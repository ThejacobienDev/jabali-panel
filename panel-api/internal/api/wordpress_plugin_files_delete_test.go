package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/apps"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"github.com/gin-gonic/gin"
)

func TestWPPluginFilesDeleteContract(t *testing.T) {
	valid := wpPluginFilesDeleteInput{Contract: wpPluginFilesContract, RequestID: "6ca8be42-fec5-4cf2-873d-849d556a38d5", Slug: "sample", ExpectedVersion: "1.2", ConfirmFilesOnly: true}
	if !valid.valid() {
		t.Fatal("valid request denied")
	}
	for name, mutate := range map[string]func(*wpPluginFilesDeleteInput){"contract": func(v *wpPluginFilesDeleteInput) { v.Contract = "legacy" }, "ID": func(v *wpPluginFilesDeleteInput) { v.RequestID = "bad" }, "path": func(v *wpPluginFilesDeleteInput) { v.Slug = "sample/main.php" }, "version": func(v *wpPluginFilesDeleteInput) { v.ExpectedVersion = "" }, "confirm": func(v *wpPluginFilesDeleteInput) { v.ConfirmFilesOnly = false }} {
		t.Run(name, func(t *testing.T) {
			changed := valid
			mutate(&changed)
			if changed.valid() {
				t.Fatal("invalid request accepted")
			}
		})
	}
	for method, path := range map[string]string{http.MethodPost: "/api/v1/applications/:id/wp-plugin-files-delete-v1", http.MethodGet: "/api/v1/applications/:id/wp-plugin-files-delete-v1/:requestId"} {
		scope, ok := resolveUserScope(method, path)
		want := "write:apps"
		if method == http.MethodGet {
			want = "read:apps"
		}
		if !ok || scope != want {
			t.Fatalf("incorrect scope %s %v", scope, ok)
		}
	}
}

const wpDeleteRouteInstall = "01H123456789ABCDEFGHJKMNPS"
const wpDeleteRouteID = "6ca8be42-fec5-4cf2-873d-849d556a38d5"
const wpDeleteRouteBody = `{"contract":"captured-inactive-v1","request_id":"6ca8be42-fec5-4cf2-873d-849d556a38d5","slug":"sample","expected_version":"1.2","confirm_files_only":true}`
const wpDeleteAgentACK = `{"contract":"captured-inactive-v1","request_id":"6ca8be42-fec5-4cf2-873d-849d556a38d5","slug":"sample","version":"1.2","files_only":true,"removed":true,"private":"must not appear"}`

func wpDeleteRouteFixture(t *testing.T, userID, scope string) (*gin.Engine, *mockAgent, *mockWordPressInstallRepo, *mockDomainRepo, *mockUserRepo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	installs, domains, users := wpUserAndDomain()
	domains.domains["domain1"].IsEnabled = true
	domains.domains["domain1"].OwnershipStatus = models.OwnershipVerified
	installs.installs = map[string]*models.WordPressInstall{wpDeleteRouteInstall: {ID: wpDeleteRouteInstall, UserID: "user1", DomainID: "domain1", AppType: "wordpress", Status: "ready", Subdirectory: "wordpress"}}
	r := gin.New()
	v1 := r.Group("/api/v1", func(c *gin.Context) {
		if userID != "" {
			ginctx.SetClaims(c, &auth.AccessClaims{UserID: userID})
		}
		c.Set(userTokenCtxKey, &models.UserAPIToken{Scopes: models.UserAPIScopes{scope}})
		c.Next()
	}, EnforceUserTokenScopes())
	registry := apps.New()
	if err := apps.RegisterDefaults(registry); err != nil {
		t.Fatal(err)
	}
	agent := &mockAgent{}
	RegisterApplicationRoutes(v1, ApplicationHandlerConfig{ApplicationInstalls: installs, Domains: domains, Users: users, Agent: agent, Apps: registry})
	return r, agent, installs, domains, users
}

func TestWPPluginFilesDeleteRealRoutes(t *testing.T) {
	cases := []struct {
		name, user, scope, method, body string
		status, calls                   int
	}{
		{"write owner", "user1", "write:apps", "POST", wpDeleteRouteBody, 200, 1},
		{"read scope cannot delete", "user1", "read:apps", "POST", wpDeleteRouteBody, 403, 0},
		{"read status", "user1", "read:apps", "GET", "", 200, 1},
		{"write scope cannot read", "user1", "write:apps", "GET", "", 403, 0},
		{"foreign owner", "user2", "write:apps", "POST", wpDeleteRouteBody, 404, 0},
		{"guest", "", "write:apps", "POST", wpDeleteRouteBody, 401, 0},
		{"caller path", "user1", "write:apps", "POST", strings.TrimSuffix(wpDeleteRouteBody, "}") + `,"doc_root":"/unrelated"}`, 400, 0},
		{"missing confirmation", "user1", "write:apps", "POST", strings.Replace(wpDeleteRouteBody, `"confirm_files_only":true`, `"confirm_files_only":false`, 1), 400, 0},
		{"trailing JSON", "user1", "write:apps", "POST", wpDeleteRouteBody + "{}", 400, 0},
		{"oversize", "user1", "write:apps", "POST", wpDeleteRouteBody + strings.Repeat(" ", 1025), 400, 0},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			r, agent, _, _, _ := wpDeleteRouteFixture(t, scenario.user, scenario.scope)
			agent.callFn = func(_ context.Context, command string, params any) (json.RawMessage, error) {
				want := "wordpress.plugin_files_delete_v1"
				if scenario.method == "GET" {
					want = "wordpress.plugin_files_delete_status_v1"
				}
				raw, err := json.Marshal(params)
				if err != nil {
					t.Fatal(err)
				}
				var input map[string]any
				if json.Unmarshal(raw, &input) != nil {
					t.Fatal("binding JSON")
				}
				if command != want || input["user_id"] != "user1" || input["os_user"] != "alice" || input["domain"] != "example.com" ||
					input["doc_root"] != "/home/alice/domains/example.com/public_html" || input["subdirectory"] != "wordpress" || input["install_id"] != wpDeleteRouteInstall || input["request_id"] != wpDeleteRouteID {
					t.Fatal("incorrect trusted target or Agent command")
				}
				return json.RawMessage(wpDeleteAgentACK), nil
			}
			path := "/api/v1/applications/" + wpDeleteRouteInstall + "/wp-plugin-files-delete-v1"
			if scenario.method == "GET" {
				path += "/" + wpDeleteRouteID
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(scenario.method, path, strings.NewReader(scenario.body)))
			if w.Code != scenario.status || agent.callCount != scenario.calls {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, agent.callCount, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "must not appear") {
				t.Fatal("private Agent fields escaped projection")
			}
		})
	}
}

