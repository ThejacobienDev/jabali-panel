//go:build !jabali_upstream

package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestYaseirAutoupdateAdvertisesAndEnforcesManagedPolicy(t *testing.T) {
	repo := newStubAutoupdate()
	r := newAutoupdateRouter(repo)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/updates/autoupdate", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"self_update_managed":true`) {
		t.Fatalf("missing policy: %d %s", rec.Code, rec.Body)
	}
	const enabled = `{"apt_enabled":true,"apt_time":"03:30","jabali_enabled":true,"jabali_time":"04:30"}`
	if rec = putAutoupdate(r, enabled); rec.Code != http.StatusConflict || repo.cfg.JabaliEnabled {
		t.Fatalf("enabled managed self-update: %d %s", rec.Code, rec.Body)
	}
	repo.cfg.JabaliEnabled = true // A pre-existing timer can still be turned off.
	if rec = putAutoupdate(r, `{"apt_enabled":true,"apt_time":"03:30","jabali_enabled":false,"jabali_time":"04:30"}`); rec.Code != http.StatusOK || repo.cfg.JabaliEnabled {
		t.Fatalf("cannot disable existing timer: %d %s", rec.Code, rec.Body)
	}
}
