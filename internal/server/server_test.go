package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/database"
	"github.com/turfaa/apotek-mcp/internal/fakebackend"
	"github.com/turfaa/apotek-mcp/internal/oauth"
	"github.com/turfaa/apotek-mcp/internal/server"
)

// These tests run the whole service against a real Postgres. Set
// TEST_DATABASE_URL to a throwaway database, e.g.
// postgres://postgres:test@localhost:55433/mcp?sslmode=disable
//
// vmedis-proxy-api and the assistants' metadata documents are faked.

const (
	secret       = "test-internal-secret-0123456789abcdef"
	adminEmail   = "admin@example.com"
	staffEmail   = "staff@example.com"
	claudeCode   = "https://claude.ai/oauth/claude-code-client-metadata"
	chatGPT      = "https://chatgpt.com/oauth/client.json"
	claudeWeb    = "https://claude.ai/oauth/mcp-oauth-client-metadata"
	claudeWebCB  = "https://claude.ai/api/mcp/auth_callback"
	claudeCodeCB = "http://localhost:5555/callback"
	chatGPTCB    = "https://chatgpt.com/connector_platform_oauth_redirect"
)

var documents = map[string]string{
	// Claude's real document (fetched 2026-12-28): it lists jwt-bearer, which
	// isn't enabled here and must be dropped, not fail the client.
	claudeWeb:  `{"client_id":"` + claudeWeb + `","client_name":"Claude","client_uri":"https://claude.ai","redirect_uris":["` + claudeWebCB + `"],"grant_types":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:jwt-bearer"],"response_types":["code"],"token_endpoint_auth_method":"none"}`,
	claudeCode: `{"client_id":"` + claudeCode + `","client_name":"Claude Code","redirect_uris":["http://localhost/callback","http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none","application_type":"native"}`,
	chatGPT:    `{"client_id":"` + chatGPT + `","client_name":"ChatGPT","redirect_uris":["` + chatGPTCB + `","https://evil.example/cb"],"grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"],"jwks_uri":"https://chatgpt.com/oauth/jwks.json"}`,
	// A document on an allowed host whose only return address isn't allowed.
	"https://claude.ai/oauth/other": `{"client_id":"https://claude.ai/oauth/other","redirect_uris":["https://evil.example/cb"],"token_endpoint_auth_method":"none"}`,
}

type env struct {
	t        *testing.T
	public   *httptest.Server
	internal *httptest.Server
	fake     *fakebackend.Server
	mcpURL   string

	mu      sync.Mutex
	roles   map[string]string
	fetched atomic.Int32
	pool    *pgxpool.Pool
}

func setup(t *testing.T) *env {
	t.Helper()
	return setupWith(t, nil)
}

// setupWith lets a test change the configuration, e.g. switch payroll data
// on.
func setupWith(t *testing.T, configure func(*config.Config)) *env {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}

	e := &env{t: t, roles: map[string]string{adminEmail: "admin", staffEmail: "staff"}}
	noRedirects = newBrowser()

	ctx := context.Background()
	if err := database.Migrate(dsn, 0); err != nil {
		t.Fatal(err)
	}
	pool, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e.pool = pool

	e.fake = fakebackend.New(t, func(email string) string {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.roles[email]
	})

	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		e.fetched.Add(1)
		doc, ok := documents[r.URL.String()]
		if !ok {
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(doc)), Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
	})

	e.public = httptest.NewUnstartedServer(nil)
	e.internal = httptest.NewUnstartedServer(nil)
	publicURL := "http://" + e.public.Listener.Addr().String()
	cfg := config.Config{
		PublicURL:      publicURL,
		DashboardURL:   "https://dashboard.example",
		InternalSecret: secret,
		VmedisProxyURL: e.fake.Vmedis.URL + "/api",
		HRISProxyURL:   e.fake.HRIS.URL + "/api",
	}
	if configure != nil {
		configure(&cfg)
	}
	e.mcpURL = cfg.MCPURL()

	h, err := server.New(cfg, pool, auth.NewClient(cfg.VmedisProxyURL), transport)
	if err != nil {
		t.Fatal(err)
	}
	e.public.Config.Handler = h.Public
	e.internal.Config.Handler = h.Internal
	e.public.Start()
	e.internal.Start()
	t.Cleanup(e.public.Close)
	t.Cleanup(e.internal.Close)
	return e
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (e *env) setRole(email, role string) {
	e.mu.Lock()
	e.roles[email] = role
	e.mu.Unlock()
}

// Requests come from different callers as far as the per-IP rate limit can
// tell, except where a test sets CF-Connecting-IP itself.
type spreadIPs struct{ n atomic.Int32 }

