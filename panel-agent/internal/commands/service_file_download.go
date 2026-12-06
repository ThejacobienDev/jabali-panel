package commands

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

const maxServiceFileDownload = 512 * 1024

type serviceFileDownloadResult struct {
	Status int    `json:"status"`
	Path   string `json:"path"`
	Size   int    `json:"size"`
	Data   string `json:"data"`
	SHA256 string `json:"sha256"`
}

// The descriptor used for both metadata checks must also supply the bytes.
// Keeping this interface small lets the tests deterministically mutate the
// same inode during a read without adding hooks to the service handler.
type serviceDownloadFile interface {
	io.Reader
	Fd() uintptr
}

func sameServiceDownloadInode(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid &&
		a.Gid == b.Gid && a.Nlink == b.Nlink && a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

func readServiceDownload(file serviceDownloadFile, uid int) ([]byte, int) {
	var before unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &before); err != nil {
		return nil, serviceFileStatus(err)
	}
	if before.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, http.StatusUnsupportedMediaType
	}
	if uid < 1 || int(before.Uid) != uid || before.Nlink != 1 {
		return nil, http.StatusForbidden
	}
	if before.Size < 0 || before.Size > maxServiceFileDownload {
		return nil, http.StatusRequestEntityTooLarge
	}
	// A metadata comparison cannot establish a coherent snapshot: a same-size
	// overwrite can preserve both timestamps, including on a dirty shared mmap.
	// A read lease excludes an existing writer (also a retained writable mmap)
	// and makes subsequent write opens/truncation break the lease before they
	// can modify the inode. Do not substitute an advisory flock or a second read.
	if _, err := unix.FcntlInt(file.Fd(), unix.F_SETLEASE, unix.F_RDLCK); err != nil {
		if errors.Is(err, unix.EAGAIN) {
			return nil, http.StatusConflict
		}
		// Unsupported filesystem, disabled leases or missing CAP_LEASE: never
		// fall back to an unprotected read. The root agent needs CAP_LEASE for
		// tenant-owned files; an ordinary process may lease its own files.
		return nil, http.StatusServiceUnavailable
	}
	defer func() { _, _ = unix.FcntlInt(file.Fd(), unix.F_SETLEASE, unix.F_UNLCK) }()

	// Linux sends SIGIO on a lease break. Go's default runtime catches SIGIO
	// without action; leave signal handling unchanged for the whole agent.
	// The kernel's per-descriptor lease state, not signal delivery, is decisive.
	data, err := io.ReadAll(io.LimitReader(file, maxServiceFileDownload+1))
	if err != nil {
		return nil, serviceFileStatus(err)
	}
	if len(data) > maxServiceFileDownload {
		return nil, http.StatusRequestEntityTooLarge
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		return nil, serviceFileStatus(err)
	}
	lease, err := unix.FcntlInt(file.Fd(), unix.F_GETLEASE, 0)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	// F_GETLEASE reports F_UNLCK as soon as a read-lease break is pending,
	// including a nonblocking writer's failed open; forced expiry also leaves
	// it unlocked. We never reacquire it, so RDLCK proves exclusion covered the
	// entire copy. A later break cannot change the already copied memory.
	// Metadata still guards ownership/link changes; it is not the snapshot lock.
	if lease != unix.F_RDLCK || !sameServiceDownloadInode(before, after) || int64(len(data)) != before.Size {
		return nil, http.StatusConflict
	}
	return data, http.StatusOK
}

func downloadServiceFile(ctx context.Context, scope *filesafe.Scope, target, rel string, uid int) serviceFileDownloadResult {
	if !validServiceFilePath(rel, false) {
		return serviceFileDownloadResult{Status: http.StatusBadRequest}
	}
	if ctx.Err() != nil {
		return serviceFileDownloadResult{Status: http.StatusServiceUnavailable}
	}
	file, err := scope.OpenInScope(target, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return serviceFileDownloadResult{Status: serviceFileStatus(err)}
	}
	defer file.Close()
	data, status := readServiceDownload(file, uid)
	if status != http.StatusOK {
		return serviceFileDownloadResult{Status: status}
	}
	if ctx.Err() != nil {
		return serviceFileDownloadResult{Status: http.StatusServiceUnavailable}
	}
	sum := sha256.Sum256(data)
	return serviceFileDownloadResult{Status: http.StatusOK, Path: rel, Size: len(data),
		Data: base64.StdEncoding.EncodeToString(data), SHA256: hex.EncodeToString(sum[:])}
}
