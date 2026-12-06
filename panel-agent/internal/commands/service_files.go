package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

const maxServiceFileText = 128 * 1024
const maxServiceFileEntries = 500
const maxServiceFileUpload = 512 * 1024

var serviceFileLocks [64]sync.Mutex
var serviceFileUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var serviceFileDomainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var serviceFileRevision = regexp.MustCompile(`^[a-f0-9]{64}$`)
var serviceFileSSOLink = regexp.MustCompile(`^jabali-sso-[A-Za-z0-9_-]{43}\.php$`)

type serviceFilesScopeKey struct{}

type serviceFilesParams struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	Domain      string `json:"domain"`
	DocRoot     string `json:"doc_root"`
	Action      string `json:"action"`
	Path        string `json:"path"`
	Revision    string `json:"revision"`
	NewName     string `json:"new_name"`
	Content     string `json:"content"`
	Data        []byte `json:"data"`
	RequestID   string `json:"request_id"`
	Operation   string `json:"operation"`
	Destination string `json:"destination"`
	Contract    string `json:"contract"`
	TextOnly    bool   `json:"text_only"`
}

type serviceFilesEntry struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}

type serviceFilesResult struct {
	Status                 int                 `json:"status"`
	Path                   string              `json:"path"`
	Entries                []serviceFilesEntry `json:"entries"`
	Truncated              bool                `json:"truncated"`
	Revision               string              `json:"revision,omitempty"`
	Content                string              `json:"content"`
	Size                   int                 `json:"size"`
	BinaryDownloadMaxBytes int                 `json:"binary_download_max_bytes,omitempty"`
	EntryLifecycleContract string              `json:"entry_lifecycle_contract,omitempty"`
}

