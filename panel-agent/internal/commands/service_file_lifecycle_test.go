package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type serviceLifecycleFixture struct {
	serviceDownloadFixture
	quarantine *os.File
}

func newServiceLifecycleFixture(t *testing.T) serviceLifecycleFixture {
	t.Helper()
	f := serviceLifecycleFixture{serviceDownloadFixture: newServiceDownloadFixture(t)}
	q := filepath.Join(t.TempDir(), "operations")
	if err := os.Mkdir(q, 0700); err != nil {
		t.Fatal(err)
	}
	var err error
	f.quarantine, err = os.Open(q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.quarantine.Close() })
	return f
}

func (f serviceLifecycleFixture) params(t *testing.T, operation, source, destination string) serviceFilesParams {
	t.Helper()
	parent, leaf, err := f.scope.OpenParentInScope(filepath.Join(f.root, source))
	if err != nil {
		t.Fatal(err)
	}
	entry, status := readLifecycleEntry(parent, leaf, f.uid, false)
	_ = parent.Close()
	if status != 200 {
		t.Fatalf("inspection status %d", status)
	}
	defer entry.close()
	p := serviceFilesParams{UserID: "user1", Username: "alice", Domain: "fixture.example.invalid", DocRoot: f.root,
		Action: "lifecycle", Operation: operation, Path: source, Revision: entry.revision, Contract: serviceFileLifecycleContract,
		RequestID: "1a2b3c4d-1234-4123-8123-123456789abc"}
	if operation == "rename" {
		p.NewName = destination
	} else if operation == "move" {
		p.Destination = destination
	}
	return p
}

func (f serviceLifecycleFixture) mutate(p serviceFilesParams) serviceLifecycleResult {
	return mutateServiceFileLifecycle(context.Background(), f.scope, f.quarantine, filepath.Join(f.root, p.Path), p, f.uid)
}

func TestServiceFileLifecycleMoveRenameDeleteAndZeroByte(t *testing.T) {
	for _, operation := range []string{"rename", "move", "delete"} {
		for _, size := range []int{0, 1, maxServiceFileLifecycle} {
			t.Run(fmt.Sprintf("%s-%d", operation, size), func(t *testing.T) {
				f := newServiceLifecycleFixture(t)
				data := bytes.Repeat([]byte{0xff}, size)
				f.write(t, "asset.bin", data)
				destination := "other.bin"
				if operation == "move" {
					if err := os.Mkdir(filepath.Join(f.root, "folder"), 0700); err != nil {
						t.Fatal(err)
					}
					destination = "folder/asset.bin"
				}
				p := f.params(t, operation, "asset.bin", destination)
				inspected := inspectLifecycleEntry(context.Background(), f.scope, filepath.Join(f.root, p.Path), p, f.uid)
				if inspected.Status != 200 || inspected.Revision != p.Revision {
					t.Fatal("inspection differs from capture revision")
				}
				inspectionJSON, err := json.Marshal(inspected)
				var inspectedWire map[string]any
				if err != nil || json.Unmarshal(inspectionJSON, &inspectedWire) != nil || inspectedWire["size"] != float64(size) {
					t.Fatal("inspection wire contract lost zero byte size")
				}
				result := f.mutate(p)
				if result.Status != 200 || !result.Applied || result.RequestID != p.RequestID || result.Revision != p.Revision || result.Size != int64(size) {
					t.Fatalf("unconfirmed result %+v", result)
				}
				if _, err := os.Lstat(filepath.Join(f.root, "asset.bin")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("source remains")
				}
				if operation != "delete" {
					got, err := os.ReadFile(filepath.Join(f.root, destination))
					if err != nil || !bytes.Equal(got, data) {
						t.Fatal("destination differs")
					}
				}
				if _, err := os.Stat(filepath.Join(f.quarantine.Name(), p.RequestID, "complete.json")); err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(result)
				if err != nil || !bytes.Contains(body, []byte(`"size":`)) {
					t.Fatal("zero byte proof missing")
				}
			})
		}
	}
}

