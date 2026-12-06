package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

type serviceDownloadFixture struct {
	root  string
	uid   int
	scope *filesafe.Scope
}

func newServiceDownloadFixture(t *testing.T) serviceDownloadFixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "public_html")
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
	scope, closeScope, err := filesafe.NewPinnedScope("user1", "alice", root, uid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeScope() })
	return serviceDownloadFixture{root: root, uid: uid, scope: scope}
}

func (f serviceDownloadFixture) write(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		if err := os.Chown(path, f.uid, -1); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func (f serviceDownloadFixture) download(name string) serviceFileDownloadResult {
	return downloadServiceFile(context.Background(), f.scope, filepath.Join(f.root, name), name, f.uid)
}

func TestServiceFileDownloadBinaryAndSizeBoundaries(t *testing.T) {
	f := newServiceDownloadFixture(t)
	for _, size := range []int{0, 1, maxServiceFileDownload, maxServiceFileDownload + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(i % 256)
			}
			f.write(t, "صورة.bin", data)
			got := f.download("صورة.bin")
			if size > maxServiceFileDownload {
				if got.Status != http.StatusRequestEntityTooLarge || got.Data != "" || got.SHA256 != "" {
					t.Fatalf("oversized read leaked data or succeeded: status %d", got.Status)
				}
				return
			}
			decoded, err := base64.StdEncoding.Strict().DecodeString(got.Data)
			sum := sha256.Sum256(data)
			if got.Status != http.StatusOK || got.Path != "صورة.bin" || got.Size != size ||
				err != nil || !bytes.Equal(decoded, data) || got.Data != base64.StdEncoding.EncodeToString(data) ||
				got.SHA256 != hex.EncodeToString(sum[:]) {
				t.Fatalf("binary round trip failed: status %d size %d", got.Status, got.Size)
			}
		})
	}
	listed := listServiceFiles(f.scope, f.root, "", f.uid)
	if listed.Status != http.StatusOK || listed.BinaryDownloadMaxBytes != maxServiceFileDownload {
		t.Fatal("agent list did not advertise its internal bounded capability")
	}
}

func TestServiceFileDownloadRejectsLinksOwnershipAndSpecialFiles(t *testing.T) {
	f := newServiceDownloadFixture(t)
	source := f.write(t, "source.bin", []byte{0, 255, 10})
	for _, setup := range []func() error{
		func() error { return os.Symlink(source, filepath.Join(f.root, "symlink.bin")) },
		func() error { return os.Symlink(f.root, filepath.Join(f.root, "linked-parent")) },
		func() error { return os.Mkdir(filepath.Join(f.root, "directory"), 0700) },
		func() error { return unix.Mkfifo(filepath.Join(f.root, "fifo"), 0600) },
	} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]int{
		"symlink.bin":              http.StatusForbidden,
		"linked-parent/source.bin": http.StatusForbidden,
		"directory":                http.StatusUnsupportedMediaType,
		"fifo":                     http.StatusUnsupportedMediaType,
		"missing.bin":              http.StatusNotFound,
	} {
		got := f.download(name)
		if got.Status != want || got.Data != "" || got.SHA256 != "" {
			t.Fatalf("%s: got status %d, wanted %d", name, got.Status, want)
		}
	}
	foreign := downloadServiceFile(context.Background(), f.scope, source, "source.bin", f.uid+1)
	if foreign.Status != http.StatusForbidden || foreign.Data != "" {
		t.Fatal("a foreign UID was accepted")
	}
	if err := os.Link(source, filepath.Join(f.root, "hardlink.bin")); err != nil {
		t.Fatal(err)
	}
	if got := f.download("source.bin"); got.Status != http.StatusForbidden || got.Data != "" {
		t.Fatal("a multiply linked inode was downloaded")
	}
	for _, name := range []string{"", "../outside.bin", "/outside.bin", "a//b", "a\\b", "jabali-sso-" + strings.Repeat("a", 43) + ".php"} {
		if got := f.download(name); got.Status != http.StatusBadRequest || got.Data != "" {
			t.Fatalf("invalid or privileged path accepted: %q", name)
		}
	}
}

