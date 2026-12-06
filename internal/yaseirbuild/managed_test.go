//go:build !jabali_upstream

package yaseirbuild

import "testing"

func TestYaseirManagedByDefault(t *testing.T) {
	if !Managed {
		t.Fatal("Yaseir builds must protect the update path by default")
	}
}
