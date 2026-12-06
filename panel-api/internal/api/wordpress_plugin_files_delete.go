package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const wpPluginFilesContract = "captured-inactive-v1"

var wpPluginFilesRequestID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

type wpPluginFilesDeleteInput struct {
	Contract         string `json:"contract"`
	RequestID        string `json:"request_id"`
	Slug             string `json:"slug"`
	ExpectedVersion  string `json:"expected_version"`
	ConfirmFilesOnly bool   `json:"confirm_files_only"`
}

func (input wpPluginFilesDeleteInput) valid() bool {
	return input.Contract == wpPluginFilesContract && wpPluginFilesRequestID.MatchString(input.RequestID) &&
		wpPluginSlug.MatchString(input.Slug) && input.ExpectedVersion != "" && len(input.ExpectedVersion) <= 64 &&
		utf8.ValidString(input.ExpectedVersion) && !strings.ContainsAny(input.ExpectedVersion, "/\\") &&
		strings.IndexFunc(input.ExpectedVersion, unicode.IsControl) < 0 && input.ConfirmFilesOnly
}

type wpPluginFilesDeleteResult struct {
	Code      string `json:"code"`
	Contract  string `json:"contract"`
	RequestID string `json:"request_id"`
	Slug      string `json:"slug"`
	Version   string `json:"version"`
	FilesOnly bool   `json:"files_only"`
	Removed   bool   `json:"removed"`
}

func writeWPPluginFilesResult(c *gin.Context, raw []byte, err error, installID, requestID, slug, version string, readOnly bool) {
	var result wpPluginFilesDeleteResult
	if err == nil && json.Unmarshal(raw, &result) == nil {
		if !readOnly && !result.Removed && (result.Code == "wp_plugin_delete_conflict" || result.Code == "wp_plugin_delete_not_manageable") {
			c.JSON(http.StatusConflict, gin.H{"error": result.Code})
			return
		}
		if result.Code == "" && result.Contract == wpPluginFilesContract && result.RequestID == requestID &&
			result.FilesOnly && result.Removed && wpPluginSlug.MatchString(result.Slug) &&
			(readOnly || result.Slug == slug && result.Version == version) &&
			(wpPluginFilesDeleteInput{Contract: result.Contract, RequestID: result.RequestID, Slug: result.Slug, ExpectedVersion: result.Version, ConfirmFilesOnly: true}).valid() {
			c.JSON(http.StatusOK, gin.H{"install_id": installID, "contract": result.Contract, "request_id": result.RequestID,
				"removed": gin.H{"name": result.Slug, "version": result.Version, "files_only": true}})
			return
		}
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_plugin_delete_requires_review"})
}

func (h *wordPressHandler) pluginFilesDelete(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	inst, target := h.inventoryTarget(c, ctx)
	if target == nil {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var input wpPluginFilesDeleteInput
	if decoder.Decode(&input) != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) || !input.valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_wp_plugin_delete"})
		return
	}
	// This distinct command fails closed on an older Agent; never downgrade
	// to a generic filesystem or legacy WordPress command after capability read.
	raw, err := h.cfg.Agent.Call(ctx, "wordpress.plugin_files_delete_v1", struct {
		*wpInventoryTarget
		wpPluginFilesDeleteInput
		InstallID string `json:"install_id"`
	}{target, input, inst.ID})
	current, currentTarget := h.inventoryTarget(c, ctx)
	if currentTarget == nil {
		return
	}
	if current.ID != inst.ID || *currentTarget != *target {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_plugin_delete_requires_review"})
		return
	}
	writeWPPluginFilesResult(c, raw, err, inst.ID, input.RequestID, input.Slug, input.ExpectedVersion, false)
}

func (h *wordPressHandler) pluginFilesDeleteStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
	defer cancel()
	inst, target := h.inventoryTarget(c, ctx)
	if target == nil {
		return
	}
	requestID := c.Param("requestId")
	if !wpPluginFilesRequestID.MatchString(requestID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_wp_plugin_delete"})
		return
	}
	raw, err := h.cfg.Agent.Call(ctx, "wordpress.plugin_files_delete_status_v1", struct {
		*wpInventoryTarget
		RequestID string `json:"request_id"`
		InstallID string `json:"install_id"`
	}{target, requestID, inst.ID})
	current, currentTarget := h.inventoryTarget(c, ctx)
	if currentTarget == nil {
		return
	}
	if current.ID != inst.ID || *currentTarget != *target {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wp_plugin_delete_requires_review"})
		return
	}
	writeWPPluginFilesResult(c, raw, err, inst.ID, requestID, "", "", true)
}
