package commands

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
)

const verifiedForgetJob = "01AC8SJ89CY6ECME3NPF62TFGG"
const verifiedForgetUser = "01AC8SJ89CY6ECME3NPF62TFGA"

type verifiedForgetFake struct {
	before, after      []backup.Snapshot
	reads, forgets     int
	readErr, forgetErr error
	ids                []string
	prune              bool
	onForget           func()
	t                  *testing.T
}

func (f *verifiedForgetFake) Snapshots(_ context.Context, tags []backup.Tag) ([]backup.Snapshot, error) {
	f.t.Helper()
	if !reflect.DeepEqual(tags, []backup.Tag{backup.MakeTag(backup.TagKeyJobID, verifiedForgetJob)}) {
		f.t.Fatal("read must use the original job namespace")
	}
	f.reads++
	if f.reads == 1 {
		return f.before, nil
	}
	return f.after, f.readErr
}

func (f *verifiedForgetFake) ForgetIDs(_ context.Context, ids []string, prune bool) ([]byte, error) {
	f.forgets++
	f.ids, f.prune = append([]string{}, ids...), prune
	if f.onForget != nil {
		f.onForget()
	}
	return nil, f.forgetErr
}

func verifiedForgetFixture(t *testing.T) (backupForgetVerifiedParams, *verifiedForgetFake, string) {
	t.Helper()
	p := backupForgetVerifiedParams{backupForgetParams: backupForgetParams{JobID: verifiedForgetJob, UserID: verifiedForgetUser, Kind: backup.KindAccountBackup}, Contract: backupDeleteContract, ExpectedSnapshotID: strings.Repeat("a", 64)}
	f := &verifiedForgetFake{t: t, before: []backup.Snapshot{
		{ID: p.ExpectedSnapshotID, Tags: backup.ToStrings(backup.AccountBackupTags(p.JobID, p.UserID, "", backup.StageManifest))},
		{ID: strings.Repeat("b", 64), Tags: backup.ToStrings(backup.AccountBackupTags(p.JobID, p.UserID, "", backup.StageHome))},
	}}
	return p, f, filepath.Join(t.TempDir(), "restore.lock")
}

func TestBackupForgetVerifiedExactIDsAndReadback(t *testing.T) {
	p, f, lock := verifiedForgetFixture(t)
	out, err := backupForgetVerified(context.Background(), p, f, lock)
	if err != nil || out == nil || !out.Verified || out.Removed != 2 || out.Remaining != 0 || f.forgets != 1 || f.reads != 2 || f.prune ||
		!reflect.DeepEqual(f.ids, []string{p.ExpectedSnapshotID, strings.Repeat("b", 64)}) {
		t.Fatalf("unverified removal: %+v %v %+v", out, err, f)
	}
	raw, _ := json.Marshal(out)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	if decoded["remaining"] != float64(0) || decoded["job_id"] != p.JobID || decoded["user_id"] != p.UserID || decoded["snapshot_id"] != p.ExpectedSnapshotID {
		t.Fatalf("incomplete serialized ACK: %s", raw)
	}
}

func TestBackupForgetVerifiedRejectsProtectedOrChangedSnapshots(t *testing.T) {
	for _, name := range []string{"empty", "duplicate", "owner", "job", "kind", "blanket", "schedule", "snapshot", "manifest", "two_manifests", "ambiguous_tags", "remote", "unknown_contract"} {
		t.Run(name, func(t *testing.T) {
			p, f, lock := verifiedForgetFixture(t)
			switch name {
			case "empty":
				f.before = nil
			case "duplicate":
				f.before = append(f.before, f.before[0])
			case "owner":
				f.before[0].Tags[3] = "user-id=01AC8SJ89CY6ECME3NPF62TFGB"
			case "job":
				f.before[0].Tags[2] = "job-id=01AC8SJ89CY6ECME3NPF62TFGH"
			case "kind":
				f.before[0].Tags[1] = "kind=system_backup"
			case "blanket":
				f.before[0].Tags[0] = "foreign"
			case "schedule":
				f.before[0].Tags = append(f.before[0].Tags, "schedule-id=operator-baseline")
			case "snapshot":
				f.before[0].ID = strings.Repeat("c", 64)
			case "manifest":
				f.before[0].Tags[4] = "stage=home"
			case "two_manifests":
				f.before[1].Tags[4] = "stage=manifest"
			case "ambiguous_tags":
				f.before[0].Tags = append(f.before[0].Tags, "user-id="+p.UserID)
			case "remote":
				p.RepoURL = "sftp:operator@example:/repo"
			case "unknown_contract":
				p.Contract = "verified-delete-v2"
			}
			if out, err := backupForgetVerified(context.Background(), p, f, lock); err == nil || out != nil || f.forgets != 0 {
				t.Fatal("unsafe forget dispatched")
			}
		})
	}
}

func TestBackupForgetVerifiedRestoreLockBlocksForget(t *testing.T) {
	p, f, lock := verifiedForgetFixture(t)
	lf, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	if out, err := backupForgetVerified(context.Background(), p, f, lock); !errors.Is(err, ErrRestoreLocked) || out != nil || f.forgets != 0 || f.reads != 0 {
		t.Fatal("restore lock did not prevent deletion")
	}
}

func TestBackupForgetVerifiedUncertainEffectNeverAcknowledged(t *testing.T) {
	for _, name := range []string{"forget_error", "read_error", "remaining", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			p, f, lock := verifiedForgetFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch name {
			case "forget_error":
				f.forgetErr = errors.New("lost response after forget")
			case "read_error":
				f.readErr = errors.New("repository unreadable")
			case "remaining":
				f.after = f.before[:1]
			case "cancelled":
				f.onForget = cancel
			}
			if out, err := backupForgetVerified(ctx, p, f, lock); err == nil || out != nil || f.forgets != 1 {
				t.Fatal("uncertain effect was accepted or repeated")
			}
		})
	}
}

func TestBackupForgetVerifiedCapability(t *testing.T) {
	out, err := agentVersionHandler(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"backup_forget_verified_v1"`) {
		t.Fatal("agent did not advertise contract")
	}
}

func TestBackupForgetVerifiedCommandIsClosedDuringAgentRollback(t *testing.T) {
	old := NewRegistry()
	legacyCalls := 0
	old.Register("backup.forget", func(context.Context, json.RawMessage) (any, error) { legacyCalls++; return nil, nil })
	p, _, _ := verifiedForgetFixture(t)
	raw, _ := json.Marshal(p)
	if _, err := old.Dispatch(context.Background(), "backup.forget_verified", raw); err == nil || err.Code != agentwire.CodeUnknownCommand || legacyCalls != 0 {
		t.Fatal("old agent dispatched legacy deletion")
	}
	if _, err := Default.Dispatch(context.Background(), "backup.forget_verified", json.RawMessage(`{}`)); err == nil || err.Code != agentwire.CodeInvalidArgument {
		t.Fatal("verified handler is absent or accepts invalid input")
	}
}

func TestBackupForgetVerifiedHandlerUsesExistingBackupSlot(t *testing.T) {
	p, _, _ := verifiedForgetFixture(t)
	raw, _ := json.Marshal(p)
	if _, ok := defaultJobSlots.acquire("backup", p.UserID, "", "another-backup"); !ok {
		t.Fatal("test slot occupied")
	}
	defer defaultJobSlots.release("backup", p.UserID, "")
	_, err := Default.Dispatch(context.Background(), "backup.forget_verified", raw)
	if err == nil || err.Code != agentwire.CodeFailedPrecondition {
		t.Fatal("handler bypassed backup slot")
	}
}
