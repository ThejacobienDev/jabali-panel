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

func TestWordPressThemeActivationScope(t *testing.T) {
	scope, ok := resolveUserScope(http.MethodPost, "/api/v1/applications/:id/wp-theme-activate")
	if !ok || scope != "write:apps" {
		t.Fatal("theme activation must use the existing app write scope")
	}
}

func TestWordPressThemeActivationBinding(t *testing.T) {
	repo, domains, users := wpUserAndDomain()
	repo.installs = map[string]*models.WordPressInstall{
		"inst1": {ID: "inst1", UserID: "user1", DomainID: "domain1", AppType: "wordpress", Status: "ready", Subdirectory: "wordpress"},
	}
	const valid = `{"slug":"twentytwentyfour","expected_active_slug":"twentytwentyfive"}`
	for _, test := range []struct {
		name, user, body, result string
		status, calls            int
		want                     string
	}{
		{"owner", "user1", valid, `{"theme":{"name":"twentytwentyfour","status":"active","version":"1.6","path":"/ignored"}}`, 200, 1, `"install_id":"inst1"`},
		{"foreign", "user2", valid, "", 404, 0, "install_not_found"},
		{"free path", "user1", `{"slug":"twentytwentyfour","expected_active_slug":"twentytwentyfive","doc_root":"/elsewhere"}`, "", 400, 0, "invalid_wp_theme_activation"},
		{"unexpected install", "user1", `{"slug":"twentytwentyfour","expected_active_slug":"twentytwentyfive","install_id":"inst2"}`, "", 400, 0, "invalid_wp_theme_activation"},
		{"argument", "user1", `{"slug":"--all","expected_active_slug":"twentytwentyfive"}`, "", 400, 0, "invalid_wp_theme_activation"},
		{"stale", "user1", valid, `{"code":"wp_theme_state_conflict"}`, 409, 1, "wp_theme_state_conflict"},
		{"parent", "user1", valid, `{"code":"wp_theme_not_manageable"}`, 409, 1, "wp_theme_not_manageable"},
		{"missing", "user1", valid, `{"code":"wp_theme_not_found"}`, 409, 1, "wp_theme_not_found"},
		{"wrong readback", "user1", valid, `{"theme":{"name":"twentytwentyfive","status":"active","version":"1.5"}}`, 503, 1, "wp_theme_activation_unavailable"},
		{"effect unconfirmed", "user1", valid, `{"theme":{"name":"twentytwentyfour","status":"inactive","version":"1.6"}}`, 503, 1, "wp_theme_activation_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			router, agent, _ := applicationsRouter(t, test.user, false, repo, domains, users, nil)
			agent.callFn = func(_ context.Context, verb string, params any) (json.RawMessage, error) {
				var binding map[string]string
				raw, err := json.Marshal(params)
				if err != nil || json.Unmarshal(raw, &binding) != nil || verb != "wordpress.theme_activate" ||
					len(binding) != 7 || binding["user_id"] != "user1" || binding["os_user"] != "alice" ||
					binding["domain"] != "example.com" || binding["doc_root"] != "/home/alice/domains/example.com/public_html" ||
					binding["subdirectory"] != "wordpress" || binding["slug"] != "twentytwentyfour" ||
					binding["expected_active_slug"] != "twentytwentyfive" {
					t.Fatal("unexpected agent binding")
				}
				return json.RawMessage(test.result), nil
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/applications/inst1/wp-theme-activate", strings.NewReader(test.body)))
			if response.Code != test.status || agent.callCount != test.calls ||
				!strings.Contains(response.Body.String(), test.want) || strings.Contains(response.Body.String(), "/ignored") ||
				response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("HTTP %d, agent calls %d, response %s", response.Code, agent.callCount, response.Body.String())
			}
		})
	}
}
