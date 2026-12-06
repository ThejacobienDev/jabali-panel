package commands

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/limits"
)

func TestUserLimitsApplyActiveCgroup(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{
		"cpu.max": "50000 100000", "memory.max": "536870912", "memory.high": "482344960",
		"memory.current": "134217728", "pids.max": "100",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want := limits.EffectiveLimits{CPUQuotaPercent: 100, MemoryLimitMB: 1024, MaxTasks: 200}
	if err := applyActiveUserCgroupLimits(context.Background(), dir, want); err != nil {
		t.Fatal(err)
	}
	check := func(name, expected string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.TrimSpace(string(data)) != expected {
			t.Fatalf("%s: got %q, err %v, want %q", name, data, err, expected)
		}
	}
	check("cpu.max", "100000 100000")
	check("memory.max", "1073741824")
	check("pids.max", "200")
	want.MemoryLimitMB = 64
	if err := applyActiveUserCgroupLimits(context.Background(), dir, want); err == nil {
		t.Fatal("accepted an active memory limit below observed usage")
	}
	check("memory.max", "1073741824")
}

func TestFallbackVerifiedCgroupRetainsIOFailure(t *testing.T) {
	dir := t.TempDir()
	want := limits.EffectiveLimits{IOReadMbps: 20}
	mismatch := "set-property io: permission denied"
	if got := fallbackVerifiedCgroup(context.Background(), dir, want, mismatch); got != mismatch {
		t.Fatalf("IO failure must not be acknowledged or hidden, got %q", got)
	}
}

func TestCgroupMismatchDetailsRejectsMissingAndMalformedControllers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cpu.max"), []byte("max invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := cgroupMismatchDetails(dir, limits.EffectiveLimits{})
	for _, part := range []string{"cpu.max=", "could not read memory.max", "could not read pids.max"} {
		if !strings.Contains(got, part) {
			t.Fatalf("missing diagnostic %q in %q", part, got)
		}
	}
}
