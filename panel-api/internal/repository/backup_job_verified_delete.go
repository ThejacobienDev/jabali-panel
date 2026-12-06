package repository

import (
	"context"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

// Optional, deliberately separate from the legacy repository interface. The
// verified customer delete contract must not fall back to unconditional Delete.
type VerifiedManualBackupDeleter interface {
	DeleteVerifiedManualBackup(context.Context, *models.BackupJob) (bool, error)
}

func (r *backupJobRepo) DeleteVerifiedManualBackup(ctx context.Context, expected *models.BackupJob) (bool, error) {
	if expected == nil || expected.ID == "" || expected.UserID == "" || len(expected.SnapshotID) != 64 ||
		expected.Kind != models.BackupJobKindAccountBackup || expected.Status != models.BackupJobStatusSucceeded ||
		(expected.Content != "folders" && expected.Content != "full") || expected.DestinationID != nil ||
		expected.ScheduleID != nil || expected.RunID != nil {
		return false, nil
	}
	result := r.db.WithContext(ctx).Where(
		"id = ? AND user_id = ? AND kind = ? AND status = ? AND snapshot_id = ? AND content = ? AND destination_id IS NULL AND schedule_id IS NULL AND run_id IS NULL",
		expected.ID, expected.UserID, expected.Kind, expected.Status, expected.SnapshotID, expected.Content,
	).Delete(&models.BackupJob{})
	return result.Error == nil && result.RowsAffected == 1, translate(result.Error)
}
