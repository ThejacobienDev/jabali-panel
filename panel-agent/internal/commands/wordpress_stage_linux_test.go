//go:build linux

package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWordPressStagePreservesExistingDestination(t *testing.T) {
	for _, kind := range []string{"file", "directory", "symlink", "none"} {
		t.Run(kind, func(t *testing.T) {
			job, doc := t.TempDir(), t.TempDir()
			tree, target := filepath.Join(job, wordpressStageTree), filepath.Join(doc, wordpressNewSlot)
			if err := os.Mkdir(tree, 0750); err != nil {
				t.Fatal(err)
			}
			protected := filepath.Join(doc, "index.html")
			if err := os.WriteFile(protected, []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
			jobFD, err := unix.Open(job, wpDirectory, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { unix.Close(jobFD) })
			docFD, err := unix.Open(doc, wpDirectory, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { unix.Close(docFD) })
			var st unix.Stat_t
			if err := unix.Fstat(docFD, &st); err != nil {
				t.Fatal(err)
			}
			stage := &wordpressStage{jobFD: jobFD, docFD: docFD, uid: st.Uid, device: st.Dev}
			// Simulate creation by a tenant after preflight returned absent.
			if err := wordpressDestinationAbsent(docFD); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "file":
				err = os.WriteFile(target, []byte("keep"), 0600)
			case "directory":
				err = os.Mkdir(target, 0750)
			case "symlink":
				err = os.Symlink(protected, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			published := stage.publish(context.Background())
			if kind == "none" {
				if published != nil {
					t.Fatal(published)
				}
			} else if !errors.Is(published, unix.EEXIST) {
				t.Fatalf("expected no replacement, got %v", published)
			}
			content, err := os.ReadFile(protected)
			if err != nil || string(content) != "preserve" {
				t.Fatalf("existing root content changed: %v", err)
			}
		})
	}
}

func TestWordPressStageRequiresCanonicalDestination(t *testing.T) {
	const doc = "/home/alice/domains/example.test/public_html"
	if _, err := wordpressDestination("alice", doc, "https://example.test/wordpress"); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"https://example.test/", "https://other.test/wordpress", "https://example.test:443/wordpress", "https://example.test/wordpress?x=1"} {
		if _, err := wordpressDestination("alice", doc, address); err == nil {
			t.Fatalf("accepted %s", address)
		}
	}
}
