package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/authz"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"github.com/gin-gonic/gin"
)

type serviceFilesInput struct {
	Path        *string `json:"path"`
	Revision    *string `json:"revision"`
	NewName     *string `json:"new_name"`
	Content     *string `json:"content"`
	Data        *string `json:"data"`
	RequestID   *string `json:"request_id"`
	Destination *string `json:"destination"`
	Contract    *string `json:"contract"`
	TextOnly    *bool   `json:"text_only"`
}

func (h *domainPathBrowseHandler) serviceFiles(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if claims := ginctx.Claims(c); claims == nil || authz.CanManageServer(authz.FromClaims(claims)) {
			c.JSON(http.StatusForbidden, gin.H{"error": "site_files_forbidden"})
			return
		}
		domain, ok := h.resolveDomain(c)
		if !ok {
			return
		}
		snapshot := *domain
		sensitive := action == "rename" || action == "download" || action == "inspect" || action == "move" || action == "delete"
		if !domain.IsEnabled || domain.WebDisabled || domain.IsQuotaSuspended ||
			(sensitive && domain.OwnershipStatus != models.OwnershipVerified) {
			c.JSON(http.StatusForbidden, gin.H{"error": "site_files_unavailable"})
			return
		}
		owner, err := h.cfg.Users.FindByID(c.Request.Context(), domain.UserID)
		if err != nil || owner == nil || owner.Username == nil || *owner.Username == "" ||
			(sensitive && (owner.ID != domain.UserID || owner.Suspended)) ||
			domain.DocRoot != filepath.Join("/home", *owner.Username, "domains", domain.Name, "public_html") {
			c.JSON(http.StatusForbidden, gin.H{"error": "site_files_unavailable"})
			return
		}
		username := *owner.Username

		limit := int64(4096)
		if action == "save" {
			limit += 2 * 128 * 1024
		}
		if action == "upload" {
			limit += 4 * ((512*1024 + 2) / 3)
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		var input serviceFilesInput
		if decoder.Decode(&input) != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) || !validServiceFilesInput(action, input) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_site_file_request"})
			return
		}
		params := map[string]any{"user_id": domain.UserID, "username": username, "domain": domain.Name,
			"doc_root": domain.DocRoot, "action": action, "path": *input.Path}
		if action == "save" {
			params["content"], params["revision"] = *input.Content, *input.Revision
		}
		if action == "upload" {
			params["data"] = *input.Data
		}
		if action == "rename" {
			params["new_name"], params["revision"] = *input.NewName, *input.Revision
		}
		lifecycle := input.Contract != nil
		if lifecycle {
			params["contract"], params["text_only"] = *input.Contract, *input.TextOnly
			if action != "inspect" {
				params["action"], params["operation"], params["request_id"], params["revision"] = "lifecycle", action, *input.RequestID, *input.Revision
			}
			if input.Destination != nil {
				params["destination"] = *input.Destination
			}
			if !h.currentServiceLifecycleAuthority(c, snapshot, username) {
				c.JSON(http.StatusForbidden, gin.H{"error": "site_files_unavailable"})
				return
			}
		}
		raw, err := h.cfg.Agent.Call(c.Request.Context(), "service.files", params)
		var result struct {
			Status int `json:"status"`
		}
		if err != nil || json.Unmarshal(raw, &result) != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "site_files_unavailable"})
			return
		}
		switch result.Status {
		case http.StatusOK:
			if lifecycle && !h.currentServiceLifecycleAuthority(c, snapshot, username) {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "site_files_unavailable"})
				return
			}
			if action == "list" {
				eligible := domain.OwnershipStatus == models.OwnershipVerified && owner.ID == domain.UserID && !owner.Suspended
				advertised, err := serviceFileDownloadCapabilities(raw, eligible)
				if err == nil {
					advertised, err = serviceFileLifecycleCapabilities(advertised, eligible)
				}
				if err != nil {
					c.JSON(http.StatusServiceUnavailable, gin.H{"error": "site_files_unavailable"})
					return
				}
				c.Data(http.StatusOK, "application/json; charset=utf-8", advertised)
				return
			}
			c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
		case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
			http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusInsufficientStorage:
			c.JSON(result.Status, gin.H{"error": "site_files_rejected"})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "site_files_unavailable"})
		}
	}
}
