package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
	"github.com/gin-gonic/gin"
)

const verifiedDeleteJobID = "01AC8SJ89CY6ECME3NPF62TFGG"
const verifiedDeleteUserID = "01AC8SJ89CY6ECME3NPF62TFGA"

type verifiedDeleteJobs struct {
	repository.BackupJobRepository
	job                         *models.BackupJob
	deletes                     int
	deleteErr, errorAfterDelete error
	noChange, keepRow           bool
}

func (r *verifiedDeleteJobs) Get(_ context.Context, id string) (*models.BackupJob, error) {
	if r.deletes > 0 && r.errorAfterDelete != nil {
		return nil, r.errorAfterDelete
	}
	if r.job == nil || r.job.ID != id {
		return nil, repository.ErrNotFound
	}
	j := *r.job
	return &j, nil
}
func (r *verifiedDeleteJobs) ListForUser(context.Context, string, int, int) ([]models.BackupJob, int64, error) {
	if r.job == nil {
		return []models.BackupJob{}, 0, nil
	}
	return []models.BackupJob{*r.job}, 1, nil
}
func (r *verifiedDeleteJobs) DeleteVerifiedManualBackup(_ context.Context, expected *models.BackupJob) (bool, error) {
	r.deletes++
	if r.deleteErr != nil {
		return false, r.deleteErr
	}
	if r.noChange {
		return false, nil
	}
	if r.job == nil || r.job.UserID != expected.UserID || r.job.SnapshotID != expected.SnapshotID {
		return false, nil
	}
	if !r.keepRow {
		r.job = nil
	}
	return true, nil
}

type verifiedDeleteAgent struct {
	calls, forgets int
	capable        bool
	ack            map[string]any
	onForget       func()
	err            error
}

func (a *verifiedDeleteAgent) Call(_ context.Context, cmd string, params any) (json.RawMessage, error) {
	a.calls++
	if cmd == "agent.version" {
		caps := []string{}
		if a.capable {
			caps = append(caps, capBackupForgetVerified)
		}
		b, _ := json.Marshal(map[string]any{"capabilities": caps})
		return b, nil
	}
	if cmd != "backup.forget_verified" {
		return nil, errors.New("unexpected command")
	}
	a.forgets++
	p := params.(map[string]any)
	if len(p) != 5 || p["contract"] != verifiedBackupDeleteContract || p["job_id"] != verifiedDeleteJobID || p["user_id"] != verifiedDeleteUserID ||
		p["expected_snapshot_id"] != strings.Repeat("a", 64) || p["kind"] != models.BackupJobKindAccountBackup {
		return nil, errors.New("unscoped agent payload")
	}
	if a.onForget != nil {
		a.onForget()
	}
	raw, _ := json.Marshal(a.ack)
	return raw, a.err
}
func verifiedDeleteFixture() (*meBackupHandler, *verifiedDeleteJobs, *verifiedDeleteAgent) {
	j := &verifiedDeleteJobs{job: &models.BackupJob{ID: verifiedDeleteJobID, UserID: verifiedDeleteUserID, Kind: models.BackupJobKindAccountBackup,
		Status: models.BackupJobStatusSucceeded, Content: "folders", SnapshotID: strings.Repeat("a", 64)}}
	a := &verifiedDeleteAgent{capable: true, ack: map[string]any{"contract": verifiedBackupDeleteContract, "job_id": verifiedDeleteJobID, "user_id": verifiedDeleteUserID,
		"snapshot_id": strings.Repeat("a", 64), "verified": true, "removed": 2, "remaining": 0}}
	return &meBackupHandler{cfg: MeBackupsHandlerConfig{Jobs: j, Agent: a}}, j, a
}
func verifiedDeleteRequest(h *meBackupHandler, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodDelete, "/api/v1/me/backups/"+verifiedDeleteJobID+"/verified", strings.NewReader(body))
	c.Params = gin.Params{{Key: "id", Value: verifiedDeleteJobID}}
	ginctx.SetClaims(c, &auth.AccessClaims{UserID: verifiedDeleteUserID})
	h.deleteVerified(c)
	return rec
}
func verifiedDeleteBody() string {
	return `{"contract":"verified-delete-v1","expected_snapshot_id":"` + strings.Repeat("a", 64) + `"}`
}

func TestBackupDeleteVerifiedAcknowledgesEffectAndRetainsLegacyIsolation(t *testing.T) {
	h, j, a := verifiedDeleteFixture()
	rec := verifiedDeleteRequest(h, verifiedDeleteBody())
	if rec.Code != 200 || a.forgets != 1 || j.deletes != 1 || j.job != nil {
		t.Fatalf("delete failed: %d %s", rec.Code, rec.Body.String())
	}
	var ack map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ack)
	if ack["status"] != "ok" || ack["remaining"] != float64(0) || ack["removed"] != float64(2) || ack["verified"] != true || ack["snapshot_id"] != strings.Repeat("a", 64) {
		t.Fatalf("incomplete ACK: %v", ack)
	}
}

