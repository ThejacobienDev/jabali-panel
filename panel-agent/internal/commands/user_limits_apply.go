package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
	"git.jabali-panel.com/shukivaknin/jabali2/internal/limits"
)

// killProcess wraps os.FindProcess + Signal so the limits handlers
// can swap in a fake during tests. Unit tests redirect to a no-op;
// production sends a real signal.
var killProcess = func(pid int, sig os.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(sig)
}

// user.limits.apply — writes /etc/systemd/system/jabali-user-<u>.slice.d/limits.conf
// with the effective cgroups v2 directives, calls setquota for the disk
// quota, reloads systemd, and puts the values on the user's running slice
// (convergeLiveLimits), checking the kernel took them.
//
// Zero = unlimited for every field — no directive emitted, and setquota
// is called with 0 0 0 0 which clears the quota on the target mount.
// This matches the resolver's invariant so the code path for "clear one
// field" is symmetric to the v1 user.limits.clear command.

type userLimitsApplyParams struct {
	Username        string `json:"username"`
	DiskQuotaMB     uint32 `json:"disk_quota_mb"`
	CPUQuotaPercent uint32 `json:"cpu_quota_percent"`
	MemoryLimitMB   uint32 `json:"memory_limit_mb"`
	IOReadMbps      uint32 `json:"io_read_mbps"`
	IOWriteMbps     uint32 `json:"io_write_mbps"`
	MaxTasks        uint32 `json:"max_tasks"`
	// QuotaMount is the explicit filesystem mount path for setquota.
	// Panel-api resolves it from limits.QuotaMountFor("/home") on startup
	// and passes it on every call — we NEVER use `setquota -a` (ADR-0032
	// §3). Empty string means "skip quota apply" (cgroups-only install).
	QuotaMount   string `json:"quota_mount"`
	VerifyCgroup bool   `json:"verify_cgroup,omitempty"`
}

type userLimitsApplyResponse struct {
	Username       string `json:"username"`
	DropinPath     string `json:"dropin_path"`
	CgroupApplied  bool   `json:"cgroup_applied"`
	CgroupVerified bool   `json:"cgroup_verified,omitempty"`
	QuotaApplied   bool   `json:"quota_applied"`
	// Set when cgroup state doesn't match the rendered directive after
	// daemon-reload — drop-in is on disk but the kernel didn't pick it
	// up. Reconciler logs this and retries on the next pass.
	KernelMismatch string `json:"kernel_mismatch,omitempty"`
	NoChange       bool   `json:"no_change,omitempty"`
}

