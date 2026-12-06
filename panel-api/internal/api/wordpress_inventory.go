package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

type wpInventoryItem struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version string `json:"version"`
}

type wpInventoryTarget struct {
	UserID       string `json:"user_id"`
	OSUser       string `json:"os_user"`
	Domain       string `json:"domain"`
	DocRoot      string `json:"doc_root"`
	Subdirectory string `json:"subdirectory"`
}

// inventoryTarget binds both inventory and plugin changes to the same owned
// WordPress installation. Linux identity and paths come from the repositories.
func (h *wordPressHandler) inventoryTarget(c *gin.Context, ctx context.Context) (*models.ApplicationInstall, *wpInventoryTarget) {
	claims := ginctx.Claims(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return nil, nil
	}
	unavailable := func() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_inventory_unavailable"})
	}

	inst, err := h.cfg.ApplicationInstalls.FindByIDAndUserID(ctx, c.Param("id"), claims.UserID)
	if err != nil && !isNotFound(err) {
		unavailable()
		return nil, nil
	}
	if inst == nil || inst.UserID != claims.UserID || inst.AppType != "wordpress" || inst.Status != "ready" {
		c.JSON(http.StatusNotFound, gin.H{"error": "install_not_found"})
		return nil, nil
	}
	domain, err := h.cfg.Domains.FindByID(ctx, inst.DomainID)
	if err != nil && !isNotFound(err) {
		unavailable()
		return nil, nil
	}
	if domain == nil || domain.UserID != claims.UserID || domain.ID != inst.DomainID ||
		!domain.IsEnabled || domain.WebDisabled || domain.IsQuotaSuspended || domain.OwnershipStatus != models.OwnershipVerified {
		c.JSON(http.StatusNotFound, gin.H{"error": "install_not_found"})
		return nil, nil
	}
	owner, err := h.cfg.Users.FindByID(ctx, inst.UserID)
	if err != nil || owner == nil || owner.ID != inst.UserID || owner.Username == nil || owner.IsAdmin || owner.Suspended ||
		h.cfg.Agent == nil || validateSubdirectory(inst.Subdirectory) != nil {
		unavailable()
		return nil, nil
	}

	return inst, &wpInventoryTarget{UserID: owner.ID, OSUser: *owner.Username,
		Domain: domain.Name, DocRoot: domain.DocRoot, Subdirectory: inst.Subdirectory}
}

func (h *wordPressHandler) inventory(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 9*time.Second)
	defer cancel()
	inst, target := h.inventoryTarget(c, ctx)
	if target == nil {
		return
	}
	raw, err := h.cfg.Agent.Call(ctx, "wordpress.inventory", target)
	var result struct {
		InstallID                 string            `json:"install_id"`
		Plugins                   []wpInventoryItem `json:"plugins"`
		Themes                    []wpInventoryItem `json:"themes"`
		PluginFilesDeleteContract string            `json:"plugin_files_delete_contract"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Plugins == nil || result.Themes == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_inventory_unavailable"})
		return
	}
	result.InstallID = inst.ID
	c.Header("Cache-Control", "no-store")
	body := gin.H{"install_id": inst.ID, "plugins": result.Plugins, "themes": result.Themes}
	if result.PluginFilesDeleteContract == wpPluginFilesContract {
		body["plugin_files_delete"] = gin.H{"contract": wpPluginFilesContract, "max_entries": 256, "max_bytes": 16777216}
	}
	c.JSON(http.StatusOK, body)
}
