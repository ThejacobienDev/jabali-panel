package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
)

const verifiedBackupDeleteContract = "verified-delete-v1"
const capBackupForgetVerified = "backup_forget_verified_v1"

var verifiedBackupDeleteID = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
var verifiedBackupDeleteSnapshot = regexp.MustCompile(`^[a-f0-9]{64}$`)

type verifiedBackupDeleteRequest struct {
	Contract           string `json:"contract"`
	ExpectedSnapshotID string `json:"expected_snapshot_id"`
}

type verifiedBackupDeleteAck struct {
	Contract   string `json:"contract"`
	JobID      string `json:"job_id"`
	UserID     string `json:"user_id"`
	SnapshotID string `json:"snapshot_id"`
	Verified   bool   `json:"verified"`
	Removed    *int   `json:"removed"`
	Remaining  *int   `json:"remaining"`
}

func (h *meBackupHandler) verifiedDeleteAvailable(ctx context.Context) bool {
	if _, ok := h.cfg.Jobs.(repository.VerifiedManualBackupDeleter); !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return agentHasCapability(ctx, h.cfg.Agent, capBackupForgetVerified)
}

func verifiedManualBackup(job *models.BackupJob, id, owner, snapshot string) bool {
	return job != nil && job.ID == id && job.UserID == owner && job.SnapshotID == snapshot &&
		job.Kind == models.BackupJobKindAccountBackup && job.Status == models.BackupJobStatusSucceeded &&
		(job.Content == "folders" || job.Content == "full") && job.ScheduleID == nil && job.DestinationID == nil && job.RunID == nil
}

func strictBackupDeleteJSON(raw []byte, into any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into) == nil && decoder.Decode(new(any)) == io.EOF
}

// This opt-in path never treats a missing/unreadable snapshot or lost agent
// response as a successful deletion. Core keeps a durable no-replay receipt
// before calling it. A distinct URL prevents a rolled-back API from ignoring
// new JSON fields and executing legacy deletion. The old DELETE is unchanged.
func (h *meBackupHandler) deleteVerified(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := ginctx.Claims(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	var input verifiedBackupDeleteRequest
	jobID := c.Param("id")
	if err != nil || !strictBackupDeleteJSON(raw, &input) || input.Contract != verifiedBackupDeleteContract ||
		!verifiedBackupDeleteID.MatchString(jobID) || !verifiedBackupDeleteID.MatchString(claims.UserID) ||
		!verifiedBackupDeleteSnapshot.MatchString(input.ExpectedSnapshotID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_verified_delete"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), backupCallTimeout)
	defer cancel()
	if !h.verifiedDeleteAvailable(ctx) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "verified_delete_unavailable"})
		return
	}
	job, err := h.cfg.Jobs.Get(ctx, jobID)
	if err != nil || !verifiedManualBackup(job, jobID, claims.UserID, input.ExpectedSnapshotID) {
		c.JSON(http.StatusConflict, gin.H{"error": "backup_changed_or_protected"})
		return
	}
	content := job.Content
	raw, err = h.cfg.Agent.Call(ctx, "backup.forget_verified", map[string]any{
		"contract": verifiedBackupDeleteContract, "job_id": jobID, "user_id": claims.UserID,
		"kind": models.BackupJobKindAccountBackup, "expected_snapshot_id": input.ExpectedSnapshotID,
	})
	var ack verifiedBackupDeleteAck
	if err != nil || len(raw) > 4096 || !strictBackupDeleteJSON(raw, &ack) ||
		ack.Contract != verifiedBackupDeleteContract || ack.JobID != jobID || ack.UserID != claims.UserID ||
		ack.SnapshotID != input.ExpectedSnapshotID || !ack.Verified || ack.Removed == nil ||
		*ack.Removed < 1 || *ack.Removed > 4096 || ack.Remaining == nil || *ack.Remaining != 0 || ctx.Err() != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backup_delete_unverified"})
		return
	}
	// Snapshot deletion and the SQL job are distinct effects. Recheck after the
	// agent call, then atomically condition the row deletion on this identity.
	fresh, err := h.cfg.Jobs.Get(ctx, jobID)
	if err != nil || !verifiedManualBackup(fresh, jobID, claims.UserID, input.ExpectedSnapshotID) || fresh.Content != content {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backup_delete_unverified"})
		return
	}
	deleted, err := h.cfg.Jobs.(repository.VerifiedManualBackupDeleter).DeleteVerifiedManualBackup(ctx, fresh)
	if err != nil || !deleted {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backup_delete_unverified"})
		return
	}
	_, err = h.cfg.Jobs.Get(ctx, jobID)
	if !errors.Is(err, repository.ErrNotFound) || ctx.Err() != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backup_delete_unverified"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "contract": ack.Contract, "job_id": ack.JobID,
		"user_id": ack.UserID, "snapshot_id": ack.SnapshotID, "verified": true, "removed": *ack.Removed, "remaining": 0})
}
