package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestWordPressProofManifestOwnerAndProjection(t *testing.T) {
	scope, ok := resolveUserScope(http.MethodGet, "/api/v1/me/backups/:id/manifest")
	if !ok || scope != "read:backups" {
		t.Fatal("expected existing backup read capability")
	}
	id := strings.Repeat("A", 26)
	dbID := strings.Repeat("B", 26)
	wp, domains, users := wpUserAndDomain()
	wp.installs = map[string]*models.WordPressInstall{
		id: {ID: id, UserID: "user1", DomainID: "domain1", AppType: "wordpress", Status: "ready", DBID: &dbID, Subdirectory: "wordpress"},
	}
	for _, test := range []struct {
		name, caller, dbOwner, query string
		code, calls                  int
	}{
		{"owner", "user1", "user1", id, 200, 1},
		{"different job owner", "user2", "user1", id, 404, 0},
		{"different database owner", "user1", "user2", id, 404, 0},
		{"duplicate query", "user1", "user1", id + "&wordpress_install_id=" + id, 400, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			ag := &mockAgent{callFn: func(_ context.Context, cmd string, params any) (json.RawMessage, error) {
				p := params.(map[string]any)["wordpress_proof"].(*backup.WordPressProofTarget)
				if cmd != "backup.manifest_read" || p.JobID != "job1" || p.Subdirectory != "wordpress" ||
					p.DocRoot != "/home/alice/domains/example.com/public_html" || p.DatabaseName != "alice_wp" ||
					p.InstallID != id || p.DatabaseID != dbID {
					t.Fatal("target not bound to the owned database and site")
				}
				return json.RawMessage(`{"install_id":"` + id + `","database_id":"` + dbID +
					`","home_complete":true,"home_warning_count":0,"home_path_present":true,"database_complete":true,"database_warning_count":0,"private_detail":"do not echo"}`), nil
			}}
			h := &meBackupHandler{cfg: MeBackupsHandlerConfig{
				AppInstalls: wp, Users: users, Domains: domains, Agent: ag,
				Databases: &mockDatabaseRepo{databases: []models.Database{
					{ID: dbID, Name: "alice_wp", UserID: test.dbOwner, Engine: "mariadb"},
				}},
				Jobs: &guardJobsRepo{run: []models.BackupJob{
					{ID: "job1", UserID: "user1", Kind: "account_backup", Content: "full", Status: "succeeded", SnapshotID: "snapshot"},
				}},
			}}
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.GET("/api/v1/me/backups/:id/manifest", func(c *gin.Context) {
				ginctx.SetClaims(c, &auth.AccessClaims{UserID: test.caller})
				h.manifest(c)
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me/backups/job1/manifest?wordpress_install_id="+test.query, nil))
			if w.Code != test.code || ag.callCount != test.calls || strings.Contains(w.Body.String(), "private_detail") {
				t.Fatalf("status %d; Agent calls %d", w.Code, ag.callCount)
			}
		})
	}
}