func validServiceFileSegment(segment string) bool {
	return segment != "" && segment != "." && segment != ".." && len(segment) <= 255 &&
		utf8.ValidString(segment) && !strings.ContainsAny(segment, `/\`) &&
		strings.IndexFunc(segment, unicode.IsControl) == -1 && !serviceFileSSOLink.MatchString(segment)
}

func validServiceFilePath(rel string, isList bool) bool {
	if rel == "" {
		return isList
	}
	if len(rel) > 1024 {
		return false
	}
	for _, segment := range strings.Split(rel, "/") {
		if !validServiceFileSegment(segment) {
			return false
		}
	}
	return true
}

func canonicalServiceWebRoot(p serviceFilesParams) bool {
	if p.UserID == "" || !serviceFileUser.MatchString(p.Username) || len(p.Domain) > 253 || !strings.Contains(p.Domain, ".") {
		return false
	}
	for _, label := range strings.Split(p.Domain, ".") {
		if !serviceFileDomainLabel.MatchString(label) {
			return false
		}
	}
	return p.DocRoot == filepath.Join("/home", p.Username, "domains", p.Domain, "public_html")
}

func serviceFileText(data []byte) bool {
	contentType := http.DetectContentType(data)
	return utf8.Valid(data) && (strings.HasPrefix(contentType, "text/") ||
		strings.Contains(contentType, "json") || strings.Contains(contentType, "xml")) &&
		strings.IndexFunc(string(data), func(r rune) bool {
			return (r < 32 || r == 127) && r != '\r' && r != '\n' && r != '\t'
		}) == -1
}

func serviceFileStatus(err error) int {
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
		return http.StatusNotFound
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM), errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV):
		return http.StatusForbidden
	case errors.Is(err, unix.EEXIST):
		return http.StatusConflict
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return http.StatusInsufficientStorage
	default:
		return http.StatusServiceUnavailable
	}
}

func listServiceFiles(scope *filesafe.Scope, target, rel string, uid int) serviceFilesResult {
	dir, err := scope.OpenDirInScope(target)
	if err != nil {
		return serviceFilesResult{Status: serviceFileStatus(err)}
	}
	defer dir.Close()
	names, err := dir.Readdirnames(maxServiceFileEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return serviceFilesResult{Status: serviceFileStatus(err)}
	}
	result := serviceFilesResult{Status: http.StatusOK, Path: rel, Entries: []serviceFilesEntry{},
		Truncated: len(names) > maxServiceFileEntries, BinaryDownloadMaxBytes: maxServiceFileDownload}
	for _, name := range names[:min(len(names), maxServiceFileEntries)] {
		var info unix.Stat_t
		if !validServiceFileSegment(name) ||
			unix.Fstatat(int(dir.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		kind := "file"
		switch info.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			kind = "directory"
		case unix.S_IFREG:
			if int(info.Uid) != uid || info.Nlink != 1 {
				continue
			}
		default:
			continue
		}
		result.Entries = append(result.Entries, serviceFilesEntry{Name: name, Type: kind, Size: info.Size,
			ModifiedAt: time.Unix(info.Mtim.Sec, info.Mtim.Nsec).UTC().Format(time.RFC3339Nano)})
	}
	return result
}

func previewServiceFile(scope *filesafe.Scope, target, rel string, uid int) serviceFilesResult {
	file, err := scope.OpenInScope(target, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return serviceFilesResult{Status: serviceFileStatus(err)}
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		return serviceFilesResult{Status: serviceFileStatus(err)}
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return serviceFilesResult{Status: http.StatusUnsupportedMediaType}
	}
	if int(info.Uid) != uid || info.Nlink != 1 {
		return serviceFilesResult{Status: http.StatusForbidden}
	}
	if info.Size > maxServiceFileText {
		return serviceFilesResult{Status: http.StatusRequestEntityTooLarge}
	}
	data, err := io.ReadAll(io.LimitReader(file, maxServiceFileText+1))
	if err != nil {
		return serviceFilesResult{Status: serviceFileStatus(err)}
	}
	if len(data) > maxServiceFileText {
		return serviceFilesResult{Status: http.StatusRequestEntityTooLarge}
	}
	if !serviceFileText(data) {
		return serviceFilesResult{Status: http.StatusUnsupportedMediaType}
	}
	sum := sha256.Sum256(data)
	return serviceFilesResult{Status: http.StatusOK, Path: rel, Content: string(data), Revision: hex.EncodeToString(sum[:])}
}

func serviceFilesHandler(ctx context.Context, raw json.RawMessage) (any, error) {
	var p serviceFilesParams
	if json.Unmarshal(raw, &p) != nil || !canonicalServiceWebRoot(p) || !validServiceFilePath(p.Path, p.Action == "list") {
		return serviceFilesResult{Status: http.StatusBadRequest}, nil
	}
	uid, gid := hostingIDs(p.Username)
	scope, closeScope, err := filesafe.NewPinnedScope(p.UserID, p.Username, p.DocRoot, uid)
	if err != nil {
		return serviceFilesResult{Status: serviceFileStatus(err)}, nil
	}
	defer closeScope()
	target := filepath.Join(p.DocRoot, p.Path)
	switch p.Action {
	case "list":
		result := listServiceFiles(scope, target, p.Path, uid)
		if quarantine, err := openServiceFileQuarantine(scope, p.DocRoot); err == nil {
			result.EntryLifecycleContract = serviceFileLifecycleContract
			_ = quarantine.Close()
		}
		return result, nil
	case "preview":
		return previewServiceFile(scope, target, p.Path, uid), nil
	case "download":
		return downloadServiceFile(ctx, scope, target, p.Path, uid), nil
	case "inspect":
		return inspectServiceFileLifecycle(ctx, scope, target, p, uid), nil
	case "save", "mkdir", "upload", "rename", "lifecycle":
		lock := &serviceFileLocks[crc32.ChecksumIEEE([]byte(p.DocRoot))%uint32(len(serviceFileLocks))]
		lock.Lock()
		defer lock.Unlock()
	default:
		return serviceFilesResult{Status: http.StatusBadRequest}, nil
	}
	if p.Action == "lifecycle" {
		quarantine, err := openServiceFileQuarantine(scope, p.DocRoot)
		if err != nil {
			return serviceLifecycleResult{Status: http.StatusServiceUnavailable}, nil
		}
		defer quarantine.Close()
		return mutateServiceFileLifecycle(ctx, scope, quarantine, target, p, uid), nil
	}
	if p.Action == "rename" {
		return renameServiceFile(ctx, scope, target, p, uid), nil
	}
	scoped := context.WithValue(ctx, serviceFilesScopeKey{}, scope)
	if p.Action == "upload" {
		if p.Data == nil || len(p.Data) > maxServiceFileUpload {
			return serviceFilesResult{Status: http.StatusRequestEntityTooLarge}, nil
		}
		if err := scope.PublishFileInScope(target, p.Data, sensitiveFileMode(target, 0640), uid, gid); err != nil {
			return serviceFilesResult{Status: serviceFileStatus(err)}, nil
		}
		return serviceFilesResult{Status: http.StatusOK, Path: p.Path, Size: len(p.Data)}, nil
	}
	if p.Action == "mkdir" {
		body, _ := json.Marshal(filesMkdirParams{UserID: p.UserID, Username: p.Username, Path: target})
		result, err := filesMkdirHandler(scoped, body)
		if err != nil {
			return serviceFilesResult{Status: http.StatusServiceUnavailable}, nil
		}
		if !result.(*filesMkdirResponse).Created {
			return serviceFilesResult{Status: http.StatusConflict}, nil
		}
		return serviceFilesResult{Status: http.StatusOK, Path: p.Path}, nil
	}
	if len(p.Content) > maxServiceFileText || !serviceFileRevision.MatchString(p.Revision) || !serviceFileText([]byte(p.Content)) {
		return serviceFilesResult{Status: http.StatusBadRequest}, nil
	}
	current := previewServiceFile(scope, target, p.Path, uid)
	if current.Status != http.StatusOK {
		return current, nil
	}
	if current.Revision != p.Revision {
		return serviceFilesResult{Status: http.StatusConflict}, nil
	}
	body, _ := json.Marshal(filesWriteParams{UserID: p.UserID, Username: p.Username, Path: target, Content: p.Content})
	if _, err := filesWriteHandler(scoped, body); err != nil {
		return serviceFilesResult{Status: http.StatusServiceUnavailable}, nil
	}
	return previewServiceFile(scope, target, p.Path, uid), nil
}

func init() {
	Default.Register("service.files", serviceFilesHandler)
}
