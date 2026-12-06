package api

import (
	"encoding/json"
	"errors"
	"regexp"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"github.com/gin-gonic/gin"
)

const serviceFileLifecycleContract = "captured-v1"
const maxServiceFileLifecycle = 512 * 1024

var serviceFileOperationID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

func validServiceFilesInput(action string, input serviceFilesInput) bool {
	if input.Path == nil {
		return false
	}
	if input.Contract == nil {
		return action != "inspect" && action != "move" && action != "delete" && input.RequestID == nil && input.Destination == nil && input.TextOnly == nil &&
			(action == "save") == (input.Content != nil) && (action == "save" || action == "rename") == (input.Revision != nil) &&
			(action == "rename") == (input.NewName != nil) && (action == "upload") == (input.Data != nil)
	}
	if *input.Contract != serviceFileLifecycleContract || input.TextOnly == nil || input.Content != nil || input.Data != nil {
		return false
	}
	if action == "inspect" {
		return input.RequestID == nil && input.Revision == nil && input.NewName == nil && input.Destination == nil
	}
	return (action == "rename" || action == "move" || action == "delete") && input.RequestID != nil && serviceFileOperationID.MatchString(*input.RequestID) &&
		input.Revision != nil && (action == "rename") == (input.NewName != nil) && (action == "move") == (input.Destination != nil)
}

func serviceFileLifecycleCapabilities(raw json.RawMessage, eligible bool) ([]byte, error) {
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil || result == nil {
		return nil, errors.New("missing file inventory")
	}
	var contract string
	available := eligible && json.Unmarshal(result["entry_lifecycle_contract"], &contract) == nil && contract == serviceFileLifecycleContract
	delete(result, "entry_lifecycle_contract")
	delete(result, "lifecycle_contract")
	delete(result, "lifecycle_max_bytes")
	result["lifecycle_supported"] = json.RawMessage("false")
	if available {
		result["lifecycle_supported"] = json.RawMessage("true")
		result["lifecycle_contract"], _ = json.Marshal(serviceFileLifecycleContract)
		result["lifecycle_max_bytes"], _ = json.Marshal(maxServiceFileLifecycle)
	}
	return json.Marshal(result)
}

func (h *domainPathBrowseHandler) currentServiceLifecycleAuthority(c *gin.Context, expected models.Domain, username string) bool {
	owner, err := h.cfg.Users.FindByID(c.Request.Context(), expected.UserID)
	if err != nil || owner == nil || owner.ID != expected.UserID || owner.Username == nil || *owner.Username != username || owner.Suspended {
		return false
	}
	domain, err := h.cfg.Domains.FindByID(c.Request.Context(), expected.ID)
	return err == nil && domain != nil && domain.ID == expected.ID && domain.UserID == expected.UserID && domain.Name == expected.Name &&
		domain.DocRoot == expected.DocRoot && domain.IsEnabled && !domain.WebDisabled && !domain.IsQuotaSuspended && domain.OwnershipStatus == models.OwnershipVerified
}
