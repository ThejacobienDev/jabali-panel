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

func TestServiceFileDownloadScope(t *testing.T) {
	scopes := models.UserAPIScopes{"read:site-files"}
	if bad, ok := ValidateUserScopes(scopes); !ok {
		t.Fatalf("invalid download scope %s", bad)
	}
	want, ok := resolveUserScope(http.MethodPost, "/api/v1/domains/:id/files/download")
	if !ok || want != "read:site-files" || !scopes.Has(want) {
		t.Fatal("download does not use the domain-scoped read permission")
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/files"},
		{http.MethodPost, "/api/v1/domains/:id/files/upload"},
		{http.MethodPost, "/api/v1/domains/:id/files/rename"},
	} {
		if required, ok := resolveUserScope(route.method, route.path); !ok || scopes.Has(required) {
			t.Fatalf("download permission unexpectedly grants %s %s", route.method, route.path)
		}
	}
}

func TestServiceFileDownloadRouteBindingAndGuards(t *testing.T) {
	const request = `{"path":"asset.bin"}`
	const response = `{"status":200,"path":"asset.bin","size":3,"data":"AP8K","sha256":"712450d3c4a79eea9509e75dc1dacdeff58034df538536cfae2da882bd8a0c50"}`
	for _, test := range []struct {
		name, actor, body, reply string
		admin                    bool
		change                   func(*models.Domain, *models.User)
		status, calls            int
	}{
		{name: "owned download", actor: "user1", body: request, reply: response, status: 200, calls: 1},
		{name: "wrong tenant", actor: "user2", body: request, status: 404},
		{name: "admin is not a customer", actor: "user1", admin: true, body: request, status: 403},
		{name: "pending domain", actor: "user1", body: request, change: func(d *models.Domain, _ *models.User) { d.OwnershipStatus = models.OwnershipPending }, status: 403},
		{name: "disabled domain", actor: "user1", body: request, change: func(d *models.Domain, _ *models.User) { d.IsEnabled = false }, status: 403},
		{name: "disabled web", actor: "user1", body: request, change: func(d *models.Domain, _ *models.User) { d.WebDisabled = true }, status: 403},
		{name: "quota suspended", actor: "user1", body: request, change: func(d *models.Domain, _ *models.User) { d.IsQuotaSuspended = true }, status: 403},
		{name: "suspended owner", actor: "user1", body: request, change: func(_ *models.Domain, u *models.User) { u.Suspended = true }, status: 403},
		{name: "owner mismatch", actor: "user1", body: request, change: func(_ *models.Domain, u *models.User) { u.ID = "different" }, status: 403},
		{name: "noncanonical root", actor: "user1", body: request, change: func(d *models.Domain, _ *models.User) { d.DocRoot = "/home/alice" }, status: 403},
		{name: "caller selected root", actor: "user1", body: `{"path":"asset.bin","doc_root":"/etc"}`, status: 400},
		{name: "missing path", actor: "user1", body: `{}`, status: 400},
		{name: "unexpected write field", actor: "user1", body: `{"path":"asset.bin","content":"write"}`, status: 400},
		{name: "unexpected data field", actor: "user1", body: `{"path":"asset.bin","data":"YQ=="}`, status: 400},
		{name: "unexpected revision", actor: "user1", body: `{"path":"asset.bin","revision":"abc"}`, status: 400},
		{name: "multiple JSON bodies", actor: "user1", body: request + `{}`, status: 400},
		{name: "oversized body", actor: "user1", body: `{"path":"` + strings.Repeat("a", 5000) + `"}`, status: 400},
		{name: "agent rejects size", actor: "user1", body: request, reply: `{"status":413,"data":"never forward this"}`, status: 413, calls: 1},
		{name: "agent detects change", actor: "user1", body: request, reply: `{"status":409,"data":"never forward this"}`, status: 409, calls: 1},
		{name: "agent malformed reply", actor: "user1", body: request, reply: `{`, status: 503, calls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, domains, users := wpUserAndDomain()
			domain, owner := domains.domains["domain1"], users.users["user1"]
			domain.IsEnabled = true
			domain.OwnershipStatus = models.OwnershipVerified
			if test.change != nil {
				test.change(domain, owner)
			}
			ag := &mockAgent{callFn: func(_ context.Context, command string, input any) (json.RawMessage, error) {
				if command != "service.files" {
					t.Fatal("download used the whole-home file API")
				}
				p := input.(map[string]any)
				if len(p) != 6 || p["action"] != "download" || p["user_id"] != "user1" || p["username"] != "alice" ||
					p["domain"] != "example.com" || p["doc_root"] != "/home/alice/domains/example.com/public_html" || p["path"] != "asset.bin" {
					t.Fatal("agent parameters are not bound to the verified owned domain")
				}
				return json.RawMessage(test.reply), nil
			}}
			gin.SetMode(gin.TestMode)
			r := gin.New()
			v1 := r.Group("/api/v1", func(c *gin.Context) {
				ginctx.SetClaims(c, &auth.AccessClaims{UserID: test.actor, IsAdmin: test.admin})
				c.Next()
			})
			RegisterDomainPathBrowseRoutes(v1, DomainPathBrowseConfig{Domains: domains, Users: users, Agent: ag})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/domains/domain1/files/download", strings.NewReader(test.body)))
			if w.Code != test.status || ag.callCount != test.calls {
				t.Fatalf("status %d; native calls %d", w.Code, ag.callCount)
			}
			if test.status == http.StatusOK && w.Body.String() != response {
				t.Fatal("download response was modified")
			}
			if test.status != http.StatusOK && strings.Contains(w.Body.String(), "never forward") {
				t.Fatal("rejected agent response leaked file bytes")
			}
		})
	}
}

