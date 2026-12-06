package commands

import "testing"

func TestWordPressThemeActivationPreflight(t *testing.T) {
	active := wordpressInventoryItem{Name: "twentytwentyfive", Status: "active"}
	target := wordpressInventoryItem{Name: "twentytwentyfour", Status: "inactive"}
	parent := wordpressInventoryItem{Name: target.Name, Status: "parent"}
	otherActive := wordpressInventoryItem{Name: "other-theme", Status: "active"}
	for _, test := range []struct {
		name   string
		themes []wordpressInventoryItem
		want   string
	}{
		{"installed", []wordpressInventoryItem{active, target}, ""},
		{"missing", []wordpressInventoryItem{active}, "wp_theme_not_found"},
		{"parent", []wordpressInventoryItem{active, parent}, "wp_theme_not_manageable"},
		{"duplicate target", []wordpressInventoryItem{active, target, target}, "wp_theme_not_manageable"},
		{"missing active", []wordpressInventoryItem{target}, "wp_theme_not_manageable"},
		{"ambiguous active", []wordpressInventoryItem{active, target, otherActive}, "wp_theme_not_manageable"},
		{"stale active", []wordpressInventoryItem{otherActive, target}, "wp_theme_state_conflict"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := wordpressThemeActivationPreflight(test.themes, target.Name, active.Name); got != test.want {
				t.Fatalf("preflight = %q, want %q", got, test.want)
			}
		})
	}

	valid := wordpressThemeActivation{Slug: target.Name, ExpectedActiveSlug: active.Name}
	if !valid.valid() {
		t.Fatal("valid activation rejected")
	}
	for _, bad := range []wordpressThemeActivation{
		{Slug: "--all", ExpectedActiveSlug: active.Name},
		{Slug: target.Name, ExpectedActiveSlug: "../theme"},
		{Slug: active.Name, ExpectedActiveSlug: active.Name},
	} {
		if bad.valid() {
			t.Fatal("invalid activation accepted")
		}
	}
}
