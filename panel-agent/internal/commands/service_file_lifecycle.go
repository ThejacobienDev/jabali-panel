package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

const serviceFileLifecycleContract = "captured-v1"
const serviceFileQuarantineParent = "/home"
const serviceFileQuarantineName = ".yaseir-file-operations"
const maxServiceFileLifecycle = 512 * 1024

var serviceFileOperationID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

type serviceLifecycleResult struct {
	Status      int    `json:"status"`
	Contract    string `json:"contract,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Path        string `json:"path,omitempty"`
	Destination string `json:"destination,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Type        string `json:"type,omitempty"`
	Size        int64  `json:"size"`
	Applied     bool   `json:"applied,omitempty"`
}

// The deployment creates this root-only directory on the hosting filesystem.
// Neither listing nor inspection creates a directory or changes permissions.
func openServiceFileQuarantine(scope *filesafe.Scope, docroot string) (*os.File, error) {
	return openServiceFileQuarantineAt(scope, docroot, serviceFileQuarantineParent, serviceFileQuarantineName)
}

func openServiceFileQuarantineAt(scope *filesafe.Scope, docroot, directory, name string) (*os.File, error) {
	parentFD, err := unix.Openat2(unix.AT_FDCWD, directory, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return nil, err
	}
	defer unix.Close(parentFD)
	var parent unix.Stat_t
	if err := unix.Fstat(parentFD, &parent); err != nil {
		return nil, err
	}
	if parent.Uid != 0 || parent.Mode&0o022 != 0 {
		return nil, unix.EACCES
	}
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	quarantine := os.NewFile(uintptr(fd), name)
	var protected, root unix.Stat_t
	webroot, err := scope.OpenDirInScope(docroot)
	if err != nil {
		_ = quarantine.Close()
		return nil, err
	}
	defer webroot.Close()
	if unix.Fstat(fd, &protected) != nil || unix.Fstat(int(webroot.Fd()), &root) != nil ||
		protected.Uid != 0 || protected.Gid != 0 || protected.Mode&0o777 != 0o700 {
		_ = quarantine.Close()
		return nil, unix.EACCES
	}
	if protected.Dev != root.Dev {
		_ = quarantine.Close()
		return nil, unix.EXDEV
	}
	return quarantine, nil
}

type serviceLifecycleEntry struct {
	file     *os.File
	stat     unix.Stat_t
	kind     string
	revision string
	digest   [32]byte
	leased   bool
}

func (entry *serviceLifecycleEntry) close() {
	if entry.leased {
		_, _ = unix.FcntlInt(entry.file.Fd(), unix.F_SETLEASE, unix.F_UNLCK)
	}
	_ = entry.file.Close()
}

func lifecycleRevision(stat unix.Stat_t, digest [32]byte) string {
	// ctime binds an inspection to the unchanged named inode before capture.
	// The subsequent rename legitimately changes ctime; capture verification
	// compares the pinned inode and content, rather than reusing this token.
	data, _ := json.Marshal([]any{stat.Dev, stat.Ino, stat.Mode, stat.Uid, stat.Gid, stat.Nlink, stat.Size, stat.Mtim, stat.Ctim, hex.EncodeToString(digest[:])})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readLifecycleEntry(parent *os.File, leaf string, uid int, textOnly bool) (*serviceLifecycleEntry, int) {
	fd, err := unix.Openat(int(parent.Fd()), leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, serviceFileStatus(err)
	}
	entry := &serviceLifecycleEntry{file: os.NewFile(uintptr(fd), leaf)}
	valid := false
	defer func() {
		if !valid {
			entry.close()
		}
	}()
	if err := unix.Fstat(fd, &entry.stat); err != nil {
		return nil, serviceFileStatus(err)
	}
	if uid < 1 || int(entry.stat.Uid) != uid {
		return nil, http.StatusForbidden
	}
	switch entry.stat.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		entry.kind = "file"
		if entry.stat.Nlink != 1 || textOnly && entry.stat.Mode&0o111 != 0 {
			return nil, http.StatusForbidden
		}
		if entry.stat.Size < 0 || entry.stat.Size > maxServiceFileLifecycle {
			return nil, http.StatusRequestEntityTooLarge
		}
		if _, err := unix.FcntlInt(entry.file.Fd(), unix.F_SETLEASE, unix.F_RDLCK); err != nil {
			if errors.Is(err, unix.EAGAIN) {
				return nil, http.StatusConflict
			}
			return nil, http.StatusServiceUnavailable
		}
		entry.leased = true
		body, err := io.ReadAll(io.LimitReader(entry.file, maxServiceFileLifecycle+1))
		if err != nil {
			return nil, serviceFileStatus(err)
		}
		if int64(len(body)) != entry.stat.Size {
			return nil, http.StatusConflict
		}
		if textOnly && (len(body) > maxServiceFileText || !serviceFileText(body)) {
			return nil, http.StatusUnsupportedMediaType
		}
		entry.digest = sha256.Sum256(body)
	case unix.S_IFDIR:
		entry.kind = "directory"
		names, err := entry.file.Readdirnames(1)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, serviceFileStatus(err)
		}
		if len(names) != 0 {
			return nil, http.StatusConflict
		}
	default:
		return nil, http.StatusUnsupportedMediaType
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || !sameServiceDownloadInode(entry.stat, after) || !entry.leaseValid() {
		return nil, http.StatusConflict
	}
	entry.revision = lifecycleRevision(entry.stat, entry.digest)
	valid = true
	return entry, http.StatusOK
}

