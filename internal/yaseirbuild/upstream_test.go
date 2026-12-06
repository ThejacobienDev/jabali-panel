//go:build jabali_upstream

package yaseirbuild

import "testing"

func TestUpstreamOptOut(t *testing.T) {
	if Managed {
		t.Fatal("jabali_upstream builds must retain upstream behavior")
	}
}