func TestServiceFileLifecycleRejectsStaleLinksSpecialAndNonEmpty(t *testing.T) {
	for _, kind := range []string{"stale", "symlink", "hardlink", "fifo", "too-large", "directory-nonempty", "wrong-owner", "bad-path", "invalid-id", "demo-binary"} {
		t.Run(kind, func(t *testing.T) {
			f := newServiceLifecycleFixture(t)
			f.write(t, "source.txt", []byte("text"))
			p := f.params(t, "delete", "source.txt", "")
			want := http.StatusForbidden
			switch kind {
			case "stale":
				p.Revision = strings.Repeat("b", 64)
				want = 409
			case "symlink":
				_ = os.Remove(filepath.Join(f.root, "source.txt"))
				if err := os.Symlink("outside", filepath.Join(f.root, "source.txt")); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(filepath.Join(f.root, "source.txt"), filepath.Join(f.root, "second.txt")); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				_ = os.Remove(filepath.Join(f.root, "source.txt"))
				if err := unix.Mkfifo(filepath.Join(f.root, "source.txt"), 0600); err != nil {
					t.Fatal(err)
				}
				_ = os.Chown(filepath.Join(f.root, "source.txt"), f.uid, -1)
				want = 415
			case "too-large":
				f.write(t, "source.txt", make([]byte, maxServiceFileLifecycle+1))
				want = 413
			case "directory-nonempty":
				_ = os.Remove(filepath.Join(f.root, "source.txt"))
				_ = os.Mkdir(filepath.Join(f.root, "source.txt"), 0700)
				_ = os.Chown(filepath.Join(f.root, "source.txt"), f.uid, -1)
				f.write(t, "source.txt/child.txt", []byte("child"))
				want = 409
			case "wrong-owner":
				// The actual inode owner is unchanged; a mismatched expected
				// tenant uid must be rejected before capture on any executor.
				f.uid++
			case "bad-path":
				p.Path = "../source.txt"
				want = 400
			case "invalid-id":
				p.RequestID = "not-a-uuid"
				want = 400
			case "demo-binary":
				f.write(t, "source.txt", []byte{0, 255})
				p.TextOnly = true
				want = 415
			}
			result := f.mutate(p)
			if result.Status != want || result.Applied {
				t.Fatalf("got %+v want %d", result, want)
			}
			entries, err := os.ReadDir(f.quarantine.Name())
			if err != nil || len(entries) != 0 {
				t.Fatal("rejected input wrote an intent")
			}
		})
	}
}

func TestServiceFileLifecycleEmptyDirectoryOnly(t *testing.T) {
	f := newServiceLifecycleFixture(t)
	target := filepath.Join(f.root, "empty")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(target, f.uid, -1); err != nil {
		t.Fatal(err)
	}
	p := f.params(t, "delete", "empty", "")
	if got := f.mutate(p); got.Status != 200 || got.Type != "directory" {
		t.Fatalf("empty dir result %+v", got)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("directory remains")
	}
}

func TestServiceFileLifecycleCaptureReplacementRetainedWithoutDeletingEitherFile(t *testing.T) {
	f := newServiceLifecycleFixture(t)
	f.write(t, "source.txt", []byte("expected"))
	p := f.params(t, "delete", "source.txt", "")
	result := mutateServiceFileLifecycleUsing(context.Background(), f.scope, f.quarantine, filepath.Join(f.root, p.Path), p, f.uid,
		func(parent *os.File, leaf string, job *os.File) error {
			if err := os.Rename(filepath.Join(f.root, leaf), filepath.Join(f.root, "original-retained.txt")); err != nil {
				return err
			}
			f.write(t, leaf, []byte("replacement"))
			return captureLifecycleEntry(parent, leaf, job)
		})
	if result.Status != 503 || result.Applied {
		t.Fatalf("replacement was confirmed: %+v", result)
	}
	assertRenameContents(t, filepath.Join(f.root, "original-retained.txt"), "expected")
	assertRenameContents(t, filepath.Join(f.quarantine.Name(), p.RequestID, "entry"), "replacement")
	if _, err := os.Stat(filepath.Join(f.quarantine.Name(), p.RequestID, "complete.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ambiguous operation completed")
	}
	// Recreating the source with identical bytes cannot replay a durable intent.
	f.write(t, "source.txt", []byte("expected"))
	retry := f.params(t, "delete", "source.txt", "")
	if got := f.mutate(retry); got.Status != 503 {
		t.Fatalf("replayed intent %+v", got)
	}
	assertRenameContents(t, filepath.Join(f.root, "source.txt"), "expected")
}

