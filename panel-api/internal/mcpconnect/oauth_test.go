package mcpconnect

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func newOAuthFixture(t *testing.T) (*OAuth, *gin.Engine, *miniredis.Miniredis) {
	t.Helper()
	r := miniredis.RunT(t)
	store := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = store.Close() })
	o := NewOAuth("https://panel.example", store)
	g := gin.New()
	o.RegisterPublic(g)
	o.RegisterConsent(g.Group("/api/v1"), func(c *gin.Context) (string, bool) {
		subject := c.GetHeader("X-Test-Subject")
		return subject, subject != ""
	})
	return o, g, r
}

func oauthFixtureCall(g *gin.Engine, method, path, contentType, body, subject string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Test-Subject", subject)
	res := httptest.NewRecorder()
	g.ServeHTTP(res, req)
	return res
}

func oauthTestString(t *testing.T, res *httptest.ResponseRecorder, status int, field string) string {
	t.Helper()
	if res.Code != status {
		t.Fatalf("HTTP %d, want %d (%s)", res.Code, status, res.Body.String())
	}
	var obj map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &obj); err != nil {
		t.Fatal(err)
	}
	value, ok := obj[field].(string)
	if !ok || value == "" {
		t.Fatalf("missing string field %q", field)
	}
	return value
}

func oauthFixtureAuth(t *testing.T, g *gin.Engine, redirect string) (url.Values, string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"client_name": "Codex", "redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := oauthFixtureCall(g, http.MethodPost, oauthRegister, "application/json", string(body), "")
	clientID := oauthTestString(t, client, 201, "client_id")
	var registration struct {
		Grants []string `json:"grant_types"`
	}
	if json.Unmarshal(client.Body.Bytes(), &registration) != nil ||
		len(registration.Grants) != 1 || registration.Grants[0] != "authorization_code" {
		t.Fatal("registration did not narrow the requested grants to authorization_code")
	}
	verifier := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifier))
	return url.Values{
		"client_id": {clientID}, "redirect_uri": {redirect},
		"state": {"client-state"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
		"scope": {oauthScope}, "response_type": {"code"}, "code_challenge_method": {"S256"},
		"resource": {"https://panel.example/mcp"},
	}, verifier
}