func (s *spreadIPs) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("CF-Connecting-IP") == "" {
		r = r.Clone(r.Context())
		n := s.n.Add(1)
		r.Header.Set("CF-Connecting-IP", fmt.Sprintf("192.0.2.%d", n%250+1))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func init() { http.DefaultClient.Transport = &spreadIPs{} }

// The browser: keeps cookies (the request is bound to the browser that
// started it), doesn't follow redirects. Reset by setup for each test.
var noRedirects *http.Client

func newBrowser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Transport: &spreadIPs{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type pkce struct{ verifier, challenge string }

func newPKCE() pkce {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return pkce{verifier: v, challenge: base64.RawURLEncoding.EncodeToString(sum[:])}
}

type authorizeOpts struct {
	clientID, redirectURI, scope, resource string
	pkce                                   pkce
}

// authorize starts sign-in and returns the response (not followed).
func (e *env) authorize(o authorizeOpts) *http.Response {
	e.t.Helper()
	if o.scope == "" {
		o.scope = "apotek.read apotek.write offline_access"
	}
	if o.resource == "" {
		o.resource = e.mcpURL
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {o.clientID},
		"redirect_uri":          {o.redirectURI},
		"scope":                 {o.scope},
		"state":                 {"st4te"},
		"code_challenge":        {o.pkce.challenge},
		"code_challenge_method": {"S256"},
		"resource":              {o.resource},
	}
	resp, err := noRedirects.Get(e.public.URL + "/authorize?" + q.Encode())
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

// requestID returns the connect request the authorize response sent the
// browser to.
func (e *env) requestID(resp *http.Response) string {
	e.t.Helper()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("authorize: got %d %s, want a redirect to the connect page", resp.StatusCode, body)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Host != "dashboard.example" || loc.Path != "/assistant/connect" {
		e.t.Fatalf("authorize redirected to %s, want the connect page", loc)
	}
	return loc.Query().Get("request")
}

func (e *env) internalDo(method, path, email string, body any) (int, map[string]any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.internal.URL+path, r)
	req.Header.Set("X-Internal-Secret", secret)
	req.Header.Set("X-Email", email)
	req.Header.Set("X-Name", url.QueryEscape("Admin Satu"))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// approve decides the request as the admin and follows the browser back to
// the authorization server; it returns the assistant's callback URL.
func (e *env) approve(id, access string) *url.URL {
	e.t.Helper()
	status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]string{"decision": "approve", "access": access})
	if status != http.StatusOK {
		e.t.Fatalf("approve: %d %v", status, out)
	}
	return e.followBack(out["redirectTo"].(string))
}

func (e *env) followBack(redirectTo string) *url.URL {
	e.t.Helper()
	resp, err := noRedirects.Get(redirectTo)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		body, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("callback: %d %s", resp.StatusCode, body)
	}
	cb, _ := url.Parse(resp.Header.Get("Location"))
	return cb
}

func (e *env) token(form url.Values) (int, map[string]any) {
	e.t.Helper()
	resp, err := http.DefaultClient.PostForm(e.public.URL+"/token", form)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *env) exchange(clientID, redirectURI, code string, p pkce) (int, map[string]any) {
	return e.token(url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"code":          {code},
		"code_verifier": {p.verifier},
		"resource":      {e.mcpURL},
	})
}

func (e *env) refresh(clientID, refreshToken string) (int, map[string]any) {
	return e.token(url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {e.mcpURL},
	})
}

// connect runs the whole flow for Claude Code and returns the tokens.
func (e *env) connect(access string) (accessToken, refreshToken string) {
	e.t.Helper()
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
	cb := e.approve(id, access)
	status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if status != http.StatusOK {
		e.t.Fatalf("token: %d %v", status, tok)
	}
	return tok["access_token"].(string), tok["refresh_token"].(string)
}

type rpcResult struct {
	status int
	header http.Header
	body   map[string]any
}

func (e *env) mcp(token, method string, params any) rpcResult {
	e.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", e.mcpURL, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := rpcResult{status: resp.StatusCode, header: resp.Header}
	_ = json.NewDecoder(resp.Body).Decode(&out.body)
	return out
}

func (e *env) callSearch(token string) rpcResult {
	return e.mcp(token, "tools/call", map[string]any{"name": "search_drugs", "arguments": map[string]any{"query": "para", "stock": "below_minimum"}})
}

