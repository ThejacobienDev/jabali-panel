package backup

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
)

type WordPressProofTarget struct {
	JobID        string `json:"job_id"`
	UserID       string `json:"user_id"`
	Username     string `json:"username"`
	InstallID    string `json:"install_id"`
	DomainID     string `json:"domain_id"`
	Domain       string `json:"domain"`
	DocRoot      string `json:"doc_root"`
	Subdirectory string `json:"subdirectory"`
	DatabaseID   string `json:"database_id"`
	DatabaseName string `json:"database_name"`
}

type WordPressProof struct {
	InstallID            string `json:"install_id"`
	DatabaseID           string `json:"database_id"`
	HomeComplete         bool   `json:"home_complete"`
	HomeWarningCount     int    `json:"home_warning_count"`
	HomePathPresent      bool   `json:"home_path_present"`
	DatabaseComplete     bool   `json:"database_complete"`
	DatabaseWarningCount int    `json:"database_warning_count"`
}

var proofSnapshotID = regexp.MustCompile(`^[0-9a-f]{64}$`)
var proofArchivePath = regexp.MustCompile(`^/[A-Za-z0-9_./-]{1,768}$`)
var errSnapshotProof = errors.New("unable to verify archive entry")

// SnapshotPaths reads the actual source paths, distinct from a matching file
// found in a wider home snapshot.
func (c *Client) SnapshotPaths(ctx context.Context, id string) ([]string, error) {
	if !proofSnapshotID.MatchString(id) {
		return nil, errSnapshotProof
	}
	out, _, err := c.run(ctx, []string{"cat", "snapshot", id}, nil)
	var info struct {
		Paths []string `json:"paths"`
	}
	if err != nil || json.Unmarshal(out, &info) != nil || info.Paths == nil {
		return nil, errSnapshotProof
	}
	return info.Paths, nil
}

// SnapshotHasRegularFiles uses exact, absolute patterns in one snapshot. It
// reads only matching file metadata, including type and size, never a dump.
func (c *Client) SnapshotHasRegularFiles(ctx context.Context, id string, files ...string) (bool, error) {
	if !proofSnapshotID.MatchString(id) || len(files) == 0 || len(files) > 3 {
		return false, errSnapshotProof
	}
	wanted := make(map[string]bool, len(files))
	for _, file := range files {
		if !proofArchivePath.MatchString(file) || path.Clean(file) != file || wanted[file] {
			return false, errSnapshotProof
		}
		wanted[file] = true
	}
	out, _, err := c.run(ctx, append([]string{"find", "--json", "--snapshot", id}, files...), nil)
	var groups []struct {
		Snapshot string `json:"snapshot"`
		Matches  []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"matches"`
	}
	if err != nil || json.Unmarshal(out, &groups) != nil {
		return false, errSnapshotProof
	}
	if len(groups) != 1 || groups[0].Snapshot != id || len(groups[0].Matches) != len(wanted) {
		return false, nil
	}
	for _, file := range groups[0].Matches {
		if !wanted[file.Path] || file.Type != "file" || file.Size <= 0 {
			return false, nil
		}
		delete(wanted, file.Path)
	}
	return true, nil
}
