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
	// A stale PUT that read true before the disable must never restore it.
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- putAutoupdate(r, enabled) }()
	rec = <-result
	if rec.Code != http.StatusConflict || repo.cfg.JabaliEnabled {
		t.Fatalf("stale request restored the timer: %d %s", rec.Code, rec.Body)
	}
}

func TestYaseirConcurrentDisableAndStaleEnable(t *testing.T) {
	repo := newStubAutoupdate()
	repo.cfg.JabaliEnabled = true
	r := newAutoupdateRouter(repo)
	start := make(chan struct{})
	enabledResult, disabledResult := make(chan int, 1), make(chan int, 1)
	go func() {
		<-start
		enabledResult <- putAutoupdate(r, `{"apt_enabled":true,"apt_time":"03:30","jabali_enabled":true,"jabali_time":"04:30"}`).Code
	}()
	go func() {
		<-start
		disabledResult <- putAutoupdate(r, `{"apt_enabled":true,"apt_time":"03:30","jabali_enabled":false,"jabali_time":"04:30"}`).Code
	}()
	close(start)
	if got := <-enabledResult; got != http.StatusConflict {
		t.Fatalf("stale enable status: %d", got)
	}
	if got := <-disabledResult; got != http.StatusOK {
		t.Fatalf("disable status: %d", got)
	}
	if repo.cfg.JabaliEnabled {
		t.Fatal("concurrent stale request restored the timer")
	}
}