func TestBackupDeleteVerifiedRefusesProtectedOrChangedJobs(t *testing.T) {
	for _, name := range []string{"owner", "snapshot", "restore", "partial", "queued", "destination", "schedule", "run", "content", "old_agent", "old_repository"} {
		t.Run(name, func(t *testing.T) {
			h, j, a := verifiedDeleteFixture()
			value := "operator"
			switch name {
			case "owner":
				j.job.UserID = "01AC8SJ89CY6ECME3NPF62TFGB"
			case "snapshot":
				j.job.SnapshotID = strings.Repeat("b", 64)
			case "restore":
				j.job.Kind = models.BackupJobKindAccountRestore
			case "partial":
				j.job.Status = models.BackupJobStatusPartial
			case "queued":
				j.job.Status = models.BackupJobStatusQueued
			case "destination":
				j.job.DestinationID = &value
			case "schedule":
				j.job.ScheduleID = &value
			case "run":
				j.job.RunID = &value
			case "content":
				j.job.Content = "files"
			case "old_agent":
				a.capable = false
			case "old_repository":
				h.cfg.Jobs = &forgetFakeJobs{}
			}
			rec := verifiedDeleteRequest(h, verifiedDeleteBody())
			if rec.Code < 400 || a.forgets != 0 || j.deletes != 0 {
				t.Fatalf("protected delete dispatched: %d", rec.Code)
			}
			if name == "old_repository" && a.calls != 0 {
				t.Fatal("unsupported repository called agent")
			}
		})
	}
}

func TestBackupDeleteVerifiedUnknownEffectKeepsJob(t *testing.T) {
	for _, name := range []string{"lost_ack", "missing_remaining", "wrong_user", "wrong_snapshot", "false_verified", "remaining", "removed_zero", "ownership_changed", "snapshot_changed", "protected_after", "cas_changed", "db_error", "readback_error", "row_remains"} {
		t.Run(name, func(t *testing.T) {
			h, j, a := verifiedDeleteFixture()
			switch name {
			case "lost_ack":
				a.err = errors.New("lost reply")
			case "missing_remaining":
				delete(a.ack, "remaining")
			case "wrong_user":
				a.ack["user_id"] = "other"
			case "wrong_snapshot":
				a.ack["snapshot_id"] = strings.Repeat("b", 64)
			case "false_verified":
				a.ack["verified"] = false
			case "remaining":
				a.ack["remaining"] = 1
			case "removed_zero":
				a.ack["removed"] = 0
			case "ownership_changed":
				a.onForget = func() { j.job.UserID = "other" }
			case "snapshot_changed":
				a.onForget = func() { j.job.SnapshotID = strings.Repeat("b", 64) }
			case "protected_after":
				a.onForget = func() { value := "archive"; j.job.ScheduleID = &value }
			case "cas_changed":
				j.noChange = true
			case "db_error":
				j.deleteErr = errors.New("db unavailable")
			case "readback_error":
				j.errorAfterDelete = errors.New("db disconnected")
			case "row_remains":
				j.keepRow = true
			}
			rec := verifiedDeleteRequest(h, verifiedDeleteBody())
			if rec.Code != 503 || a.forgets != 1 {
				t.Fatalf("uncertain removal acknowledged/repeated: %d %s", rec.Code, rec.Body.String())
			}
			if name != "readback_error" && j.job == nil {
				t.Fatal("unverified job was deleted")
			}
		})
	}
}

func TestBackupDeleteVerifiedStrictRequestAndCapability(t *testing.T) {
	for _, body := range []string{`{}`, `null`, verifiedDeleteBody() + `{}`, strings.Replace(verifiedDeleteBody(), `"contract"`, `"unexpected"`, 1), strings.Repeat("x", 1025)} {
		h, j, a := verifiedDeleteFixture()
		rec := verifiedDeleteRequest(h, body)
		if rec.Code != 400 || a.calls != 0 || j.deletes != 0 {
			t.Fatal("invalid input dispatched")
		}
	}
	for _, capable := range []bool{true, false} {
		h, _, a := verifiedDeleteFixture()
		a.capable = capable
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/api/v1/me/backups?page=1&page_size=100", nil)
		ginctx.SetClaims(c, &auth.AccessClaims{UserID: verifiedDeleteUserID})
		h.list(c)
		var listing map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &listing)
		if rec.Code != 200 || (listing["delete_contract"] == verifiedBackupDeleteContract) != capable {
			t.Fatalf("partial deployment not closed: %s", rec.Body.String())
		}
	}
}

type verifiedDeleteUnusedUsers struct{ repository.UserRepository }
type verifiedDeleteUnusedPackages struct{ repository.PackageRepository }

func TestBackupDeleteVerifiedRouteAndWriteScope(t *testing.T) {
	for _, write := range []bool{false, true} {
		h, j, a := verifiedDeleteFixture()
		h.cfg.Users = &verifiedDeleteUnusedUsers{}
		h.cfg.Packages = &verifiedDeleteUnusedPackages{}
		r := gin.New()
		scope := "read:backups"
		if write {
			scope = "write:backups"
		}
		v1 := r.Group("/api/v1", func(c *gin.Context) {
			c.Set(userTokenCtxKey, &models.UserAPIToken{Scopes: models.UserAPIScopes{scope}})
			ginctx.SetClaims(c, &auth.AccessClaims{UserID: verifiedDeleteUserID})
			c.Next()
		}, EnforceUserTokenScopes())
		RegisterMeBackupRoutes(v1, h.cfg)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/me/backups/"+verifiedDeleteJobID+"/verified", strings.NewReader(verifiedDeleteBody())))
		want := http.StatusForbidden
		if write {
			want = http.StatusOK
		}
		if rec.Code != want || (a.forgets == 1) != write || (j.deletes == 1) != write {
			t.Fatalf("scope/route mismatch: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestBackupDeleteVerifiedOldAPIRejectsNewRouteWithoutLegacyEffect(t *testing.T) {
	h, j, a := verifiedDeleteFixture()
	r := gin.New()
	r.DELETE("/api/v1/me/backups/:id", h.delete)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/me/backups/"+verifiedDeleteJobID+"/verified", strings.NewReader(verifiedDeleteBody())))
	if rec.Code != http.StatusNotFound || a.calls != 0 || j.deletes != 0 || j.job == nil {
		t.Fatal("API rollback could execute legacy deletion")
	}
}
