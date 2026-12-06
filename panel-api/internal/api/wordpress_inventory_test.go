package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestWordPressInventoryScope(t *testing.T) {
	scope, ok := resolveUserScope(http.MethodGet, "/api/v1/applications/:id/wp-inventory")
	if !ok || scope != "read:apps" {
		t.Fatal("inventory must use the existing app read scope")
	}
}

func TestWordPressInventoryOwner(t *testing.T) {
	wpRepo, domains, users := wpUserAndDomain()
	domains.domains["domain1"].IsEnabled = true
	domains.domains["domain1"].OwnershipStatus = models.OwnershipVerified
	wpRepo.installs = map[string]*models.WordPressInstall{
		"inst1": {ID: "inst1", UserID: "user1", DomainID: "domain1", AppType: "wordpress", Status: "ready", Subdirectory: "wordpress"},
	}
	for _, test := range []struct {
		name, userID, agentResult string
		status, calls             int
	}{
		{"owner", "user1", `{"plugins":[{"name":"akismet","status":"inactive","version":"5.7","path":"/ignored"}],"themes":[]}`, 200, 1},
		{"foreign", "user2", "", 404, 0},
		{"guest", "", "", 401, 0},
		{"incomplete inventory", "user1", `{"plugins":[]}`, 503, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, agent, _ := applicationsRouter(t, test.userID, false, wpRepo, domains, users, nil)
			agent.callFn = func(_ context.Context, verb string, params any) (json.RawMessage, error) {
				p := params.(*wpInventoryTarget)
				if verb != "wordpress.inventory" || p.UserID != "user1" || p.OSUser != "alice" ||
					p.Domain != "example.com" || p.DocRoot != "/home/alice/domains/example.com/public_html" ||
					p.Subdirectory != "wordpress" {
					t.Fatal("unexpected agent binding")
				}
				return json.RawMessage(test.agentResult), nil
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/applications/inst1/wp-inventory?domain=unrelated.example", nil))
			if w.Code != test.status || agent.callCount != test.calls {
				t.Fatalf("status %d, Agent calls %d", w.Code, agent.callCount)
			}
			if test.status == 200 {
				const want = `{"install_id":"inst1","plugins":[{"name":"akismet","status":"inactive","version":"5.7"}],"themes":[]}`
				if w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("unexpected inventory response")
				}
			}
		})
	}
}
