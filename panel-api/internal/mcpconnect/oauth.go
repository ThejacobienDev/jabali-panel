package mcpconnect

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	oauthScope      = "read:domains"
	oauthAuthorize  = "/mcp/oauth/authorize"
	oauthRegister   = "/mcp/oauth/register"
	oauthToken      = "/mcp/oauth/token"
	oauthTicketTTL  = 5 * time.Minute
	oauthCodeTTL    = 90 * time.Second
	oauthAccessTTL  = 30 * time.Minute
	oauthClientTTL  = 24 * time.Hour
	oauthVersionTTL = time.Hour
	oauthMaxBody    = 16 << 10
)

var (
	oauthOpaque   = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")
	oauthVerifier = regexp.MustCompile("^[A-Za-z0-9._~-]{43,128}$")
	oauthCallback = regexp.MustCompile("^/callback(/[A-Za-z0-9_-]{1,64})?$")
)

// OAuth provides native-client browser authorization for the read-only MCP
// resource. Tokens never enter the panel's personal-token namespace.
type OAuth struct {
	issuer   string
	resource string
	store    *redis.Client
	prefix   string
}

func NewOAuth(issuer string, store *redis.Client) *OAuth {
	issuer = strings.TrimSuffix(issuer, "/")
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Path != "" || parsed.ForceQuery ||
		parsed.RawQuery != "" || parsed.Fragment != "" || store == nil {
		return nil
	}
	// Redis grants panel-api access to keys in the jabali:* namespace.
	return &OAuth{issuer: issuer, resource: issuer + "/mcp", store: store, prefix: "jabali:yaseir:mcp:oauth:" + oauthHash(issuer) + ":"}
}

func (o *OAuth) RegisterPublic(g gin.IRoutes) {
	g.GET("/.well-known/oauth-authorization-server", o.metadata)
	g.GET(oauthAuthorize, o.authorize)
	g.POST(oauthRegister, o.register)
	g.POST(oauthToken, o.exchange)
}

// RegisterConsent expects the same-origin mutation guard and session
// authentication on its router group. Subject must reject act-as sessions.
func (o *OAuth) RegisterConsent(g gin.IRoutes, subject func(*gin.Context) (string, bool)) {
	g.GET("/mcp-connect/request", o.withSubject(subject, o.requestConsent))
	g.POST("/mcp-connect/decision", o.withSubject(subject, o.decide))
	g.POST("/mcp-connect/revoke", o.withSubject(subject, o.revoke))
}

func (o *OAuth) withSubject(subject func(*gin.Context) (string, bool), handle func(*gin.Context, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		oauthNoStore(c)
		id, ok := subject(c)
		if !ok || id == "" {
			oauthError(c, http.StatusForbidden, "access_denied")
			return
		}
		handle(c, id)
	}
}

func (o *OAuth) metadata(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                         o.issuer,
		"authorization_endpoint":                         o.issuer + oauthAuthorize,
		"registration_endpoint":                          o.issuer + oauthRegister,
		"token_endpoint":                                 o.issuer + oauthToken,
		"scopes_supported":                               []string{oauthScope},
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
	})
}

type oauthClient struct {
	Name      string   `json:"client_name"`
	Redirects []string `json:"redirect_uris"`
}

type oauthRegistration struct {
	oauthClient
	GrantTypes  []string `json:"grant_types"`
	Responses   []string `json:"response_types"`
	TokenMethod string   `json:"token_endpoint_auth_method"`
	Scope       string   `json:"scope"`
}

