//go:build linux

package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagedWordPressMagicLinkConsumption(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("PHP unavailable")
	}
	for _, tc := range []struct {
		name         string
		admin        bool
		refuseUnlink bool
		signedIn     bool
	}{
		{"consume-before-cookie", true, false, true},
		{"no-fallback-account", false, false, false},
		{"no-cookie-on-filesystem-failure", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), wordpressNewSlot)
			if err := os.Mkdir(root, 0750); err != nil {
				t.Fatal(err)
			}
			loader := filepath.Join(root, "wp-load.php")
			admin := "false"
			if tc.admin {
				admin = "(object)['ID' => 123]"
			}
			stub := `<?php
function get_user_by($field,$value) { return ` + admin + `; }
function user_can($user,$perm) { return $user->ID === 123; }
class WP_User_Query { public function __construct($args) { echo 'fallback-used'; } }
function wp_set_current_user($id) {}
function wp_set_auth_cookie($id,$remember,$secure) { echo 'issued-cookie-'.($id === 123 ? 'assigned' : 'other'); }
function is_ssl() { return true; }
function admin_url() { return '/wordpress/wp-admin/'; }
function wp_safe_redirect($url) {}
`
			if err := os.WriteFile(loader, []byte(stub), 0600); err != nil {
				t.Fatal(err)
			}
			body, err := RenderWordPressSSOTemplate(validNonce, loader, validULID, "admin")
			if err != nil {
				t.Fatal(err)
			}
			if tc.refuseUnlink {
				body = strings.Replace(body, "!@unlink(__FILE__)", "true", 1)
			}
			entry := filepath.Join(root, "sso-test.php")
			if err := os.WriteFile(entry, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			output, err := exec.Command(php, entry).Output()
			if err != nil {
				t.Fatal(err)
			}
			if string(output) == "issued-cookie-assigned" != tc.signedIn || strings.Contains(string(output), "fallback") {
				t.Fatalf("unexpected cookie behavior: %q", output)
			}
			if tc.signedIn {
				if _, err := os.Lstat(entry); !os.IsNotExist(err) {
					t.Fatalf("entry was not consumed: %v", err)
				}
			}
		})
	}
}