func TestOAuthBrowserGrant(t *testing.T) {
	o, g, _ := newOAuthFixture(t)
	query, verifier := oauthFixtureAuth(t, g, "http://127.0.0.1:35000/callback/fixture")
	query.Set("redirect_uri", "http://127.0.0.1:37000/callback/fixture")
	res := oauthFixtureCall(g, http.MethodGet, oauthAuthorize+"?"+query.Encode(), "", "", "")
	if res.Code != http.StatusFound || !strings.HasPrefix(res.Header().Get("Location"), "/mcp-connect?") {
		t.Fatal("authorize did not redirect to the local consent page")
	}

	consent := oauthFixtureCall(g, http.MethodGet, "/api/v1/mcp-connect/request?"+query.Encode(), "", "", "owner-a")
	ticket := oauthTestString(t, consent, 200, "ticket")
	decision := `{"allow":true,"ticket":"` + ticket + `"}`
	other := oauthFixtureCall(g, http.MethodPost, "/api/v1/mcp-connect/decision", "application/json", decision, "owner-b")
	if other.Code != http.StatusBadRequest {
		t.Fatal("another subject approved an authorization")
	}
	approved := oauthFixtureCall(g, http.MethodPost, "/api/v1/mcp-connect/decision", "application/json", decision, "owner-a")
	redirect, err := url.Parse(oauthTestString(t, approved, 200, "redirect_url"))
	if err != nil || redirect.Host != "127.0.0.1:37000" || redirect.Path != "/callback/fixture" ||
		redirect.Query().Get("state") != "client-state" || redirect.Query().Get("iss") != o.issuer {
		t.Fatal("authorization callback lost its binding")
	}
	reusedTicket := oauthFixtureCall(g, http.MethodPost, "/api/v1/mcp-connect/decision", "application/json", decision, "owner-a")
	if reusedTicket.Code != http.StatusBadRequest {
		t.Fatal("authorized twice with one ticket")
	}

	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {redirect.Query().Get("code")},
		"client_id": {query.Get("client_id")}, "redirect_uri": {query.Get("redirect_uri")},
		"code_verifier": {strings.Repeat("b", 43)}, "resource": {o.resource},
	}
	rejected := oauthFixtureCall(g, http.MethodPost, oauthToken, "application/x-www-form-urlencoded", form.Encode(), "")
	if rejected.Code != http.StatusBadRequest {
		t.Fatal("accepted invalid PKCE verifier")
	}

	form.Set("code_verifier", verifier)
	var attempts [2]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() {
			attempts[i] = oauthFixtureCall(g, http.MethodPost, oauthToken, "application/x-www-form-urlencoded", form.Encode(), "")
		})
	}
	wg.Wait()
	if attempts[0].Code == http.StatusOK {
		attempts[0], attempts[1] = attempts[1], attempts[0]
	}
	if attempts[0].Code != http.StatusBadRequest {
		t.Fatal("authorization code was redeemable more than once")
	}
	token := oauthTestString(t, attempts[1], http.StatusOK, "access_token")
	if subject, ok := o.Lookup(context.Background(), token); !ok || subject != "owner-a" {
		t.Fatal("token did not authorize only its consent owner")
	}
	otherRevoked := oauthFixtureCall(g, http.MethodPost, "/api/v1/mcp-connect/revoke", "", "", "owner-b")
	if _, ok := o.Lookup(context.Background(), token); otherRevoked.Code != http.StatusOK || !ok {
		t.Fatal("revoking another subject affected the owner token")
	}
	revoked := oauthFixtureCall(g, http.MethodPost, "/api/v1/mcp-connect/revoke", "", "", "owner-a")
	if _, ok := o.Lookup(context.Background(), token); revoked.Code != http.StatusOK || ok {
		t.Fatal("owner revocation did not invalidate the token")
	}
}

func TestOAuthRejectsForeignRedirectAndAudience(t *testing.T) {
	_, g, _ := newOAuthFixture(t)
	handler := func(uri string) *httptest.ResponseRecorder {
		return oauthFixtureCall(g, http.MethodPost, oauthRegister, "application/json", `{"redirect_uris":["`+uri+`"]}`, "")
	}
	for _, invalid := range []string{
		"https://example.com/callback", "http://localhost.evil.example:3000/callback",
		"http://127.0.0.1:3000/callback#",
		"http://127.0.0.1:3000/%63allback",
	} {
		if res := handler(invalid); res.Code != http.StatusBadRequest {
			t.Errorf("registered non-native callback %q", invalid)
		}
	}
	query, _ := oauthFixtureAuth(t, g, "http://127.0.0.1:35000/callback/fixture")
	for _, callback := range []string{
		"http://localhost:35000/callback/fixture", "http://127.0.0.1:35000/callback/other",
	} {
		query.Set("redirect_uri", callback)
		res := oauthFixtureCall(g, http.MethodGet, oauthAuthorize+"?"+query.Encode(), "", "", "")
		if res.Code != http.StatusBadRequest || res.Header().Get("Location") != "" {
			t.Errorf("unexpected redirect for %q", callback)
		}
	}
	query.Set("redirect_uri", "http://127.0.0.1:35000/callback/fixture")
	query.Set("resource", "https://wrong.example/mcp")
	res := oauthFixtureCall(g, http.MethodGet, oauthAuthorize+"?"+query.Encode(), "", "", "")
	if res.Code != http.StatusBadRequest {
		t.Fatal("accepted a foreign resource audience")
	}
}

func TestOAuthAccessExpires(t *testing.T) {
	o, _, mini := newOAuthFixture(t)
	ctx := context.Background()
	version, err := o.currentVersion(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	token, err := o.issue(ctx, "access", oauthAccess{"owner", version}, oauthAccessTTL)
	if err != nil {
		t.Fatal(err)
	}
	mini.FastForward(oauthAccessTTL + time.Second)
	if _, ok := o.Lookup(ctx, token); ok {
		t.Fatal("accepted an expired token")
	}
}