func TestServiceFileLifecycleDestinationRaceAndMovedParentRetainCapture(t *testing.T) {
	for _, race := range []string{"destination-created", "destination-parent-moved", "source-parent-moved"} {
		t.Run(race, func(t *testing.T) {
			f := newServiceLifecycleFixture(t)
			_ = os.Mkdir(filepath.Join(f.root, "source"), 0700)
			_ = os.Mkdir(filepath.Join(f.root, "dest"), 0700)
			f.write(t, "source/asset.bin", []byte("expected"))
			p := f.params(t, "move", "source/asset.bin", "dest/asset.bin")
			outside := filepath.Join(t.TempDir(), "moved")
			result := mutateServiceFileLifecycleUsing(context.Background(), f.scope, f.quarantine, filepath.Join(f.root, p.Path), p, f.uid,
				func(parent *os.File, leaf string, job *os.File) error {
					if race == "source-parent-moved" {
						if err := os.Rename(filepath.Join(f.root, "source"), outside); err != nil {
							return err
						}
					}
					if err := captureLifecycleEntry(parent, leaf, job); err != nil {
						return err
					}
					if race == "destination-created" {
						f.write(t, "dest/asset.bin", []byte("existing"))
					}
					if race == "destination-parent-moved" {
						return os.Rename(filepath.Join(f.root, "dest"), outside)
					}
					return nil
				})
			if result.Status != 503 || result.Applied {
				t.Fatalf("unsafe race result %+v", result)
			}
			assertRenameContents(t, filepath.Join(f.quarantine.Name(), p.RequestID, "entry"), "expected")
			if race == "destination-created" {
				assertRenameContents(t, filepath.Join(f.root, "dest/asset.bin"), "existing")
			}
		})
	}
}

func TestServiceFileLifecycleWriterAndLeaseBreakRetainBytes(t *testing.T) {
	t.Run("writer already open", func(t *testing.T) {
		f := newServiceLifecycleFixture(t)
		f.write(t, "asset.bin", []byte("value"))
		p := f.params(t, "delete", "asset.bin", "")
		writer, err := os.OpenFile(filepath.Join(f.root, "asset.bin"), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		if result := f.mutate(p); result.Status != 409 {
			t.Fatalf("writer not excluded %+v", result)
		}
		assertRenameContents(t, filepath.Join(f.root, "asset.bin"), "value")
	})
	t.Run("lease break after capture", func(t *testing.T) {
		f := newServiceLifecycleFixture(t)
		f.write(t, "asset.bin", []byte("value"))
		p := f.params(t, "delete", "asset.bin", "")
		held, err := os.Open(filepath.Join(f.root, "asset.bin"))
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		result := mutateServiceFileLifecycleUsing(context.Background(), f.scope, f.quarantine, filepath.Join(f.root, p.Path), p, f.uid,
			func(parent *os.File, leaf string, job *os.File) error {
				if err := captureLifecycleEntry(parent, leaf, job); err != nil {
					return err
				}
				fd, err := unix.Open(fmt.Sprintf("/proc/self/fd/%d", held.Fd()), unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
				if fd >= 0 {
					_ = unix.Close(fd)
				}
				if !errors.Is(err, unix.EWOULDBLOCK) {
					t.Fatalf("lease break writer result %v", err)
				}
				return nil
			})
		if result.Status != 503 || result.Applied {
			t.Fatalf("lease break confirmed %+v", result)
		}
		assertRenameContents(t, filepath.Join(f.quarantine.Name(), p.RequestID, "entry"), "value")
	})
}

func TestServiceFileLifecycleProtectedStageDoesNotCreateOrRepairIt(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("root-owned staging policy")
	}
	f := newServiceLifecycleFixture(t)
	parent := t.TempDir()
	name := "operations"
	if _, err := openServiceFileQuarantineAt(f.scope, f.root, parent, name); err == nil {
		t.Fatal("missing stage accepted")
	}
	if _, err := os.Stat(filepath.Join(parent, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created stage")
	}
	if err := os.Mkdir(filepath.Join(parent, name), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := openServiceFileQuarantineAt(f.scope, f.root, parent, name); err == nil {
		t.Fatal("public stage accepted")
	}
	if err := os.Chmod(filepath.Join(parent, name), 0700); err != nil {
		t.Fatal(err)
	}
	stage, err := openServiceFileQuarantineAt(f.scope, f.root, parent, name)
	if err != nil {
		t.Fatal(err)
	}
	stage.Close()
	if err := os.Chown(filepath.Join(parent, name), f.uid, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := openServiceFileQuarantineAt(f.scope, f.root, parent, name); err == nil {
		t.Fatal("tenant-owned stage accepted")
	}
}
