//go:build linux

package commands

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
	"golang.org/x/sys/unix"
)

const wordpressNewSlot = "wordpress"
const wordpressStageBase = "/home/.ypanel-wp-stage"
const wordpressStageTree = "site"
const wpDirectory = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW

var wpStageUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var wpStageDomain = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)
var errWordPressDestinationExists = errors.New("WordPress destination already exists")

type wordpressStage struct {
	path   string
	job    string
	jobFD  int
	docFD  int
	homeFD int
	rel    string
	uid    uint32
	gid    int
	device uint64
}

func wordpressDestination(osUser, docroot, siteURL string) (string, error) {
	u, err := url.Parse(siteURL)
	if err != nil || !wpStageUser.MatchString(osUser) || u.Scheme != "https" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || u.Path != "/"+wordpressNewSlot ||
		!wpStageDomain.MatchString(u.Host) || len(u.Host) > 253 {
		return "", errors.New("invalid WordPress location")
	}
	rel := filepath.Join(osUser, "domains", u.Host, "public_html")
	if docroot != filepath.Join("/home", rel) {
		return "", errors.New("WordPress requires the canonical document root")
	}
	return rel, nil
}

func wordpressDestinationAbsent(fd int) error {
	var st unix.Stat_t
	err := unix.Fstatat(fd, wordpressNewSlot, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err == nil {
		return errWordPressDestinationExists
	}
	return err
}

func openWordPressTarget(osUser, docroot, siteURL string) (*wordpressStage, error) {
	rel, err := wordpressDestination(osUser, docroot, siteURL)
	if err != nil {
		return nil, err
	}
	uid, gid, err := lookupOwnerIDs(osUser, "www-data")
	if err != nil || uid < 1 || gid < 1 {
		return nil, errors.New("WordPress owner unavailable")
	}
	homeFD, err := unix.Open("/home", wpDirectory, 0)
	if err != nil {
		return nil, err
	}
	stage := &wordpressStage{homeFD: homeFD, docFD: -1, jobFD: -1, rel: rel, uid: uint32(uid), gid: gid}
	ready := false
	defer func() {
		if !ready {
			stage.close()
		}
	}()
	var st unix.Stat_t
	if err := unix.Fstat(homeFD, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
		return nil, errors.New("untrusted home parent")
	}
	stage.docFD, err = unix.Openat2(homeFD, rel, &unix.OpenHow{Flags: wpDirectory,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return nil, err
	}
	if err := unix.Fstat(stage.docFD, &st); err != nil || st.Uid != stage.uid {
		return nil, errors.New("document root owner mismatch")
	}
	stage.device = st.Dev
	if err := wordpressDestinationAbsent(stage.docFD); err != nil {
		return nil, err
	}
	ready = true
	return stage, nil
}

func wordpressInstallPreflight(_ context.Context, params json.RawMessage) (any, error) {
	var req wordpressInstallReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInvalidArgument, Message: "Invalid WordPress destination"}
	}
	stage, err := openWordPressTarget(req.OSUser, req.Docroot, req.SiteURL)
	if errors.Is(err, errWordPressDestinationExists) {
		return nil, &agentwire.AgentError{Code: agentwire.CodeAlreadyExists, Message: "WordPress destination already exists"}
	}
	if err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: "WordPress destination unavailable"}
	}
	defer stage.close()
	baseFD, err := stage.openBase()
	if err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: "WordPress staging unavailable"}
	}
	unix.Close(baseFD)
	return map[string]bool{"available": true}, nil
}

func (s *wordpressStage) openBase() (int, error) {
	baseFD, err := unix.Openat(s.homeFD, filepath.Base(wordpressStageBase), wpDirectory, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(baseFD, &st); err != nil || st.Uid != 0 || st.Mode&0777 != 0711 || st.Dev != s.device {
		unix.Close(baseFD)
		return -1, errors.New("untrusted WordPress staging parent")
	}
	return baseFD, nil
}

func prepareWordPressStage(osUser, docroot, siteURL string) (*wordpressStage, error) {
	stage, err := openWordPressTarget(osUser, docroot, siteURL)
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			stage.close()
		}
	}()
	baseFD, err := stage.openBase()
	if err != nil {
		return nil, err
	}
	defer unix.Close(baseFD)
	stage.job, err = os.MkdirTemp(wordpressStageBase, "install-")
	if err != nil {
		return nil, err
	}
	stage.jobFD, err = unix.Openat(baseFD, filepath.Base(stage.job), wpDirectory, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.Fchmod(stage.jobFD, 0711); err != nil {
		return nil, err
	}
	if err := unix.Mkdirat(stage.jobFD, wordpressStageTree, 0700); err != nil {
		return nil, err
	}
	treeFD, err := unix.Openat(stage.jobFD, wordpressStageTree, wpDirectory, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(treeFD)
	if err := unix.Fchown(treeFD, int(stage.uid), stage.gid); err != nil {
		return nil, err
	}
	if err := unix.Fchmod(treeFD, unix.S_ISGID|0750); err != nil {
		return nil, err
	}
	stage.path = filepath.Join(stage.job, wordpressStageTree)
	ready = true
	return stage, nil
}

func (s *wordpressStage) close() {
	if s.jobFD >= 0 {
		unix.Close(s.jobFD)
	}
	if s.docFD >= 0 {
		unix.Close(s.docFD)
	}
	if s.homeFD >= 0 {
		unix.Close(s.homeFD)
	}
	if s.job != "" {
		// Rmdir only succeeds for an empty root-owned job parent after publish.
		// A failed job is retained outside the served tree for investigation.
		_ = unix.Rmdir(s.job)
	}
}

func (s *wordpressStage) publish(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var src, dst unix.Stat_t
	if err := unix.Fstatat(s.jobFD, wordpressStageTree, &src, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		src.Uid != s.uid || src.Mode&unix.S_IFMT != unix.S_IFDIR || src.Dev != s.device {
		return errors.New("staged WordPress directory changed")
	}
	if err := unix.Fstat(s.docFD, &dst); err != nil || dst.Uid != s.uid || dst.Dev != s.device {
		return errors.New("destination WordPress directory changed")
	}
	if s.rel != "" {
		var live unix.Stat_t
		fd, err := unix.Openat2(s.homeFD, s.rel, &unix.OpenHow{Flags: wpDirectory,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		if err := unix.Fstat(fd, &live); err != nil || live.Ino != dst.Ino || live.Dev != dst.Dev {
			return errors.New("current document root changed")
		}
	}
	return unix.Renameat2(s.jobFD, wordpressStageTree, s.docFD, wordpressNewSlot, unix.RENAME_NOREPLACE)
}