func userLimitsApplyHandler(ctx context.Context, params json.RawMessage) (any, error) {
	var p userLimitsApplyParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: fmt.Sprintf("failed to parse params: %v", err),
		}
	}
	if !userSliceUsernameRegex.MatchString(p.Username) {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: fmt.Sprintf("invalid username %q", p.Username),
		}
	}

	// Defense-in-depth bounds validation — API layer validates, we
	// validate again here so a stray internal call can't slip through.
	effective := limits.EffectiveLimits{
		DiskQuotaMB:     p.DiskQuotaMB,
		CPUQuotaPercent: p.CPUQuotaPercent,
		MemoryLimitMB:   p.MemoryLimitMB,
		IOReadMbps:      p.IOReadMbps,
		IOWriteMbps:     p.IOWriteMbps,
		MaxTasks:        p.MaxTasks,
	}
	if err := effective.Validate(); err != nil {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: err.Error(),
		}
	}

	testMutex.Lock()
	systemdRootFn := systemdRoot
	runCmdFn := runCmd
	testMutex.Unlock()
	root := systemdRootFn()
	if root == "/etc/systemd/system" {
		if err := checkUserCgroupMemory(userCgroupPath(p.Username), effective.MemoryLimitMB); err != nil {
			return nil, &agentwire.AgentError{Code: agentwire.CodeInternal, Message: err.Error()}
		}
	}

	dropinDir := filepath.Join(root, fmt.Sprintf("jabali-user-%s.slice.d", p.Username))
	dropinPath := filepath.Join(dropinDir, "limits.conf")
	content := buildLimitsDropinContent(effective)

	// Idempotent: if drop-in content matches, we still call
	// daemon-reload (cheap, ensures verification below runs), but we
	// skip the write.
	existing, _ := os.ReadFile(dropinPath)
	noChange := bytes.Equal(existing, []byte(content))

	if !noChange {
		if err := os.MkdirAll(dropinDir, 0755); err != nil {
			return nil, &agentwire.AgentError{
				Code:    agentwire.CodeInternal,
				Message: fmt.Sprintf("mkdir %s: %v", dropinDir, err),
			}
		}
		if content == "" {
			// All zeros → no directives. Remove any existing drop-in to
			// avoid a stale file. (limits.clear covers the standalone
			// case; this catches "admin set everything back to package
			// defaults via an override.")
			if _, err := os.Stat(dropinPath); err == nil {
				if err := os.Remove(dropinPath); err != nil {
					return nil, &agentwire.AgentError{
						Code:    agentwire.CodeInternal,
						Message: fmt.Sprintf("remove stale drop-in: %v", err),
					}
				}
			}
		} else {
			if err := writeFileAtomically(dropinPath, []byte(content), 0644); err != nil {
				return nil, &agentwire.AgentError{
					Code:    agentwire.CodeInternal,
					Message: fmt.Sprintf("write drop-in: %v", err),
				}
			}
		}
	}

	// Disk quota — applied unconditionally, before the no-change early
	// return below. It does NOT depend on the cgroup drop-in content: a
	// raise that touches only disk_quota_mb leaves the drop-in bytes
	// identical (buildLimitsDropinContent renders no disk directive), so
	// gating setquota behind the drop-in diff dropped the new ceiling on
	// the floor (GH #1660). setquota is idempotent and cheap, so we run
	// it every call. Skipping when no mount is supplied lets the same
	// command work on cgroups-only hosts (early ops testing, CI).
	var quotaApplied bool
	if p.QuotaMount != "" {
		// setquota expects block counts in 1KB units; disk_quota_mb is MB,
		// so multiply by 1024. Zero → clears the quota (unlimited).
		blocks := uint64(p.DiskQuotaMB) * 1024
		blocksStr := fmt.Sprintf("%d", blocks)
		if _, stderr, err := runCmdFn(ctx, "setquota",
			"-u", p.Username,
			blocksStr, blocksStr, "0", "0",
			p.QuotaMount,
		); err != nil {
			return nil, &agentwire.AgentError{
				Code:    agentwire.CodeInternal,
				Message: fmt.Sprintf("setquota: %v (%s)", err, strings.TrimSpace(string(stderr))),
			}
		}
		quotaApplied = true
	}

	verifyCgroup := p.VerifyCgroup && root == "/etc/systemd/system"
	if noChange {
		resp := &userLimitsApplyResponse{Username: p.Username, DropinPath: dropinPath, CgroupApplied: true, QuotaApplied: quotaApplied, NoChange: true}
		if root == "/etc/systemd/system" {
			// Verification must re-apply IO: cgroup verification below checks
			// CPU, memory and tasks, but does not inspect per-device io.max.
			mismatch := convergeLiveLimits(ctx, runCmdFn, p.Username, effective, verifyCgroup)
			if verifyCgroup && mismatch != "" {
				mismatch = fallbackVerifiedCgroup(ctx, userCgroupPath(p.Username), effective, mismatch)
			}
			if verifyCgroup && mismatch == "" {
				mismatch = verifyCgroupState(p.Username, effective, true)
			}
			if mismatch != "" {
				resp.KernelMismatch = mismatch
				resp.CgroupApplied = false
			}
			resp.CgroupVerified = verifyCgroup && mismatch == ""
		}
		return resp, nil
	}

	// SIGHUP to PID 1 is systemd's daemon-reload: it loads the changed
	// drop-in, which is what a slice gets when it next starts (a reboot).
	// It does not re-apply limits to a slice that is already running;
	// convergeLiveLimits below does that.
	if err := killProcess(1, syscall.SIGHUP); err != nil {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInternal,
			Message: fmt.Sprintf("kill -HUP 1: %v", err),
		}
	}
	// systemd processes SIGHUP-induced daemon-reload async. Give
	// it a beat so the kernel-state verification below sees the
	// new drop-in.
	time.Sleep(250 * time.Millisecond)

	resp := &userLimitsApplyResponse{
		Username:       p.Username,
		DropinPath:     dropinPath,
		CgroupApplied:  true,
		CgroupVerified: verifyCgroup,
		QuotaApplied:   quotaApplied,
		NoChange:       noChange,
	}

	// Put the new values on the running slice and check the kernel took
	// them (review M10). Skipped against a test JABALI_SYSTEMD_ROOT: the
	// kernel and systemd know nothing of fake slice files.
	if root == "/etc/systemd/system" {
		mismatch := convergeLiveLimits(ctx, runCmdFn, p.Username, effective, true)
		if verifyCgroup && mismatch != "" {
			mismatch = fallbackVerifiedCgroup(ctx, userCgroupPath(p.Username), effective, mismatch)
		}
		if verifyCgroup && mismatch == "" {
			mismatch = verifyCgroupState(p.Username, effective, true)
		}
		if mismatch != "" {
			resp.KernelMismatch = mismatch
			resp.CgroupApplied = false
		}
	}

	return resp, nil
}