func (o *OAuth) register(c *gin.Context) {
	if !o.allow(c, "register", 20) {
		return
	}
	var req oauthRegistration
	if !oauthDecode(c, &req) || len(req.Redirects) == 0 || len(req.Redirects) > 4 {
		oauthError(c, http.StatusBadRequest, "invalid_client_metadata")
		return
	}
	for _, redirect := range req.Redirects {
		if _, valid := oauthLoopback(redirect); !valid {
			oauthError(c, http.StatusBadRequest, "invalid_redirect_uri")
			return
		}
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		req.Name = "MCP client"
	}
	if !oauthClientName(req.Name) || (req.TokenMethod != "" && req.TokenMethod != "none") ||
		(req.Scope != "" && req.Scope != oauthScope) ||
		!oauthCodeGrantRequested(req.GrantTypes) || !oauthOnly(req.Responses, "code") {
		oauthError(c, http.StatusBadRequest, "invalid_client_metadata")
		return
	}
	id, err := o.issue(c.Request.Context(), "client", req.oauthClient, oauthClientTTL)
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"client_id": id, "client_id_issued_at": time.Now().Unix(),
		"client_name": req.Name, "redirect_uris": req.Redirects,
		"grant_types": []string{"authorization_code"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "none", "scope": oauthScope,
	})
}

type oauthRequest struct {
	ClientID  string
	Redirect  string
	State     string
	Challenge string
}

func (o *OAuth) parseRequest(c *gin.Context) (oauthRequest, oauthClient, bool) {
	if len(c.Request.URL.RawQuery) > 4096 {
		return oauthRequest{}, oauthClient{}, false
	}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || !oauthNoDuplicates(query) {
		return oauthRequest{}, oauthClient{}, false
	}
	req := oauthRequest{
		ClientID: query.Get("client_id"), Redirect: query.Get("redirect_uri"),
		State: query.Get("state"), Challenge: query.Get("code_challenge"),
	}
	if !oauthOpaque.MatchString(req.ClientID) || !oauthOpaque.MatchString(req.Challenge) ||
		req.State == "" || len(req.State) > 512 || query.Get("resource") != o.resource ||
		query.Get("response_type") != "code" || query.Get("code_challenge_method") != "S256" ||
		(query.Get("scope") != "" && query.Get("scope") != oauthScope) ||
		(query.Get("response_mode") != "" && query.Get("response_mode") != "query") {
		return oauthRequest{}, oauthClient{}, false
	}
	var client oauthClient
	ctx := c.Request.Context()
	if !o.read(ctx, "client", req.ClientID, &client) {
		return oauthRequest{}, oauthClient{}, false
	}
	for _, allowed := range client.Redirects {
		if oauthRedirectMatches(allowed, req.Redirect) {
			return req, client, true
		}
	}
	return oauthRequest{}, oauthClient{}, false
}

func (o *OAuth) authorize(c *gin.Context) {
	if !o.allow(c, "authorize", 40) {
		return
	}
	req, _, valid := o.parseRequest(c)
	if !valid {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	query := url.Values{
		"client_id": {req.ClientID}, "redirect_uri": {req.Redirect},
		"state": {req.State}, "code_challenge": {req.Challenge},
		"scope": {oauthScope}, "response_type": {"code"},
		"code_challenge_method": {"S256"}, "resource": {o.resource},
	}
	c.Redirect(http.StatusFound, "/mcp-connect?"+query.Encode())
}

type oauthGrant struct {
	Request oauthRequest
	Subject string
	Version string
}

func (o *OAuth) requestConsent(c *gin.Context, subject string) {
	if !o.allow(c, "request", 40) {
		return
	}
	req, client, valid := o.parseRequest(c)
	if !valid {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx := c.Request.Context()
	version, err := o.currentVersion(ctx, subject)
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	ticket, err := o.issue(ctx, "ticket", oauthGrant{Request: req, Subject: subject, Version: version}, oauthTicketTTL)
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"client_name": client.Name, "scope": oauthScope, "ticket": ticket})
}

