package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestWordPressPluginStateScope(t *testing.T) {
	scope, ok := resolveUserScope(http.MethodPost, "/api/v1/applications/:id/wp-plugin-state")
	if !ok || scope != "write:apps" {
		t.Fatal("plugin change must use the existing app write scope")
	}
}

func TestWordPressPluginStateOwner(t *testing.T) {
	wpRepo, domains, users := wpUserAndDomain()
	wpRepo.installs = map[string]*models.WordPressInstall{
		"inst1": {ID: "inst1", UserID: "user1", DomainID: "domain1", AppType: "wordpress", Status: "ready", Subdirectory: "wordpress"},
	}
	const valid = `{"slug":"hello","expected_status":"inactive","desired_status":"active"}`
	for _, test := range []struct {
		name, userID, input, agentResult string
		status, calls                    int
		contains                         string
	}{
		{"owner", "user1", valid, `{"plugin":{"name":"hello","status":"active","version":"1.7.2","file":"/ignored"}}`, 200, 1, `"install_id":"inst1"`},
		{"forbidden input", "user1", `{"slug":"--all","expected_status":"inactive","desired_status":"active"}`, "", 400, 0, "invalid_wp_plugin_change"},
		{"unexpected path", "user1", `{"slug":"hello","expected_status":"inactive","desired_status":"active","doc_root":"/ignore"}`, "", 400, 0, "invalid_wp_plugin_change"},
		{"foreign", "user2", valid, "", 404, 0, "install_not_found"},
		{"stale", "user1", valid, `{"code":"wp_plugin_state_conflict"}`, 409, 1, "wp_plugin_state_conflict"},
		{"special", "user1", valid, `{"code":"wp_plugin_not_manageable"}`, 409, 1, "wp_plugin_not_manageable"},
		{"missing", "user1", valid, `{"code":"wp_plugin_not_found"}`, 409, 1, "wp_plugin_not_found"},
		{"unverified", "user1", valid, `{"plugin":{"name":"hello","status":"inactive","version":"1.7.2"}}`, 503, 1, "wp_plugin_state_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, agent, _ := applicationsRouter(t, test.userID, false, wpRepo, domains, users, nil)
			agent.callFn = func(_ context.Context, verb string, params any) (json.RawMessage, error) {
				var bind map[string]string
				raw, err := json.Marshal(params)
				if err != nil || json.Unmarshal(raw, &bind) != nil || verb != "wordpress.plugin_state" ||
					bind["os_user"] != "alice" || bind["domain"] != "example.com" ||
					bind["doc_root"] != "/home/alice/domains/example.com/public_html" || bind["subdirectory"] != "wordpress" ||
					bind["user_id"] != "user1" || bind["slug"] != "hello" ||
					bind["expected_status"] != "inactive" || bind["desired_status"] != "active" {
					t.Fatal("unexpected agent binding")
				}
				return json.RawMessage(test.agentResult), nil
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/applications/inst1/wp-plugin-state", strings.NewReader(test.input)))
			if w.Code != test.status || agent.callCount != test.calls ||
				!strings.Contains(w.Body.String(), test.contains) || strings.Contains(w.Body.String(), "/ignored") {
				t.Fatalf("status %d, agent calls %d, body %s", w.Code, agent.callCount, w.Body.String())
			}
		})
	}
}
