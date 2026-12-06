package limits

import (
	"context"
	"encoding/json"
	"fmt"
)

// AgentCaller is the minimal agent surface LimitsPlan.Execute needs — satisfied
// structurally by the panel's agent client, so the limits package stays free of
// any dependency on it.
type AgentCaller interface {
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
}

// PlanKind is Apply (converge the effective limits) or Clear (the user must be
// unlimited — remove any drop-in + POSIX quota a previously-assigned package
// left behind).
type PlanKind int

const (
	PlanApply PlanKind = iota
	PlanClear
)

// LimitsPlan is the typed Apply/Clear decision for one user's effective resource
// limits, shared by the Reconciler and the operator CLI so both emit identical
// plans for identical stored state (JAB-309). The REST layer computes the same
// effective limits for its read view via Resolve but does not dispatch.
type LimitsPlan struct {
	Kind      PlanKind
	Effective EffectiveLimits // meaningful only for PlanApply
	// QuotaMount is the setquota mount path passed to the agent. For Apply it is
	// gated by the disk-quota feature toggle ("" when disabled, so the agent's
	// setquota step short-circuits while cgroup limits still apply). For Clear it
	// is ALWAYS the raw mount: removing a POSIX quota needs the mount even when
	// the feature is currently disabled, or a stale quota from a prior package
	// survives on disk — the exact "old quota wall" a clear exists to remove.
	QuotaMount string
	// Shares is what the user's isolated FTP/SFTP accounts hold of its disk
	// quota; the user's own uid gets the rest (TenantDiskQuotaMB).
	Shares IsolatedShares
}

// PlanFor computes the plan from stored state. No package AND no override → the
// user must be unlimited, so Clear (skipping instead would leave stale quota +
// cgroup drop-ins on the host). Otherwise Apply the resolved effective limits,
// with the user's own disk limit leaving room for shares.
func PlanFor(pkg *PackageLimits, override *OverrideLimits, quotaEnabled bool, quotaMount string, shares IsolatedShares) LimitsPlan {
	if pkg == nil && override == nil {
		return LimitsPlan{Kind: PlanClear, QuotaMount: quotaMount}
	}
	applyMount := quotaMount
	if !quotaEnabled {
		applyMount = ""
	}
	return LimitsPlan{Kind: PlanApply, Effective: Resolve(pkg, override), QuotaMount: applyMount, Shares: shares}
}

// Execute dispatches the plan and reports any remaining kernel mismatch.
func (p LimitsPlan) Execute(ctx context.Context, ag AgentCaller, username string) (string, error) {
	return p.execute(ctx, ag, username, false)
}

// ExecuteVerified requires strict confirmation of active cgroup and disk limits.
func (p LimitsPlan) ExecuteVerified(ctx context.Context, ag AgentCaller, username string) error {
	_, err := p.execute(ctx, ag, username, true)
	return err
}

func (p LimitsPlan) execute(ctx context.Context, ag AgentCaller, username string, verify bool) (string, error) {
	method := "user.limits.apply"
	params := map[string]any{
		"username": username, "disk_quota_mb": p.TenantDiskQuotaMB(),
		"cpu_quota_percent": p.Effective.CPUQuotaPercent, "memory_limit_mb": p.Effective.MemoryLimitMB,
		"io_read_mbps": p.Effective.IOReadMbps, "io_write_mbps": p.Effective.IOWriteMbps,
		"max_tasks": p.Effective.MaxTasks, "quota_mount": p.QuotaMount,
	}
	if p.Kind == PlanClear {
		method = "user.limits.clear"
		params = map[string]any{"username": username, "quota_mount": p.QuotaMount}
	} else if verify {
		params["verify_cgroup"] = true
	}
	raw, err := ag.Call(ctx, method, params)
	if err != nil {
		return "", err
	}
	var result struct {
		KernelMismatch string `json:"kernel_mismatch"`
		CgroupApplied  bool   `json:"cgroup_applied"`
		CgroupVerified bool   `json:"cgroup_verified"`
		QuotaApplied   bool   `json:"quota_applied"`
	}
	if err := json.Unmarshal(raw, &result); err != nil && verify {
		return "", fmt.Errorf("decode resource verification: %w", err)
	}
	if verify && p.Kind == PlanApply && (!result.CgroupVerified || !result.CgroupApplied || (p.QuotaMount != "" && !result.QuotaApplied)) {
		return result.KernelMismatch, fmt.Errorf("agent did not confirm cgroup limits or the enabled disk quota")
	}
	return result.KernelMismatch, nil
}

// VerifyCgroup reads the live PHP slice and compares it with the resolved
// CPU, memory and process limits. It does not mutate the unit or disk quota.
func (p LimitsPlan) VerifyCgroup(ctx context.Context, ag AgentCaller, username string) (bool, error) {
	if p.Kind != PlanApply {
		return false, nil
	}
	raw, err := ag.Call(ctx, "user.limits.verify", map[string]any{
		"username":          username,
		"cpu_quota_percent": p.Effective.CPUQuotaPercent,
		"memory_limit_mb":   p.Effective.MemoryLimitMB,
		"max_tasks":         p.Effective.MaxTasks,
	})
	if err != nil {
		return false, err
	}
	var result struct {
		Verified bool `json:"verified"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return false, fmt.Errorf("decode cgroup verification: %w", err)
	}
	return result.Verified, nil
}

// Describe renders the plan for a dry-run, without dispatching.
func (p LimitsPlan) Describe(username string) string {
	if p.Kind == PlanClear {
		return fmt.Sprintf("clear  %s (no package or override — remove limits)", username)
	}
	return fmt.Sprintf("apply  %s (disk=%dMB of %dMB, %dMB to isolated accounts cpu=%d%% mem=%dMB io_r=%d io_w=%d tasks=%d quota_mount=%q)",
		username, p.TenantDiskQuotaMB(), p.Effective.DiskQuotaMB, p.Shares.SharesMB, p.Effective.CPUQuotaPercent, p.Effective.MemoryLimitMB,
		p.Effective.IOReadMbps, p.Effective.IOWriteMbps, p.Effective.MaxTasks, p.QuotaMount)
}
