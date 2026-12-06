package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"github.com/gin-gonic/gin"
)

func TestServiceFileLifecycleScopedRoutes(t *testing.T) {
	for _, action := range []string{"inspect", "rename", "move", "delete"} {
		want := "write:site-files"
		if action == "inspect" {
			want = "read:site-files"
		}
		if got, ok := resolveUserScope(http.MethodPost, "/api/v1/domains/:id/files/"+action); !ok || got != want {
			t.Fatalf("%s scope %s", action, got)
		}
	}
}

func TestServiceFileLifecycleAPIRequiresContractAndCurrentOwnedDomain(t *testing.T) {
	base := map[string]any{"path": "asset.bin", "contract": "captured-v1", "text_only": false,
		"request_id": "1a2b3c4d-1234-4123-8123-123456789abc", "revision": strings.Repeat("a", 64)}
	for _, test := range []struct {
		name, action, actor string
		admin               bool
		change              func(map[string]any, *models.Domain, *models.User)
		post                func(*models.Domain, *models.User)
		status, calls       int
	}{
		{name: "delete", action: "delete", actor: "user1", status: 200, calls: 1},
		{name: "rename", action: "rename", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["new_name"] = "new.bin" }, status: 200, calls: 1},
		{name: "move", action: "move", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["destination"] = "folder/asset.bin" }, status: 200, calls: 1},
		{name: "inspect", action: "inspect", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) {
			delete(b, "request_id")
			delete(b, "revision")
		}, status: 200, calls: 1},
		{name: "wrong tenant", action: "delete", actor: "user2", status: 404},
		{name: "admin", action: "delete", actor: "user1", admin: true, status: 403},
		{name: "old contract cannot delete", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) {
			delete(b, "contract")
			delete(b, "text_only")
		}, status: 400},
		{name: "unknown contract", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["contract"] = "unsafe" }, status: 400},
		{name: "missing request", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { delete(b, "request_id") }, status: 400},
		{name: "invalid request", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["request_id"] = "bad" }, status: 400},
		{name: "caller docroot", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["doc_root"] = "/etc" }, status: 400},
		{name: "unexpected destination", action: "delete", actor: "user1", change: func(b map[string]any, _ *models.Domain, _ *models.User) { b["destination"] = "other" }, status: 400},
		{name: "native mutation field in inspect", action: "inspect", actor: "user1", status: 400},
		{name: "pending ownership", action: "delete", actor: "user1", change: func(_ map[string]any, d *models.Domain, _ *models.User) { d.OwnershipStatus = models.OwnershipPending }, status: 403},
		{name: "suspended", action: "delete", actor: "user1", change: func(_ map[string]any, _ *models.Domain, u *models.User) { u.Suspended = true }, status: 403},
		{name: "quota", action: "delete", actor: "user1", change: func(_ map[string]any, d *models.Domain, _ *models.User) { d.IsQuotaSuspended = true }, status: 403},
		{name: "noncanonical", action: "delete", actor: "user1", change: func(_ map[string]any, d *models.Domain, _ *models.User) { d.DocRoot = "/home/alice" }, status: 403},
		{name: "owner changed in flight", action: "delete", actor: "user1", post: func(d *models.Domain, _ *models.User) { d.UserID = "user2" }, status: 503, calls: 1},
		{name: "username changed in flight", action: "delete", actor: "user1", post: func(_ *models.Domain, u *models.User) { u.Username = strPtr("changed") }, status: 503, calls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, domains, users := wpUserAndDomain()
			domain, owner := domains.domains["domain1"], users.users["user1"]
			domain.IsEnabled = true
			domain.OwnershipStatus = models.OwnershipVerified
			body := map[string]any{}
			for key, value := range base {
				body[key] = value
			}
			if test.change != nil {
				test.change(body, domain, owner)
			}
			ag := &mockAgent{callFn: func(_ context.Context, command string, input any) (json.RawMessage, error) {
				if command != "service.files" {
					t.Fatal("whole-home API used")
				}
				p := input.(map[string]any)
				if p["user_id"] != "user1" || p["username"] != "alice" || p["domain"] != "example.com" || p["doc_root"] != "/home/alice/domains/example.com/public_html" || p["contract"] != "captured-v1" {
					t.Fatal("native scope not server derived")
				}
				if test.action == "inspect" {
					if p["action"] != "inspect" {
						t.Fatal("inspection became effect")
					}
				} else if p["action"] != "lifecycle" || p["operation"] != test.action || p["request_id"] != base["request_id"] {
					t.Fatal("missing exact lifecycle mapping")
				}
				if test.post != nil {
					test.post(domain, owner)
				}
				return json.RawMessage(`{"status":200,"applied":true}`), nil
			}}
			gin.SetMode(gin.TestMode)
			r := gin.New()
			g := r.Group("/api/v1", func(c *gin.Context) {
				ginctx.SetClaims(c, &auth.AccessClaims{UserID: test.actor, IsAdmin: test.admin})
				c.Next()
			})
			RegisterDomainPathBrowseRoutes(g, DomainPathBrowseConfig{Domains: domains, Users: users, Agent: ag})
			encoded, _ := json.Marshal(body)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/domains/domain1/files/"+test.action, strings.NewReader(string(encoded))))
			if w.Code != test.status || ag.callCount != test.calls {
				t.Fatalf("status %d calls %d, want %d %d", w.Code, ag.callCount, test.status, test.calls)
			}
			if test.status != 200 && strings.Contains(w.Body.String(), "applied") {
				t.Fatal("revoked effect response leaked")
			}
		})
	}
}

func TestServiceFileLifecycleCapabilitiesFailClosedAcrossVersions(t *testing.T) {
	for _, test := range []struct {
		raw            string
		eligible, want bool
	}{
		{`{"entry_lifecycle_contract":"captured-v1"}`, true, true},
		{`{"entry_lifecycle_contract":"captured-v1"}`, false, false},
		{`{}`, true, false},
		{`{"entry_lifecycle_contract":"unsafe"}`, true, false},
		{`{"entry_lifecycle_contract":true}`, true, false},
		{`{"lifecycle_supported":true,"lifecycle_contract":"captured-v1","lifecycle_max_bytes":524288}`, true, false},
	} {
		result, err := serviceFileLifecycleCapabilities(json.RawMessage(test.raw), test.eligible)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if json.Unmarshal(result, &body) != nil {
			t.Fatal("invalid capability JSON")
		}
		if body["lifecycle_supported"] != test.want {
			t.Fatalf("incorrect handshake %s", result)
		}
		if _, ok := body["entry_lifecycle_contract"]; ok {
			t.Fatal("internal marker escaped")
		}
		if test.want && (body["lifecycle_contract"] != "captured-v1" || body["lifecycle_max_bytes"] != float64(524288)) {
			t.Fatal("wrong public contract")
		}
		if !test.want && body["lifecycle_contract"] != nil {
			t.Fatal("stale public contract escaped")
		}
	}
}
