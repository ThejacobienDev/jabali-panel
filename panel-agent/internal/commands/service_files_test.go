package commands

import (
	"strings"
	"testing"
)

func TestServiceFileInput(t *testing.T) {
	for _, value := range []string{"../index.html", "/index.html", "a/../b", "a//b", "a\\b", "a/"} {
		if validServiceFilePath(value, false) {
			t.Errorf("accepted invalid relative path: %q", value)
		}
	}
	if !validServiceFilePath("مجلد/index.html", false) || !validServiceFilePath("", true) || validServiceFilePath("", false) {
		t.Fatal("valid relative path or root rejected")
	}
	if !serviceFileText([]byte("سلام\n")) || serviceFileText([]byte{0xFF, 0xD8, 0xFF, 0xE0}) || serviceFileText([]byte{'a', 0, 'b'}) {
		t.Fatal("text format validation mismatch")
	}
	if validServiceFileSegment("jabali-sso-" + strings.Repeat("p", 43) + ".php") {
		t.Fatal("temporary administrative link was exposed as a file")
	}
}
