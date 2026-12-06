package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
)

const wordpressInventoryMaxItems = 200
const wordpressInventoryMaxOutput = 128 * 1024

var wordpressInventorySlot = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var errWordPressInventory = errors.New("WordPress inventory unavailable")

type wordpressInventoryParams struct {
	UserID       string `json:"user_id"`
	OSUser       string `json:"os_user"`
	Domain       string `json:"domain"`
	DocRoot      string `json:"doc_root"`
	Subdirectory string `json:"subdirectory"`
}

type wordpressInventoryItem struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version string `json:"version"`
}

func (p wordpressInventoryParams) installRoot() (string, error) {
	if !canonicalServiceWebRoot(serviceFilesParams{
		UserID: p.UserID, Username: p.OSUser, Domain: p.Domain, DocRoot: p.DocRoot,
	}) || (p.Subdirectory != "" && !wordpressInventorySlot.MatchString(p.Subdirectory)) {
		return "", errWordPressInventory
	}
	root := filepath.Join(p.DocRoot, p.Subdirectory)
	if resolved, err := filepath.EvalSymlinks(root); err != nil || resolved != root {
		return "", errWordPressInventory
	}
	for _, name := range []string{"wp-load.php", "wp-config.php"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil || !info.Mode().IsRegular() {
			return "", errWordPressInventory
		}
	}
	return root, nil
}

// Capture stdout only and stop accepting data at the cap while the child runs.
type wordpressInventoryOutput struct{ buffer bytes.Buffer }

func (o *wordpressInventoryOutput) Write(p []byte) (int, error) {
	if len(p) > wordpressInventoryMaxOutput-o.buffer.Len() {
		return 0, errWordPressInventory
	}
	return o.buffer.Write(p)
}

func wordpressInventoryText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsAny(s, `/\`) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func decodeWordPressInventory(raw []byte, allowedStatuses map[string]bool) ([]wordpressInventoryItem, error) {
	var items []wordpressInventoryItem
	if !utf8.Valid(raw) || json.Unmarshal(raw, &items) != nil || items == nil || len(items) > wordpressInventoryMaxItems {
		return nil, errWordPressInventory
	}
	for _, item := range items {
		if item.Name == "" || !wordpressInventoryText(item.Name, 190) ||
			!wordpressInventoryText(item.Version, 64) || !allowedStatuses[item.Status] {
			return nil, errWordPressInventory
		}
	}
	return items, nil
}

var wordpressPluginStatuses = map[string]bool{
	"active": true, "inactive": true, "active-network": true, "dropin": true, "must-use": true,
}

var wordpressThemeStatuses = map[string]bool{"active": true, "inactive": true, "parent": true}

func runWordPressCLI(ctx context.Context, osUser, root string, args ...string) ([]byte, error) {
	// WP-CLI still bootstraps WordPress with ordinary plugins and themes
	// skipped. Use the same tenant identity and slice for all operations.
	command := []string{
		"--working-directory=/", "--setenv=WP_CLI_CONFIG_PATH=/dev/null",
		"--property=RuntimeMaxSec=3s", "--property=TimeoutStopSec=1s",
		"--property=PrivateNetwork=yes", "--property=NoNewPrivileges=yes",
		"--property=ProtectSystem=strict", "--property=ProtectHome=read-only",
		"--", "/usr/local/bin/wp", "--path=" + root, "--skip-themes", "--skip-packages",
	}
	cmd := buildSystemdRunCmd(ctx, osUser, append(command, args...)...)
	output := &wordpressInventoryOutput{}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		return nil, errWordPressInventory
	}
	return output.buffer.Bytes(), nil
}

func readWordPressInventory(ctx context.Context, osUser, root, group string, statuses map[string]bool) ([]wordpressInventoryItem, error) {
	raw, err := runWordPressCLI(ctx, osUser, root, group, "list", "--format=json",
		"--fields=name,status,version", "--skip-update-check", "--skip-plugins")
	if err != nil {
		return nil, err
	}
	return decodeWordPressInventory(raw, statuses)
}

func wordpressInventoryHandler(ctx context.Context, payload json.RawMessage) (any, error) {
	var p wordpressInventoryParams
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInvalidArgument, Message: errWordPressInventory.Error()}
	}
	root, err := p.installRoot()
	if err != nil {
		return nil, err
	}
	plugins, err := readWordPressInventory(ctx, p.OSUser, root, "plugin", wordpressPluginStatuses)
	if err != nil {
		return nil, err
	}
	themes, err := readWordPressInventory(ctx, p.OSUser, root, "theme", wordpressThemeStatuses)
	if err != nil {
		return nil, err
	}
	return struct {
		Plugins                   []wordpressInventoryItem `json:"plugins"`
		Themes                    []wordpressInventoryItem `json:"themes"`
		PluginFilesDeleteContract string                   `json:"plugin_files_delete_contract,omitempty"`
	}{Plugins: plugins, Themes: themes, PluginFilesDeleteContract: wordpressPluginFilesCapability(p)}, nil
}

func init() {
	Default.Register("wordpress.inventory", wordpressInventoryHandler)
}
