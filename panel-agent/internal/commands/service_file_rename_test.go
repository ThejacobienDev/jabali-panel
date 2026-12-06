package commands

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
)

type serviceRenameFixture struct {
	scope *filesafe.Scope
	root  string
	uid   int
}

func newServiceRenameFixture(t *testing.T) serviceRenameFixture {
	t.Helper()
	root := t.TempDir()
	uid := os.Getuid()
	if uid == 0 {
		uid = 65534
		if err := os.Chown(root, uid, -1); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, serviceRenameRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	scope, closeScope, err := filesafe.NewPinnedScope("user1", "alice", root, uid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeScope() })
	return serviceRenameFixture{scope, root, uid}
}

func (f serviceRenameFixture) path(name string) string {
	return filepath.Join(f.root, serviceRenameRoot, name)
}

func (f serviceRenameFixture) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		if err := os.Chown(f.path(name), f.uid, -1); err != nil {
			t.Fatal(err)
		}
	}
}

func (f serviceRenameFixture) rename(name, destination, contents string) serviceRenameResult {
	p := serviceFilesParams{Path: serviceRenameRoot + "/" + name,
		NewName: destination, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))}
	return renameServiceFile(context.Background(), f.scope, f.path(name), p, f.uid)
}

func assertRenameContents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("unexpected contents at %s: %q, %v", filepath.Base(path), got, err)
	}
}

func TestServiceFileRenameNoReplaceAndLinks(t *testing.T) {
	f := newServiceRenameFixture(t)
	f.write(t, "original.txt", "source\n")
	f.write(t, "existing.txt", "destination\n")
	if got := f.rename("original.txt", "existing.txt", "source\n"); got.Status != http.StatusConflict {
		t.Fatalf("existing file status %d", got.Status)
	}
	if err := os.Symlink(f.path("existing.txt"), f.path("alias.txt")); err != nil {
		t.Fatal(err)
	}
	if got := f.rename("original.txt", "alias.txt", "source\n"); got.Status != http.StatusConflict {
		t.Fatalf("existing symlink status %d", got.Status)
	}
	if dest, err := os.Readlink(f.path("alias.txt")); err != nil || dest != f.path("existing.txt") {
		t.Fatal("destination symlink was modified")
	}
	if got := f.rename("alias.txt", "new-alias.txt", "destination\n"); got.Status != http.StatusForbidden {
		t.Fatalf("source symlink status %d", got.Status)
	}
	if err := os.Link(f.path("original.txt"), f.path("another-link.txt")); err != nil {
		t.Fatal(err)
	}
	if got := f.rename("original.txt", "not-renamed.txt", "source\n"); got.Status != http.StatusForbidden {
		t.Fatalf("source hardlink status %d", got.Status)
	}
	assertRenameContents(t, f.path("original.txt"), "source\n")
	assertRenameContents(t, f.path("existing.txt"), "destination\n")
}

func TestServiceFileRenameRequiresSafeNamesAndRevision(t *testing.T) {
	f := newServiceRenameFixture(t)
	f.write(t, "original.txt", "value\n")
	for name, status := range map[string]int{"outside/new.txt": 400, "../outside.txt": 400, "unsafe.php": 403, "private.txt": 403} {
		if got := f.rename("original.txt", name, "value\n"); got.Status != status {
			t.Fatalf("%s: got %d want %d", name, got.Status, status)
		}
	}
	if got := f.rename("original.txt", "new.txt", "stale\n"); got.Status != http.StatusConflict {
		t.Fatalf("stale revision status %d", got.Status)
	}
	assertRenameContents(t, f.path("original.txt"), "value\n")
	if err := os.Chmod(f.path("original.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := f.rename("original.txt", "new.txt", "value\n"); got.Status != http.StatusForbidden {
		t.Fatalf("executable source status %d", got.Status)
	}
	if err := os.Symlink(f.root, f.path("out")); err != nil {
		t.Fatal(err)
	}
	if got := f.rename("out/file.txt", "new.txt", "value\n"); got.Status != http.StatusForbidden {
		t.Fatalf("parent symlink status %d", got.Status)
	}
	outside := serviceFilesParams{Path: "index.html", NewName: "other.html", Revision: strings.Repeat("a", 64)}
	if got := renameServiceFile(context.Background(), f.scope, filepath.Join(f.root, "index.html"), outside, f.uid); got.Status != http.StatusForbidden {
		t.Fatalf("unscoped file status %d", got.Status)
	}
}

func TestServiceFileRenameTwoSourcesNeverReplace(t *testing.T) {
	f := newServiceRenameFixture(t)
	a, b := "one\n", "two\n"
	f.write(t, "first.txt", a)
	f.write(t, "second.txt", b)
	start := make(chan struct{})
	out := make(chan serviceRenameResult, 2)
	go func() { <-start; out <- f.rename("first.txt", "target.txt", a) }()
	go func() { <-start; out <- f.rename("second.txt", "target.txt", b) }()
	close(start)
	one, two := <-out, <-out
	if one.Status == http.StatusConflict {
		one, two = two, one
	}
	if one.Status != http.StatusOK || two.Status != http.StatusConflict || one.Path != serviceRenameRoot+"/target.txt" {
		t.Fatalf("got unexpected outcomes: %+v, %+v", one, two)
	}
	winner, err := os.ReadFile(f.path("target.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if one.Revision != fmt.Sprintf("%x", sha256.Sum256(winner)) {
		t.Fatal("readback did not bind to the new file")
	}
	if string(winner) == a {
		assertRenameContents(t, f.path("second.txt"), b)
	} else if string(winner) == b {
		assertRenameContents(t, f.path("first.txt"), a)
	} else {
		t.Fatal("destination was replaced by unexpected content")
	}
}
