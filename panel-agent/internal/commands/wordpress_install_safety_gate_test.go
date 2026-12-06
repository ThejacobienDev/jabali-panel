package commands

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/agentwire"
)

// The gate is before mkdir, rm, wp-cli, chmod and chown. It must reject even
// a syntactically valid request, without relying on filesystem checks.
func TestWordPressInstallSafetyGateNoCommands(t *testing.T) {
	previous := execCommandContext
	calls := 0
	execCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		calls++
		return exec.CommandContext(ctx, "this-command-must-never-execute")
	}
	t.Cleanup(func() { execCommandContext = previous })
	req := wordpressInstallReq{
		OSUser: "alice", Docroot: "/home/alice/domains/example.test/public_html",
		DBName: "test_db", DBUser: "test_user", DBPassword: "synthetic-password",
		DBHost: "localhost", SiteURL: "https://example.test", SiteTitle: "Test",
		AdminUser: "admin", AdminPass: "synthetic-password", AdminEmail: "a@example.test",
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = wordpressInstallHandler(context.Background(), data)
	var ae *agentwire.AgentError
	if !errors.As(err, &ae) || ae.Code != agentwire.CodeFailedPrecondition {
		t.Fatalf("expected fail-closed precondition, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("executed or constructed %d host commands", calls)
	}
}
