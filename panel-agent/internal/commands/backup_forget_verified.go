package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
)

const backupDeleteContract = "verified-delete-v1"
const backupDeleteMaxSnapshots = 4096

var backupDeleteSnapshotRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

type backupForgetVerifiedParams struct {
	backupForgetParams
	Contract           string `json:"contract"`
	ExpectedSnapshotID string `json:"expected_snapshot_id"`
}

func validVerifiedForgetParams(p backupForgetVerifiedParams) bool {
	return p.Contract == backupDeleteContract && ulidRE.MatchString(p.JobID) && ulidRE.MatchString(p.UserID) &&
		p.Kind == backup.KindAccountBackup && backupDeleteSnapshotRE.MatchString(p.ExpectedSnapshotID) &&
		p.RepoURL == "" && p.CredentialsRef == "" && p.PasswordFile == "" && p.SFTP == nil
}

// A distinct command is required, even after a capability handshake: an
// older agent must reject this name instead of ignoring new JSON fields and
// executing legacy forget+prune during a rollback between requests.
func backupForgetVerifiedHandler(ctx context.Context, raw json.RawMessage) (any, error) {
	var p backupForgetVerifiedParams
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 4096 || decoder.Decode(&p) != nil || decoder.Decode(new(any)) != io.EOF || !validVerifiedForgetParams(p) {
		return nil, bkInvalidArg("invalid verified backup deletion")
	}
	if existing, ok := defaultJobSlots.acquire("backup", p.UserID, p.RepoURL, p.JobID); !ok {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: fmt.Sprintf("another backup operation (%s) is running", existing)}
	}
	defer defaultJobSlots.release("backup", p.UserID, p.RepoURL)
	cfg, err := bkResticConfigWithPassword("", "", "", nil)
	if err != nil {
		return nil, bkInternal("restic config", err)
	}
	return backupForgetVerified(ctx, p, backup.New(cfg), restoreLockPath)
}

func init() {
	Default.Register("backup.forget_verified", backupForgetVerifiedHandler)
}

type backupVerifiedForgetClient interface {
	Snapshots(context.Context, []backup.Tag) ([]backup.Snapshot, error)
	ForgetIDs(context.Context, []string, bool) ([]byte, error)
}

type backupVerifiedForgetResponse struct {
	Contract   string `json:"contract"`
	JobID      string `json:"job_id"`
	UserID     string `json:"user_id"`
	SnapshotID string `json:"snapshot_id"`
	Verified   bool   `json:"verified"`
	Removed    int    `json:"removed"`
	Remaining  int    `json:"remaining"`
}

// The opt-in customer contract is deliberately narrower than legacy forget:
// only a completed manual account backup in the default repository, with its
// exact manifest and all job tags verified. No global prune runs here. It can
// free a backup allowance slot; physical pack reclamation remains maintenance.
func backupForgetVerified(ctx context.Context, p backupForgetVerifiedParams, c backupVerifiedForgetClient, lockPath string) (*backupVerifiedForgetResponse, error) {
	if !validVerifiedForgetParams(p) {
		return nil, bkInvalidArg("invalid verified backup deletion")
	}
	// Selective/admin restores hold this same global flock, not jobSlots. Keep
	// it across BOTH observations and forget, while the caller also holds the
	// ordinary per-account backup slot. A restore must never lose its snapshot
	// between its manifest, database and file restore stages.
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, bkInternal("mkdir restore lock dir", err)
	}
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o640)
	if err != nil {
		return nil, bkInternal("open restore lock", err)
	}
	defer lf.Close()
	if info, err := lf.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, bkInvalidArg("unsafe restore lock")
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, ErrRestoreLocked
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	filter := []backup.Tag{backup.MakeTag(backup.TagKeyJobID, p.JobID)}
	snaps, err := c.Snapshots(ctx, filter)
	if err != nil {
		return nil, bkInternal("verify backup snapshots", err)
	}
	if len(snaps) == 0 || len(snaps) > backupDeleteMaxSnapshots {
		return nil, bkInvalidArg("backup snapshots cannot be verified")
	}
	ids := make([]string, 0, len(snaps))
	seen := make(map[string]bool, len(snaps))
	manifest := false
	for _, snap := range snaps {
		if !backupDeleteSnapshotRE.MatchString(snap.ID) || seen[snap.ID] {
			return nil, bkInvalidArg("backup snapshot identity is invalid")
		}
		seen[snap.ID] = true
		tags := make(map[string]string)
		blanket := false
		for _, tag := range snap.Tags {
			if tag == string(backup.TagBlanket) {
				blanket = true
				continue
			}
			key, value, ok := strings.Cut(tag, "=")
			if !ok {
				continue
			}
			if _, duplicate := tags[key]; duplicate {
				return nil, bkInvalidArg("ambiguous backup snapshot tags")
			}
			tags[key] = value
		}
		_, scheduled := tags[backup.TagKeyScheduleID]
		if !blanket || scheduled || tags[backup.TagKeyJobID] != p.JobID || tags[backup.TagKeyUserID] != p.UserID ||
			tags[backup.TagKeyKind] != backup.KindAccountBackup || tags[backup.TagKeyStage] == "" {
			return nil, bkInvalidArg("backup snapshot ownership cannot be verified")
		}
		if tags[backup.TagKeyStage] == backup.StageManifest {
			if manifest || snap.ID != p.ExpectedSnapshotID {
				return nil, bkInvalidArg("backup manifest changed")
			}
			manifest = true
		}
		ids = append(ids, snap.ID)
	}
	if !manifest {
		return nil, bkInvalidArg("expected backup manifest not found")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := c.ForgetIDs(ctx, ids, false); err != nil {
		return nil, bkInternal("forget verified backup", err)
	}
	// A failed or unauthorized read is not proof of absence. This is the same
	// client/repository and job namespace as the positive preflight above.
	remaining, err := c.Snapshots(ctx, filter)
	if err != nil {
		return nil, bkInternal("verify forgotten backup", err)
	}
	if len(remaining) != 0 {
		return nil, bkInternal("verify forgotten backup", fmt.Errorf("backup snapshots remain"))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &backupVerifiedForgetResponse{Contract: backupDeleteContract, JobID: p.JobID, UserID: p.UserID,
		SnapshotID: p.ExpectedSnapshotID, Verified: true, Removed: len(ids), Remaining: 0}, nil
}
