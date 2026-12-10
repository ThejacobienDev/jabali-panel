package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/middleware"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
)

type mcpSettings struct {
	repository.ServerSettingsRepository
	enabled bool
}

func (s mcpSettings) Get(context.Context) (*models.ServerSettings, error) {
	return &models.ServerSettings{APIEnabled: s.enabled}, nil
}

func TestMCPBrowserStatusRequiresDirectCustomer(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	for _, tc := range []struct {
		name    string
		user    *auth.AccessClaims
		actAs   bool
		enabled bool
		want    int
	}{
		{name: "direct customer", user: &auth.AccessClaims{UserID: "tenant"}, enabled: true, want: http.StatusOK},
		{name: "act-as", user: &auth.AccessClaims{UserID: "tenant"}, actAs: true, enabled: true, want: http.StatusForbidden},
		{name: "admin", user: &auth.AccessClaims{UserID: "admin", IsAdmin: true}, enabled: true, want: http.StatusForbidden},
		{name: "api disabled", user: &auth.AccessClaims{UserID: "tenant"}, want: http.StatusForbidden},
		{name: "no session", enabled: true, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			deps := Deps{
				Users:          &struct{ repository.UserRepository }{},
				Domains:        &struct{ repository.DomainRepository }{},
				ServerSettings: mcpSettings{enabled: tc.enabled},
				Redis:          client,
			}
			issuer := "https://panel.example.com"
			registerMCPBrowser(r, deps, func(c *gin.Context) {
				if tc.user == nil {
					c.AbortWithStatus(http.StatusUnauthorized)
					return
				}
				ginctx.SetClaims(c, tc.user)
				c.Next()
			}, issuer)
			req := httptest.NewRequest(http.MethodGet, issuer+"/api/v1/mcp-connect/status", nil)
			if tc.actAs {
				req.Header.Set(middleware.ImpersonateHeader, "act-as-grant")
			}
			out := httptest.NewRecorder()
			r.ServeHTTP(out, req)
			if out.Code != tc.want {
				t.Fatalf("status = %d, want %d", out.Code, tc.want)
			}
		})
	}
}
