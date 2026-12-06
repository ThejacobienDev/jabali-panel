package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
)

type generatedRotationUsers struct {
	*ownerDBUsers
	finds      int
	onFind     func(int)
	onHash     func()
	failHash   bool
	ignoreHash bool
}

func (r *generatedRotationUsers) FindByID(context.Context, string) (*models.DatabaseUser, error) {
	r.finds++
	if r.onFind != nil {
		r.onFind(r.finds)
	}
	row := *r.row
	return &row, nil
}
func (r *generatedRotationUsers) ListByUserID(context.Context, string, repository.ListOptions) ([]models.DatabaseUser, int64, error) {
	return []models.DatabaseUser{*r.row}, 1, nil
}
func (r *generatedRotationUsers) UpdatePasswordHash(_ context.Context, id, hash string) error {
	if r.failHash {
		return errors.New("synthetic persistence failure")
	}
	r.rotated = id
	if !r.ignoreHash {
		r.row.PasswordHash = hash
	}
	if r.onHash != nil {
		r.onHash()
	}
	return nil
}

type generatedRotationGrants struct{ ownerGrants }

func (generatedRotationGrants) ListByDatabaseUserIDs(context.Context, []string) ([]models.DatabaseUserGrant, error) {
	return nil, nil
}

type generatedRotationAgent struct {
	calls    int
	password string
	ack      json.RawMessage
	err      error
	onCall   func()
}

func (a *generatedRotationAgent) Call(_ context.Context, command string, input any) (json.RawMessage, error) {
	a.calls++
	params := input.(map[string]any)
	if command != "db_user.rotate_password" || params["db_user_name"] != "alice_app" {
		return nil, errors.New("unexpected native rotation command")
	}
	a.password, _ = params["new_password"].(string)
	if a.onCall != nil {
		a.onCall()
	}
	return a.ack, a.err
}

func generatedRotationFixture() (*databaseUserHandler, *generatedRotationUsers, *generatedRotationAgent, *models.User) {
	username := "alice"
	owner := &models.User{ID: "u1", Username: &username}
	rows := &generatedRotationUsers{ownerDBUsers: &ownerDBUsers{
		rows: map[string]int64{"mariadb|alice_app": 1},
		row:  &models.DatabaseUser{ID: "du1", UserID: "u1", Username: "alice_app", Engine: "mariadb"},
	}}
	agent := &generatedRotationAgent{ack: json.RawMessage(`{"ok":true}`)}
	handler := &databaseUserHandler{cfg: DatabaseUserHandlerConfig{
		Users: &quotaUsers{u: owner}, DatabaseUsers: rows, DatabaseGrants: generatedRotationGrants{}, Agent: agent,
	}}
	return handler, rows, agent, owner
}

const generatedRotationBody = `{"mode":"generated-v1","expected_username":"alice_app","expected_engine":"mariadb"}`

func TestDatabaseUserGeneratedRotationAppliesAndReturnsOnlyGeneratedCredential(t *testing.T) {
	h, rows, agent, _ := generatedRotationFixture()
	w := ownerRequest(http.MethodPost, "/api/v1/database-users/du1/rotate-password", generatedRotationBody, h.rotatePassword)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("rotation status = %d", w.Code)
	}
	var result struct {
		Contract string `json:"contract"`
		Applied  bool   `json:"applied"`
		ID       string `json:"id"`
		UserID   string `json:"user_id"`
		Username string `json:"username"`
		Engine   string `json:"engine"`
		Password string `json:"password"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Contract != "generated-v1" || !result.Applied ||
		result.ID != "du1" || result.UserID != "u1" || result.Username != "alice_app" || result.Engine != "mariadb" ||
		len(result.Password) < 12 || result.Password != agent.password || agent.calls != 1 || rows.rotated != "du1" ||
		bcrypt.CompareHashAndPassword([]byte(rows.row.PasswordHash), []byte(result.Password)) != nil {
		t.Fatal("generated ACK, native password, or stored hash did not agree")
	}
}

func TestDatabaseUserGeneratedRotationCapabilityRequiresAgent(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		h, _, _, _ := generatedRotationFixture()
		if !enabled {
			h.cfg.Agent = nil
		}
		w := ownerRequest(http.MethodGet, "/api/v1/database-users", "", h.list)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"password_rotation_contract":"generated-v1"`) != enabled {
			t.Fatal("rotation capability does not match availability")
		}
		if strings.Contains(w.Body.String(), "password_hash") {
			t.Fatal("inventory exposed a hash")
		}
	}
}