func (o *OAuth) decide(c *gin.Context, subject string) {
	if !o.allow(c, "decision", 40) {
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
		Allow  *bool  `json:"allow"`
	}
	if !oauthDecode(c, &req) || !oauthOpaque.MatchString(req.Ticket) || req.Allow == nil {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx := c.Request.Context()
	var grant oauthGrant
	if !o.read(ctx, "ticket", req.Ticket, &grant) || grant.Subject != subject ||
		!o.versionMatches(ctx, grant.Subject, grant.Version) || !o.consume(ctx, "ticket", req.Ticket) {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	callback, valid := oauthLoopback(grant.Request.Redirect)
	if !valid {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	query := url.Values{"state": {grant.Request.State}, "iss": {o.issuer}}
	if *req.Allow {
		code, err := o.issue(ctx, "code", grant, oauthCodeTTL)
		if err != nil {
			oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
			return
		}
		query.Set("code", code)
	} else {
		query.Set("error", "access_denied")
	}
	callback.RawQuery = query.Encode()
	c.JSON(http.StatusOK, gin.H{"redirect_url": callback.String()})
}

func (o *OAuth) exchange(c *gin.Context) {
	if !o.allow(c, "token", 60) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, oauthMaxBody)
	if c.ContentType() != "application/x-www-form-urlencoded" || c.Request.ParseForm() != nil ||
		!oauthNoDuplicates(c.Request.PostForm) || c.GetHeader("Authorization") != "" {
		oauthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	form := c.Request.PostForm
	if form.Get("grant_type") != "authorization_code" {
		oauthError(c, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	if form.Get("resource") != o.resource {
		oauthError(c, http.StatusBadRequest, "invalid_target")
		return
	}
	code, verifier := form.Get("code"), form.Get("code_verifier")
	if !oauthOpaque.MatchString(code) || !oauthVerifier.MatchString(verifier) {
		oauthError(c, http.StatusBadRequest, "invalid_grant")
		return
	}
	ctx := c.Request.Context()
	var grant oauthGrant
	if !o.read(ctx, "code", code, &grant) ||
		grant.Request.ClientID != form.Get("client_id") || grant.Request.Redirect != form.Get("redirect_uri") ||
		!oauthPKCE(verifier, grant.Request.Challenge) || !o.versionMatches(ctx, grant.Subject, grant.Version) ||
		!o.consume(ctx, "code", code) {
		oauthError(c, http.StatusBadRequest, "invalid_grant")
		return
	}
	token, err := o.issue(ctx, "access", oauthAccess{grant.Subject, grant.Version}, oauthAccessTTL)
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"access_token": token, "token_type": "Bearer", "expires_in": int(oauthAccessTTL.Seconds()), "scope": oauthScope})
}

type oauthAccess struct {
	Subject string
	Version string
}

func (o *OAuth) Lookup(ctx context.Context, rawToken string) (string, bool) {
	var access oauthAccess
	if !oauthOpaque.MatchString(rawToken) || !o.read(ctx, "access", rawToken, &access) ||
		!o.versionMatches(ctx, access.Subject, access.Version) {
		return "", false
	}
	return access.Subject, true
}

func (o *OAuth) revoke(c *gin.Context, subject string) {
	if !o.allow(c, "revoke", 15) {
		return
	}
	version := oauthRandom()
	if err := o.store.Set(c.Request.Context(), o.key("version", subject), version, oauthVersionTTL).Err(); err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked": true})
}

func oauthLoopback(raw string) (*url.URL, bool) {
	if len(raw) > 256 {
		return nil, false
	}
	addr, err := url.Parse(raw)
	if err != nil || addr.Scheme != "http" || addr.User != nil || addr.Opaque != "" ||
		addr.ForceQuery || addr.RawQuery != "" || strings.Contains(raw, "#") ||
		!oauthCallback.MatchString(addr.EscapedPath()) {
		return nil, false
	}
	switch addr.Hostname() {
	case "127.0.0.1", "::1", "localhost":
	default:
		return nil, false
	}
	if addr.Port() != "" {
		port, err := strconv.Atoi(addr.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, false
		}
	} else if strings.HasSuffix(addr.Host, ":") {
		return nil, false
	}
	return addr, true
}

func oauthRedirectMatches(registered, actual string) bool {
	a, aOK := oauthLoopback(registered)
	b, bOK := oauthLoopback(actual)
	if !aOK || !bOK || b.Port() == "" {
		return false
	}
	return registered == actual || (a.Hostname() == b.Hostname() &&
		a.Hostname() != "localhost" && a.EscapedPath() == b.EscapedPath())
}

func oauthPKCE(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

func oauthClientName(name string) bool {
	if len(name) > 100 || !utf8.ValidString(name) {
		return false
	}
	for _, char := range name {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return false
		}
	}
	return true
}

func oauthOnly(values []string, allowed string) bool {
	return len(values) == 0 || (len(values) == 1 && values[0] == allowed)
}

// Codex requests refresh_token alongside authorization_code during registration.
// Return the supported subset and issue access tokens without refresh grants.
func oauthCodeGrantRequested(grants []string) bool {
	return oauthOnly(grants, "authorization_code") || (len(grants) == 2 &&
		((grants[0] == "authorization_code" && grants[1] == "refresh_token") ||
			(grants[1] == "authorization_code" && grants[0] == "refresh_token")))
}

func oauthNoDuplicates(query url.Values) bool {
	for _, values := range query {
		if len(values) != 1 {
			return false
		}
	}
	return true
}

func oauthDecode(c *gin.Context, dest any) bool {
	if c.ContentType() != "application/json" {
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, oauthMaxBody)
	return c.ShouldBindJSON(dest) == nil
}

func oauthNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("Referrer-Policy", "no-referrer")
}

func oauthError(c *gin.Context, status int, code string) {
	oauthNoStore(c)
	c.AbortWithStatusJSON(status, gin.H{"error": code})
}

func oauthHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func oauthRandom() string {
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	return base64.RawURLEncoding.EncodeToString(secret[:])
}

func (o *OAuth) key(kind, id string) string { return o.prefix + kind + ":" + oauthHash(id) }

func (o *OAuth) allow(c *gin.Context, kind string, limit int64) bool {
	oauthNoStore(c)
	// The minute suffix makes the window fixed. The transaction gives every
	// bucket a TTL even when simultaneous requests start on different workers.
	bucket := middleware.RealClientIP(c) + ":" + strconv.FormatInt(time.Now().Unix()/60, 10)
	key := o.key("rate-"+kind, bucket)
	ctx := c.Request.Context()
	var count *redis.IntCmd
	_, err := o.store.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		count = pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, 2*time.Minute)
		return nil
	})
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "temporarily_unavailable")
		return false
	}
	if count.Val() > limit {
		c.Header("Retry-After", "60")
		oauthError(c, http.StatusTooManyRequests, "temporarily_unavailable")
		return false
	}
	return true
}

