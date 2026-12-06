package userops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/kratosclient"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/repository"
)

type strictTrackedUsers struct {
	*adoptUsers
	deletedID string
}

func TestCreate_RequiredDependenciesMissingBeforeWrite(t *testing.T) {
	var typedNil *syncAgent
	for _, tc := range []struct {
		name   string
		kratos *kratosclient.Client
		agent  AgentCaller
	}{
		{"both absent", nil, nil},
		{"kratos absent", nil, &syncAgent{}},
		{"agent absent", kratosclient.NewClient("http://127.0.0.1:1", "http://127.0.0.1:1"), nil},
		{"typed nil agent", kratosclient.NewClient("http://127.0.0.1:1", "http://127.0.0.1:1"), typedNil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := &createUsers{}
			name := "buyer"
			_, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4, KratosClient: tc.kratos, Agent: tc.agent}, CreateInput{
				Username: &name, Password: "Str0ng-pass-1", RequireProvisionDependencies: true,
			})
			if !errors.Is(err, ErrDeps) || users.created != nil {
				t.Fatalf("expected dependency error before write: err=%v created=%v", err, users.created != nil)
			}
		})
	}
}

func (u *strictTrackedUsers) Delete(ctx context.Context, id string) error {
	u.deletedID = id
	return u.adoptUsers.Delete(ctx, id)
}

// The server emulates a pre-existing Kratos identity, either orphaned or
// already linked. Neither password updates nor deletion is ever permitted.
func TestCreate_RejectExistingIdentityDoesNotMutateIt(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(map[bool]string{false: "orphan", true: "linked"}[linked], func(t *testing.T) {
			var mu sync.Mutex
			var changes []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/admin/identities":
					w.WriteHeader(http.StatusConflict)
				case r.Method == http.MethodGet && r.URL.Path == "/admin/identities":
					_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "existing-1", "traits": map[string]any{"email": "carol@example.com"}}})
				default:
					mu.Lock()
					changes = append(changes, r.Method+" "+r.URL.Path)
					mu.Unlock()
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer srv.Close()
			users := &strictTrackedUsers{adoptUsers: &adoptUsers{}}
			if linked {
				users.owners = map[string]*models.User{"existing-1": {ID: "other"}}
			}
			name := "carol"
			_, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4,
				KratosClient: kratosclient.NewClient(srv.URL, srv.URL)}, CreateInput{
				Email: "carol@example.com", Password: "Str0ng-pass-1", Username: &name,
				IsAdmin: true, RejectExistingIdentity: true,
			})
			if !errors.Is(err, ErrIdentityTaken) {
				t.Fatalf("want identity conflict, got %v", err)
			}
			if !users.deleted || users.linked != "" || users.created == nil || users.deletedID != users.created.ID {
				t.Fatalf("rollback=%v linked=%q", users.deleted, users.linked)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(changes) != 0 {
				t.Fatalf("existing identity was modified: %v", changes)
			}
		})
	}
}

type failedStrictRollback struct{ *adoptUsers }

func (f *failedStrictRollback) Delete(context.Context, string) error {
	return errors.New("database unavailable")
}

type strictUIDUsers struct {
	*adoptUsers
	updateFailure bool
	updateCalls   int
}

func (u *strictUIDUsers) Update(_ context.Context, _ *models.User) error {
	u.updateCalls++
	if u.updateFailure {
		return errors.New("synthetic database update failed")
	}
	return nil
}

type strictUIDAgent struct {
	response json.RawMessage
	reloaded chan struct{}
}

func (a *strictUIDAgent) Call(_ context.Context, method string, _ any) (json.RawMessage, error) {
	if method == "user.create" {
		return a.response, nil
	}
	if method == "security.malware.monitor.reload" && a.reloaded != nil {
		a.reloaded <- struct{}{}
	}
	return json.RawMessage(`{}`), nil
}

