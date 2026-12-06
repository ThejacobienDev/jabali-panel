package reconciler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/yaseirdomains"
)

func TestManagedACMEVhostRequiresCorrectOriginRoute(t *testing.T) {
	const site = "mynewsite.sites.yaseir.site"
	tests := []struct {
		name   string
		status int
		header string
		ready  bool
	}{
		{"correct vhost", http.StatusNoContent, site, true},
		{"wrong vhost", http.StatusNoContent, "other.sites.yaseir.site", false},
		{"default site", http.StatusOK, "", false},
		{"missing route", http.StatusNotFound, "", false},
		{"redirect", http.StatusFound, site, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != yaseirdomains.ACMEProbePath || r.Host != site {
					t.Errorf("unexpected probe path or host")
				}
				w.Header().Set(yaseirdomains.ACMEProbeHeader, tc.header)
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			if ready := checkManagedACMEVhost(t.Context(), strings.TrimPrefix(server.URL, "http://"), site); ready != tc.ready {
				t.Errorf("vhost readiness=%v, want %v", ready, tc.ready)
			}
		})
	}
}