func (entry *serviceLifecycleEntry) leaseValid() bool {
	if !entry.leased {
		return entry.kind == "directory"
	}
	lease, err := unix.FcntlInt(entry.file.Fd(), unix.F_GETLEASE, 0)
	return err == nil && lease == unix.F_RDLCK
}

func inspectServiceFileLifecycle(ctx context.Context, scope *filesafe.Scope, target string, p serviceFilesParams, uid int) serviceLifecycleResult {
	if p.Contract != serviceFileLifecycleContract || !validServiceFilePath(p.Path, false) || ctx.Err() != nil {
		return serviceLifecycleResult{Status: http.StatusBadRequest}
	}
	quarantine, err := openServiceFileQuarantine(scope, p.DocRoot)
	if err != nil {
		return serviceLifecycleResult{Status: http.StatusServiceUnavailable}
	}
	_ = quarantine.Close()
	return inspectLifecycleEntry(ctx, scope, target, p, uid)
}

func inspectLifecycleEntry(ctx context.Context, scope *filesafe.Scope, target string, p serviceFilesParams, uid int) serviceLifecycleResult {
	if ctx.Err() != nil {
		return serviceLifecycleResult{Status: http.StatusServiceUnavailable}
	}
	parent, leaf, err := scope.OpenParentInScope(target)
	if err != nil {
		return serviceLifecycleResult{Status: serviceFileStatus(err)}
	}
	defer parent.Close()
	entry, status := readLifecycleEntry(parent, leaf, uid, p.TextOnly)
	if status != http.StatusOK {
		return serviceLifecycleResult{Status: status}
	}
	defer entry.close()
	var named unix.Stat_t
	if unix.Fstatat(int(parent.Fd()), leaf, &named, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameServiceDownloadInode(entry.stat, named) || !entry.leaseValid() {
		return serviceLifecycleResult{Status: http.StatusConflict}
	}
	return serviceLifecycleResult{Status: http.StatusOK, Contract: serviceFileLifecycleContract, Path: p.Path,
		Revision: entry.revision, Type: entry.kind, Size: entry.stat.Size}
}

func writeLifecycleRecord(directory *os.File, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return directory.Sync()
}

// captureLifecycleEntry is intentionally small: the namespace change is atomic,
// but it does NOT assert a source-inode CAS. The protected result must be checked
// before any irreversible unlink or publication. An existing intent never replays.
func captureLifecycleEntry(parent *os.File, leaf string, operation *os.File) error {
	return unix.Renameat2(int(parent.Fd()), leaf, int(operation.Fd()), "entry", unix.RENAME_NOREPLACE)
}

// A held directory descriptor cannot be redirected by replacing a path with a
// symlink. Re-resolve from the pinned web root as well, so a renamed parent is
// detected before the next step and cannot produce a confirmed scoped result.
func currentLifecycleParent(scope *filesafe.Scope, target string, parent *os.File) bool {
	current, _, err := scope.OpenParentInScope(target)
	if err != nil {
		return false
	}
	defer current.Close()
	var opened, named unix.Stat_t
	return unix.Fstat(int(parent.Fd()), &opened) == nil && unix.Fstat(int(current.Fd()), &named) == nil &&
		opened.Dev == named.Dev && opened.Ino == named.Ino && opened.Uid == named.Uid && opened.Gid == named.Gid && opened.Mode == named.Mode
}

func verifyCapturedLifecycle(entry *serviceLifecycleEntry, operation *os.File) bool {
	var captured, opened unix.Stat_t
	if unix.Fstatat(int(operation.Fd()), "entry", &captured, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		unix.Fstat(int(entry.file.Fd()), &opened) != nil || !sameServiceRenameInode(entry.stat, opened) ||
		!sameServiceDownloadInode(opened, captured) || !entry.leaseValid() {
		return false
	}
	if _, err := entry.file.Seek(0, io.SeekStart); err != nil {
		return false
	}
	if entry.kind == "directory" {
		names, err := entry.file.Readdirnames(1)
		return len(names) == 0 && (err == nil || errors.Is(err, io.EOF))
	}
	body, err := io.ReadAll(io.LimitReader(entry.file, maxServiceFileLifecycle+1))
	return err == nil && int64(len(body)) == entry.stat.Size && sha256.Sum256(body) == entry.digest && entry.leaseValid()
}

func mutateServiceFileLifecycle(ctx context.Context, scope *filesafe.Scope, quarantine *os.File, target string, p serviceFilesParams, uid int) serviceLifecycleResult {
	return mutateServiceFileLifecycleUsing(ctx, scope, quarantine, target, p, uid, captureLifecycleEntry)
}

func mutateServiceFileLifecycleUsing(ctx context.Context, scope *filesafe.Scope, quarantine *os.File, target string, p serviceFilesParams, uid int,
	capture func(*os.File, string, *os.File) error) serviceLifecycleResult {
	bad := serviceLifecycleResult{Status: http.StatusBadRequest}
	unknown := serviceLifecycleResult{Status: http.StatusServiceUnavailable}
	if p.Contract != serviceFileLifecycleContract || !serviceFileOperationID.MatchString(p.RequestID) ||
		!validServiceFilePath(p.Path, false) || !serviceFileRevision.MatchString(p.Revision) {
		return bad
	}
	destination := p.Destination
	switch p.Operation {
	case "rename":
		if !validServiceFileSegment(p.NewName) || p.NewName == filepath.Base(p.Path) || p.Destination != "" {
			return bad
		}
		destination = filepath.Join(filepath.Dir(p.Path), p.NewName)
	case "move":
		if !validServiceFilePath(destination, false) || destination == p.Path || filepath.Base(destination) != filepath.Base(p.Path) || p.NewName != "" {
			return bad
		}
	case "delete":
		if destination != "" || p.NewName != "" {
			return bad
		}
	default:
		return bad
	}
	if destination != "" && !validServiceFilePath(destination, false) {
		return bad
	}
	parent, leaf, err := scope.OpenParentInScope(target)
	if err != nil {
		return serviceLifecycleResult{Status: serviceFileStatus(err)}
	}
	defer parent.Close()
	entry, status := readLifecycleEntry(parent, leaf, uid, p.TextOnly)
	if status != http.StatusOK {
		return serviceLifecycleResult{Status: status}
	}
	defer entry.close()
	if entry.kind == "directory" && p.Operation != "delete" {
		return serviceLifecycleResult{Status: http.StatusUnsupportedMediaType}
	}
	if entry.revision != p.Revision {
		return serviceLifecycleResult{Status: http.StatusConflict}
	}
	var destParent *os.File
	var destLeaf string
	if destination != "" {
		destParent, destLeaf, err = scope.OpenParentInScope(filepath.Join(p.DocRoot, destination))
		if err != nil {
			return serviceLifecycleResult{Status: serviceFileStatus(err)}
		}
		defer destParent.Close()
		var destinationStat unix.Stat_t
		if unix.Fstat(int(destParent.Fd()), &destinationStat) != nil || destinationStat.Dev != entry.stat.Dev {
			return serviceLifecycleResult{Status: http.StatusForbidden}
		}
		var existing unix.Stat_t
		if err = unix.Fstatat(int(destParent.Fd()), destLeaf, &existing, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
			if err == nil {
				return serviceLifecycleResult{Status: http.StatusConflict}
			}
			return serviceLifecycleResult{Status: serviceFileStatus(err)}
		}
	}
	var staged unix.Stat_t
	if unix.Fstat(int(quarantine.Fd()), &staged) != nil || staged.Dev != entry.stat.Dev {
		return serviceLifecycleResult{Status: http.StatusForbidden}
	}
	if ctx.Err() != nil || !entry.leaseValid() || !currentLifecycleParent(scope, target, parent) {
		return unknown
	}
	if err = unix.Mkdirat(int(quarantine.Fd()), p.RequestID, 0o700); err != nil {
		// An existing durable intent is never an invitation to replay, even
		// after a process restart or a missing response to its first call.
		if errors.Is(err, unix.EEXIST) {
			return unknown
		}
		return serviceLifecycleResult{Status: serviceFileStatus(err)}
	}
	jobFD, err := unix.Openat(int(quarantine.Fd()), p.RequestID, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return unknown
	}
	job := os.NewFile(uintptr(jobFD), p.RequestID)
	defer job.Close()
	intent := map[string]any{"contract": p.Contract, "request_id": p.RequestID, "owner_id": p.UserID, "domain": p.Domain,
		"doc_root": p.DocRoot, "operation": p.Operation, "path": p.Path, "destination": destination, "revision": p.Revision,
		"type": entry.kind, "device": entry.stat.Dev, "inode": entry.stat.Ino, "uid": uid}
	if writeLifecycleRecord(job, "intent.json", intent) != nil || quarantine.Sync() != nil {
		return unknown
	}
	if ctx.Err() != nil || !entry.leaseValid() || !currentLifecycleParent(scope, target, parent) {
		return unknown
	}
	// No copy fallback, rollback, or cleanup after this capture. If the named
	// source was replaced, the captured replacement is retained for review;
	// neither it nor the previously opened inode is unlinked by this request.
	if err = capture(parent, leaf, job); err != nil {
		return serviceLifecycleResult{Status: serviceFileStatus(err)}
	}
	if parent.Sync() != nil || job.Sync() != nil || !verifyCapturedLifecycle(entry, job) || ctx.Err() != nil ||
		!currentLifecycleParent(scope, target, parent) {
		return unknown
	}
	if p.Operation == "delete" {
		flags := 0
		if entry.kind == "directory" {
			flags = unix.AT_REMOVEDIR
		}
		if unix.Unlinkat(jobFD, "entry", flags) != nil || job.Sync() != nil {
			return unknown
		}
		var deleted unix.Stat_t
		if unix.Fstat(int(entry.file.Fd()), &deleted) != nil || deleted.Dev != entry.stat.Dev || deleted.Ino != entry.stat.Ino ||
			deleted.Uid != entry.stat.Uid || deleted.Gid != entry.stat.Gid || deleted.Mode != entry.stat.Mode ||
			deleted.Size != entry.stat.Size || deleted.Mtim != entry.stat.Mtim || deleted.Nlink != 0 {
			return unknown
		}
	} else {
		if !currentLifecycleParent(scope, filepath.Join(p.DocRoot, destination), destParent) {
			return unknown
		}
		if unix.Renameat2(jobFD, "entry", int(destParent.Fd()), destLeaf, unix.RENAME_NOREPLACE) != nil ||
			job.Sync() != nil || destParent.Sync() != nil {
			return unknown
		}
		var named, opened unix.Stat_t
		if unix.Fstatat(int(destParent.Fd()), destLeaf, &named, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			unix.Fstat(int(entry.file.Fd()), &opened) != nil || !sameServiceRenameInode(entry.stat, opened) ||
			!sameServiceDownloadInode(opened, named) || !entry.leaseValid() ||
			!currentLifecycleParent(scope, filepath.Join(p.DocRoot, destination), destParent) {
			return unknown
		}
	}
	var source unix.Stat_t
	if !errors.Is(unix.Fstatat(int(parent.Fd()), leaf, &source, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) ||
		!currentLifecycleParent(scope, target, parent) || !entry.leaseValid() || ctx.Err() != nil {
		return unknown
	}
	result := serviceLifecycleResult{Status: http.StatusOK, Contract: p.Contract, RequestID: p.RequestID, Operation: p.Operation,
		Path: p.Path, Destination: destination, Revision: p.Revision, Type: entry.kind, Size: entry.stat.Size, Applied: true}
	if writeLifecycleRecord(job, "complete.json", result) != nil {
		return unknown
	}
	return result
}
