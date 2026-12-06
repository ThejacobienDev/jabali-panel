package api

import (
	"encoding/json"
	"errors"
)

const maxServiceFileDownload = 512 * 1024

// The agent advertises only its internal binary_download_max_bytes field.
// Only an API version that also registers the download route can translate
// that into the public capability. Mixed-version upgrades therefore fail
// closed regardless of whether the API or agent is installed first.
func serviceFileDownloadCapabilities(raw json.RawMessage, eligible bool) ([]byte, error) {
	var result map[string]json.RawMessage
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("missing site file list")
	}
	var limit int
	available := eligible && json.Unmarshal(result["binary_download_max_bytes"], &limit) == nil && limit == maxServiceFileDownload
	delete(result, "binary_download_max_bytes")
	delete(result, "download_max_bytes")
	result["download_supported"] = json.RawMessage("false")
	if available {
		result["download_supported"] = json.RawMessage("true")
		result["download_max_bytes"], _ = json.Marshal(maxServiceFileDownload)
	}
	return json.Marshal(result)
}
