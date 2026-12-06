package api

import (
	"net/http"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestServiceFileScopes(t *testing.T) {
	scopes := models.UserAPIScopes{"read:site-files", "write:site-files"}
	if bad, ok := ValidateUserScopes(scopes); !ok {
		t.Fatalf("invalid token scope %s", bad)
	}
	for _, tc := range []struct{ path, expected string }{
		{"/api/v1/domains/:id/files/list", "read:site-files"},
		{"/api/v1/domains/:id/files/preview", "read:site-files"},
		{"/api/v1/domains/:id/files/mkdir", "write:site-files"},
		{"/api/v1/domains/:id/files/save", "write:site-files"},
		{"/api/v1/domains/:id/files/upload", "write:site-files"},
		{"/api/v1/domains/:id/files/rename", "write:site-files"},
	} {
		if got, ok := resolveUserScope(http.MethodPost, tc.path); !ok || got != tc.expected {
			t.Fatalf("wrong scope %s for %s", got, tc.path)
		}
	}
	if want, ok := resolveUserScope(http.MethodGet, "/api/v1/files"); !ok || scopes.Has(want) {
		t.Fatal("site file token can access whole-home file manager")
	}
}
