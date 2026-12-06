package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type wpThemeActivation struct {
	Slug               string `json:"slug"`
	ExpectedActiveSlug string `json:"expected_active_slug"`
}

func (p wpThemeActivation) valid() bool {
	return p.Slug != p.ExpectedActiveSlug &&
		wpPluginSlug.MatchString(p.Slug) &&
		wpPluginSlug.MatchString(p.ExpectedActiveSlug)
}

func (h *wordPressHandler) themeActivate(c *gin.Context) {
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
	var input wpThemeActivation
	if decoder.Decode(&input) != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) || !input.valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_wp_theme_activation"})
		return
	}
	raw, err := h.cfg.Agent.Call(ctx, "wordpress.theme_activate", struct {
		*wpInventoryTarget
		wpThemeActivation
	}{target, input})
	var result struct {
		Code  string           `json:"code"`
		Theme *wpInventoryItem `json:"theme"`
	}
	if err == nil && json.Unmarshal(raw, &result) == nil {
		switch result.Code {
		case "wp_theme_state_conflict", "wp_theme_not_manageable", "wp_theme_not_found":
			if result.Theme == nil {
				c.JSON(http.StatusConflict, gin.H{"error": result.Code})
				return
			}
		case "":
			if result.Theme != nil && result.Theme.Name == input.Slug && result.Theme.Status == "active" {
				c.JSON(http.StatusOK, gin.H{"install_id": inst.ID, "theme": result.Theme})
				return
			}
		}
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_theme_activation_unavailable"})
}