func TestDatabaseUserGeneratedRotationPreservesLegacyCallersAndWriteScope(t *testing.T) {
	h, _, agent, _ := generatedRotationFixture()
	agent.ack = json.RawMessage(`{}`) // The legacy contract did not inspect the ACK payload.
	w := ownerRequest(http.MethodPost, "/api/v1/database-users/du1/rotate-password", `{"new_password":"legacy-placeholder-only"}`, h.rotatePassword)
	var response map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response) != 1 ||
		response["password"] != agent.password || response["password"] == "legacy-placeholder-only" || agent.calls != 1 {
		t.Fatal("legacy generated-password behavior changed")
	}
	if scope, ok := resolveUserScope(http.MethodPost, "/api/v1/database-users/:id/rotate-password"); !ok || scope != "write:databases" {
		t.Fatal("rotation must use the existing native write:databases scope")
	}
}

func TestDatabaseUserGeneratedRotationRejectsBeforeDispatch(t *testing.T) {
	cases := []struct {
		name   string
		change func(*generatedRotationUsers, *models.User)
		body   string
	}{
		{"wrong name", nil, strings.Replace(generatedRotationBody, "alice_app", "alice_other", 1)},
		{"postgres", nil, strings.Replace(generatedRotationBody, "mariadb", "postgres", 1)},
		{"missing contract", nil, `{}`},
		{"client password", nil, strings.TrimSuffix(generatedRotationBody, "}") + `,"new_password":"Synthetic-Password-Only"}`},
		{"empty client password", nil, strings.TrimSuffix(generatedRotationBody, "}") + `,"new_password":""}`},
		{"unexpected generated field", nil, strings.TrimSuffix(generatedRotationBody, "}") + `,"unapproved":true}`},
		{"foreign owner", func(r *generatedRotationUsers, _ *models.User) { r.row.UserID = "another-owner" }, ""},
		{"shared native account", func(r *generatedRotationUsers, _ *models.User) { r.rows["mariadb|alice_app"] = 2 }, ""},
		{"suspended", func(_ *generatedRotationUsers, owner *models.User) { owner.Suspended = true }, ""},
		{"ownership changed during final read", func(r *generatedRotationUsers, _ *models.User) {
			r.onFind = func(n int) {
				if n == 2 {
					r.row.UserID = "another-owner"
				}
			}
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, rows, agent, owner := generatedRotationFixture()
			if c.change != nil {
				c.change(rows, owner)
			}
			body := c.body
			if body == "" {
				body = generatedRotationBody
			}
			w := ownerRequest(http.MethodPost, "/api/v1/database-users/du1/rotate-password", body, h.rotatePassword)
			if w.Code < 400 || agent.calls != 0 || rows.rotated != "" || strings.Contains(w.Body.String(), `"password":`) {
				t.Fatalf("preflight did not fail closed: HTTP %d, calls %d", w.Code, agent.calls)
			}
		})
	}
}

func TestDatabaseUserGeneratedRotationWithholdsUnconfirmedCredential(t *testing.T) {
	cases := []struct {
		name   string
		change func(*generatedRotationUsers, *generatedRotationAgent, *models.User)
	}{
		{"lost agent ACK", func(_ *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.err = errors.New("synthetic ACK loss")
		}},
		{"missing agent ACK", func(_ *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.ack = json.RawMessage(`{}`)
		}},
		{"false agent ACK", func(_ *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.ack = json.RawMessage(`{"ok":false}`)
		}},
		{"malformed agent ACK", func(_ *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.ack = json.RawMessage(`{"ok":"true"}`)
		}},
		{"hash save failed", func(r *generatedRotationUsers, _ *generatedRotationAgent, _ *models.User) { r.failHash = true }},
		{"hash readback mismatch", func(r *generatedRotationUsers, _ *generatedRotationAgent, _ *models.User) { r.ignoreHash = true }},
		{"owner changed during agent", func(r *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.onCall = func() { r.row.UserID = "other-owner" }
		}},
		{"shared during agent", func(r *generatedRotationUsers, a *generatedRotationAgent, _ *models.User) {
			a.onCall = func() { r.rows["mariadb|alice_app"] = 2 }
		}},
		{"suspended during agent", func(_ *generatedRotationUsers, a *generatedRotationAgent, owner *models.User) {
			a.onCall = func() { owner.Suspended = true }
		}},
		{"owner changed during hash save", func(r *generatedRotationUsers, _ *generatedRotationAgent, _ *models.User) {
			r.onHash = func() { r.row.UserID = "other-owner" }
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, rows, agent, owner := generatedRotationFixture()
			c.change(rows, agent, owner)
			w := ownerRequest(http.MethodPost, "/api/v1/database-users/du1/rotate-password", generatedRotationBody, h.rotatePassword)
			if w.Code < 400 || agent.calls != 1 || strings.Contains(w.Body.String(), `"password":`) {
				t.Fatalf("uncertain rotation must not disclose credentials: HTTP %d, calls %d", w.Code, agent.calls)
			}
		})
	}
}
