// Package oauth is the service's OAuth 2.1 authorization server, built on
// go-oidc (github.com/luikyv/go-oidc), an OpenID-certified provider library:
//
//   - authorization code flow only, with S256 PKCE required
//   - public clients identified by Client ID Metadata Documents from
//     claude.ai and chatgpt.com only; no client registration
//   - iss in every authorization response (RFC 9207)
//   - opaque access tokens valid for an hour; refresh tokens that rotate on
//     every use and expire after 30 days unused
//   - scopes apotek.read and apotek.write, plus offline_access
//
// Sign-in and consent happen on the dashboard: the authorization endpoint
// sends the browser to the dashboard's connect page, the admin decides there
// (through the internal API), and the browser comes back to
// /authorize/{request} to finish.
package oauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/luikyv/go-oidc/pkg/provider"

	"github.com/turfaa/apotek-mcp/internal/store"
)

// Scopes.
const (
	ScopeRead          = "apotek.read"
	ScopeWrite         = "apotek.write"
	ScopeOfflineAccess = "offline_access"
)

const (
	accessTokenLifetimeSecs  = 60 * 60           // 1 hour
	refreshTokenLifetimeSecs = 30 * 24 * 60 * 60 // 30 days
	connectRequestSecs       = 10 * 60           // 10 minutes
	clientCacheSecs          = 60 * 60           // 1 hour
)

type Config struct {
	// Issuer is the service's public origin, e.g. https://mcp.auliafarma.co.id.
	Issuer string
	// Resource is the MCP endpoint, Issuer + "/mcp".
	Resource string
	// ConnectURL is the dashboard's connect page; ?request=<id> is added.
	ConnectURL string
	// Transport fetches metadata documents. Nil means http.DefaultTransport.
	Transport http.RoundTripper
}

type Server struct {
	op      *provider.Provider
	handler http.Handler
}

func New(cfg Config, st *store.Store) (*Server, error) {
	// No ID tokens are issued (there's no openid scope), but the library
	// needs a signing key. It never leaves this process.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	jwks := goidc.JSONWebKeySet{Keys: []goidc.JSONWebKey{{KeyID: "unused", Key: key, Algorithm: string(goidc.SigAlgES256), Use: string(goidc.KeyUsageSignature)}}}

	documents := documentClient(cfg.Transport)
	op, err := provider.New(
		provider.Config{
			Issuer:      cfg.Issuer,
			Manager:     st,
			JWKS:        func(context.Context) (goidc.JSONWebKeySet, error) { return jwks, nil },
			IDTokenAlgs: []goidc.SignatureAlgorithm{goidc.SigAlgES256},
		},
		provider.WithScopes(
			goidc.NewScope(ScopeRead),
			goidc.NewScope(ScopeWrite),
			goidc.NewScope(ScopeOfflineAccess),
		),
		provider.WithNoneAuthn(),
		provider.WithDefaultAuthn(goidc.AuthnMethodNone),
		provider.WithRPMetadataChoices(),
		provider.WithAuthCodeGrant(
			provider.AuthCodeGrantConfig{Manager: st, ResponseTypes: []goidc.ResponseType{goidc.ResponseTypeCode}},
			provider.WithPKCE([]goidc.CodeChallengeMethod{goidc.CodeChallengeMethodSHA256}, provider.WithPKCERequired()),
			provider.WithIssuerResponseParameter(),
			provider.WithAuthPolicies(goidc.NewPolicy("dashboard",
				func(*http.Request, *goidc.AuthnSession, *goidc.Client) bool { return true },
				authenticate(cfg),
			)),
		),
		provider.WithAuthSessionLifetime(connectRequestSecs),
		provider.WithRefreshTokenGrant(st,
			provider.WithRefreshTokenRotation(),
			provider.WithRefreshTokenLifetime(refreshTokenLifetimeSecs),
		),
		provider.WithTokenOptions(
			func(context.Context, *goidc.Grant, *goidc.Client) goidc.TokenOptions {
				return goidc.NewOpaqueTokenOptions(accessTokenLifetimeSecs)
			},
			provider.WithOpaqueTokens(st),
		),
		provider.WithResourceIndicators([]goidc.ResourceIndicator{cfg.Resource}),
		provider.WithLocalhostRedirectURIs(),
		// No flow we enable takes a client-signed JWT today (clients are
		// public, without request objects or DPoP), but if one is turned on,
		// its JWTs are single use across replicas.
		provider.WithJTIConsumer(st.ConsumeJTI),
		provider.WithClientIDMetadataDocument(newClientCache(),
			provider.WithCIMDHTTPClient(func(context.Context) *http.Client { return documents }),
			provider.WithCIMDClientHandler(handleClient),
			provider.WithCIMDLifetime(clientCacheSecs),
		),
		provider.WithErrorHandler(func(ctx context.Context, err error) {
			// The library's errors never hold token or code values.
			slog.WarnContext(ctx, "OAuth request failed", "error", err)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create provider: %w", err)
	}

	return &Server{op: op, handler: routes(op.Handler())}, nil
}

// Handler serves the OAuth endpoints: discovery, /authorize, the callback
// /authorize/{request} and /token. Nothing else of the library is exposed.
func (s *Server) Handler() http.Handler { return s.handler }

func routes(op http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /.well-known/oauth-authorization-server", metadata(op))
	// (guard is applied to the other routes below.)
	for _, pattern := range []string{
		"GET /authorize",
		"POST /authorize",
		"GET /authorize/{request}",
		"POST /token",
	} {
		mux.Handle(pattern, guard(op))
	}
	return mux
}

// metadata serves the authorization server metadata (RFC 8414) without
// what the library adds for OpenID Connect: this server issues no ID tokens
// and has no userinfo endpoint, and advertising openid would make clients
// such as ChatGPT ask for it.
func metadata(op http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		op.ServeHTTP(rec, r)
		var m map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &m) != nil {
			http.Error(w, "metadata unavailable", http.StatusInternalServerError)
			return
		}
		for _, k := range []string{"claim_types_supported", "id_token_signing_alg_values_supported", "jwks_uri", "subject_types_supported", "userinfo_endpoint", "claims_supported", "claims_parameter_supported"} {
			delete(m, k)
		}
		m["scopes_supported"] = []string{ScopeRead, ScopeWrite, ScopeOfflineAccess}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_ = json.NewEncoder(w).Encode(m)
	})
}