type mutatingServiceDownloadFile struct {
	*os.File
	change func()
	once   bool
}

func (f *mutatingServiceDownloadFile) Read(data []byte) (int, error) {
	n, err := f.File.Read(data)
	if !f.once {
		f.once = true
		f.change()
	}
	return n, err
}

func assertServiceDownloadWriterBlocked(t *testing.T, file *os.File, path string, flags int) {
	t.Helper()
	var before, after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &before); err != nil {
		t.Fatal(err)
	}
	writer, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK|flags, 0)
	if writer != nil {
		_ = writer.Close()
		t.Fatal("read lease allowed a conflicting writer")
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("conflicting open: wanted EWOULDBLOCK, got %v", err)
	}
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		t.Fatal(err)
	}
	// An exact, deterministic equal-metadata observation: detection must not
	// depend on timestamp resolution. The attempted write broke the lease even
	// though the kernel denied access and every compared field stayed equal.
	if !sameServiceDownloadInode(before, after) {
		t.Fatal("denied write unexpectedly changed inode metadata")
	}
	if lease, err := unix.FcntlInt(file.Fd(), unix.F_GETLEASE, 0); err != nil || lease != unix.F_UNLCK {
		t.Fatalf("pending write did not invalidate read lease: %d, %v", lease, err)
	}
}

func assertServiceDownloadLeaseReleased(t *testing.T, file *os.File, path string) {
	t.Helper()
	if lease, err := unix.FcntlInt(file.Fd(), unix.F_GETLEASE, 0); err != nil || lease != unix.F_UNLCK {
		t.Fatalf("download retained lease: %d, %v", lease, err)
	}
	writer, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("download left subsequent writer blocked: %v", err)
	}
	_ = writer.Close()
}

