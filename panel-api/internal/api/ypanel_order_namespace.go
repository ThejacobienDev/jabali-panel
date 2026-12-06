package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/domainops"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/middleware"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
	"github.com/gin-gonic/gin"
)

var ypanelReservedName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]\.sites\.yaseir\.site$`)

func registerYPanelOrderNamespaceRead(r *gin.RouterGroup, cfg AutomationConfig) {
	r.GET("/domain-availability", middleware.RequireScope("read:domains"), func(c *gin.Context) {
		name := c.Query("name")
		aliases := cfg.DomainCreate.WebDomainAliases
		if !ypanelReservedName.MatchString(name) || strings.HasPrefix(name, "xn--") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_domain"})
			return
		}
		if cfg.Domains == nil || aliases == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "namespace_unavailable"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		domain, domainErr := cfg.Domains.FindByName(ctx, name)
		alias, aliasErr := aliases.FindByHostname(ctx, name)
		if (domainErr != nil && !errors.Is(domainErr, repository.ErrNotFound)) || (aliasErr != nil && !errors.Is(aliasErr, repository.ErrNotFound)) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "namespace_unavailable"})
			return
		}
		// An empty owner only permits inherited ownership when the verified
		// parent has explicitly allowed delegation to other hosting users.
		covered := domainops.ParentCovers(ctx, cfg.Domains, name, "")
		result := gin.H{"available": domain == nil && alias == nil, "covered_by_parent": covered}
		if domain != nil {
			result["domain"] = gin.H{"id": domain.ID, "name": domain.Name, "user_id": domain.UserID, "is_enabled": domain.IsEnabled && !domain.WebDisabled && !domain.IsQuotaSuspended,
				"ownership_status": domain.OwnershipStatus, "ownership_method": domain.OwnershipMethod}
		}
		c.JSON(http.StatusOK, result)
	})
}
