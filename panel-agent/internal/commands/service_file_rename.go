package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

const serviceRenameRoot = "ypanel-demo-files"

var serviceRenameName = regexp.MustCompile(`^[\p{L}\p{N}_ -]+$`)
var serviceRenamePrivate = regexp.MustCompile(`(?i)(?:^|[._ -])(?:wordpress|wp-config|wp-admin|wp-content|wp-includes|env|secrets?|credentials?|private|passwd|password|tokens?)(?:$|[._ -])`)

type serviceRenameResult struct {
	Status   int    `json:"status"`
	Path     string `json:"path,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func allowedServiceRenamePath(rel string) bool {
	if !validServiceFilePath(rel, false) || !strings.HasPrefix(rel, serviceRenameRoot+"/") {
		return false
	}
	ext := filepath.Ext(rel)
	switch strings.ToLower(ext) {
	case ".html", ".css", ".txt":
	default:
		return false
	}
	// Apply the same text filename policy to both endpoints of the rename.
	for _, part := range strings.Split(strings.TrimSuffix(rel, ext), "/") {
		if !serviceRenameName.MatchString(part) || serviceRenamePrivate.MatchString(part) {
			return false
		}
	}
	return true
}

func validServiceRenameInode(stat unix.Stat_t, uid int) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Mode&0o111 == 0 && int(stat.Uid) == uid && stat.Nlink == 1
}

func readServiceRenameRevision(file *os.File, uid int) (unix.Stat_t, string, int) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return stat, "", serviceFileStatus(err)
	}
	if !validServiceRenameInode(stat, uid) {
		return stat, "", http.StatusForbidden
	}
	if stat.Size > maxServiceFileText {
		return stat, "", http.StatusRequestEntityTooLarge
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return stat, "", serviceFileStatus(err)
	}
	body, err := io.ReadAll(io.LimitReader(file, maxServiceFileText+1))
	if err != nil {
		return stat, "", serviceFileStatus(err)
	}
	if len(body) > maxServiceFileText {
		return stat, "", http.StatusRequestEntityTooLarge
	}
	if !serviceFileText(body) {
		return stat, "", http.StatusUnsupportedMediaType
	}
	sum := sha256.Sum256(body)
	return stat, hex.EncodeToString(sum[:]), http.StatusOK
}

func sameServiceRenameInode(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid &&
		a.Gid == b.Gid && a.Nlink == b.Nlink && a.Size == b.Size && a.Mtim == b.Mtim
}

func renameServiceFile(ctx context.Context, scope *filesafe.Scope, target string, p serviceFilesParams, uid int) serviceRenameResult {
	if !validServiceFileSegment(p.NewName) || p.NewName == filepath.Base(p.Path) || !serviceFileRevision.MatchString(p.Revision) {
		return serviceRenameResult{Status: http.StatusBadRequest}
	}
	destination := filepath.Join(filepath.Dir(p.Path), p.NewName)
	if !allowedServiceRenamePath(p.Path) || !allowedServiceRenamePath(destination) {
		return serviceRenameResult{Status: http.StatusForbidden}
	}
	parent, leaf, err := scope.OpenParentInScope(target)
	if err != nil {
		return serviceRenameResult{Status: serviceFileStatus(err)}
	}
	defer parent.Close()
	dir := int(parent.Fd())
	var original unix.Stat_t
	if err := unix.Fstatat(dir, leaf, &original, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return serviceRenameResult{Status: serviceFileStatus(err)}
	}
	if !validServiceRenameInode(original, uid) {
		return serviceRenameResult{Status: http.StatusForbidden}
	}
	fd, err := unix.Openat(dir, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return serviceRenameResult{Status: serviceFileStatus(err)}
	}
	file := os.NewFile(uintptr(fd), leaf)
	defer file.Close()

	initial, revision, status := readServiceRenameRevision(file, uid)
	if status != http.StatusOK {
		return serviceRenameResult{Status: status}
	}
	var current unix.Stat_t
	if err := unix.Fstatat(dir, leaf, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return serviceRenameResult{Status: serviceFileStatus(err)}
	}
	if revision != p.Revision || !sameServiceRenameInode(original, initial) || !sameServiceRenameInode(initial, current) ||
		original.Ctim != initial.Ctim || initial.Ctim != current.Ctim {
		return serviceRenameResult{Status: http.StatusConflict}
	}
	if ctx.Err() != nil {
		return serviceRenameResult{Status: http.StatusServiceUnavailable}
	}
	// The syscall enforces no replacement, even for a target created
	// concurrently. Keep it relative to this single pinned parent.
	if err := unix.Renameat2(dir, leaf, dir, p.NewName, unix.RENAME_NOREPLACE); err != nil {
		return serviceRenameResult{Status: serviceFileStatus(err)}
	}

	// The rename may already have happened: any readback failure here is an
	// uncertain result. Do not undo it or delete either name.
	moved, confirmed, status := readServiceRenameRevision(file, uid)
	if status != http.StatusOK || confirmed != revision || !sameServiceRenameInode(initial, moved) ||
		unix.Fstatat(dir, p.NewName, &current, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		!sameServiceRenameInode(moved, current) || moved.Ctim != current.Ctim || unix.Fsync(dir) != nil {
		return serviceRenameResult{Status: http.StatusServiceUnavailable}
	}
	return serviceRenameResult{Status: http.StatusOK, Path: destination, Revision: confirmed}
}
