package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
)

// wordpressInstallReq is the input shape for wordpress.install.
type wordpressInstallReq struct {
	OSUser     string `json:"os_user"`     // domain owner (e.g. "shuki")
	Docroot    string `json:"docroot"`     // /home/shuki/domains/example.com/public_html
	DBName     string `json:"db_name"`     // already-provisioned
	DBUser     string `json:"db_user"`     // already-provisioned
	DBPassword string `json:"db_password"` // plaintext, single-use
	DBHost     string `json:"db_host"`     // "localhost" (unix socket) or "127.0.0.1"
	SiteURL    string `json:"site_url"`    // https://example.com
	SiteTitle  string `json:"site_title"`
	AdminUser  string `json:"admin_user"`
	AdminPass  string `json:"admin_pass"`
	AdminEmail string `json:"admin_email"`
	Locale     string `json:"locale"`
	// Version is the WordPress core release to install: "latest" (default,
	// resolved by wp-cli at install time) or a concrete version like "6.7.1"
	// (JAB-180). Validated below; integrity is enforced by verify-checksums
	// against whatever version actually landed.
	Version      string `json:"version"`
	UseWWW       bool   `json:"use_www"`      // prepend www. to domain in siteurl
	Subdirectory string `json:"subdirectory"` // install in subdirectory (optional)

	// M16 Wave D Step 7 — per-install OIDC plugin bootstrap. All three
	// must be non-empty to trigger plugin install; any empty value
	// skips the OIDC step entirely (WP still installs correctly, just
	// without SSO). The secret is plaintext and one-shot — the panel
	// sealed a copy before forwarding it here, and the agent forwards
	// it directly into the plugin's options table.
	//
	// (M16 was rolled back; these fields are vestigial — the panel no
	// longer sends them and the install path no longer reads them.
	// Kept on the struct so older payloads still decode without error;
	// scheduled for removal in a chore commit once all hosts have
	// updated past Step 9 of the rollback.)
	OIDCClientID     string `json:"oidc_client_id,omitempty"`
	OIDCClientSecret string `json:"oidc_client_secret,omitempty"`
	OIDCIssuer       string `json:"oidc_issuer,omitempty"`

	// (M22 magic-link mu-plugin fields PanelHost + InstallID removed in the
	// M22 rework — see ADR-0040. The new design uses wordpress.create_sso_file
	// per login instead of a persistent must-use plugin per install.)
}

// wordpressInstallResp is the output shape for wordpress.install.
type wordpressInstallResp struct {
	Version string `json:"version"` // what wp-cli actually installed
}

// validateDocrootPath ensures the docroot is within /home/<osuser>/domains/
// wordpressVersionRe validates the requested core version: "latest" or a
// numeric X / X.Y / X.Y.Z (JAB-180). Anything else is rejected so the value
// can't smuggle extra wp-cli args or shell metacharacters into the download.
var wordpressVersionRe = regexp.MustCompile(`^(latest|[0-9]+(\.[0-9]+){0,2})$`)