// limitsCgroupParent is where systemd realizes jabali-user-<u>.slice (a var
// so tests can point it at a temp dir).
var limitsCgroupParent = "/sys/fs/cgroup/jabali.slice/jabali-user.slice"

// liveLimitsProps renders the `systemctl set-property` assignments for every
// directive buildLimitsDropinContent can write, with systemd's reset value for
// a field that is 0 (unlimited), so the runtime values never keep a limit the
// drop-in no longer has. IO comes back separately (see convergeLiveLimits).
func liveLimitsProps(e limits.EffectiveLimits) (props, ioProps []string) {
	cpu, mem, high, tasks := "CPUQuota=", "MemoryMax=infinity", "MemoryHigh=infinity", "TasksMax=infinity"
	if e.CPUQuotaPercent > 0 {
		cpu = fmt.Sprintf("CPUQuota=%d%%", e.CPUQuotaPercent)
	}
	if e.MemoryLimitMB > 0 {
		mem = fmt.Sprintf("MemoryMax=%dM", e.MemoryLimitMB)
		high = fmt.Sprintf("MemoryHigh=%dM", limits.MemoryHighMB(e.MemoryLimitMB))
	}
	if e.MaxTasks > 0 {
		tasks = fmt.Sprintf("TasksMax=%d", e.MaxTasks)
	}
	rd, wr := "IOReadBandwidthMax=", "IOWriteBandwidthMax="
	if e.IOReadMbps > 0 {
		rd = fmt.Sprintf("IOReadBandwidthMax=/ %dM", e.IOReadMbps)
	}
	if e.IOWriteMbps > 0 {
		wr = fmt.Sprintf("IOWriteBandwidthMax=/ %dM", e.IOWriteMbps)
	}
	return []string{cpu, mem, high, tasks}, []string{rd, wr}
}

// convergeLiveLimits makes a running user slice's cgroup match want. A
// daemon-reload loads a changed drop-in but leaves a slice that is already
// running on its old limits until it restarts, which in practice is the next
// reboot. `systemctl set-property --runtime` applies them now; systemd keeps
// those values under /run/systemd/system.control until reboot, when the
// drop-in alone applies again (both carry every property, so they agree).
//
// force runs set-property after a drop-in change; otherwise it runs only when
// the kernel differs from want. Returns "" when the kernel matches or the slice
// is not running (its drop-in applies when it starts), else what still differs.
func convergeLiveLimits(ctx context.Context, run func(context.Context, string, ...string) ([]byte, []byte, error), username string, want limits.EffectiveLimits, force bool) string {
	cgroupDir := filepath.Join(limitsCgroupParent, fmt.Sprintf("jabali-user-%s.slice", username))
	if _, err := os.Stat(cgroupDir); err != nil {
		return ""
	}
	if !force && cgroupMismatchDetails(cgroupDir, want) == "" {
		return ""
	}
	unit := fmt.Sprintf("jabali-user-%s.slice", username)
	props, ioProps := liveLimitsProps(want)
	var notes []string
	if _, stderr, err := run(ctx, "systemctl", append([]string{"set-property", "--runtime", unit}, props...)...); err != nil {
		notes = append(notes, fmt.Sprintf("set-property: %v (%s)", err, strings.TrimSpace(string(stderr))))
	}
	// IO in its own call: where "/" resolves to no block device, the IO
	// assignment must not keep the CPU, memory and task limits from applying.
	if _, stderr, err := run(ctx, "systemctl", append([]string{"set-property", "--runtime", unit}, ioProps...)...); err != nil {
		notes = append(notes, fmt.Sprintf("set-property io: %v (%s)", err, strings.TrimSpace(string(stderr))))
	}
	if mismatch := cgroupMismatchDetails(cgroupDir, want); mismatch != "" {
		notes = append(notes, mismatch)
	}
	return strings.Join(notes, "; ")
}

