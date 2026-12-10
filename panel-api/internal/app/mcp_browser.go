package app

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/api"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/mcpconnect"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/middleware"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
)

func registerMCPBrowser(r *gin.Engine, deps Deps, requireBrowser gin.HandlerFunc, issuer string) {
	issuer = strings.TrimSuffix(strings.TrimSpace(issuer), "/")
	issuerOAuth := mcpconnect.NewOAuth(issuer, deps.Redis)
	if issuerOAuth == nil || deps.Users == nil || deps.Domains == nil || deps.ServerSettings == nil {
		return
	}
	apiEnabled := func(ctx context.Context) bool {
		settings, err := deps.ServerSettings.Get(ctx)
		return err == nil && settings != nil && settings.APIEnabled
	}
	subject := func(c *gin.Context) (string, bool) {
		claims := ginctx.Claims(c)
		if claims == nil || claims.UserID == "" || claims.IsAdmin ||
			c.GetHeader(middleware.ImpersonateHeader) != "" || !apiEnabled(c.Request.Context()) {
			return "", false
		}
		return claims.UserID, true
	}
	consent := r.Group("/api/v1", requireBrowser, api.EnforceSameOriginForCookieMutations(),
		middleware.AuditRecord(deps.AuditRecorder), middleware.StandbyReadOnly(deps.ServerSettings, deps.Log))
	issuerOAuth.RegisterConsent(consent, subject)
	consent.GET("/mcp-connect/status", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if _, ok := subject(c); !ok {
			c.JSON(http.StatusForbidden, gin.H{"error": "connection_unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"url": issuer + "/mcp"})
	})
	issuerOAuth.RegisterPublic(r)
	mcpconnect.RegisterResource(r, issuer, func(ctx context.Context, rawToken string) (string, bool) {
		userID, ok := issuerOAuth.Lookup(ctx, rawToken)
		if !ok || !apiEnabled(ctx) {
			return "", false
		}
		user, err := deps.Users.FindByID(ctx, userID)
		return userID, err == nil && user != nil && !user.IsAdmin && !user.Suspended
	}, func(ctx context.Context, userID string, page, size int, query string) (mcpconnect.DomainPage, error) {
		rows, total, err := deps.Domains.ListByUserID(ctx, userID, repository.ListOptions{
			Offset: (page - 1) * size, Limit: size, Search: query,
			Sort: "name", Order: "asc", OmitHeavyColumns: true,
		})
		if err != nil {
			return mcpconnect.DomainPage{}, err
		}
		domains := make([]mcpconnect.DomainSummary, 0, len(rows))
		for _, row := range rows {
			status := "disabled"
			if row.IsEnabled {
				status = "enabled"
			}
			domains = append(domains, mcpconnect.DomainSummary{ID: row.ID, Name: row.Name, Status: status})
		}
		return mcpconnect.DomainPage{Domains: domains, Total: total}, nil
	})
}
