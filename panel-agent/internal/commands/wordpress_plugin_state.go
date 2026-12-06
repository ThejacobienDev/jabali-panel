package commands

import (
	"context"
	"encoding/json"
	"regexp"
)

// The guard runs in the mutation process after WordPress loads, before
// WP-CLI dispatches the command. On multisite WordPress can automatically
// activate a network-only plugin even without a --network argument.
const wordpressSingleSite = `--exec=WP_CLI::add_hook('after_wp_load',static function(){if(is_multisite()){WP_CLI::error('Multisite plugin changes are unavailable');}});`

var wordpressPluginSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,189}$`)

type wordpressPluginStateParams struct {
	wordpressInventoryParams
	Slug     string `json:"slug"`
	Expected string `json:"expected_status"`
	Desired  string `json:"desired_status"`
}

type wordpressPluginStateResult struct {
	Code   string                  `json:"code,omitempty"`
	Plugin *wordpressInventoryItem `json:"plugin,omitempty"`
}

func (p wordpressPluginStateParams) action() string {
	if !wordpressPluginSlug.MatchString(p.Slug) {
		return ""
	}
	switch {
	case p.Expected == "inactive" && p.Desired == "active":
		return "activate"
	case p.Expected == "active" && p.Desired == "inactive":
		return "deactivate"
	default:
		return ""
	}
}

func ordinaryWordPressPlugin(list []wordpressInventoryItem, slug string) (*wordpressInventoryItem, string) {
	var found *wordpressInventoryItem
	for i := range list {
		p := &list[i]
		if p.Name != slug {
			continue
		}
		if found != nil || (p.Status != "active" && p.Status != "inactive") {
			return nil, "wp_plugin_not_manageable"
		}
		found = p
	}
	if found == nil {
		return nil, "wp_plugin_not_found"
	}
	return found, ""
}

func wordpressPluginStateHandler(ctx context.Context, payload json.RawMessage) (any, error) {
	var p wordpressPluginStateParams
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, errWordPressInventory
	}
	action := p.action()
	if action == "" {
		return nil, errWordPressInventory
	}
	root, err := p.installRoot()
	if err != nil {
		return nil, err
	}
	plugins, err := readWordPressInventory(ctx, p.OSUser, root, "plugin", wordpressPluginStatuses)
	if err != nil {
		return nil, err
	}
	plugin, code := ordinaryWordPressPlugin(plugins, p.Slug)
	if code != "" {
		return wordpressPluginStateResult{Code: code}, nil
	}
	if plugin.Status != p.Expected {
		return wordpressPluginStateResult{Code: "wp_plugin_state_conflict"}, nil
	}

	// The native deactivation hooks need the active plugin to be loaded.
	// The unit keeps the same read-only filesystem and private network as
	// inventory; WordPress applies the status through its local database.
	if _, err := runWordPressCLI(ctx, p.OSUser, root, wordpressSingleSite, "plugin", action, p.Slug); err != nil {
		return nil, err
	}
	plugins, err = readWordPressInventory(ctx, p.OSUser, root, "plugin", wordpressPluginStatuses)
	if err != nil {
		return nil, err
	}
	plugin, code = ordinaryWordPressPlugin(plugins, p.Slug)
	if code != "" || plugin.Status != p.Desired {
		return nil, errWordPressInventory
	}
	return wordpressPluginStateResult{Plugin: plugin}, nil
}

func init() {
	Default.Register("wordpress.plugin_state", wordpressPluginStateHandler)
}
