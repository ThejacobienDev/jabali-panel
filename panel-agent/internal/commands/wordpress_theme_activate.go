package commands

import (
	"context"
	"encoding/json"
)

type wordpressThemeActivation struct {
	wordpressInventoryParams
	Slug               string `json:"slug"`
	ExpectedActiveSlug string `json:"expected_active_slug"`
}

type wordpressThemeActivationResult struct {
	Code  string                  `json:"code,omitempty"`
	Theme *wordpressInventoryItem `json:"theme,omitempty"`
}

func activeWordPressTheme(themes []wordpressInventoryItem) *wordpressInventoryItem {
	var active *wordpressInventoryItem
	for i := range themes {
		if themes[i].Status == "active" {
			if active != nil {
				return nil
			}
			active = &themes[i]
		}
	}
	return active
}

func (p wordpressThemeActivation) valid() bool {
	return p.Slug != p.ExpectedActiveSlug &&
		wordpressPluginSlug.MatchString(p.Slug) &&
		wordpressPluginSlug.MatchString(p.ExpectedActiveSlug)
}

func wordpressThemeActivationPreflight(themes []wordpressInventoryItem, slug, expectedActiveSlug string) string {
	current := activeWordPressTheme(themes)
	if current == nil {
		return "wp_theme_not_manageable"
	}
	if current.Name != expectedActiveSlug {
		return "wp_theme_state_conflict"
	}
	found := false
	for _, theme := range themes {
		if theme.Name == slug {
			if found || theme.Status != "inactive" {
				return "wp_theme_not_manageable"
			}
			found = true
		}
	}
	if !found {
		return "wp_theme_not_found"
	}
	return ""
}

func wordpressThemeActivateHandler(ctx context.Context, payload json.RawMessage) (any, error) {
	var p wordpressThemeActivation
	if json.Unmarshal(payload, &p) != nil || !p.valid() {
		return nil, errWordPressInventory
	}
	root, err := p.installRoot()
	if err != nil {
		return nil, err
	}
	themes, err := readWordPressInventory(ctx, p.OSUser, root, "theme", wordpressThemeStatuses)
	if err != nil {
		return nil, err
	}
	if code := wordpressThemeActivationPreflight(themes, p.Slug, p.ExpectedActiveSlug); code != "" {
		return wordpressThemeActivationResult{Code: code}, nil
	}

	// This changes WordPress's selected theme in the database under the tenant's
	// identity. Keep the filesystem and network restrictions of inventory.
	if _, err := runWordPressCLI(ctx, p.OSUser, root, wordpressSingleSite, "theme", "activate", p.Slug); err != nil {
		return nil, err
	}
	themes, err = readWordPressInventory(ctx, p.OSUser, root, "theme", wordpressThemeStatuses)
	if err != nil {
		return nil, err
	}
	active := activeWordPressTheme(themes)
	if active == nil || active.Name != p.Slug {
		return nil, errWordPressInventory
	}
	return wordpressThemeActivationResult{Theme: active}, nil
}

func init() {
	Default.Register("wordpress.theme_activate", wordpressThemeActivateHandler)
}
