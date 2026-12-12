package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/agent"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	ginctx "git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestScopedDomainPHPVersionBind(t *testing.T) {
	const select83 = `{"php_version":"8.3"}`
	for _, tt := range []struct {
		name, owner, scope, body string
		versions                 []string
		status                   int
		code                     string
	}{
		{"installed", "u1", "write:php", select83, []string{"8.3", "8.4"}, 200, ""},
		{"read scope", "u1", "read:php", select83, []string{"8.3", "8.4"}, 403, ""},
		{"foreign owner", "u2", "write:php", select83, []string{"8.3", "8.4"}, 404, "domain_not_found"},
		{"missing install", "u1", "write:php", select83, []string{"8.4"}, 400, "unsupported_php_version"},
		{"missing inventory", "u1", "write:php", select83, nil, 503, "php_versions_unavailable"},
		{"pool selection", "u1", "write:php", `{"pool_id":"p84"}`, []string{"8.4"}, 400, "invalid_php_version"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			router := gin.New()
			routes := router.Group("/api/v1", func(c *gin.Context) {
				ginctx.SetClaims(c, &auth.AccessClaims{UserID: tt.owner})
				c.Set(userTokenCtxKey, &models.UserAPIToken{Scopes: models.UserAPIScopes{tt.scope}})
				c.Next()
			}, EnforceUserTokenScopes())
			domains := newMockDomainRepo()
			pools := newMockPHPPoolRepo()
			ctx := context.Background()
			currentID := "p84"
			domains.Create(ctx, &models.Domain{ID: "d1", UserID: "u1", Name: "example.com", PHPPoolID: &currentID})
			domains.Create(ctx, &models.Domain{ID: "d2", UserID: "u1", Name: "sibling.example.com", PHPPoolID: &currentID})
			pools.Create(ctx, &models.PHPPool{ID: currentID, UserID: "u1", PHPVersion: "8.4", Status: "active"})
			mockAgent := agent.NewMockClient().On("php.version.list", map[string]any{"versions": tt.versions})
			RegisterDomainPHPPoolRoutes(routes, DomainPHPPoolHandlerConfig{Domains: domains, PHPPools: pools, Agent: mockAgent})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/domains/d1/php-pool", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.status || !strings.Contains(response.Body.String(), tt.code) {
				t.Fatalf("HTTP %d, body %s", response.Code, response.Body.String())
			}
			saved := domains.domains["d1"].PHPPoolID
			sibling := domains.domains["d2"].PHPPoolID
			if saved == nil || sibling == nil || *sibling != currentID {
				t.Fatal("original domain or sibling binding lost")
			}
			alternate, err := pools.FindByUserAndVersion(ctx, "u1", "8.3")
			if tt.status == http.StatusOK {
				if err != nil || alternate.Status != "pending" || *saved != alternate.ID {
					t.Fatal("new pool not prepared for this domain")
				}
			} else if *saved != currentID || err == nil {
				t.Fatal("a refused request produced an effect")
			}
		})
	}
}