// cgroupMismatchDetails reports every missing or differing controller so an
// operator can see all failures in a single convergence pass.
func cgroupMismatchDetails(dir string, want limits.EffectiveLimits) string {
	var diffs []string
	for _, v := range []struct{ name, expected string }{
		{"memory.max", maxCgroupValue(uint64(want.MemoryLimitMB) * 1024 * 1024)},
		{"memory.high", maxCgroupValue(uint64(limits.MemoryHighMB(want.MemoryLimitMB)) * 1024 * 1024)},
		{"pids.max", maxCgroupValue(uint64(want.MaxTasks))},
	} {
		data, err := os.ReadFile(filepath.Join(dir, v.name))
		if err != nil {
			diffs = append(diffs, "could not read "+v.name)
			continue
		}
		if got := strings.TrimSpace(string(data)); got != v.expected {
			diffs = append(diffs, fmt.Sprintf("%s=%s want=%s", v.name, got, v.expected))
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "cpu.max"))
	if err != nil {
		diffs = append(diffs, "could not read cpu.max")
	} else {
		got := strings.TrimSpace(string(data))
		fields := strings.Fields(got)
		periodOK := false
		if len(fields) == 2 {
			period, err := strconv.ParseUint(fields[1], 10, 64)
			periodOK = err == nil && period > 0
		}
		if !periodOK || !cpuMaxMatches(got, want.CPUQuotaPercent) {
			diffs = append(diffs, fmt.Sprintf("cpu.max=%q want=%d%%", got, want.CPUQuotaPercent))
		}
	}
	return strings.Join(diffs, "; ")
}

// buildLimitsDropinContent renders the [Slice] drop-in body. Returns
// empty string when every field is zero (caller deletes any existing
// drop-in rather than writing a no-op file).
func buildLimitsDropinContent(e limits.EffectiveLimits) string {
	var b strings.Builder
	b.WriteString("[Slice]\n")
	hasAny := false
	if e.CPUQuotaPercent > 0 {
		fmt.Fprintf(&b, "CPUQuota=%d%%\n", e.CPUQuotaPercent)
		hasAny = true
	}
	if e.MemoryLimitMB > 0 {
		fmt.Fprintf(&b, "MemoryMax=%dM\n", e.MemoryLimitMB)
		fmt.Fprintf(&b, "MemoryHigh=%dM\n", limits.MemoryHighMB(e.MemoryLimitMB))
		hasAny = true
	}
	if e.IOReadMbps > 0 {
		// systemd expects path + bandwidth. We apply to /, the block-
		// device root — cgroup v2 IO controller aggregates per-device
		// but the "/" path works as a catch-all for hosting workloads.
		fmt.Fprintf(&b, "IOReadBandwidthMax=/ %dM\n", e.IOReadMbps)
		hasAny = true
	}
	if e.IOWriteMbps > 0 {
		fmt.Fprintf(&b, "IOWriteBandwidthMax=/ %dM\n", e.IOWriteMbps)
		hasAny = true
	}
	if e.MaxTasks > 0 {
		fmt.Fprintf(&b, "TasksMax=%d\n", e.MaxTasks)
		hasAny = true
	}
	if !hasAny {
		return ""
	}
	return b.String()
}

// verifyCgroupState reads the cgroup v2 property files after
// daemon-reload and checks they match what we asked for. Returns a
// diagnostic string on mismatch (empty string on success). Non-fatal
// to the caller — reconciler retries next pass.
//
// Why this exists: systemd `daemon-reload` on a slice that has no
// running processes still updates the unit file registration, but the
// cgroup won't exist under /sys/fs/cgroup until the slice has at
// least one live process. If the user hasn't logged in or spawned
// anything, the drop-in is authoritative but invisible to the kernel.
// We treat that case as success (no cgroup dir → no mismatch).
func userCgroupPath(username string) string {
	return "/sys/fs/cgroup/jabali.slice/jabali-user.slice/jabali-user-" + username + ".slice"
}

