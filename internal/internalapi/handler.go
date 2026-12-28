// Package internalapi serves /internal/v1 to the dashboard, on the
// cluster-only port. Every request needs the shared secret, and the admin's
// identity, which the dashboard's proxy sets from its session (X-Email,
// X-Name). The role is never taken from the dashboard: every request checks
// it live.
package internalapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luikyv/go-oidc/pkg/goidc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/turfaa/apotek-mcp/internal/oauth"
	"github.com/turfaa/apotek-mcp/internal/roles"
	"github.com/turfaa/apotek-mcp/internal/store"
)

// SecretHeader carries the shared secret.
const SecretHeader = "X-Internal-Secret"

type Store interface {
	ConnectRequest(ctx context.Context, id string) (store.ConnectRequest, error)
	Decide(ctx context.Context, id string, d store.Decision) error
	Connections(ctx context.Context) ([]store.Connection, error)
	EndConnection(ctx context.Context, id, reason, by string) error
}

type Clients interface {
	Client(ctx context.Context, id string) (*goidc.Client, error)
}

type Handler struct {
	secret  []byte
	issuer  string
	mcpURL  string
	store   Store
	roles   roles.Checker
	clients Clients
}

func New(secret, issuer, mcpURL string, st Store, rc roles.Checker, clients Clients) *Handler {
	return &Handler{secret: []byte(secret), issuer: issuer, mcpURL: mcpURL, store: st, roles: rc, clients: clients}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/connect/{id}", h.admin(h.getConnect))
	mux.HandleFunc("POST /internal/v1/connect/{id}", h.admin(h.postConnect))
	mux.HandleFunc("GET /internal/v1/connections", h.admin(h.listConnections))
	mux.HandleFunc("DELETE /internal/v1/connections/{id}", h.admin(h.endConnection))
	mux.HandleFunc("GET /internal/v1/server", h.admin(h.serverInfo))
	return mux
}

type admin struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// admin checks the shared secret, then that the caller is an admin now.
func (h *Handler) admin(next func(http.ResponseWriter, *http.Request, admin)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get(SecretHeader))
		if len(h.secret) == 0 || subtle.ConstantTimeCompare(got, h.secret) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or wrong internal secret.")
			return
		}

		a := admin{Email: strings.TrimSpace(r.Header.Get("X-Email"))}
		if name, err := url.QueryUnescape(r.Header.Get("X-Name")); err == nil {
			a.Name = name
		}
		if a.Email == "" {
			writeError(w, http.StatusUnauthorized, "signed_out", "Sign in first.")
			return
		}

		ok, err := roles.IsAdmin(r.Context(), h.roles, a.Email)
		if err != nil {
			slog.WarnContext(r.Context(), "Checking the admin role", "error", err)
			writeError(w, http.StatusServiceUnavailable, "role_unavailable", "Your role could not be checked. Try again in a moment.")
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, "not_admin", "Only admins can connect an assistant.")
			return
		}
		next(w, r, a)
	}
}

