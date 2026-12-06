package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"github.com/DATA-DOG/go-sqlmock"
)

func TestBackupJobVerifiedDeleteConditionalIdentity(t *testing.T) {
	for _, affected := range []int64{1, 0} {
		db, mock, raw := newMockBackupDB(t)
		job := &models.BackupJob{ID: "01AC8SJ89CY6ECME3NPF62TFGG", UserID: "01AC8SJ89CY6ECME3NPF62TFGA", Kind: models.BackupJobKindAccountBackup,
			Status: models.BackupJobStatusSucceeded, Content: "folders", SnapshotID: strings.Repeat("a", 64)}
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `backup_jobs` WHERE id = ? AND user_id = ? AND kind = ? AND status = ? AND snapshot_id = ? AND content = ? AND destination_id IS NULL AND schedule_id IS NULL AND run_id IS NULL")).
			WithArgs(job.ID, job.UserID, job.Kind, job.Status, job.SnapshotID, job.Content).WillReturnResult(sqlmock.NewResult(0, affected))
		mock.ExpectCommit()
		deleted, err := NewBackupJobRepository(db).(VerifiedManualBackupDeleter).DeleteVerifiedManualBackup(context.Background(), job)
		if err != nil || deleted != (affected == 1) {
			t.Fatalf("conditional result: %v %v", deleted, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		raw.Close()
	}
}

func TestBackupJobVerifiedDeleteProtectsScheduledAndRemote(t *testing.T) {
	db, mock, raw := newMockBackupDB(t)
	defer raw.Close()
	archive := "01AC8SJ89CY6ECME3NPF62TFGH"
	for _, kind := range []string{"schedule", "destination", "run", "restore", "partial"} {
		job := &models.BackupJob{ID: "job", UserID: "user", Kind: models.BackupJobKindAccountBackup, Status: models.BackupJobStatusSucceeded, Content: "full", SnapshotID: strings.Repeat("a", 64)}
		switch kind {
		case "schedule":
			job.ScheduleID = &archive
		case "destination":
			job.DestinationID = &archive
		case "run":
			job.RunID = &archive
		case "restore":
			job.Kind = models.BackupJobKindAccountRestore
		case "partial":
			job.Status = models.BackupJobStatusPartial
		}
		if done, err := NewBackupJobRepository(db).(VerifiedManualBackupDeleter).DeleteVerifiedManualBackup(context.Background(), job); done || err != nil {
			t.Fatal("protected row deleted")
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