func TestCreate_StrictProvisionUIDPartialRetainsUser(t *testing.T) {
	for _, tc := range []struct {
		name, reply                string
		updateFailure, wantWarning bool
		wantUpdates                int
	}{
		{"malformed", `broken`, false, true, 0}, {"missing", `{}`, false, true, 0},
		{"zero", `{"uid":0}`, false, true, 0}, {"negative", `{"uid":-1}`, false, true, 0},
		{"reserved", `{"uid":4294967295}`, false, true, 0}, {"overflow", `{"uid":4294967296}`, false, true, 0},
		{"database failure", `{"uid":1001}`, true, true, 1},
		{"success", `{"uid":1001}`, false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/admin/identities" {
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"id":"synthetic-identity"}`))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()
			users := &strictUIDUsers{adoptUsers: &adoptUsers{}, updateFailure: tc.updateFailure}
			name := "buyer"
			agent := &strictUIDAgent{response: json.RawMessage(tc.reply), reloaded: make(chan struct{}, 1)}
			res, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4,
				KratosClient: kratosclient.NewClient(srv.URL, srv.URL), Agent: agent}, CreateInput{
				Email: "a@example.com", Username: &name, Password: "Str0ng-pass-1",
				RejectExistingIdentity: true, RequireProvisionDependencies: true,
			})
			if err != nil || res == nil || res.User == nil || users.created == nil || users.deleted {
				t.Fatalf("created user must be retained: err=%v result=%v deleted=%v", err, res != nil, users.deleted)
			}
			if (res.ProvisionWarning != "") != tc.wantWarning || users.updateCalls != tc.wantUpdates {
				t.Fatalf("warning=%q updateCalls=%d", res.ProvisionWarning, users.updateCalls)
			}
			if tc.wantWarning && res.User.LinuxUID != nil {
				t.Fatal("partial result must not claim persisted UID")
			}
			if !tc.wantWarning && (res.User.LinuxUID == nil || *res.User.LinuxUID != 1001) {
				t.Fatal("valid UID not retained")
			}
			select {
			case <-agent.reloaded:
				if tc.wantWarning {
					t.Fatal("monitor reloaded after partial provisioning")
				}
			case <-time.After(100 * time.Millisecond):
				if !tc.wantWarning {
					t.Fatal("monitor did not reload after successful provisioning")
				}
			}
		})
	}
}

func TestCreate_NonStrictUIDFailureKeepsPreviousPolicy(t *testing.T) {
	users := &strictUIDUsers{adoptUsers: &adoptUsers{}, updateFailure: true}
	name := "buyer"
	agent := &strictUIDAgent{response: json.RawMessage(`{"uid":1001}`), reloaded: make(chan struct{}, 1)}
	res, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4,
		Agent: agent}, CreateInput{
		Username: &name, Password: "Str0ng-pass-1",
	})
	if err != nil || res == nil || res.ProvisionWarning != "" || users.updateCalls != 1 {
		t.Fatalf("non-strict policy changed: err=%v result=%v", err, res)
	}
	select {
	case <-agent.reloaded:
	case <-time.After(time.Second):
		t.Fatal("non-strict monitor reload policy changed")
	}
}

func TestCreate_RejectExistingIdentityRollbackFailureIsNotConflictSuccess(t *testing.T) {
	k := &fakeKratosAdmin{patches: map[string]string{}}
	srv := httptest.NewServer(k)
	defer srv.Close()
	users := &failedStrictRollback{&adoptUsers{}}
	name := "carol"
	_, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4,
		KratosClient: kratosclient.NewClient(srv.URL, srv.URL)}, CreateInput{
		Email: "carol@example.com", Password: "Str0ng-pass-1", Username: &name,
		IsAdmin: true, RejectExistingIdentity: true,
	})
	if !errors.Is(err, ErrInternal) || errors.Is(err, ErrIdentityTaken) {
		t.Fatalf("rollback failure must signal internal error, got %v", err)
	}
	if len(k.patches) != 0 || users.linked != "" {
		t.Fatal("existing identity was changed")
	}
}

// Simulates the unique username index atomically. This is a behavioural
// concurrency test, not evidence that a particular MariaDB installation has
// the index or that distinct databases coordinate safely.
type atomicUsernameUsers struct {
	repository.UserRepository
	mu   sync.Mutex
	seen map[string]bool
}

func (f *atomicUsernameUsers) Create(_ context.Context, u *models.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen[*u.Username] {
		return repository.ErrConflict
	}
	f.seen[*u.Username] = true
	return nil
}

func TestCreate_ConcurrentUsernameConflictHasOneWinner(t *testing.T) {
	users := &atomicUsernameUsers{seen: map[string]bool{}}
	const n = 12
	results := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			name := "sameuser"
			_, err := Create(context.Background(), Deps{Users: users, BcryptCost: 4}, CreateInput{
				Username: &name, Email: "a@example.com", Password: "Str0ng-pass-1", RejectExistingIdentity: true,
			})
			results <- err
		}()
	}
	close(start)
	winners, conflicts := 0, 0
	for i := 0; i < n; i++ {
		err := <-results
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrUsernameTaken):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if winners != 1 || conflicts != n-1 {
		t.Fatalf("winners=%d conflicts=%d", winners, conflicts)
	}
}