func toolText(t *testing.T, r rpcResult) (text string, isError bool) {
	t.Helper()
	if r.status != http.StatusOK {
		t.Fatalf("tools/call: HTTP %d", r.status)
	}
	res, ok := r.body["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call: no result: %v", r.body)
	}
	content := res["content"].([]any)
	isErr, _ := res["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

func TestConnectAndSearch(t *testing.T) {
	e := setup(t)

	// Discovery: what Claude and ChatGPT need to find and use the server.
	resp, err := http.Get(e.public.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&meta)
	resp.Body.Close()
	if meta["client_id_metadata_document_supported"] != true {
		t.Errorf("client_id_metadata_document_supported = %v", meta["client_id_metadata_document_supported"])
	}
	if fmt.Sprint(meta["token_endpoint_auth_methods_supported"]) != "[none]" {
		t.Errorf("token_endpoint_auth_methods_supported = %v", meta["token_endpoint_auth_methods_supported"])
	}
	if !strings.Contains(fmt.Sprint(meta["scopes_supported"]), "offline_access") {
		t.Errorf("scopes_supported = %v", meta["scopes_supported"])
	}
	if strings.Contains(fmt.Sprint(meta["scopes_supported"]), "openid") {
		t.Errorf("scopes_supported advertises openid: %v", meta["scopes_supported"])
	}
	// Clients ask for what is advertised: claude.ai asks for every scope.
	if !strings.Contains(fmt.Sprint(meta["scopes_supported"]), "apotek.payroll") {
		t.Errorf("scopes_supported doesn't list apotek.payroll: %v", meta["scopes_supported"])
	}
	if fmt.Sprint(meta["code_challenge_methods_supported"]) != "[S256]" {
		t.Errorf("code_challenge_methods_supported = %v", meta["code_challenge_methods_supported"])
	}
	if meta["authorization_response_iss_parameter_supported"] != true {
		t.Errorf("authorization_response_iss_parameter_supported = %v", meta["authorization_response_iss_parameter_supported"])
	}
	for _, k := range []string{"registration_endpoint", "userinfo_endpoint", "jwks_uri"} {
		if _, ok := meta[k]; ok {
			t.Errorf("advertises %s", k)
		}
	}

	// Without a token: 401 pointing to the resource metadata.
	r := e.mcp("", "tools/list", map[string]any{})
	if r.status != http.StatusUnauthorized || !strings.Contains(r.header.Get("WWW-Authenticate"), `resource_metadata="`+e.public.URL+`/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatalf("no token: %d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
	resp, err = http.Get(e.public.URL + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var prm map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if prm["resource"] != e.mcpURL || fmt.Sprint(prm["authorization_servers"]) != "["+e.public.URL+"]" {
		t.Fatalf("protected resource metadata: %v", prm)
	}
	if !strings.Contains(fmt.Sprint(prm["scopes_supported"]), "apotek.payroll") {
		t.Errorf("protected resource metadata doesn't list apotek.payroll: %v", prm["scopes_supported"])
	}

	// The connect page sees who's connecting and where codes go.
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
	status, req := e.internalDo("GET", "/internal/v1/connect/"+id, adminEmail, nil)
	if status != http.StatusOK {
		t.Fatalf("connect request: %d %v", status, req)
	}
	client := req["client"].(map[string]any)
	if client["name"] != "Claude Code" || client["host"] != "claude.ai" || req["localRedirect"] != true || req["redirectHost"] != "localhost:5555" {
		t.Fatalf("connect request: %v", req)
	}

	cb := e.approve(id, "read_write")
	if cb.String()[:len(claudeCodeCB)] != claudeCodeCB || cb.Query().Get("state") != "st4te" || cb.Query().Get("iss") != e.public.URL {
		t.Fatalf("callback: %s", cb)
	}
	status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if status != http.StatusOK {
		t.Fatalf("token: %d %v", status, tok)
	}
	if tok["scope"] != "apotek.read apotek.write offline_access" || tok["refresh_token"] == nil {
		t.Fatalf("token: %v", tok)
	}

	// The connection is listed.
	status, list := e.internalDo("GET", "/internal/v1/connections", adminEmail, nil)
	conns := list["connections"].([]any)
	if status != http.StatusOK || len(conns) == 0 {
		t.Fatalf("connections: %d %v", status, list)
	}

	// The server names its logo, on its own origin, and serves it.
	r = e.mcp(tok["access_token"].(string), "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"},
	})
	info, _ := r.body["result"].(map[string]any)["serverInfo"].(map[string]any)
	icons, _ := info["icons"].([]any)
	if r.status != http.StatusOK || len(icons) == 0 {
		t.Fatalf("initialize without icons: %d %v", r.status, r.body)
	}
	for _, i := range icons {
		src := i.(map[string]any)["src"].(string)
		if !strings.HasPrefix(src, e.public.URL+"/") {
			t.Fatalf("icon %s is not on the server's origin", src)
		}
		resp, err := http.Get(src)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || http.DetectContentType(body) != "image/png" {
			t.Fatalf("icon %s: %d %s", src, resp.StatusCode, http.DetectContentType(body))
		}
	}
	if resp, err := http.Get(e.public.URL + "/favicon.ico"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("favicon: %v %v", err, resp)
	} else {
		resp.Body.Close()
	}

	// search_drugs runs as the connection's admin.
	r = e.mcp(tok["access_token"].(string), "tools/list", map[string]any{})
	if r.status != http.StatusOK || !strings.Contains(fmt.Sprint(r.body), "search_drugs") {
		t.Fatalf("tools/list: %d %v", r.status, r.body)
	}
	text, isErr := toolText(t, e.callSearch(tok["access_token"].(string)))
	// Stocks are strings in vmedis-proxy-api's OpenAPI spec ("10 TABLET");
	// the fake above follows it, and they reach the assistant unchanged.
	// X-Name is encoded as encodeURIComponent does: apotek-hris decodes it
	// with url.PathUnescape, which would keep a "+" as is.
	if isErr || !strings.Contains(text, "Paracetamol 500") || !strings.Contains(text, `"minimumStock":"10 TABLET"`) || !strings.Contains(text, `"3 TABLET"`) {
		t.Fatalf("search_drugs: %s", text)
	}
	var last http.Header
	for _, r := range e.fake.Requests() {
		if r.Operation == "GET /api/v1/drugs" {
			last = r.Header
		}
	}
	if last.Get("X-Email") != adminEmail || last.Get("X-Name") != "Admin%20Satu" {
		t.Fatalf("search_drugs ran as %q %q", last.Get("X-Email"), last.Get("X-Name"))
	}
}

func TestRefusals(t *testing.T) {
	e := setup(t)

	t.Run("staff account", func(t *testing.T) {
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: newPKCE()}))
		if status, _ := e.internalDo("GET", "/internal/v1/connect/"+id, staffEmail, nil); status != http.StatusForbidden {
			t.Fatalf("staff viewing a connect request: %d, want 403", status)
		}
		status, _ := e.internalDo("POST", "/internal/v1/connect/"+id, staffEmail, map[string]string{"decision": "approve", "access": "read_write"})
		if status != http.StatusForbidden {
			t.Fatalf("staff approving: %d, want 403", status)
		}
		// A guest (unknown account) is refused too.
		if status, _ := e.internalDo("GET", "/internal/v1/connections", "nobody@example.com", nil); status != http.StatusForbidden {
			t.Fatalf("guest listing connections: %d, want 403", status)
		}
	})

	t.Run("no or wrong internal secret", func(t *testing.T) {
		for _, s := range []string{"", "wrong", secret + "x"} {
			req, _ := http.NewRequest("GET", e.internal.URL+"/internal/v1/connections", nil)
			req.Header.Set("X-Internal-Secret", s)
			req.Header.Set("X-Email", adminEmail)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("secret %q: %d, want 401", s, resp.StatusCode)
			}
		}
		// The internal API isn't on the public listener.
		resp, err := http.Get(e.public.URL + "/internal/v1/connections")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("internal API on the public port: %d", resp.StatusCode)
		}
	})

	t.Run("admin demoted while connected", func(t *testing.T) {
		at, _ := e.connect("read_write")
		e.setRole(adminEmail, "staff")
		defer e.setRole(adminEmail, "admin")
		text, isErr := toolText(t, e.callSearch(at))
		if !isErr || !strings.Contains(text, "no longer an admin") {
			t.Fatalf("demoted admin: %v %s", isErr, text)
		}
	})

	t.Run("role check unavailable", func(t *testing.T) {
		at, _ := e.connect("read_write")
		e.setRole(adminEmail, "ERR")
		defer e.setRole(adminEmail, "admin")
		text, isErr := toolText(t, e.callSearch(at))
		if !isErr || !strings.Contains(text, "could not be checked") {
			t.Fatalf("role check down: %v %s", isErr, text)
		}
	})

	t.Run("ended connection", func(t *testing.T) {
		at, rt := e.connect("read_write")
		_, list := e.internalDo("GET", "/internal/v1/connections", adminEmail, nil)
		var id string
		for _, c := range list["connections"].([]any) {
			c := c.(map[string]any)
			if c["endedAt"] == nil {
				id = c["id"].(string)
				break
			}
		}
		if status, _ := e.internalDo("DELETE", "/internal/v1/connections/"+id, adminEmail, nil); status != http.StatusNoContent {
			t.Fatalf("end connection: %d", status)
		}
		if r := e.mcp(at, "tools/list", map[string]any{}); r.status != http.StatusUnauthorized {
			t.Fatalf("access token of an ended connection: %d", r.status)
		}
		if status, out := e.refresh(claudeCode, rt); status != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Fatalf("refresh token of an ended connection: %d %v", status, out)
		}
	})

	t.Run("reused code", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
		code := e.approve(id, "read_write").Query().Get("code")
		status, tok := e.exchange(claudeCode, claudeCodeCB, code, p)
		if status != http.StatusOK {
			t.Fatalf("first exchange: %d %v", status, tok)
		}
		status, out := e.exchange(claudeCode, claudeCodeCB, code, p)
		if status != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Fatalf("reused code: %d %v, want invalid_grant", status, out)
		}
		// The connection made with the code is revoked too (RFC 6749 4.1.2).
		if r := e.mcp(tok["access_token"].(string), "tools/list", map[string]any{}); r.status != http.StatusUnauthorized {
			t.Fatalf("token from a reused code still works: %d", r.status)
		}
		if status, out := e.refresh(claudeCode, tok["refresh_token"].(string)); status != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Fatalf("refresh token from a reused code still works: %d %v", status, out)
		}
	})

	t.Run("replayed callback", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
		status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]string{"decision": "approve", "access": "read"})
		if status != http.StatusOK {
			t.Fatal(status, out)
		}
		_ = e.followBack(out["redirectTo"].(string))
		resp, err := noRedirects.Get(out["redirectTo"].(string))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if loc := resp.Header.Get("Location"); strings.Contains(loc, "code=") {
			t.Fatalf("replaying the callback issued another code: %s", loc)
		}
		// Deciding twice is refused too.
		if status, _ := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]string{"decision": "approve", "access": "read_write"}); status == http.StatusOK {
			t.Fatalf("deciding a completed request: %d", status)
		}
	})

	t.Run("reused refresh token", func(t *testing.T) {
		at, rt := e.connect("read_write")
		status, tok := e.refresh(claudeCode, rt)
		if status != http.StatusOK || tok["refresh_token"] == rt {
			t.Fatalf("refresh: %d %v", status, tok)
		}
		status, out := e.refresh(claudeCode, rt)
		if status != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Fatalf("reused refresh token: %d %v, want invalid_grant", status, out)
		}
		// Reuse ends the connection: the newest tokens die too.
		if status, out := e.refresh(claudeCode, tok["refresh_token"].(string)); status != http.StatusBadRequest || out["error"] != "invalid_grant" {
			t.Fatalf("rotated refresh token after reuse: %d %v", status, out)
		}
		for _, token := range []string{at, tok["access_token"].(string)} {
			if r := e.mcp(token, "tools/list", map[string]any{}); r.status != http.StatusUnauthorized {
				t.Fatalf("access token after refresh reuse: %d", r.status)
			}
		}
	})

	t.Run("wrong return address", func(t *testing.T) {
		for _, tc := range []struct{ client, redirect string }{
			{claudeCode, "https://evil.example/callback"},
			{claudeCode, "http://localhost:5555/other"},
			{claudeCode, "http://localhost.evil.example:5555/callback"},
			{chatGPT, "https://evil.example/cb"}, // listed in its document, but not allowed
			{"https://claude.ai/oauth/other", "https://evil.example/cb"},
		} {
			resp := e.authorize(authorizeOpts{clientID: tc.client, redirectURI: tc.redirect, pkce: newPKCE()})
			resp.Body.Close()
			if loc := resp.Header.Get("Location"); resp.StatusCode/100 == 3 {
				t.Fatalf("%s %s: redirected to %s, want an error page", tc.client, tc.redirect, loc)
			}
		}
		// The exchange must use the same return address.
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
		code := e.approve(id, "read").Query().Get("code")
		if status, out := e.exchange(claudeCode, "http://localhost:6666/callback", code, p); status != http.StatusBadRequest {
			t.Fatalf("exchange with another return address: %d %v", status, out)
		}
	})

	t.Run("client host not allowed", func(t *testing.T) {
		before := e.fetched.Load()
		for _, id := range []string{
			"https://evil.example/client.json",
			"https://claude.ai.evil.example/client.json",
			"http://claude.ai/oauth/claude-code-client-metadata",
			"https://claude.ai:8443/oauth/claude-code-client-metadata",
			"https://user@claude.ai/oauth/claude-code-client-metadata",
		} {
			resp := e.authorize(authorizeOpts{clientID: id, redirectURI: claudeCodeCB, pkce: newPKCE()})
			resp.Body.Close()
			if resp.StatusCode/100 == 3 {
				t.Fatalf("%s: redirected to %s", id, resp.Header.Get("Location"))
			}
		}
		if n := e.fetched.Load() - before; n != 0 {
			t.Fatalf("fetched %d documents from hosts that aren't allowed", n)
		}
	})

	t.Run("missing or plain PKCE", func(t *testing.T) {
		q := url.Values{"response_type": {"code"}, "client_id": {claudeCode}, "redirect_uri": {claudeCodeCB}, "scope": {"apotek.read"}, "resource": {e.mcpURL}}
		for _, extra := range []url.Values{{}, {"code_challenge": {"abc"}, "code_challenge_method": {"plain"}}} {
			qq := url.Values{}
			for k, v := range q {
				qq[k] = v
			}
			for k, v := range extra {
				qq[k] = v
			}
			resp, err := noRedirects.Get(e.public.URL + "/authorize?" + qq.Encode())
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			loc, _ := url.Parse(resp.Header.Get("Location"))
			if loc != nil && loc.Host == "dashboard.example" {
				t.Fatalf("PKCE %v: went on to the connect page", extra)
			}
		}
		// A wrong verifier is refused.
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
		code := e.approve(id, "read").Query().Get("code")
		if status, _ := e.exchange(claudeCode, claudeCodeCB, code, newPKCE()); status != http.StatusBadRequest {
			t.Fatalf("wrong code_verifier: %d", status)
		}
	})

	t.Run("wrong audience", func(t *testing.T) {
		resp := e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: newPKCE(), resource: "https://other.example/mcp"})
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if loc == nil || loc.Query().Get("error") != "invalid_target" {
			t.Fatalf("authorize for another resource: %d %s, want invalid_target", resp.StatusCode, resp.Header.Get("Location"))
		}
		// A token request for another resource is refused.
		_, rt := e.connect("read")
		status, out := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {claudeCode}, "refresh_token": {rt}, "resource": {"https://other.example/mcp"}})
		if status != http.StatusBadRequest {
			t.Fatalf("refresh for another resource: %d %v", status, out)
		}
	})

	t.Run("read-only connection", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
		code := e.approve(id, "read").Query().Get("code")
		status, tok := e.exchange(claudeCode, claudeCodeCB, code, p)
		if status != http.StatusOK || tok["scope"] != "apotek.read offline_access" {
			t.Fatalf("read-only token: %d %v", status, tok)
		}
		// Refreshing can't widen it.
		status, out := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {claudeCode}, "refresh_token": {tok["refresh_token"].(string)}, "scope": {"apotek.read apotek.write"}, "resource": {e.mcpURL}})
		if status == http.StatusOK && strings.Contains(fmt.Sprint(out["scope"]), "apotek.write") {
			t.Fatalf("refresh widened a read-only connection: %v", out)
		}
		// It can still read.
		if text, isErr := toolText(t, e.callSearch(tok["access_token"].(string))); isErr {
			t.Fatalf("read-only search: %s", text)
		}
	})

	t.Run("refused by the admin", func(t *testing.T) {
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: newPKCE()}))
		status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]string{"decision": "refuse"})
		if status != http.StatusOK {
			t.Fatal(status, out)
		}
		cb := e.followBack(out["redirectTo"].(string))
		if cb.Query().Get("error") != "access_denied" || cb.Query().Get("code") != "" || cb.Query().Get("iss") != e.public.URL {
			t.Fatalf("refused: %s", cb)
		}
	})

	t.Run("ChatGPT", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: chatGPT, redirectURI: chatGPTCB, pkce: p}))
		cb := e.approve(id, "read")
		if cb.Query().Get("iss") != e.public.URL {
			t.Fatalf("ChatGPT callback without iss: %s", cb)
		}
		if status, tok := e.exchange(chatGPT, chatGPTCB, cb.Query().Get("code"), p); status != http.StatusOK {
			t.Fatalf("ChatGPT token: %d %v", status, tok)
		}
	})

	t.Run("Claude, with a grant type that isn't offered", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeWeb, redirectURI: claudeWebCB, pkce: p}))
		cb := e.approve(id, "read")
		if status, tok := e.exchange(claudeWeb, claudeWebCB, cb.Query().Get("code"), p); status != http.StatusOK {
			t.Fatalf("Claude token: %d %v", status, tok)
		}
		// The dropped grant can't be used.
		r, err := noRedirects.PostForm(e.public.URL+"/token", url.Values{
			"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
			"client_id":  {claudeWeb},
			"assertion":  {"x.y.z"},
		})
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode == http.StatusOK {
			t.Fatal("jwt-bearer grant was accepted")
		}
	})

	t.Run("openid or unknown scope", func(t *testing.T) {
		for _, scope := range []string{"openid apotek.read", "apotek.read email", "apotek.admin"} {
			resp := e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: newPKCE(), scope: scope})
			resp.Body.Close()
			loc, _ := url.Parse(resp.Header.Get("Location"))
			if loc == nil || loc.Query().Get("error") != "invalid_scope" {
				t.Fatalf("scope %q: %d %s, want invalid_scope", scope, resp.StatusCode, resp.Header.Get("Location"))
			}
		}
	})

	t.Run("callback from another browser or without the admin's secret", func(t *testing.T) {
		victim := noRedirects
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))

		// Someone who learned the request ID opens the callback before the
		// admin decides: it must not move the request to their browser.
		attacker := newBrowser()
		resp, err := attacker.Get(e.public.URL + "/authorize/" + id)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()

		status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]string{"decision": "approve", "access": "read_write"})
		if status != http.StatusOK {
			t.Fatal(status, out)
		}
		redirectTo, _ := url.Parse(out["redirectTo"].(string))
		withoutSecret := *redirectTo
		withoutSecret.RawQuery = ""
		wrongSecret := *redirectTo
		wrongSecret.RawQuery = "c=wrong"

		for name, try := range map[string]struct {
			client *http.Client
			url    string
		}{
			"another browser, with the secret": {attacker, redirectTo.String()},
			"another browser, no secret":       {attacker, withoutSecret.String()},
			"no cookies at all":                {&http.Client{CheckRedirect: noRedirects.CheckRedirect}, redirectTo.String()},
			"same browser, no secret":          {victim, withoutSecret.String()},
			"same browser, wrong secret":       {victim, wrongSecret.String()},
		} {
			resp, err := try.client.Get(try.url)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if loc := resp.Header.Get("Location"); strings.Contains(loc, "code=") || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s: %d %s, want 403 and no code", name, resp.StatusCode, loc)
			}
		}

		// The browser that started it, with the secret, still finishes.
		cb := e.followBack(redirectTo.String())
		if status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p); status != http.StatusOK {
			t.Fatalf("the right browser: %d %v", status, tok)
		}
	})

	t.Run("scopes never exceed the request", func(t *testing.T) {
		p := newPKCE()
		id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read"}))
		code := e.approve(id, "read_write").Query().Get("code")
		status, tok := e.exchange(claudeCode, claudeCodeCB, code, p)
		if status != http.StatusOK || tok["scope"] != "apotek.read" {
			t.Fatalf("client asked for apotek.read only: %d %v", status, tok)
		}
	})

	t.Run("rate limit per IP", func(t *testing.T) {
		limited := false
		for i := 0; i < 40 && !limited; i++ {
			req, _ := http.NewRequest("POST", e.public.URL+"/token", strings.NewReader("grant_type=refresh_token&client_id="+url.QueryEscape(claudeCode)+"&refresh_token=x"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("CF-Connecting-IP", "198.51.100.7")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			limited = resp.StatusCode == http.StatusTooManyRequests
		}
		if !limited {
			t.Fatal("40 token requests from one IP at once were all allowed")
		}
	})

	t.Run("oversized state", func(t *testing.T) {
		q := url.Values{"response_type": {"code"}, "client_id": {claudeCode}, "redirect_uri": {claudeCodeCB}, "state": {strings.Repeat("x", 600)}}
		resp, err := noRedirects.Get(e.public.URL + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestURITooLong {
			t.Fatalf("oversized state: %d", resp.StatusCode)
		}
	})

	t.Run("bad token", func(t *testing.T) {
		if r := e.mcp("not-a-token", "tools/list", map[string]any{}); r.status != http.StatusUnauthorized {
			t.Fatalf("bad token: %d", r.status)
		}
	})

	// No enabled flow takes a client-signed JWT, so this goes to the JTI
	// consumer the OAuth library is given, as two replicas sharing a database.
	t.Run("replayed JWT ID", func(t *testing.T) {
		ctx := context.Background()
		dsn := os.Getenv("TEST_DATABASE_URL")
		poolA, err := database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer poolA.Close()
		replicaA := oauth.NewDatabase(poolA)
		poolB, err := database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer poolB.Close()
		replicaB := oauth.NewDatabase(poolB)

		jti := rand.Text()
		if err := replicaA.ConsumeJTI(ctx, jti); err != nil {
			t.Fatalf("first use: %v", err)
		}
		if err := replicaA.ConsumeJTI(ctx, jti); !errors.Is(err, oauth.ErrJTIUsed) {
			t.Fatalf("reuse on the same replica: %v", err)
		}
		if err := replicaB.ConsumeJTI(ctx, jti); !errors.Is(err, oauth.ErrJTIUsed) {
			t.Fatalf("reuse on the other replica: %v", err)
		}
		if err := replicaB.ConsumeJTI(ctx, ""); err == nil {
			t.Fatal("a JWT without an ID was accepted")
		}
	})
}

// toolCases calls every tool in each of its modes. TestPayrollNeverLeaks
// fails if a tool has no case, so a new tool can't skip it.
var toolCases = map[string][]map[string]any{
	"search_drugs":     {{"query": "para"}},
	"get_drug_history": {{"code": "OB1"}},
	"get_stock_opnames": {
		{}, {"view": "by_drug", "from": "2026-12-01", "until": "2026-12-07"}, {"view": "summary", "from": "2026-12-01", "until": "2026-12-07"},
		{"view": "to_count", "mode": "conservative", "date": "2026-12-01"},
	},
	"get_sales_statistics":        {{"intraday": true, "from": "2026-12-01", "until": "2026-12-07"}},
	"get_sold_drugs":              {{}},
	"find_sales_invoices":         {{"query": "FJ", "payment": []string{"Tunai"}}, {"invoiceNumber": "FJ-0001"}},
	"find_sales_returns":          {{"query": "FJ", "payment": []string{"TUNAI"}, "from": "2025-12-01", "until": "2026-01-31"}, {"returnId": 31}},
	"get_shifts":                  {{}},
	"get_reorder_recommendations": {{"query": "para"}},
	"find_purchase_orders":        {{"from": "2026-12-01", "until": "2026-12-28", "status": "active", "supplierId": 21}, {"id": 11}},
	"find_purchase_invoices":      {{"supplier": []string{"PBF Contoh"}}, {"invoiceNumber": "FB-0001"}},
	"get_suppliers":               {{"query": "pbf"}, {"view": "purchase_totals", "from": "2026-12-01", "until": "2026-12-28"}},
	"get_invoice_calculators":     {{"supplier": "contoh"}},
	"find_rejected_drugs":         {{"resolutions": []string{"UNRESOLVED"}, "from": "2026-12-01", "until": "2026-12-28"}, {"id": 41}},
	"get_supplier_debts":          {{}},
	"get_payment_files":           {{"from": "2026-12-01", "until": "2026-12-28"}, {"id": 71}},
	"get_bank_accounts":           {{}},
	"get_employees":               {{"includeInactive": true}},
	"get_attendance": {
		{}, {"from": "2026-11-30", "until": "2026-12-02"}, {"view": "types"}, {"view": "quotas"}, {"view": "quotas", "employeeId": 1},
		{"view": "quota_changes"}, {"view": "quota_changes", "employeeId": 1},
	},
	"get_work_logs":         {{"employeeId": 1}, {"view": "types"}},
	"get_ed_sales":          {{"month": "2026-12"}, {"view": "candidates", "from": "2026-12-01", "until": "2026-12-07", "discounted": true}},
	"get_salary":            {{"employeeId": 1, "month": "2026-12"}},
	"get_leave_conversions": {{"month": "2026-12"}},
	"get_salary_snapshots":  {{"month": "2026-11"}, {"view": "detail", "id": 7}, {"view": "transfer_preview", "month": "2026-11"}},
	"search_journals":       {{"query": "gaji", "status": "all", "from": "2026-12-01", "until": "2026-12-28"}},
	"get_journal":           {{"id": 501}},
	"get_sync_status":       {{}},
	"get_vmedis_tokens":     {{}},
	// No such approval: answered with an error, checked in TestApprovals.
	"get_approval_status":        {{"id": "none"}},
	"get_purchase_order_options": {{}},
}

// failingCases are toolCases expected to answer with an error.
var failingCases = []string{"get_approval_status"}

// writeTools are the tools that change data, by name.
func writeTools() map[string]bool {
	out := map[string]bool{}
	for _, t := range server.Tools(config.Config{}, approval.NewTools(nil, "")) {
		out[t.Name] = t.Write
	}
	return out
}

// explorerTools are the Riset Vmedis tools, by name: off in the other
// tests, covered by TestExplorer.
func explorerTools() map[string]bool {
	out := map[string]bool{}
	for _, t := range server.Tools(config.Config{}, approval.NewTools(nil, "")) {
		if t.Explore {
			out[t.Name] = true
		}
	}
	return out
}

var payrollTools = []string{"get_bank_accounts", "get_salary", "get_salary_snapshots", "get_leave_conversions", "search_journals", "get_journal"}

// connectWithPayroll connects Claude Code asking for apotek.payroll, with
// "Sertakan gaji, jurnal, dan rekening bank" ticked.
func (e *env) connectWithPayroll() string {
	e.t.Helper()
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read apotek.payroll offline_access"}))
	status, got := e.internalDo("GET", "/internal/v1/connect/"+id, adminEmail, nil)
	if status != http.StatusOK || got["payrollOffered"] != true {
		e.t.Fatalf("connect request: %d %v, want payroll offered", status, got)
	}
	status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]any{"decision": "approve", "access": "read", "payroll": true})
	if status != http.StatusOK {
		e.t.Fatalf("approve: %d %v", status, out)
	}
	cb := e.followBack(out["redirectTo"].(string))
	status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if status != http.StatusOK || !strings.Contains(fmt.Sprint(tok["scope"]), "apotek.payroll") {
		e.t.Fatalf("token: %d %v", status, tok)
	}
	return tok["access_token"].(string)
}

func (e *env) listTools(token string) []string {
	e.t.Helper()
	r := e.mcp(token, "tools/list", map[string]any{})
	res, _ := r.body["result"].(map[string]any)
	var names []string
	for _, t := range res["tools"].([]any) {
		names = append(names, t.(map[string]any)["name"].(string))
	}
	return names
}

// A connection without the payroll permission sees no salary, journal or
// bank data in any tool, and no tool ever returns a patient's name unless
// asked or a Vmedis session token (FR-17, FR-23). Every tool is called in
// every mode, against fakes whose payroll fields hold planted values.
func TestPayrollNeverLeaks(t *testing.T) {
	for _, sc := range []struct {
		name         string
		payrollOn    bool
		payrollScope bool
		wantPayroll  bool
	}{
		{name: "payroll switched on, connection without it", payrollOn: true},
		{name: "connection with it, payroll switched off", payrollScope: true},
		{name: "payroll switched on, connection with it", payrollOn: true, payrollScope: true, wantPayroll: true},
	} {
		t.Run(sc.name, func(t *testing.T) {
			e := setupWith(t, func(c *config.Config) { c.PayrollTools = sc.payrollOn; c.JournalsNeedPayroll = true })
			var token string
			if sc.payrollScope {
				token = e.connectWithPayroll()
			} else {
				p := newPKCE()
				id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read apotek.write apotek.payroll offline_access"}))
				cb := e.approve(id, "read")
				_, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
				token = tok["access_token"].(string)
			}

			listed := e.listTools(token)
			for _, name := range listed {
				if _, ok := toolCases[name]; !ok {
					t.Errorf("tool %s has no case in toolCases", name)
				}
			}
			for name := range toolCases {
				payroll := slices.Contains(payrollTools, name)
				if want := !payroll || sc.wantPayroll; slices.Contains(listed, name) != want {
					t.Errorf("%s listed: %v, want %v", name, !want, want)
				}
			}

			sawPayroll := map[string]bool{}
			for name, cases := range toolCases {
				for _, args := range cases {
					r := e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args})
					payroll := slices.Contains(payrollTools, name)
					if payroll && !sc.wantPayroll {
						// Not offered, so the call never reaches the tool.
						if rpcErr, _ := r.body["error"].(map[string]any); r.body["result"] != nil || !strings.Contains(fmt.Sprint(rpcErr["message"]), "unknown tool") {
							t.Errorf("%s %v: want an unknown tool error, got %v", name, args, r.body)
						}
						continue
					}
					text, isErr := toolText(t, r)
					if isErr != slices.Contains(failingCases, name) {
						t.Errorf("%s %v: error %v: %s", name, args, isErr, text)
					}
					if strings.Contains(text, fakebackend.PlantedPayroll) {
						if !sc.wantPayroll {
							t.Errorf("%s %v leaked payroll data: %s", name, args, text)
						}
						sawPayroll[name] = true
					}
					if sc.wantPayroll && strings.Contains(text, "salary, journal and bank data") {
						t.Errorf("%s %v says payroll fields were left out on a payroll connection: %s", name, args, text)
					}
					if strings.Contains(text, fakebackend.PlantedPatient) {
						t.Errorf("%s %v returned a patient's name without includePatientNames: %s", name, args, text)
					}
					if strings.Contains(text, fakebackend.PlantedSecret) {
						t.Errorf("%s %v returned a secret: %s", name, args, text)
					}
				}
			}

			if !sc.wantPayroll {
				// Left-out fields are named, with the reason.
				text, _ := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_suppliers", "arguments": map[string]any{}}))
				if !strings.Contains(text, `"omitted":[{"fields":["bankAccountNumber"]`) {
					t.Errorf("get_suppliers doesn't say what it left out: %s", text)
				}
				return
			}
			// With the permission, the planted values come through: the
			// fields are decoded, not silently lost.
			for _, name := range []string{"get_suppliers", "get_supplier_debts", "get_payment_files", "get_bank_accounts", "get_employees", "get_work_logs", "get_ed_sales", "get_salary", "get_salary_snapshots", "search_journals", "get_journal"} {
				if !sawPayroll[name] {
					t.Errorf("%s never returned its payroll fields on a payroll connection", name)
				}
			}
			// Patient names, when asked for.
			for name, args := range map[string]map[string]any{
				"find_sales_invoices": {"invoiceNumber": "FJ-0001", "includePatientNames": true},
				"find_sales_returns":  {"returnId": 31, "includePatientNames": true},
				"get_work_logs":       {"includePatientNames": true},
			} {
				text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
				if isErr || !strings.Contains(text, fakebackend.PlantedPatient) {
					t.Errorf("%s with includePatientNames: %s", name, text)
				}
			}
			// Every endpoint a tool is said to use was called, so each one
			// went through the spec check.
			called := map[string]bool{}
			for _, r := range e.fake.Requests() {
				called[r.Backend+" "+r.Operation] = true
			}
			writes := writeTools()
			explore := explorerTools()
			for tool, eps := range server.ToolEndpoints() {
				if writes[tool] || explore[tool] {
					continue // TestWriteTools, TestExplorer
				}
				for _, ep := range eps {
					if !called[ep] {
						t.Errorf("%s: %s was never called", tool, ep)
					}
				}
			}
		})
	}
}

// The connect page offers the payroll permission only when the assistant
// asked for it, and granting it anyway is refused.
func TestPayrollOnlyWhenAsked(t *testing.T) {
	e := setup(t)
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
	if status, got := e.internalDo("GET", "/internal/v1/connect/"+id, adminEmail, nil); status != http.StatusOK || got["payrollOffered"] != false {
		t.Fatalf("connect request: %d %v, want payroll not offered", status, got)
	}
	status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]any{"decision": "approve", "access": "read", "payroll": true})
	if status != http.StatusBadRequest {
		t.Fatalf("payroll not asked for but granted: %d %v", status, out)
	}
	// The request is still open, and can be approved without it.
	cb := e.approve(id, "read")
	_, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if strings.Contains(fmt.Sprint(tok["scope"]), "apotek.payroll") {
		t.Fatalf("got payroll: %v", tok)
	}
}

// With journals_need_payroll off, journals don't need apotek.payroll, but
// they still hold posted salaries: switching payroll data off hides them.
func TestJournalsWithoutPayrollScope(t *testing.T) {
	for _, payrollOn := range []bool{false, true} {
		e := setupWith(t, func(c *config.Config) { c.PayrollTools = payrollOn; c.JournalsNeedPayroll = false })
		token, _ := e.connect("read")
		listed := slices.Contains(e.listTools(token), "search_journals")
		if listed != payrollOn {
			t.Errorf("payroll_tools %v: search_journals listed %v", payrollOn, listed)
		}
		if payrollOn {
			text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_journal", "arguments": map[string]any{"id": 501}}))
			if isErr || !strings.Contains(text, "JU-0001") {
				t.Errorf("get_journal: %s", text)
			}
		}
	}
}

// A refresh can't add apotek.payroll to a connection that wasn't given it.
func TestRefreshCantAddPayroll(t *testing.T) {
	e := setup(t)
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read apotek.payroll offline_access"}))
	cb := e.approve(id, "read")
	_, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if strings.Contains(fmt.Sprint(tok["scope"]), "apotek.payroll") {
		t.Fatalf("payroll granted without being ticked: %v", tok)
	}
	status, out := e.token(url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {claudeCode},
		"refresh_token": {tok["refresh_token"].(string)},
		"resource":      {e.mcpURL},
		"scope":         {"apotek.read apotek.payroll"},
	})
	if status == http.StatusOK && strings.Contains(fmt.Sprint(out["scope"]), "apotek.payroll") {
		t.Fatalf("refresh added payroll: %v", out)
	}
	if status == http.StatusOK {
		t.Fatalf("refresh asking for more scope succeeded: %v", out)
	}
}
