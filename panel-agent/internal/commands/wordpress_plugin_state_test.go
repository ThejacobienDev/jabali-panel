package commands

import "testing"

func TestWordPressPluginStateTargets(t *testing.T) {
	p := wordpressPluginStateParams{Slug: "hello", Expected: "inactive", Desired: "active"}
	if p.action() != "activate" {
		t.Fatal("expected activation")
	}
	p.Expected, p.Desired = p.Desired, p.Expected
	if p.action() != "deactivate" {
		t.Fatal("expected deactivation")
	}
	for _, slug := range []string{"--all", "../hello", "/hello", "hello,akismet", "hello php"} {
		p.Slug = slug
		if p.action() != "" {
			t.Fatal("non-slug argument accepted")
		}
	}

	normal := wordpressInventoryItem{Name: "hello", Status: "inactive"}
	if item, code := ordinaryWordPressPlugin([]wordpressInventoryItem{normal}, "hello"); item == nil || code != "" {
		t.Fatal("ordinary installed plugin refused")
	}
	if _, code := ordinaryWordPressPlugin([]wordpressInventoryItem{normal}, "hell"); code != "wp_plugin_not_found" {
		t.Fatal("partial slug match accepted")
	}
	if _, code := ordinaryWordPressPlugin([]wordpressInventoryItem{normal, normal}, "hello"); code != "wp_plugin_not_manageable" {
		t.Fatal("ambiguous duplicate accepted")
	}
	for _, special := range []string{"active-network", "must-use", "dropin"} {
		item := wordpressInventoryItem{Name: "hello", Status: special}
		if _, code := ordinaryWordPressPlugin([]wordpressInventoryItem{item}, "hello"); code != "wp_plugin_not_manageable" {
			t.Fatalf("special plugin accepted: %s", special)
		}
	}
}
