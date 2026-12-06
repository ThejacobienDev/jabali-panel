//go:build !jabali_upstream

package commands

import (
	"context"
	"testing"
)

func TestYaseirBlocksPanelUpdateBeforeStartingUnit(t *testing.T) {
	_, err := systemUpdateRunHandler(context.Background(), nil)
	if err == nil {
		t.Fatal("managed update unexpectedly started")
	}
}