func TestWPPluginFilesDeleteRejectsAgentDowngradeAndOwnershipDrift(t *testing.T) {
	for _, scenario := range []string{"old Agent", "missing contract", "new owner", "suspended owner", "changed target", "changed native status"} {
		t.Run(scenario, func(t *testing.T) {
			r, agent, installs, domains, users := wpDeleteRouteFixture(t, "user1", "write:apps")
			agent.callFn = func(_ context.Context, command string, _ any) (json.RawMessage, error) {
				if command != "wordpress.plugin_files_delete_v1" {
					t.Fatal("legacy fallback attempted")
				}
				switch scenario {
				case "old Agent":
					return nil, errors.New("unknown command")
				case "missing contract":
					return json.RawMessage(`{"removed":true}`), nil
				case "new owner":
					installs.installs[wpDeleteRouteInstall].UserID = "user2"
				case "suspended owner":
					users.users["user1"].Suspended = true
				case "changed target":
					domains.domains["domain1"].DocRoot = "/home/alice/domains/replaced.example/public_html"
				case "changed native status":
					installs.installs[wpDeleteRouteInstall].Status = "failed"
				}
				return json.RawMessage(wpDeleteAgentACK), nil
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/applications/"+wpDeleteRouteInstall+"/wp-plugin-files-delete-v1", strings.NewReader(wpDeleteRouteBody)))
			if w.Code == 200 || agent.callCount != 1 || strings.Contains(w.Body.String(), `"removed"`) {
				t.Fatalf("unsafe result status=%d calls=%d body=%s", w.Code, agent.callCount, w.Body.String())
			}
		})
	}
}

func TestWPPluginFilesDeleteInventoryHandshake(t *testing.T) {
	for _, contract := range []string{"", "legacy", wpPluginFilesContract} {
		t.Run(contract, func(t *testing.T) {
			r, agent, _, _, _ := wpDeleteRouteFixture(t, "user1", "read:apps")
			agent.callFn = func(_ context.Context, command string, _ any) (json.RawMessage, error) {
				if command != "wordpress.inventory" {
					t.Fatal(command)
				}
				return json.RawMessage(`{"plugins":[],"themes":[],"plugin_files_delete_contract":"` + contract + `"}`), nil
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/applications/"+wpDeleteRouteInstall+"/wp-inventory", nil))
			if w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			var result map[string]any
			if json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatal("JSON")
			}
			_, supported := result["plugin_files_delete"]
			if supported != (contract == wpPluginFilesContract) {
				t.Fatal("capability mismatch")
			}
			if _, leaked := result["plugin_files_delete_contract"]; leaked {
				t.Fatal("internal Agent capability escaped")
			}
		})
	}
}

func TestWPPluginFilesDeleteRejectsUnprovenNativeResult(t *testing.T) {
	gin.SetMode(gin.TestMode)
	input := wpPluginFilesDeleteInput{Contract: wpPluginFilesContract, RequestID: "6ca8be42-fec5-4cf2-873d-849d556a38d5", Slug: "sample", ExpectedVersion: "1.2", ConfirmFilesOnly: true}
	base := wpPluginFilesDeleteResult{Contract: wpPluginFilesContract, RequestID: input.RequestID, Slug: input.Slug, Version: input.ExpectedVersion, FilesOnly: true, Removed: true}
	for name, mutate := range map[string]func(*wpPluginFilesDeleteResult){"verified": func(*wpPluginFilesDeleteResult) {}, "contract": func(v *wpPluginFilesDeleteResult) { v.Contract = "" }, "request": func(v *wpPluginFilesDeleteResult) { v.RequestID = "other" }, "slug": func(v *wpPluginFilesDeleteResult) { v.Slug = "other" }, "version": func(v *wpPluginFilesDeleteResult) { v.Version = "older" }, "ack only": func(v *wpPluginFilesDeleteResult) { v.Removed = false }} {
		t.Run(name, func(t *testing.T) {
			value := base
			mutate(&value)
			raw, _ := json.Marshal(value)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			writeWPPluginFilesResult(c, raw, nil, "owned-install", input.RequestID, input.Slug, input.ExpectedVersion, false)
			want := http.StatusServiceUnavailable
			if name == "verified" {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
