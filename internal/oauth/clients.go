package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luikyv/go-oidc/pkg/goidc"

	"github.com/turfaa/apotek-mcp/internal/connection"
)

// The assistants allowed to connect (FR-2). A client is identified by a
// Client ID Metadata Document: an https URL whose host must be one of these,
// checked before anything is fetched. Of the return addresses a document
// lists, only the ones here are kept, so a document can't send codes
// anywhere else.
//
//   - Claude (web, desktop, mobile): https://claude.ai/api/mcp/auth_callback
//   - Claude Code: http://localhost/callback and http://127.0.0.1/callback,
//     on any port (RFC 8252 loopback redirects)
//   - ChatGPT: https://chatgpt.com/connector_platform_oauth_redirect, the
//     fixed address it uses with servers that send iss (RFC 9207)
var allowedRedirects = map[string][]string{
	"claude.ai": {
		"https://claude.ai/api/mcp/auth_callback",
		"http://localhost/callback",
		"http://127.0.0.1/callback",
	},
	"chatgpt.com": {
		"https://chatgpt.com/connector_platform_oauth_redirect",
	},
}

// AllowedClientHost says whether a client ID (a metadata document URL) may
// be fetched at all.
func AllowedClientHost(clientID string) bool {
	u, err := url.Parse(clientID)
	if err != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil {
		return false
	}
	_, ok := allowedRedirects[u.Host]
	return ok
}

// maxDocumentBytes bounds a metadata document; the library also caps it.
const maxDocumentBytes = 16 << 10

// documentClient fetches metadata documents: only from the allowed hosts
// (checked before anything is sent), over https, to public addresses only,
// without a proxy, without following redirects, within 5 seconds and
// maxDocumentBytes. A URL that failed isn't fetched again for a minute.
func documentClient(base http.RoundTripper) *http.Client {
	if base == nil {
		base = publicTransport()
	}
	failed := newFailureCache()
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if !AllowedClientHost(r.URL.String()) {
				return nil, fmt.Errorf("client metadata documents are only fetched from %s", strings.Join(allowedHosts(), ", "))
			}
			if failed.recent(r.URL.String()) {
				return nil, errors.New("this client metadata document failed recently")
			}
			resp, err := base.RoundTrip(r)
			if err != nil || resp.StatusCode != http.StatusOK {
				failed.add(r.URL.String())
			}
			if err != nil {
				return nil, err
			}
			resp.Body = http.MaxBytesReader(nil, resp.Body, maxDocumentBytes)
			if resp.StatusCode != http.StatusOK {
				return resp, nil
			}
			return withSupportedGrants(resp)
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// supportedGrants are the grant types a client can use here. handleClient
// keeps only these too.
var supportedGrants = []string{string(goidc.GrantAuthorizationCode), string(goidc.GrantRefreshToken)}

// withSupportedGrants drops the grant types this server doesn't offer from a
// client metadata document. The library refuses a whole document that lists
// one, and Claude's lists jwt-bearer, which is deliberately not enabled. The
// rest of the document is passed on unchanged.
func withSupportedGrants(resp *http.Response) (*http.Response, error) {
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read client metadata document: %w", err)
	}
	var doc map[string]json.RawMessage
	var grants []string
	if json.Unmarshal(body, &doc) == nil && json.Unmarshal(doc["grant_types"], &grants) == nil && grants != nil {
		kept := []string{}
		for _, g := range grants {
			if slices.Contains(supportedGrants, g) && !slices.Contains(kept, g) {
				kept = append(kept, g)
			}
		}
		if doc["grant_types"], err = json.Marshal(kept); err != nil {
			return nil, err
		}
		if body, err = json.Marshal(doc); err != nil {
			return nil, err
		}
	}
	// A document that isn't a JSON object is passed on as it is, for the
	// library to refuse.
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Del("Content-Length")
	return resp, nil
}

// publicTransport dials only public addresses, so even a poisoned DNS
// answer for an allowed host can't make this server reach inside the
// cluster, and ignores proxy settings.
func publicTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = (&net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				return fmt.Errorf("refusing to fetch a client metadata document from %s", ip)
			}
			return nil
		},
	}).DialContext
	return t
}

// failureCache remembers documents that failed, for a minute, bounded.
type failureCache struct {
	mu   sync.Mutex
	urls map[string]time.Time
}