func maxCgroupValue(value uint64) string {
	if value == 0 {
		return "max"
	}
	return strconv.FormatUint(value, 10)
}

func checkUserCgroupMemory(cgroupDir string, memoryLimitMB uint32) error {
	if memoryLimitMB == 0 {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(cgroupDir, "memory.current"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read current cgroup memory: %w", err)
	}
	used, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return fmt.Errorf("parse current cgroup memory: %w", err)
	}
	if used > uint64(memoryLimitMB)*1024*1024 {
		return fmt.Errorf("active cgroup memory usage exceeds the requested limit")
	}
	return nil
}

// The direct fallback cannot apply or verify IO limits. Retain an IO failure
// instead of acknowledging a partially applied plan.
func fallbackVerifiedCgroup(ctx context.Context, cgroupDir string, want limits.EffectiveLimits, mismatch string) string {
	if strings.Contains(mismatch, "set-property io:") {
		return mismatch
	}
	if err := applyActiveUserCgroupLimits(ctx, cgroupDir, want); err != nil {
		return mismatch + "; fallback: " + err.Error()
	}
	return verifyCgroupDirectory(cgroupDir, want, true)
}

func applyActiveUserCgroupLimits(ctx context.Context, cgroupDir string, want limits.EffectiveLimits) error {
	// All paths are named cgroup v2 controller files under the validated
	// Jabali user slice. Never create files or accept a path over the wire.
	if err := checkUserCgroupMemory(cgroupDir, want.MemoryLimitMB); err != nil {
		return err
	}
	cpuPath := filepath.Join(cgroupDir, "cpu.max")
	data, err := os.ReadFile(cpuPath)
	if err != nil {
		return fmt.Errorf("could not read the active user cgroup: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return fmt.Errorf("cpu.max contains an invalid period")
	}
	period, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || period < 1000 || period > 1000000 {
		return fmt.Errorf("cpu.max contains an invalid period")
	}
	cpu := maxCgroupValue(uint64(want.CPUQuotaPercent)*period/100) + " " + fields[1]
	for _, limit := range []struct {
		file, value string
	}{
		{"cpu.max", cpu},
		{"memory.high", maxCgroupValue(uint64(limits.MemoryHighMB(want.MemoryLimitMB)) * 1024 * 1024)},
		{"memory.max", maxCgroupValue(uint64(want.MemoryLimitMB) * 1024 * 1024)},
		{"pids.max", maxCgroupValue(uint64(want.MaxTasks))},
	} {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(cgroupDir, limit.file)
		current, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read cgroup %s: %w", limit.file, err)
		}
		if strings.TrimSpace(string(current)) == limit.value {
			continue
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return fmt.Errorf("open cgroup %s: %w", limit.file, err)
		}
		_, err = file.WriteString(limit.value + "\n")
		closeErr := file.Close()
		if err != nil {
			return fmt.Errorf("set cgroup %s: %w", limit.file, err)
		}
		if closeErr != nil {
			return fmt.Errorf("close cgroup %s: %w", limit.file, closeErr)
		}
	}
	return nil
}

func verifyCgroupState(username string, want limits.EffectiveLimits, requireActive bool) string {
	return verifyCgroupDirectory(userCgroupPath(username), want, requireActive)
}