func TestServiceFileDownloadRejectsConcurrentMutation(t *testing.T) {
	for _, kind := range []string{"overwrite", "truncate", "grow", "link"} {
		t.Run(kind, func(t *testing.T) {
			f := newServiceDownloadFixture(t)
			path := f.write(t, "changing.bin", []byte("original"))
			file, err := f.scope.OpenInScope(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			mutating := &mutatingServiceDownloadFile{File: file, change: func() {
				var err error
				switch kind {
				case "overwrite":
					assertServiceDownloadWriterBlocked(t, file, path, 0)
				case "truncate":
					assertServiceDownloadWriterBlocked(t, file, path, os.O_TRUNC)
				case "grow":
					assertServiceDownloadWriterBlocked(t, file, path, os.O_APPEND)
				case "link":
					err = os.Link(path, filepath.Join(f.root, "new-link"))
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			data, status := readServiceDownload(mutating, f.uid)
			if status != http.StatusConflict || data != nil {
				t.Fatalf("%s returned status %d and %d bytes", kind, status, len(data))
			}
			assertServiceDownloadLeaseReleased(t, file, path)
		})
	}
}

func TestServiceFileDownloadRejectsExistingWriterAndSharedMapping(t *testing.T) {
	for _, kind := range []string{"writer", "shared_mapping_after_close"} {
		t.Run(kind, func(t *testing.T) {
			f := newServiceDownloadFixture(t)
			path := f.write(t, "busy.bin", []byte("original"))
			writer, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			var mapping []byte
			if kind == "shared_mapping_after_close" {
				mapping, err = unix.Mmap(int(writer.Fd()), 0, 8, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if mapping != nil {
						_ = unix.Munmap(mapping)
					}
				}()
				// The mapping retains a writable file reference even after close.
				// Warm the page and then overwrite it without another open/write
				// syscall: metadata-only readers cannot infer a stable snapshot.
				copy(mapping, []byte("original"))
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				copy(mapping, []byte("replaced"))
			}
			file, err := f.scope.OpenInScope(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			data, status := readServiceDownload(file, f.uid)
			if status != http.StatusConflict || data != nil {
				t.Fatalf("writable reference returned status %d and %d bytes", status, len(data))
			}
			if mapping != nil {
				if err := unix.Munmap(mapping); err != nil {
					t.Fatal(err)
				}
				mapping = nil
			} else if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			assertServiceDownloadLeaseReleased(t, file, path)
			data, status = readServiceDownload(file, f.uid)
			want := "original"
			if kind == "shared_mapping_after_close" {
				want = "replaced"
			}
			if status != http.StatusOK || string(data) != want {
				t.Fatalf("stable file remained unavailable: %d", status)
			}
			assertServiceDownloadLeaseReleased(t, file, path)
		})
	}
}

func TestServiceFileDownloadRejectsLostLease(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		t.Run(fmt.Sprint(overwrite), func(t *testing.T) {
			f := newServiceDownloadFixture(t)
			path := f.write(t, "lost.bin", []byte("original"))
			file, err := f.scope.OpenInScope(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			mutating := &mutatingServiceDownloadFile{File: file, change: func() {
				// Simulate a forced lease loss without changing the system-wide
				// timeout or waiting for it. In the false case metadata is equal.
				if _, err := unix.FcntlInt(file.Fd(), unix.F_SETLEASE, unix.F_UNLCK); err != nil {
					t.Fatal(err)
				}
				if overwrite {
					if err := os.WriteFile(path, []byte("replaced"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}}
			data, status := readServiceDownload(mutating, f.uid)
			if status != http.StatusConflict || data != nil {
				t.Fatalf("lost lease returned status %d and %d bytes", status, len(data))
			}
			assertServiceDownloadLeaseReleased(t, file, path)
		})
	}
}

type failingServiceDownloadFile struct{ *os.File }

func (f failingServiceDownloadFile) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestServiceFileDownloadLeaseFailureAndReadError(t *testing.T) {
	f := newServiceDownloadFixture(t)
	path := f.write(t, "failure.bin", []byte("original"))
	// O_PATH supports Fstat but cannot acquire a lease. The failure must never
	// fall back to a read, just like unsupported/disabled leases or CAP_LEASE.
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	opath := os.NewFile(uintptr(fd), path)
	data, status := readServiceDownload(opath, f.uid)
	_ = opath.Close()
	if status != http.StatusServiceUnavailable || data != nil {
		t.Fatalf("unavailable lease returned status %d and %d bytes", status, len(data))
	}
	file, err := f.scope.OpenInScope(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, status = readServiceDownload(failingServiceDownloadFile{file}, f.uid)
	if status == http.StatusOK || data != nil {
		t.Fatalf("read error returned status %d and %d bytes", status, len(data))
	}
	assertServiceDownloadLeaseReleased(t, file, path)
}

func TestServiceFileDownloadLeaseBreakSignal(t *testing.T) {
	const childFlag = "YASEIR_DOWNLOAD_LEASE_SIGNAL_TEST"
	if os.Getenv(childFlag) != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServiceFileDownloadLeaseBreakSignal$", "-test.count=1")
		cmd.Env = append(os.Environ(), childFlag+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("default SIGIO handling did not survive lease break: %v\n%s", err, output)
		}
		return
	}
	f := newServiceDownloadFixture(t)
	path := f.write(t, "signal.bin", []byte("original"))
	file, err := f.scope.OpenInScope(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	mutating := &mutatingServiceDownloadFile{File: file, change: func() {
		assertServiceDownloadWriterBlocked(t, file, path, 0)
	}}
	if data, status := readServiceDownload(mutating, f.uid); status != http.StatusConflict || data != nil {
		t.Fatalf("lease break did not reject payload: %d", status)
	}
	assertServiceDownloadLeaseReleased(t, file, path)
}

func TestServiceFileDownloadUsesPinnedRootAndCancellation(t *testing.T) {
	f := newServiceDownloadFixture(t)
	f.write(t, "same.bin", []byte{0, 255, 1})
	if err := os.Rename(f.root, f.root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	f.write(t, "same.bin", []byte("replacement"))
	got := f.download("same.bin")
	if got.Status != http.StatusOK || got.Data != base64.StdEncoding.EncodeToString([]byte{0, 255, 1}) {
		t.Fatal("pathname replacement redirected the pinned web root")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got = downloadServiceFile(ctx, f.scope, filepath.Join(f.root, "same.bin"), "same.bin", f.uid)
	if got.Status != http.StatusServiceUnavailable || got.Data != "" {
		t.Fatal("cancelled request returned bytes")
	}
}
