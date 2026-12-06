//go:build !jabali_upstream

package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/notifications"
)

func TestYaseirRejectsSelfUpdateBeforeWork(t *testing.T) {
	// A nil command would panic if the updater advanced past the guard.
	if err := runUpdate(nil, nil); err == nil || !strings.Contains(err.Error(), "Yaseir-managed") {
		t.Fatalf("managed self-update must fail before work: %v", err)
	}
}

func TestYaseirSecurityAdvisoryKeepsAptAndWarnsWithoutClaimingFix(t *testing.T) {
	git, commits := feedRepo(t)
	calls := &hostCalls{}
	h := testHost(git, calls)
	h.YaseirManaged = true
	adv := jabaliAdvisory(commits["m2"], commits["m3"])
	adv.Apt = true
	state := &advisoryState{}
	lines := joined(processAdvisory(h, adv, state))
	if calls.apt != 1 || calls.update != 0 || calls.converger != 0 || state.Fixed {
		t.Fatalf("unexpected advisory actions: %+v state %+v", calls, state)
	}
	if !strings.Contains(lines, "automatic application has not been verified") {
		t.Fatalf("missing managed warning: %s", lines)
	}
	if lines := processAdvisory(h, adv, state); len(lines) != 0 {
		t.Fatalf("duplicate notice: %v", lines)
	}
}

func TestYaseirOldAdvisoryIsReportedWithoutReplayingApt(t *testing.T) {
	git, commits := feedRepo(t)
	for _, state := range []*advisoryState{{}, {FirstSeen: testHost(git, &hostCalls{}).Now(), Ignored: true}, {FirstSeen: testHost(git, &hostCalls{}).Now(), Fixed: true}} {
		calls := &hostCalls{}
		h := testHost(git, calls)
		h.YaseirManaged = true
		adv := jabaliAdvisory(commits["m2"], "")
		adv.Published, adv.Apt = "2025-01-01", true
		lines := joined(processAdvisory(h, adv, state))
		if calls.apt != 0 || calls.update != 0 || state.Fixed || !strings.Contains(lines, "Yaseir-managed") {
			t.Fatalf("old advisory not reported safely: calls=%+v lines=%q", calls, lines)
		}
	}
}

func TestYaseirPreservesAptRefreshSubcommand(t *testing.T) {
	cmd, _, err := newUpdateCmd().Find([]string{"apt-refresh"})
	if err != nil || cmd == nil || cmd.Name() != "apt-refresh" {
		t.Fatalf("apt-refresh must remain a separate subcommand: %v", err)
	}
}

func TestYaseirAdvisoryNotificationRetries(t *testing.T) {
	root := privateTempDir(t)
	adv := jabaliAdvisory(strings.Repeat("a", 40), "")
	body, err := json.Marshal(securityFeed{Schema: 1, Advisories: []securityAdvisory{adv}})
	if err != nil {
		t.Fatal(err)
	}
	calls := &hostCalls{}
	var alerts []notifications.Envelope
	fail := true
	r := securityFeedRun{
		FeedURL: "https://feed.test/advisories.json", StatePath: filepath.Join(root, "state.json"), TrustedDir: root,
		Fetch: func(context.Context, string) ([]byte, error) { return body, nil },
		Host: func(context.Context, bool) (securityFeedHost, error) {
			h := testHost(nil, calls)
			h.YaseirManaged = true
			return h, nil
		},
		Publish: func(_ context.Context, e notifications.Envelope) error {
			if fail {
				return errors.New("queue unavailable")
			}
			alerts = append(alerts, e)
			return nil
		},
		Log: func(string, ...any) {},
	}
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	fail = false
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || !strings.Contains(alerts[0].Body, "Yaseir-managed") || calls.update != 0 || calls.converger != 0 {
		t.Fatalf("notice was not retried safely: alerts=%v calls=%+v", alerts, calls)
	}
}