// wordpressLocaleRe validates a WordPress locale before it is passed to wp-cli
// (as a positional arg to `wp language core install` / `wp site
// switch-language`). It MUST start with a letter — so a value can never begin
// with "-" and smuggle a wp-cli flag (e.g. --require=<php>) — and allows only
// letters, digits and underscores, which covers every real WP locale shape
// (en_US, he_IL, pt_BR, es_419, de_DE_formal, ckb, …) without permitting
// spaces, "=", or shell metacharacters.
var wordpressLocaleRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{1,31}$`)

func validateDocrootPath(osUser, docroot string) error {
	allowedPrefix := filepath.Join("/home", osUser, "domains")
	absDocroot, err := filepath.Abs(docroot)
	if err != nil {
		return fmt.Errorf("failed to resolve docroot path: %v", err)
	}
	// Ensure absDocroot is under allowedPrefix
	relPath, err := filepath.Rel(allowedPrefix, absDocroot)
	if err != nil {
		return fmt.Errorf("docroot not in allowed path: %v", err)
	}
	// Check for path traversal (relPath containing ..)
	if strings.HasPrefix(relPath, "..") || strings.HasPrefix(relPath, "/") {
		return fmt.Errorf("docroot path traversal detected")
	}
	return nil
}

// buildSystemdRunCmd wraps a command in systemd-run for the given user/slice.
//
// `--quiet` suppresses systemd-run's own "Running as unit: ..." chatter
// on stderr — when callers pipe CombinedOutput into a downstream
// command (e.g. `find ... | xargs php`), that chatter contaminates
// the path. It also makes failure-error messages 90% shorter so
// LastError stays readable at the column's 1024-byte cap.
func buildSystemdRunCmd(ctx context.Context, osUser string, args ...string) *exec.Cmd {
	cmdArgs := []string{
		"systemd-run",
		"--quiet",
		"--uid=" + osUser,
		"--gid=" + osUser,
		"--slice=jabali-user-" + osUser + ".slice",
		// Pin PATH inside the transient unit. systemd-run does NOT
		// inherit the agent's PATH; the manager default can omit
		// /usr/local/bin on minimal builds, so a bare `wp` (symlink
		// at /usr/local/bin/wp) intermittently failed with
		// "Failed to find executable wp: No such file or directory".
		// The explicit PATH also lets wp-cli's #!/usr/bin/env php
		// shebang resolve the php alternative.
		"--setenv=PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"--pipe",
		"--wait",
		"--collect",
	}
	// Resolve args[0] to an absolute path from the agent's own PATH
	// (agent runs as root with the full PATH) so the transient unit
	// never depends on its own PATH for the primary binary. Bare-name
	// fallback + caller-supplied absolute paths pass straight through.
	if len(args) > 0 && !filepath.IsAbs(args[0]) {
		if resolved, lpErr := exec.LookPath(args[0]); lpErr == nil {
			args = append([]string{resolved}, args[1:]...)
		}
	}
	// Name the unit after the binary only. Without --description the unit's
	// Description, and the journal's "Started run-uN.service - …" line, is
	// the whole command line. A command line is no place for a secret either
	// way (see php_script_run.go).
	desc := "jabali-agent task"
	for _, a := range args {
		// Skip systemd-run options a caller put first (--working-directory=…).
		if !strings.HasPrefix(a, "-") {
			desc += ": " + filepath.Base(a)
			break
		}
	}
	cmdArgs = append(cmdArgs, "--description="+desc)
	cmdArgs = append(cmdArgs, args...)
	return execCommandContext(ctx, cmdArgs[0], cmdArgs[1:]...)
}

// removePlaceholderIndex deletes index.html at the install root if present.
// domain.create writes a "this domain is provisioned" placeholder there;
// nginx's `index index.html index.php` directive serves it before WP's
// index.php, so it must go before the install completes — otherwise the
// browser keeps seeing the placeholder until the user manually removes it.
//
// Safe to call unconditionally: the install API rejects re-installs (DB
// idempotency check) so the only index.html the user could lose here is
// either the placeholder or a hand-uploaded file the user is intentionally
// replacing by clicking "Install WordPress" on this domain.
// assertSafeInstallRoot refuses root-side operations on an app install root
// that is a symlink or a non-directory (GH #457). The attack: a tenant
// pre-creates <docroot>/<subdir> as a symlink before clicking install, so a
// later root-side `chown -R` / `rm -rf` / chmod dereferences it into a
// directory the tenant does not own (privilege escalation / destruction).
// Lstat (no-follow) detects the planted symlink; a not-yet-existing root is
// fine (it will be created as a real dir). Shared by every app installer via
// removePlaceholderIndex + normalizePermsToWwwData.
func assertSafeInstallRoot(installPath string) error {
	fi, err := os.Lstat(installPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat install root %s: %w", installPath, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing install: root %s is a symlink", installPath)
	}
	if !fi.IsDir() {
		return fmt.Errorf("refusing install: root %s is not a directory", installPath)
	}
	return nil
}

func removePlaceholderIndex(ctx context.Context, installPath string) {
	if err := assertSafeInstallRoot(installPath); err != nil {
		return // never rm through a planted symlink (#457)
	}
	_ = execCommandContext(ctx, "rm", "-f", filepath.Join(installPath, "index.html")).Run()
}

// normalizePermsToWwwData makes the WP tree match the project's ownership
// convention used by domain.create: owner=<user>, group=www-data,
// dirs 2750 (setgid), files 0640. nginx (in the www-data group) traverses via
// group bits; FPM (running AS the user) writes via owner bits. The setgid bit
// is load-bearing: it forces every file/dir the tenant later creates inside the
// tree to group www-data, so nginx keeps read access to uploads/plugins without
// the tenant being in www-data. A plain 0750 strips that, and new uploads land
// group <user> -> nginx 403 (repair "docroot-www-data-group" flags exactly this).
func normalizePermsToWwwData(ctx context.Context, installPath, osUser string) error {
	// Fail closed before any root-side chown/chmod if the root was swapped for
	// a symlink (#457) — chown -R would otherwise follow it off-tree.
	if err := assertSafeInstallRoot(installPath); err != nil {
		return err
	}
	if err := execCommandContext(ctx, "chown", "-R", osUser+":www-data", installPath).Run(); err != nil {
		return fmt.Errorf("chown -R %s:www-data %s: %w", osUser, installPath, err)
	}
	if err := execCommandContext(ctx, "find", installPath, "-type", "d", "-exec", "chmod", "2750", "{}", "+").Run(); err != nil {
		return fmt.Errorf("chmod dirs 2750 under %s: %w", installPath, err)
	}
	if err := execCommandContext(ctx, "find", installPath, "-type", "f", "-exec", "chmod", "0640", "{}", "+").Run(); err != nil {
		return fmt.Errorf("chmod files 0640 under %s: %w", installPath, err)
	}
	// #430 interim: wp-config.php / .env hold DB + cache creds; keep them
	// owner-only so another tenant's un-sandboxed cron-php can't read them across
	// the shared www-data group.
	hardenSensitiveFilesInScope(osUser, installPath)
	return nil
}

func wordpressInstallHandler(ctx context.Context, params json.RawMessage) (any, error) {
	var req wordpressInstallReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: fmt.Sprintf("failed to parse params: %v", err),
		}
	}

	// Validate required fields
	if req.OSUser == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "os_user is required",
		}
	}
	if req.Docroot == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "docroot is required",
		}
	}
	if req.DBName == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "db_name is required",
		}
	}
	if req.DBUser == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "db_user is required",
		}
	}
	if req.DBPassword == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "db_password is required",
		}
	}
	if req.DBHost == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "db_host is required",
		}
	}
	if req.SiteURL == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "site_url is required",
		}
	}
	if req.AdminUser == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "admin_user is required",
		}
	}
	if req.AdminPass == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "admin_pass is required",
		}
	}
	if req.AdminEmail == "" {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: "admin_email is required",
		}
	}

	// Default locale if not provided
	if req.Locale == "" {
		req.Locale = "en_US"
	}
	// Validate before the locale reaches wp-cli as a positional arg (Step 3c),
	// so a crafted value can't smuggle a flag / metacharacters.
	if !wordpressLocaleRe.MatchString(req.Locale) {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: fmt.Sprintf("invalid locale %q (want a code like en_US or he_IL)", req.Locale),
		}
	}

	// Default to latest stable (JAB-180); validate before it reaches wp-cli.
	if req.Version == "" {
		req.Version = "latest"
	}
	if !wordpressVersionRe.MatchString(req.Version) {
		return nil, &agentwire.AgentError{
			Code:    agentwire.CodeInvalidArgument,
			Message: fmt.Sprintf("invalid version %q (want \"latest\" or a number like 6.7.1)", req.Version),
		}
	}

	// Only the staged flow may write WordPress files. The browser has no
	// control over this location, and direct RPC callers face the same gate.
	if req.Subdirectory != wordpressNewSlot || req.UseWWW {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: "WordPress requires a new /wordpress directory"}
	}

	stage, err := prepareWordPressStage(req.OSUser, req.Docroot, req.SiteURL)
	if err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: "WordPress destination unavailable"}
	}
	defer stage.close()

	// Reuse the native WordPress workflow on the staged tree. Every command
	// writing tenant files runs as the tenant. Passwords are sent on stdin;
	// subprocess output is discarded so failures cannot log credentials.
	wp := func(secret string, args ...string) (string, error) {
		command := []string{"wp", "--path=" + stage.path, "--skip-packages", "--skip-plugins", "--skip-themes"}
		cmd := buildSystemdRunCmd(ctx, req.OSUser, append(command, args...)...)
		if secret != "" {
			cmd.Stdin = strings.NewReader(secret + "\n")
		}
		out, err := cmd.Output()
		if err != nil {
			return "", &agentwire.AgentError{Code: agentwire.CodeInternal, Message: "WordPress " + strings.Join(args[:2], " ") + " failed"}
		}
		return strings.TrimSpace(string(out)), nil
	}
	// WP-CLI 2.12 uses PHP PharData for the default tarball, which can
	// truncate PAX filenames. The same official release is available as ZIP.
	archive := "https://wordpress.org/latest.zip"
	if req.Version != "latest" {
		archive = "https://wordpress.org/wordpress-" + req.Version + ".zip"
	}
	if _, err := wp("", "core", "download", archive); err != nil {
		return nil, err
	}
	if _, err := wp("", "core", "verify-checksums", "--locale=en_US"); err != nil {
		return nil, err
	}
	if _, err := wp(req.DBPassword, "config", "create", "--dbname="+req.DBName, "--dbuser="+req.DBUser,
		"--dbhost="+req.DBHost, "--dbcharset=utf8mb4", "--dbcollate=utf8mb4_unicode_ci", "--skip-check", "--prompt=dbpass"); err != nil {
		return nil, err
	}
	if err := buildSystemdRunCmd(ctx, req.OSUser, "chmod", "0600", filepath.Join(stage.path, "wp-config.php")).Run(); err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInternal, Message: "WordPress config permissions failed"}
	}
	if _, err := wp(req.AdminPass, "core", "install", "--url="+req.SiteURL, "--title="+req.SiteTitle,
		"--admin_user="+req.AdminUser, "--admin_email="+req.AdminEmail, "--skip-email", "--prompt=admin_password"); err != nil {
		return nil, err
	}
	if _, err := wp("", "rewrite", "structure", "/%postname%/"); err != nil {
		return nil, err
	}
	if req.Locale != "en_US" {
		if _, err := wp("", "language", "core", "install", req.Locale); err != nil {
			return nil, err
		}
		if _, err := wp("", "site", "switch-language", req.Locale); err != nil {
			return nil, err
		}
	}
	if _, err := wp("", "core", "is-installed"); err != nil {
		return nil, err
	}
	version, err := wp("", "core", "version")
	if err != nil || !wordpressVersionRe.MatchString(version) || version == "latest" {
		return nil, &agentwire.AgentError{Code: agentwire.CodeInternal, Message: "WordPress installed version unavailable"}
	}
	if err := stage.publish(ctx); err != nil {
		return nil, &agentwire.AgentError{Code: agentwire.CodeFailedPrecondition, Message: "WordPress publication requires review"}
	}
	return wordpressInstallResp{Version: version}, nil
}

func init() {
	Default.Register("wordpress.install_preflight", wordpressInstallPreflight)
	// Legacy command — still registered so any straggler caller keeps
	// working through the M19 release window. M19.1 deletes this line.
	Default.Register("wordpress.install", wordpressInstallHandler)
	// M19 dispatch table: lets the panel call app.install with
	// app_type="wordpress" (see panel-agent/internal/commands/app_dispatch.go).
	RegisterAppInstaller("wordpress", wordpressInstallHandler)
}

// truncateStr trims s to at most n runes, appending "…" when truncated.
// Used to keep error messages small enough to fit in panel_api log
// fields and DB columns.
func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