func newFailureCache() *failureCache { return &failureCache{urls: map[string]time.Time{}} }

func (f *failureCache) recent(u string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	at, ok := f.urls[u]
	return ok && time.Since(at) < time.Minute
}

func (f *failureCache) add(u string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.urls) > 1000 {
		f.urls = map[string]time.Time{}
	}
	f.urls[u] = time.Now()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func allowedHosts() []string {
	var hosts []string
	for h := range allowedRedirects {
		hosts = append(hosts, h)
	}
	slices.Sort(hosts)
	return hosts
}

// handleClient narrows a client resolved from its metadata document: only
// the allowed return addresses, only our scopes, only the code and refresh
// token grants.
func handleClient(ctx context.Context, c *goidc.Client) error {
	u, err := url.Parse(c.ID)
	if err != nil || !AllowedClientHost(c.ID) {
		return goidc.NewError(goidc.ErrorCodeInvalidClient, "this assistant is not allowed to connect")
	}

	allowed := allowedRedirects[u.Host]
	var redirects []string
	for _, r := range c.RedirectURIs {
		if slices.Contains(allowed, r) {
			redirects = append(redirects, r)
		}
	}
	if len(redirects) == 0 {
		return goidc.NewError(goidc.ErrorCodeInvalidClient, "the assistant's return address is not allowed")
	}
	c.RedirectURIs = redirects
	if ru := loopbackRedirect(ctx, c); ru != "" {
		c.RedirectURIs = append(c.RedirectURIs, ru)
	}

	c.ScopeIDs = strings.Join([]string{connection.ScopeRead, connection.ScopeWrite, connection.ScopeOfflineAccess}, " ")
	c.GrantTypes = slices.DeleteFunc(slices.Clone(c.GrantTypes), func(g goidc.GrantType) bool {
		return g != goidc.GrantAuthorizationCode && g != goidc.GrantRefreshToken
	})
	if !slices.Contains(c.GrantTypes, goidc.GrantAuthorizationCode) {
		return goidc.NewError(goidc.ErrorCodeInvalidClient, "the assistant must use the authorization code flow")
	}
	return nil
}

// redirectKey carries the redirect_uri of the current request, so a
// localhost return address with a port can be matched (see loopbackRedirect).
type redirectKey struct{}

// withRequestedRedirect remembers the request's redirect_uri in its context.
func withRequestedRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ru := r.URL.Query().Get("redirect_uri"); ru != "" {
			r = r.WithContext(context.WithValue(r.Context(), redirectKey{}, ru))
		}
		next.ServeHTTP(w, r)
	})
}

var localhostRedirect = regexp.MustCompile(`^http://localhost:([0-9]{1,5})/callback$`)

// loopbackRedirect returns the requested redirect_uri when it is
// http://localhost:<port>/callback and the client registered
// http://localhost/callback. RFC 8252 lets native apps pick any loopback
// port; the library matches ports only for IP addresses, and Claude Code
// uses localhost.
func loopbackRedirect(ctx context.Context, c *goidc.Client) string {
	ru, _ := ctx.Value(redirectKey{}).(string)
	if ru == "" || !localhostRedirect.MatchString(ru) {
		return ""
	}
	if !slices.Contains(c.RedirectURIs, "http://localhost/callback") {
		return ""
	}
	return ru
}

// clientCache keeps resolved clients in memory, per replica. The library
// re-fetches a document once its lifetime passes.
type clientCache struct {
	mu      sync.Mutex
	clients map[string]goidc.Client
}

func newClientCache() *clientCache { return &clientCache{clients: map[string]goidc.Client{}} }

func (m *clientCache) SaveClient(_ context.Context, c *goidc.Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := *c
	stored.RedirectURIs = slices.DeleteFunc(slices.Clone(c.RedirectURIs), localhostRedirect.MatchString)
	m.clients[c.ID] = stored
	return nil
}

func (m *clientCache) Client(ctx context.Context, id string) (*goidc.Client, error) {
	m.mu.Lock()
	c, ok := m.clients[id]
	m.mu.Unlock()
	if !ok {
		return nil, goidc.ErrNotFound
	}
	c.RedirectURIs = slices.Clone(c.RedirectURIs)
	if ru := loopbackRedirect(ctx, &c); ru != "" {
		c.RedirectURIs = append(c.RedirectURIs, ru)
	}
	return &c, nil
}