func verifyCgroupDirectory(cgroupDir string, want limits.EffectiveLimits, requireActive bool) string {
	if _, err := os.Stat(cgroupDir); os.IsNotExist(err) {
		// Slice not active (no processes yet). Drop-in is on disk;
		// first process that lands in the slice will inherit the
		// right limits via the unit's config. Not a mismatch.
		if requireActive {
			return "user cgroup is inactive"
		}
		return ""
	} else if err != nil {
		return "could not inspect the user cgroup"
	}
	for _, limit := range []struct {
		file  string
		value uint64
	}{
		{"memory.max", uint64(want.MemoryLimitMB) * 1024 * 1024},
		{"memory.high", uint64(limits.MemoryHighMB(want.MemoryLimitMB)) * 1024 * 1024},
		{"pids.max", uint64(want.MaxTasks)},
	} {
		if limit.value == 0 && !requireActive {
			continue
		}
		expected := maxCgroupValue(limit.value)
		data, err := os.ReadFile(filepath.Join(cgroupDir, limit.file))
		if err != nil {
			return "could not read " + limit.file
		}
		if got := strings.TrimSpace(string(data)); got != expected {
			return fmt.Sprintf("%s=%s want=%s", limit.file, got, expected)
		}
	}
	// cpu.max format: "<quota> <period>" — period default 100000us.
	// CPUQuota=200% → 200000 quota / 100000 period = 2.0 cores.
	if want.CPUQuotaPercent > 0 || requireActive {
		data, err := os.ReadFile(filepath.Join(cgroupDir, "cpu.max"))
		if err != nil {
			return "could not read cpu.max"
		}
		fields := strings.Fields(string(data))
		if len(fields) != 2 {
			return "cpu.max contains an invalid quota period"
		}
		if want.CPUQuotaPercent == 0 {
			if fields[0] != "max" {
				return fmt.Sprintf("cpu.max=%s want=max", fields[0])
			}
			return ""
		}
		quota, quotaErr := strconv.ParseUint(fields[0], 10, 64)
		period, periodErr := strconv.ParseUint(fields[1], 10, 64)
		if quotaErr != nil || periodErr != nil || period == 0 ||
			math.Abs(float64(quota)*100/float64(period)-float64(want.CPUQuotaPercent)) > 0.1 {
			return fmt.Sprintf("cpu.max=%s want=%d%%", strings.Join(fields, " "), want.CPUQuotaPercent)
		}
	}
	return ""
}

// cpuMaxMatches reports whether cpu.max ("<quota> <period>" or "max <period>")
// holds percent of one CPU (0 = no quota). systemd turns CPUQuota=150% into
// "150000 100000"; a difference under 1% is rounding, not a mismatch.
func cpuMaxMatches(cpuMax string, percent uint32) bool {
	f := strings.Fields(cpuMax)
	if len(f) != 2 {
		return true // not a format we know: leave it alone rather than re-apply every pass
	}
	if percent == 0 {
		return f[0] == "max"
	}
	quota, err1 := strconv.ParseInt(f[0], 10, 64)
	period, err2 := strconv.ParseInt(f[1], 10, 64)
	if err1 != nil || err2 != nil || period <= 0 {
		return false
	}
	diff := quota*100 - int64(percent)*period
	if diff < 0 {
		diff = -diff
	}
	return diff < period
}

// The service readiness check is read-only. Require PHP worker membership
// in the intended cgroup as well as live controller values.
func userLimitsVerifyHandler(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Username        string `json:"username"`
		CPUQuotaPercent uint32 `json:"cpu_quota_percent"`
		MemoryLimitMB   uint32 `json:"memory_limit_mb"`
		MaxTasks        uint32 `json:"max_tasks"`
	}
	if err := json.Unmarshal(params, &p); err != nil || !userSliceUsernameRegex.MatchString(p.Username) {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInvalidArgument, Message: "invalid resource verification request"}
	}
	effective := limits.EffectiveLimits{
		CPUQuotaPercent: p.CPUQuotaPercent,
		MemoryLimitMB:   p.MemoryLimitMB,
		MaxTasks:        p.MaxTasks,
	}
	if err := effective.Validate(); err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInvalidArgument, Message: err.Error()}
	}
	verified := verifyTenantPHPCgroup(userCgroupPath(p.Username), p.Username, effective)
	return map[string]bool{"verified": verified}, nil
}

func verifyTenantPHPCgroup(cgroupDir, username string, effective limits.EffectiveLimits) bool {
	fpmProcs := filepath.Join(cgroupDir, "jabali-fpm@"+username+".service", "cgroup.procs")
	procs, err := os.ReadFile(fpmProcs)
	return err == nil && strings.TrimSpace(string(procs)) != "" && verifyCgroupDirectory(cgroupDir, effective, true) == ""
}

func init() {
	Default.Register("user.limits.apply", userLimitsApplyHandler)
	Default.Register("user.limits.verify", userLimitsVerifyHandler)
}