type connectRequest struct {
	ID              string    `json:"id"`
	Client          client    `json:"client"`
	RedirectURI     string    `json:"redirectUri"`
	RedirectHost    string    `json:"redirectHost"`
	LocalRedirect   bool      `json:"localRedirect"`
	RequestedScopes []string  `json:"requestedScopes"`
	Account         admin     `json:"account"`
	CreatedAt       time.Time `json:"createdAt"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

type client struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Host is where the client's identity document was verified, e.g.
	// claude.ai.
	Host string `json:"host"`
}

func (h *Handler) getConnect(w http.ResponseWriter, r *http.Request, a admin) {
	req, ok := h.loadRequest(w, r)
	if !ok {
		return
	}

	c, err := h.clients.Client(r.Context(), req.ClientID)
	if err != nil {
		slog.WarnContext(r.Context(), "Resolving a connect request's client", "error", err)
		writeError(w, http.StatusBadGateway, "client_unavailable", "The assistant's identity could not be checked. Start connecting again.")
		return
	}

	clientURL, _ := url.Parse(req.ClientID)
	redirectURL, _ := url.Parse(req.RedirectURI)
	resp := connectRequest{
		ID:              req.ID,
		Client:          client{ID: req.ClientID, Name: oauth.ClientName(c), Host: clientURL.Host},
		RedirectURI:     req.RedirectURI,
		RequestedScopes: strings.Fields(req.RequestedScopes),
		Account:         a,
		CreatedAt:       req.CreatedAt,
		ExpiresAt:       req.ExpiresAt,
	}
	if redirectURL != nil {
		resp.RedirectHost = redirectURL.Host
		host := redirectURL.Hostname()
		resp.LocalRedirect = host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	writeJSON(w, http.StatusOK, resp)
}

type decision struct {
	// approve or refuse.
	Decision string `json:"decision"`
	// read ("Baca saja") or read_write ("Baca dan ubah").
	Access string `json:"access"`
}

func (h *Handler) postConnect(w http.ResponseWriter, r *http.Request, a admin) {
	if !isJSON(r) {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "Send JSON.")
		return
	}
	var body decision
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request.")
		return
	}

	d := store.Decision{Email: a.Email, Name: a.Name}
	switch body.Decision {
	case "approve":
		d.Decision = store.DecisionApproved
		switch body.Access {
		case "read":
			d.GrantedScopes = oauth.ScopeRead
		case "read_write":
			d.GrantedScopes = oauth.ScopeRead + " " + oauth.ScopeWrite
		default:
			writeError(w, http.StatusBadRequest, "bad_request", `access must be "read" or "read_write".`)
			return
		}
	case "refuse":
		d.Decision = store.DecisionRefused
	default:
		writeError(w, http.StatusBadRequest, "bad_request", `decision must be "approve" or "refuse".`)
		return
	}

	if _, ok := h.loadRequest(w, r); !ok {
		return
	}
	id := r.PathValue("id")

	// Only the browser that gets this secret, the deciding admin's, can
	// finish the request at /authorize/{id}?c=<secret>: knowing the request
	// ID isn't enough to collect the code.
	secret := rand.Text()
	d.CompletionHash = store.Hash(secret)
	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("apotek.decision", d.Decision))
	switch err := h.store.Decide(r.Context(), id, d); {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "expired", "This connect request expired or was already used. Start connecting again from the assistant.")
		return
	case errors.Is(err, store.ErrDecided):
		writeError(w, http.StatusConflict, "decided", "This connect request was already decided.")
		return
	case err != nil:
		slog.ErrorContext(r.Context(), "Deciding a connect request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}

	slog.InfoContext(r.Context(), "Connect request decided", "decision", d.Decision, "scopes", d.GrantedScopes)
	// The browser goes back to the authorization server, which finishes the
	// request: a code to the assistant, or access_denied.
	writeJSON(w, http.StatusOK, map[string]string{
		"redirectTo": h.issuer + "/authorize/" + url.PathEscape(id) + "?" + url.Values{"c": {secret}}.Encode(),
	})
}

func (h *Handler) loadRequest(w http.ResponseWriter, r *http.Request) (store.ConnectRequest, bool) {
	req, err := h.store.ConnectRequest(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "expired", "This connect request expired or was already used. Start connecting again from the assistant.")
		return store.ConnectRequest{}, false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Loading a connect request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return store.ConnectRequest{}, false
	}
	return req, true
}

func (h *Handler) listConnections(w http.ResponseWriter, r *http.Request, _ admin) {
	conns, err := h.store.Connections(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "Listing connections", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}
	if conns == nil {
		conns = []store.Connection{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": conns})
}

func (h *Handler) endConnection(w http.ResponseWriter, r *http.Request, a admin) {
	err := h.store.EndConnection(r.Context(), r.PathValue("id"), "disconnected", a.Email)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "No such connection.")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Ending a connection", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}
	slog.InfoContext(r.Context(), "Connection ended", "connection_id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// serverInfo is what the Asisten AI page shows: the address to add.
func (h *Handler) serverInfo(w http.ResponseWriter, _ *http.Request, _ admin) {
	writeJSON(w, http.StatusOK, map[string]string{"url": h.mcpURL})
}

func isJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
