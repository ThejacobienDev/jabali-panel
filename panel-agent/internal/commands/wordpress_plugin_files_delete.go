package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/filesafe"
	"golang.org/x/sys/unix"
)

const wordpressPluginFilesContract = "captured-inactive-v1"
const wordpressPluginQuarantine = ".yaseir-wordpress-plugin-operations"
const wordpressPluginMaxEntries = 256
const wordpressPluginMaxBytes = 16 * 1024 * 1024
const wordpressPluginMaxFileBytes = 4 * 1024 * 1024
const wordpressPluginMaxDepth = 8

var wordpressPluginInstallID = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

type wordpressPluginFilesParams struct {
	wordpressInventoryParams
	InstallID        string `json:"install_id"`
	Contract         string `json:"contract"`
	RequestID        string `json:"request_id"`
	Slug             string `json:"slug"`
	ExpectedVersion  string `json:"expected_version"`
	ConfirmFilesOnly bool   `json:"confirm_files_only"`
}

type wordpressPluginFilesResult struct {
	Code      string `json:"code,omitempty"`
	Contract  string `json:"contract,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Slug      string `json:"slug,omitempty"`
	Version   string `json:"version,omitempty"`
	FilesOnly bool   `json:"files_only,omitempty"`
	Removed   bool   `json:"removed,omitempty"`
}

// This is a fixed read-only command. In particular, read the raw option rather
// than inferring inactivity from a list that omits a captured plugin's files.
// No uninstall hooks, database writes, downloads, or WP-CLI delete are run.
const wordpressPluginFilesContextPHP = `require_once ABSPATH.'wp-admin/includes/plugin.php'; global $wpdb;
$raw=$wpdb->get_var($wpdb->prepare("SELECT option_value FROM {$wpdb->options} WHERE option_name=%s",'active_plugins'));
$active=maybe_unserialize($raw); if(!is_array($active)){WP_CLI::error('Plugin state unavailable');}
$plugins=[]; foreach(get_plugins() as $file=>$data){$path=WP_PLUGIN_DIR.'/'.$file;if(!is_file($path)){continue;}$fresh=get_plugin_data($path,false,false);$plugins[]=['file'=>$file,'version'=>(string)$fresh['Version']];}
echo json_encode(['multisite'=>is_multisite(),'root'=>rtrim(ABSPATH,'/'),'content'=>WP_CONTENT_DIR,'plugins_root'=>WP_PLUGIN_DIR,'mu_root'=>WPMU_PLUGIN_DIR,'active'=>array_values($active),'plugins'=>$plugins],JSON_UNESCAPED_SLASHES|JSON_THROW_ON_ERROR);`

type wordpressPluginFilesContext struct {
	Multisite   bool     `json:"multisite"`
	Root        string   `json:"root"`
	Content     string   `json:"content"`
	PluginsRoot string   `json:"plugins_root"`
	MURoot      string   `json:"mu_root"`
	Active      []string `json:"active"`
	Plugins     []struct {
		File    string `json:"file"`
		Version string `json:"version"`
	} `json:"plugins"`
}

func readWordPressPluginFilesContext(ctx context.Context, osUser, root string) (*wordpressPluginFilesContext, error) {
	raw, err := runWordPressCLI(ctx, osUser, root, "eval", wordpressPluginFilesContextPHP, "--skip-plugins")
	var state wordpressPluginFilesContext
	if err != nil || json.Unmarshal(raw, &state) != nil || !state.valid(root) {
		return nil, errWordPressInventory
	}
	return &state, nil
}

func (state *wordpressPluginFilesContext) valid(root string) bool {
	if state == nil || state.Multisite || state.Root != root || state.Content != root+"/wp-content" ||
		state.PluginsRoot != root+"/wp-content/plugins" || state.MURoot != root+"/wp-content/mu-plugins" ||
		state.Active == nil || len(state.Active) > wordpressInventoryMaxItems || state.Plugins == nil || len(state.Plugins) > wordpressInventoryMaxItems {
		return false
	}
	seen := map[string]bool{}
	for _, file := range state.Active {
		if !wordpressPluginRelativeFile(file) || seen[file] {
			return false
		}
		seen[file] = true
	}
	seen = map[string]bool{}
	for _, plugin := range state.Plugins {
		if !wordpressPluginRelativeFile(plugin.File) || seen[plugin.File] ||
			!wordpressInventoryText(plugin.Version, 64) {
			return false
		}
		seen[plugin.File] = true
	}
	return true
}

func wordpressPluginRelativeFile(file string) bool {
	parts := strings.Split(file, "/")
	if len(parts) < 1 || len(parts) > 2 || !strings.HasSuffix(file, ".php") {
		return false
	}
	for _, part := range parts {
		if !wordpressPluginLeaf(part) {
			return false
		}
	}
	return true
}

func wordpressPluginLeaf(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (state *wordpressPluginFilesContext) inactive(slug, version string) (string, bool) {
	leaf := ""
	matches := 0
	for _, plugin := range state.Plugins {
		if plugin.File == slug+".php" || strings.HasPrefix(plugin.File, slug+"/") {
			matches++
			if plugin.Version != version {
				return "", false
			}
			leaf = strings.Split(plugin.File, "/")[0]
		}
	}
	return leaf, matches == 1 && state.notActive(slug)
}

func (state *wordpressPluginFilesContext) notActive(slug string) bool {
	for _, file := range state.Active {
		if file == slug+".php" || strings.HasPrefix(file, slug+"/") {
			return false
		}
	}
	return true
}

func sameWordPressActive(before, after *wordpressPluginFilesContext) bool {
	if before == nil || after == nil || len(before.Active) != len(after.Active) {
		return false
	}
	a := append([]string{}, before.Active...)
	b := append([]string{}, after.Active...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type wordpressPluginManifest struct {
	Name     string                     `json:"name"`
	Mode     uint32                     `json:"mode"`
	UID      uint32                     `json:"uid"`
	GID      uint32                     `json:"gid"`
	Device   uint64                     `json:"device"`
	Inode    uint64                     `json:"inode"`
	Size     int64                      `json:"size"`
	SHA256   string                     `json:"sha256,omitempty"`
	Children []*wordpressPluginManifest `json:"children,omitempty"`
	file     *os.File
	stat     unix.Stat_t
	leased   bool
}

func (node *wordpressPluginManifest) close() {
	if node == nil {
		return
	}
	for _, child := range node.Children {
		child.close()
	}
	if node.leased {
		_, _ = unix.FcntlInt(node.file.Fd(), unix.F_SETLEASE, unix.F_UNLCK)
	}
	if node.file != nil {
		_ = node.file.Close()
	}
}

func wordpressPluginOpen(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func wordpressPluginNames(file *os.File) ([]string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	names, err := file.Readdirnames(wordpressPluginMaxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) > wordpressPluginMaxEntries {
		return nil, errWordPressInventory
	}
	for _, name := range names {
		if !wordpressPluginLeaf(name) {
			return nil, errWordPressInventory
		}
	}
	sort.Strings(names)
	return names, nil
}

func inspectWordPressPluginTree(parent *os.File, leaf string, uid int, depth int, entries *int, total *int64) (*wordpressPluginManifest, error) {
	*entries++
	if *entries > wordpressPluginMaxEntries || depth > wordpressPluginMaxDepth {
		return nil, errWordPressInventory
	}
	file, err := wordpressPluginOpen(parent, leaf)
	if err != nil {
		return nil, err
	}
	node := &wordpressPluginManifest{Name: leaf, file: file}
	valid := false
	defer func() {
		if !valid {
			node.close()
		}
	}()
	if unix.Fstat(int(file.Fd()), &node.stat) != nil || uid < 1 || int(node.stat.Uid) != uid {
		return nil, errWordPressInventory
	}
	node.Mode = node.stat.Mode
	node.UID = node.stat.Uid
	node.GID = node.stat.Gid
	node.Device = node.stat.Dev
	node.Inode = node.stat.Ino
	node.Size = node.stat.Size
	switch node.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		if node.stat.Nlink != 1 || node.Size < 0 || node.Size > wordpressPluginMaxFileBytes {
			return nil, errWordPressInventory
		}
		*total += node.Size
		if *total > wordpressPluginMaxBytes {
			return nil, errWordPressInventory
		}
		if _, err = unix.FcntlInt(file.Fd(), unix.F_SETLEASE, unix.F_RDLCK); err != nil {
			return nil, err
		}
		node.leased = true
		body, err := io.ReadAll(io.LimitReader(file, wordpressPluginMaxFileBytes+1))
		if err != nil || int64(len(body)) != node.Size {
			return nil, errWordPressInventory
		}
		sum := sha256.Sum256(body)
		node.SHA256 = hex.EncodeToString(sum[:])
	case unix.S_IFDIR:
		names, err := wordpressPluginNames(file)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			child, err := inspectWordPressPluginTree(file, name, uid, depth+1, entries, total)
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, child)
		}
	default:
		return nil, errWordPressInventory
	}
	var after unix.Stat_t
	if unix.Fstat(int(file.Fd()), &after) != nil || !sameServiceDownloadInode(node.stat, after) || !node.leaseValid() {
		return nil, errWordPressInventory
	}
	valid = true
	return node, nil
}

func (node *wordpressPluginManifest) leaseValid() bool {
	if !node.leased {
		return node.Mode&unix.S_IFMT == unix.S_IFDIR
	}
	lease, err := unix.FcntlInt(node.file.Fd(), unix.F_GETLEASE, 0)
	return err == nil && lease == unix.F_RDLCK
}

// The parent is already root-only before each child is opened. A retained
// tenant dirfd/CWD does not bypass current directory write/search permissions.
// Do not chown ordinary files: a concurrent hard-link alias must not acquire
// root-owned metadata outside this captured tree.
func protectWordPressPluginDirectory(file *os.File) error {
	if err := unix.Fchown(int(file.Fd()), 0, 0); err != nil {
		return err
	}
	if err := unix.Fchmod(int(file.Fd()), 0o700); err != nil {
		return err
	}
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Uid != 0 || stat.Gid != 0 || stat.Mode&0o7777 != 0o700 {
		return unix.EACCES
	}
	return file.Sync()
}

func freezeWordPressPluginTree(parent *os.File, leaf string, node *wordpressPluginManifest, protect func(*os.File) error) bool {
	current, err := wordpressPluginOpen(parent, leaf)
	if err != nil {
		return false
	}
	defer current.Close()
	var captured unix.Stat_t
	if unix.Fstat(int(current.Fd()), &captured) != nil || !sameServiceRenameInode(node.stat, captured) || !node.leaseValid() {
		return false
	}
	if node.Mode&unix.S_IFMT == unix.S_IFREG {
		var held unix.Stat_t
		return unix.Fstat(int(node.file.Fd()), &held) == nil && sameServiceDownloadInode(held, captured) && captured.Nlink == 1
	}
	if protect(current) != nil {
		return false
	}
	names, err := wordpressPluginNames(current)
	if err != nil || len(names) != len(node.Children) {
		return false
	}
	for i, child := range node.Children {
		if names[i] != child.Name || !freezeWordPressPluginTree(current, child.Name, child, protect) {
			return false
		}
	}
	return true
}

func removeWordPressPluginTree(parent *os.File, leaf string, node *wordpressPluginManifest) bool {
	var current unix.Stat_t
	if unix.Fstatat(int(parent.Fd()), leaf, &current, unix.AT_SYMLINK_NOFOLLOW) != nil || current.Dev != node.Device || current.Ino != node.Inode || !node.leaseValid() {
		return false
	}
	flags := 0
	if node.Mode&unix.S_IFMT == unix.S_IFDIR {
		for _, child := range node.Children {
			if !removeWordPressPluginTree(node.file, child.Name, child) {
				return false
			}
		}
		names, err := wordpressPluginNames(node.file)
		if err != nil || len(names) != 0 {
			return false
		}
		flags = unix.AT_REMOVEDIR
	} else if current.Nlink != 1 || !sameServiceRenameInode(node.stat, current) {
		return false
	}
	if unix.Unlinkat(int(parent.Fd()), leaf, flags) != nil || parent.Sync() != nil {
		return false
	}
	var removed unix.Stat_t
	return unix.Fstat(int(node.file.Fd()), &removed) == nil && removed.Dev == node.Device && removed.Ino == node.Inode && removed.Nlink == 0 && node.leaseValid()
}

type wordpressPluginFilesIntent struct {
	Contract  string                   `json:"contract"`
	RequestID string                   `json:"request_id"`
	Target    wordpressInventoryParams `json:"target"`
	InstallID string                   `json:"install_id"`
	Slug      string                   `json:"slug"`
	Version   string                   `json:"version"`
	Leaf      string                   `json:"leaf"`
	Manifest  *wordpressPluginManifest `json:"manifest"`
}

func (p wordpressPluginFilesParams) valid() bool {
	return p.Contract == wordpressPluginFilesContract && wordpressPluginInstallID.MatchString(p.InstallID) && serviceFileOperationID.MatchString(p.RequestID) &&
		wordpressPluginSlug.MatchString(p.Slug) && p.ExpectedVersion != "" && wordpressInventoryText(p.ExpectedVersion, 64) && p.ConfirmFilesOnly
}

type wordpressPluginFilesEnvironment struct {
	root       string
	parent     *os.File
	quarantine *os.File
	uid        int
	current    func() bool
	read       func(context.Context) (*wordpressPluginFilesContext, error)
}

func wordpressPluginFilesDelete(ctx context.Context, p wordpressPluginFilesParams, env wordpressPluginFilesEnvironment) wordpressPluginFilesResult {
	return wordpressPluginFilesDeleteUsing(ctx, p, env, protectWordPressPluginDirectory, captureLifecycleEntry)
}

func wordpressPluginFilesDeleteUsing(ctx context.Context, p wordpressPluginFilesParams, env wordpressPluginFilesEnvironment,
	protect func(*os.File) error, capture func(*os.File, string, *os.File) error) wordpressPluginFilesResult {
	unknown := wordpressPluginFilesResult{Code: "wp_plugin_delete_requires_review"}
	blocked := wordpressPluginFilesResult{Code: "wp_plugin_delete_not_manageable"}
	conflict := wordpressPluginFilesResult{Code: "wp_plugin_delete_conflict"}
	if !p.valid() {
		return blocked
	}
	before, err := env.read(ctx)
	if err != nil || !before.valid(env.root) {
		return blocked
	}
	leaf, ok := before.inactive(p.Slug, p.ExpectedVersion)
	if !ok {
		return conflict
	}
	entries := 0
	var total int64
	manifest, err := inspectWordPressPluginTree(env.parent, leaf, env.uid, 0, &entries, &total)
	if err != nil {
		return blocked
	}
	defer manifest.close()
	// No intent exists yet: a conflict or unsupported tree here has no effect.
	latest, err := env.read(ctx)
	if err != nil || !latest.valid(env.root) {
		return blocked
	}
	latestLeaf, ok := latest.inactive(p.Slug, p.ExpectedVersion)
	if !ok || latestLeaf != leaf || !sameWordPressActive(before, latest) {
		return conflict
	}
	if ctx.Err() != nil || !env.current() {
		return blocked
	}
	if unix.Mkdirat(int(env.quarantine.Fd()), p.RequestID, 0o700) != nil {
		return unknown
	}
	job, err := wordpressPluginOpen(env.quarantine, p.RequestID)
	if err != nil {
		return unknown
	}
	defer job.Close()
	intent := wordpressPluginFilesIntent{wordpressPluginFilesContract, p.RequestID, p.wordpressInventoryParams, p.InstallID, p.Slug, p.ExpectedVersion, leaf, manifest}
	// Includes original directory UID/GID/mode for manual recovery. Never
	// automatically undo a capture or restore permissions after uncertainty.
	if writeLifecycleRecord(job, "intent.json", intent) != nil || env.quarantine.Sync() != nil {
		return unknown
	}
	if ctx.Err() != nil || !env.current() {
		return unknown
	}
	if capture(env.parent, leaf, job) != nil {
		return unknown
	}
	if env.parent.Sync() != nil || job.Sync() != nil || !env.current() ||
		!freezeWordPressPluginTree(job, "entry", manifest, protect) {
		return unknown
	}
	after, err := env.read(ctx)
	if err != nil || !after.valid(env.root) || !sameWordPressActive(latest, after) || !after.notActive(p.Slug) || ctx.Err() != nil || !env.current() {
		return unknown
	}
	if !removeWordPressPluginTree(job, "entry", manifest) {
		return unknown
	}
	var recreated unix.Stat_t
	if !errors.Is(unix.Fstatat(int(env.parent.Fd()), leaf, &recreated, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) || !env.current() {
		return unknown
	}
	final, err := env.read(ctx)
	if err != nil || !final.valid(env.root) || !sameWordPressActive(after, final) || !final.notActive(p.Slug) || ctx.Err() != nil ||
		!wordPressPluginFilesAbsent(env, job, leaf) {
		return unknown
	}
	result := wordpressPluginFilesResult{Contract: wordpressPluginFilesContract, RequestID: p.RequestID, Slug: p.Slug, Version: p.ExpectedVersion, FilesOnly: true, Removed: true}
	if writeLifecycleRecord(job, "complete.json", result) != nil {
		return unknown
	}
	return result
}

func openWordPressPluginFiles(p wordpressInventoryParams) (wordpressPluginFilesEnvironment, func(), error) {
	var env wordpressPluginFilesEnvironment
	root, err := p.installRoot()
	if err != nil {
		return env, nil, err
	}
	uid, _ := hostingIDs(p.OSUser)
	if uid < 1 || os.Geteuid() != 0 {
		return env, nil, errWordPressInventory
	}
	scope, closeScope, err := filesafe.NewPinnedScope(p.UserID, p.OSUser, p.DocRoot, uid)
	if err != nil {
		return env, nil, err
	}
	install, err := scope.OpenDirInScope(root)
	if err != nil {
		_ = closeScope()
		return env, nil, err
	}
	parent, err := wordpressPluginOpen(install, "wp-content/plugins")
	if err != nil {
		_ = install.Close()
		_ = closeScope()
		return env, nil, err
	}
	var original unix.Stat_t
	if unix.Fstat(int(parent.Fd()), &original) != nil || original.Mode&unix.S_IFMT != unix.S_IFDIR || int(original.Uid) != uid {
		_ = parent.Close()
		_ = install.Close()
		_ = closeScope()
		return env, nil, errWordPressInventory
	}
	quarantine, err := openServiceFileQuarantineAt(scope, p.DocRoot, serviceFileQuarantineParent, wordpressPluginQuarantine)
	if err != nil {
		_ = parent.Close()
		_ = install.Close()
		_ = closeScope()
		return env, nil, err
	}
	closeAll := func() { _ = quarantine.Close(); _ = parent.Close(); _ = install.Close(); _ = closeScope() }
	env = wordpressPluginFilesEnvironment{root: root, parent: parent, quarantine: quarantine, uid: uid}
	env.current = func() bool {
		current, err := scope.OpenDirInScope(root)
		if err != nil {
			return false
		}
		defer current.Close()
		var pinned, named unix.Stat_t
		if unix.Fstat(int(install.Fd()), &pinned) != nil || unix.Fstat(int(current.Fd()), &named) != nil || pinned.Dev != named.Dev || pinned.Ino != named.Ino {
			return false
		}
		plugins, err := wordpressPluginOpen(current, "wp-content/plugins")
		if err != nil {
			return false
		}
		defer plugins.Close()
		return unix.Fstat(int(plugins.Fd()), &named) == nil && named.Dev == original.Dev && named.Ino == original.Ino && named.Uid == original.Uid && named.Mode == original.Mode
	}
	env.read = func(ctx context.Context) (*wordpressPluginFilesContext, error) {
		return readWordPressPluginFilesContext(ctx, p.OSUser, root)
	}
	return env, closeAll, nil
}

func wordpressPluginFilesDeleteHandler(ctx context.Context, payload json.RawMessage) (any, error) {
	var p wordpressPluginFilesParams
	if json.Unmarshal(payload, &p) != nil || !p.valid() {
		return nil, errWordPressInventory
	}
	env, closeAll, err := openWordPressPluginFiles(p.wordpressInventoryParams)
	if err != nil {
		return wordpressPluginFilesResult{Code: "wp_plugin_delete_not_manageable"}, nil
	}
	defer closeAll()
	return wordpressPluginFilesDelete(ctx, p, env), nil
}

func readWordPressPluginRecord(directory *os.File, name string, value any) bool {
	file, err := wordpressPluginOpen(directory, name)
	if err != nil {
		return false
	}
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != 0 || stat.Nlink != 1 || stat.Size < 1 || stat.Size > 256*1024 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(file, 256*1024+1))
	return err == nil && len(body) <= 256*1024 && json.Unmarshal(body, value) == nil
}

func wordPressPluginFilesAbsent(env wordpressPluginFilesEnvironment, job *os.File, leaf string) bool {
	var stat unix.Stat_t
	return env.current() && errors.Is(unix.Fstatat(int(job.Fd()), "entry", &stat, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) &&
		errors.Is(unix.Fstatat(int(env.parent.Fd()), leaf, &stat, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT)
}

func observeWordPressPluginFilesDeletion(ctx context.Context, env wordpressPluginFilesEnvironment, job *os.File, leaf, slug string) bool {
	if !wordPressPluginFilesAbsent(env, job, leaf) {
		return false
	}
	state, err := env.read(ctx)
	return err == nil && state.valid(env.root) && state.notActive(slug) && ctx.Err() == nil && wordPressPluginFilesAbsent(env, job, leaf)
}

func wordpressPluginFilesStatusHandler(ctx context.Context, payload json.RawMessage) (any, error) {
	var p struct {
		wordpressInventoryParams
		RequestID string `json:"request_id"`
		InstallID string `json:"install_id"`
	}
	unknown := wordpressPluginFilesResult{Code: "wp_plugin_delete_requires_review"}
	if json.Unmarshal(payload, &p) != nil || !serviceFileOperationID.MatchString(p.RequestID) || !wordpressPluginInstallID.MatchString(p.InstallID) {
		return nil, errWordPressInventory
	}
	env, closeAll, err := openWordPressPluginFiles(p.wordpressInventoryParams)
	if err != nil {
		return unknown, nil
	}
	defer closeAll()
	job, err := wordpressPluginOpen(env.quarantine, p.RequestID)
	if err != nil {
		return unknown, nil
	}
	defer job.Close()
	var intent wordpressPluginFilesIntent
	var result wordpressPluginFilesResult
	if !readWordPressPluginRecord(job, "intent.json", &intent) || intent.Contract != wordpressPluginFilesContract || intent.RequestID != p.RequestID ||
		intent.Target != p.wordpressInventoryParams || intent.InstallID != p.InstallID || !wordpressPluginSlug.MatchString(intent.Slug) || !wordpressPluginLeaf(intent.Leaf) ||
		!readWordPressPluginRecord(job, "complete.json", &result) || result.Contract != wordpressPluginFilesContract || result.RequestID != p.RequestID ||
		result.Slug != intent.Slug || result.Version != intent.Version || !result.FilesOnly || !result.Removed || result.Code != "" {
		return unknown, nil
	}
	if !observeWordPressPluginFilesDeletion(ctx, env, job, intent.Leaf, intent.Slug) {
		return unknown, nil
	}
	return result, nil
}

func wordpressPluginFilesCapability(p wordpressInventoryParams) string {
	env, closeAll, err := openWordPressPluginFiles(p)
	if err != nil {
		return ""
	}
	defer closeAll()
	if !env.current() {
		return ""
	}
	return wordpressPluginFilesContract
}

func init() {
	Default.Register("wordpress.plugin_files_delete_v1", wordpressPluginFilesDeleteHandler)
	Default.Register("wordpress.plugin_files_delete_status_v1", wordpressPluginFilesStatusHandler)
}