func TestServiceFileDownloadCapabilityMixedVersions(t *testing.T) {
	for _, test := range []struct {
		name, reply string
		eligible    bool
		want        bool
	}{
		{"new agent and API", `{"status":200,"path":"","entries":[],"binary_download_max_bytes":524288}`, true, true},
		{"old agent", `{"status":200,"path":"","entries":[]}`, true, false},
		{"ineligible owner", `{"status":200,"path":"","entries":[],"binary_download_max_bytes":524288}`, false, false},
		{"string limit", `{"status":200,"binary_download_max_bytes":"524288"}`, true, false},
		{"larger limit", `{"status":200,"binary_download_max_bytes":1048576}`, true, false},
		{"fractional limit", `{"status":200,"binary_download_max_bytes":524288.5}`, true, false},
		{"untrusted public flag", `{"status":200,"download_supported":true,"download_max_bytes":524288}`, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := serviceFileDownloadCapabilities(json.RawMessage(test.reply), test.eligible)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got["download_supported"] != test.want {
				t.Fatalf("unexpected capability: %s", data)
			}
			if _, found := got["binary_download_max_bytes"]; found {
				t.Fatal("internal agent capability was forwarded")
			}
			if test.want {
				if got["download_max_bytes"] != float64(maxServiceFileDownload) {
					t.Fatal("wrong bounded public limit")
				}
			} else if _, found := got["download_max_bytes"]; found {
				t.Fatal("unavailable capability has a public byte limit")
			}
		})
	}
	for _, bad := range []string{"null", "[]", "{"} {
		if _, err := serviceFileDownloadCapabilities(json.RawMessage(bad), true); err == nil {
			t.Fatalf("accepted malformed list %q", bad)
		}
	}
}

func TestServiceFileDownloadListRouteAdvertisesCapability(t *testing.T) {
	_, domains, users := wpUserAndDomain()
	domain := domains.domains["domain1"]
	domain.IsEnabled = true
	domain.OwnershipStatus = models.OwnershipVerified
	ag := &mockAgent{callFn: func(_ context.Context, command string, input any) (json.RawMessage, error) {
		if command != "service.files" || input.(map[string]any)["action"] != "list" {
			t.Fatal("unexpected list operation")
		}
		return json.RawMessage(`{"status":200,"path":"","entries":[],"binary_download_max_bytes":524288}`), nil
	}}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1", func(c *gin.Context) {
		ginctx.SetClaims(c, &auth.AccessClaims{UserID: "user1"})
		c.Next()
	})
	RegisterDomainPathBrowseRoutes(v1, DomainPathBrowseConfig{Domains: domains, Users: users, Agent: ag})
	for _, active := range []bool{true, false} {
		users.users["user1"].Suspended = !active
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/domains/domain1/files/list", strings.NewReader(`{"path":""}`)))
		var reply map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply["download_supported"] != active {
			t.Fatalf("incorrect list capability for active=%v: %s", active, w.Body.String())
		}
	}
}
