package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
)

var wpPluginSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,189}$`)

type wpPluginChange struct {
	Slug     string `json:"slug"`
	Expected string `json:"expected_status"`
	Desired  string `json:"desired_status"`
}

func (p wpPluginChange) valid() bool {
	return wpPluginSlug.MatchString(p.Slug) &&
		((p.Expected == "active" && p.Desired == "inactive") ||
			(p.Expected == "inactive" && p.Desired == "active"))
}

func (h *wordPressHandler) pluginState(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	inst, target := h.inventoryTarget(c, ctx)
	if target == nil {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var input wpPluginChange
	if decoder.Decode(&input) != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) || !input.valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_wp_plugin_change"})
		return
	}
	raw, err := h.cfg.Agent.Call(ctx, "wordpress.plugin_state", struct {
		*wpInventoryTarget
		wpPluginChange
	}{target, input})
	var result struct {
		Code   string           `json:"code"`
		Plugin *wpInventoryItem `json:"plugin"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_plugin_state_unavailable"})
		return
	}
	switch result.Code {
	case "wp_plugin_state_conflict", "wp_plugin_not_manageable", "wp_plugin_not_found":
		if result.Plugin == nil {
			c.JSON(http.StatusConflict, gin.H{"error": result.Code})
			return
		}
	case "":
		if result.Plugin != nil && result.Plugin.Name == input.Slug && result.Plugin.Status == input.Desired {
			c.JSON(http.StatusOK, gin.H{"install_id": inst.ID, "plugin": result.Plugin})
			return
		}
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_plugin_state_unavailable"})
}