// storeBrowserHash is the session Store key of the hash of the browser
// cookie set when the request started.
const storeBrowserHash = "_browser_hash"

// authenticate is the sign-in policy. The first time, it sends the browser to
// the dashboard's connect page and binds the request to that browser with a
// cookie. When the browser comes back, it completes the request with the
// admin's decision, which the internal API stored after checking the admin's
// live role, but only for a browser that has both:
//   - the cookie, so it started this request, and
//   - the one-time secret (?c=) the internal API gave the deciding admin.
//
// Knowing the request ID, which is in the connect page's address, is
// therefore not enough to collect the code.
func authenticate(cfg Config) goidc.AuthnFunc {
	cookieName, secure := "apotek_connect", false
	if strings.HasPrefix(cfg.Issuer, "https://") {
		cookieName, secure = "__Host-apotek_connect", true
	}

	return func(w http.ResponseWriter, r *http.Request, as *goidc.AuthnSession, c *goidc.Client) (goidc.Status, error) {
		w.Header().Set("Cache-Control", "no-store")
		if as.Store == nil {
			as.Store = map[string]any{}
		}

		d := store.DecisionOf(as)
		if d.Decision == "" {
			// Bind the request to this browser, once: a later visit (anyone
			// opening /authorize/{id}) mustn't move it to another browser.
			if _, ok := as.Store[storeBrowserHash]; !ok {
				value := rand.Text()
				as.Store[storeBrowserHash] = hex.EncodeToString(store.Hash(value))
				http.SetCookie(w, &http.Cookie{
					Name:     cookieName,
					Value:    value,
					Path:     "/",
					MaxAge:   connectRequestSecs,
					HttpOnly: true,
					Secure:   secure,
					SameSite: http.SameSiteLaxMode,
				})
			}
			u, err := url.Parse(cfg.ConnectURL)
			if err != nil {
				return goidc.StatusFailure, err
			}
			u.RawQuery = url.Values{"request": {as.ID}}.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
			return goidc.StatusPending, nil
		}

		// Decided: only the browser that started the request, coming back
		// with the deciding admin's secret, may finish it. Anyone else gets
		// an error page, and the request stays open for the right browser.
		if !sameBrowser(r, cookieName, as) || !matchesHash(r.URL.Query().Get("c"), d.CompletionHash) {
			slog.WarnContext(r.Context(), "Refused to finish a connect request from another browser")
			http.Error(w, "This connect request can only be finished in the browser that started it, right after an admin approves it. Start connecting again from your assistant.", http.StatusForbidden)
			return goidc.StatusPending, nil
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})

		switch d.Decision {
		case store.DecisionApproved:
			if d.Email == "" {
				return goidc.StatusFailure, errors.New("approved without an admin")
			}
			as.Subject = d.Email
			as.Username = d.Name
			as.GrantedScopes = GrantedScopes(d.GrantedScopes, as.Scopes)
			as.GrantedResources = goidc.Resources{cfg.Resource}
			as.Store[store.StoreClientName] = ClientName(c)
			return goidc.StatusSuccess, nil
		default:
			return goidc.StatusFailure, goidc.NewError(goidc.ErrorCodeAccessDenied, "the connection was refused")
		}
	}
}

func sameBrowser(r *http.Request, cookieName string, as *goidc.AuthnSession) bool {
	want, _ := as.Store[storeBrowserHash].(string)
	cookie, err := r.Cookie(cookieName)
	if err != nil || want == "" {
		return false
	}
	wantHash, err := hex.DecodeString(want)
	return err == nil && matchesHash(cookie.Value, wantHash)
}

func matchesHash(value string, want []byte) bool {
	return value != "" && len(want) > 0 && subtle.ConstantTimeCompare(store.Hash(value), want) == 1
}

// GrantedScopes is what a connection gets: the admin's choice, never more
// than the client asked for, plus offline_access when the client asked for
// it. A client that asked for none of our scopes gets the admin's choice.
func GrantedScopes(chosen, requested string) string {
	req := strings.Fields(requested)
	askedForAny := slices.Contains(req, ScopeRead) || slices.Contains(req, ScopeWrite)
	var scopes []string
	for _, s := range strings.Fields(chosen) {
		if !askedForAny || slices.Contains(req, s) || (s == ScopeRead && slices.Contains(req, ScopeWrite)) {
			scopes = append(scopes, s)
		}
	}
	if slices.Contains(req, ScopeOfflineAccess) {
		scopes = append(scopes, ScopeOfflineAccess)
	}
	return strings.Join(scopes, " ")
}

// ClientName is the name the connect page and the connection list show:
// the document's client_name, or its host.
func ClientName(c *goidc.Client) string {
	if c.Name != "" {
		return c.Name
	}
	if u, err := url.Parse(c.ID); err == nil {
		return u.Host
	}
	return c.ID
}

// Client resolves a client ID (fetching its document when needed).
func (s *Server) Client(ctx context.Context, id string) (*goidc.Client, error) {
	if !AllowedClientHost(id) {
		return nil, goidc.ErrNotFound
	}
	return s.op.Client(ctx, id)
}
