package backup

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestWordPressProofFindsExactRegularArchiveFiles(t *testing.T) {
	snap := strings.Repeat("a", 64)
	files := []string{"/home/u/wordpress/wp-load.php", "/home/u/wordpress/wp-config.php"}
	for _, test := range []struct {
		name, kind, id, path string
		want                 bool
	}{
		{"exact", "file", snap, files[1], true},
		{"not a file", "symlink", snap, files[1], false},
		{"wrong snapshot", "file", strings.Repeat("b", 64), files[1], false},
		{"different folder", "file", snap, files[1] + ".bak", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, _ := json.Marshal([]map[string]any{{
				"snapshot": test.id,
				"matches": []map[string]any{
					{"path": files[0], "type": "file", "size": 40},
					{"path": test.path, "type": test.kind, "size": 30},
				},
			}})
			r := &fakeRunner{stdout: raw}
			ok, err := newClient(t, r).SnapshotHasRegularFiles(context.Background(), snap, files...)
			if err != nil || ok != test.want {
				t.Fatalf("proof = %v, err = %v", ok, err)
			}
			want := append([]string{"find", "--json", "--snapshot", snap}, files...)
			args := r.calls[0].args
			if !slices.Equal(args[len(args)-len(want):], want) {
				t.Fatal("restic query is not confined to exact file paths")
			}
		})
	}
	r := &fakeRunner{}
	if _, err := newClient(t, r).SnapshotHasRegularFiles(context.Background(), snap, "/*"); err == nil || len(r.calls) != 0 {
		t.Fatal("wildcard dispatched")
	}
}
