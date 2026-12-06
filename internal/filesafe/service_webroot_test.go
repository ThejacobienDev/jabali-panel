package filesafe

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPinnedServiceWebRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "public_html")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	if uid == 0 {
		uid = 65534
		if err := os.Chown(root, uid, -1); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, closeRoot, err := NewPinnedScope("y", "demo", filepath.Join(link, "public_html"), uid); err == nil {
		closeRoot()
		t.Fatal("symlink ancestor was accepted")
	}
	scope, closeRoot, err := NewPinnedScope("y", "demo", root, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer closeRoot()
	file := filepath.Join(root, "new.txt")
	if err := scope.PublishFileInScope(file, []byte("first"), 0640, uid, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if err := scope.PublishFileInScope(file, []byte("second"), 0640, uid, os.Getgid()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected conflict for existing upload, got %v", err)
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "first" {
		t.Fatalf("expected intact first upload, got %q (%v)", content, err)
	}
	if err := os.Mkdir(filepath.Join(root, "real"), 0700); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(root, "alias")
	if err := os.Symlink("real", symlink); err != nil {
		t.Fatal(err)
	}
	if f, err := scope.OpenDirInScope(symlink); err == nil {
		f.Close()
		t.Fatal("pinned service scope followed a symlink")
	}
	moved := filepath.Join(dir, "previous-root")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := scope.OpenDirInScope(filepath.Join(root, "real")); err != nil {
		t.Fatalf("operation failed after path changed rather than using the verified directory: %v", err)
	} else {
		f.Close()
	}
}