func (o *OAuth) issue(ctx context.Context, kind string, value any, ttl time.Duration) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	id := oauthRandom()
	ok, err := o.store.SetNX(ctx, o.key(kind, id), body, ttl).Result()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("MCP authorization identifier collision")
	}
	return id, nil
}

func (o *OAuth) read(ctx context.Context, kind, id string, dest any) bool {
	body, err := o.store.Get(ctx, o.key(kind, id)).Bytes()
	return err == nil && json.Unmarshal(body, dest) == nil
}

func (o *OAuth) consume(ctx context.Context, kind, id string) bool {
	return o.store.GetDel(ctx, o.key(kind, id)).Err() == nil
}

func (o *OAuth) currentVersion(ctx context.Context, subject string) (string, error) {
	key := o.key("version", subject)
	value, err := o.store.GetEx(ctx, key, oauthVersionTTL).Result()
	if err != redis.Nil {
		return value, err
	}
	value = oauthRandom()
	ok, err := o.store.SetNX(ctx, key, value, oauthVersionTTL).Result()
	if err != nil || ok {
		return value, err
	}
	return o.store.GetEx(ctx, key, oauthVersionTTL).Result()
}

func (o *OAuth) versionMatches(ctx context.Context, subject, version string) bool {
	value, err := o.store.Get(ctx, o.key("version", subject)).Result()
	return err == nil && value == version
}
