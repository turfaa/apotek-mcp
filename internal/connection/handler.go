package connection

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luikyv/go-oidc/pkg/goidc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/httpjson"
)

// Clients resolves an assistant's client ID to its verified metadata.
type Clients interface {
	Client(ctx context.Context, id string) (*goidc.Client, error)
}

// Handler serves the dashboard's endpoints about connections, on the
// cluster-only port. Every route goes through guard.
type Handler struct {
	guard   *auth.Guard
	issuer  string
	mcpURL  string
	db      *Database
	clients Clients
}

func NewHandler(guard *auth.Guard, issuer, mcpURL string, db *Database, clients Clients) *Handler {
	return &Handler{guard: guard, issuer: issuer, mcpURL: mcpURL, db: db, clients: clients}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/connect/{id}", h.guard.Admin(h.getConnect))
	mux.HandleFunc("POST /internal/v1/connect/{id}", h.guard.Admin(h.postConnect))
	mux.HandleFunc("GET /internal/v1/connections", h.guard.Admin(h.listConnections))
	mux.HandleFunc("DELETE /internal/v1/connections/{id}", h.guard.Admin(h.endConnection))
	mux.HandleFunc("GET /internal/v1/server", h.guard.Admin(h.serverInfo))
	return mux
}

type connectRequest struct {
	ID              string   `json:"id"`
	Client          client   `json:"client"`
	RedirectURI     string   `json:"redirectUri"`
	RedirectHost    string   `json:"redirectHost"`
	LocalRedirect   bool     `json:"localRedirect"`
	RequestedScopes []string `json:"requestedScopes"`
	// PayrollOffered: the connect page offers "Sertakan gaji, jurnal, dan
	// rekening bank" (the client asked for apotek.payroll).
	PayrollOffered bool `json:"payrollOffered"`
	// ExplorerOffered: the connect page offers "Sertakan Riset Vmedis" (the
	// client asked for apotek.explore).
	ExplorerOffered bool       `json:"explorerOffered"`
	Account         auth.Admin `json:"account"`
	CreatedAt       time.Time  `json:"createdAt"`
	ExpiresAt       time.Time  `json:"expiresAt"`
}

type client struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Host is where the client's identity document was verified, e.g.
	// claude.ai.
	Host string `json:"host"`
}

func (h *Handler) getConnect(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	req, ok := h.loadRequest(w, r)
	if !ok {
		return
	}

	c, err := h.clients.Client(r.Context(), req.ClientID)
	if err != nil {
		slog.WarnContext(r.Context(), "Resolving a connect request's client", "error", err)
		httpjson.WriteError(w, http.StatusBadGateway, "client_unavailable", "The assistant's identity could not be checked. Start connecting again.")
		return
	}

	clientURL, _ := url.Parse(req.ClientID)
	redirectURL, _ := url.Parse(req.RedirectURI)
	resp := connectRequest{
		ID:              req.ID,
		Client:          client{ID: req.ClientID, Name: ClientName(c), Host: clientURL.Host},
		RedirectURI:     req.RedirectURI,
		RequestedScopes: strings.Fields(req.RequestedScopes),
		PayrollOffered:  PayrollOffered(req.RequestedScopes),
		ExplorerOffered: ExplorerOffered(req.RequestedScopes),
		Account:         a,
		CreatedAt:       req.CreatedAt,
		ExpiresAt:       req.ExpiresAt,
	}
	if redirectURL != nil {
		resp.RedirectHost = redirectURL.Host
		host := redirectURL.Hostname()
		resp.LocalRedirect = host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	httpjson.Write(w, http.StatusOK, resp)
}

type decision struct {
	// approve or refuse.
	Decision string `json:"decision"`
	// read ("Baca saja") or read_write ("Baca dan ubah").
	Access string `json:"access"`
	// Payroll: "Sertakan gaji, jurnal, dan rekening bank" was ticked.
	Payroll bool `json:"payroll"`
	// Explorer: "Sertakan Riset Vmedis" was ticked.
	Explorer bool `json:"explorer"`
}

func (h *Handler) postConnect(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	if !httpjson.Is(r) {
		httpjson.WriteError(w, http.StatusUnsupportedMediaType, "bad_request", "Send JSON.")
		return
	}
	var body decision
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "bad_request", "Invalid request.")
		return
	}

	d := Decision{Email: a.Email, Name: a.Name}
	switch body.Decision {
	case "approve":
		d.Decision = DecisionApproved
		switch body.Access {
		case "read":
			d.GrantedScopes = ScopeRead
		case "read_write":
			d.GrantedScopes = ScopeRead + " " + ScopeWrite
		default:
			httpjson.WriteError(w, http.StatusBadRequest, "bad_request", `access must be "read" or "read_write".`)
			return
		}
	case "refuse":
		d.Decision = DecisionRefused
	default:
		httpjson.WriteError(w, http.StatusBadRequest, "bad_request", `decision must be "approve" or "refuse".`)
		return
	}

	req, ok := h.loadRequest(w, r)
	if !ok {
		return
	}
	if body.Payroll {
		// Never more than the client asked for: GrantedScopes would drop it
		// anyway, but the admin must not believe it was granted.
		if !PayrollOffered(req.RequestedScopes) {
			httpjson.WriteError(w, http.StatusBadRequest, "bad_request", "This assistant didn't ask for salary, journal and bank data.")
			return
		}
		if d.Decision == DecisionApproved {
			d.GrantedScopes += " " + ScopePayroll
		}
	}
	if body.Explorer {
		if !ExplorerOffered(req.RequestedScopes) {
			httpjson.WriteError(w, http.StatusBadRequest, "bad_request", "This assistant didn't ask for Riset Vmedis.")
			return
		}
		if d.Decision == DecisionApproved {
			d.GrantedScopes += " " + ScopeExplore
		}
	}
	id := r.PathValue("id")

	// Only the browser that gets this secret, the deciding admin's, can
	// finish the request at /authorize/{id}?c=<secret>: knowing the request
	// ID isn't enough to collect the code.
	secret := rand.Text()
	d.CompletionHash = Hash(secret)
	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("apotek.decision", d.Decision))
	switch err := h.db.Decide(r.Context(), id, d); {
	case errors.Is(err, ErrNotFound):
		httpjson.WriteError(w, http.StatusNotFound, "expired", "This connect request expired or was already used. Start connecting again from the assistant.")
		return
	case errors.Is(err, ErrDecided):
		httpjson.WriteError(w, http.StatusConflict, "decided", "This connect request was already decided.")
		return
	case err != nil:
		slog.ErrorContext(r.Context(), "Deciding a connect request", "error", err)
		httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}

	slog.InfoContext(r.Context(), "Connect request decided", "decision", d.Decision, "scopes", d.GrantedScopes)
	// The browser goes back to the authorization server, which finishes the
	// request: a code to the assistant, or access_denied.
	httpjson.Write(w, http.StatusOK, map[string]string{
		"redirectTo": h.issuer + "/authorize/" + url.PathEscape(id) + "?" + url.Values{"c": {secret}}.Encode(),
	})
}

func (h *Handler) loadRequest(w http.ResponseWriter, r *http.Request) (ConnectRequest, bool) {
	req, err := h.db.ConnectRequest(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		httpjson.WriteError(w, http.StatusNotFound, "expired", "This connect request expired or was already used. Start connecting again from the assistant.")
		return ConnectRequest{}, false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Loading a connect request", "error", err)
		httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return ConnectRequest{}, false
	}
	return req, true
}

func (h *Handler) listConnections(w http.ResponseWriter, r *http.Request, _ auth.Admin) {
	conns, err := h.db.Connections(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "Listing connections", "error", err)
		httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}
	if conns == nil {
		conns = []Connection{}
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"connections": conns})
}

func (h *Handler) endConnection(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	err := h.db.EndConnection(r.Context(), r.PathValue("id"), "disconnected", a.Email)
	if errors.Is(err, ErrNotFound) {
		httpjson.WriteError(w, http.StatusNotFound, "not_found", "No such connection.")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Ending a connection", "error", err)
		httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
		return
	}
	slog.InfoContext(r.Context(), "Connection ended", "connection_id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// serverInfo is what the Asisten AI page shows: the address to add.
func (h *Handler) serverInfo(w http.ResponseWriter, _ *http.Request, _ auth.Admin) {
	httpjson.Write(w, http.StatusOK, map[string]string{"url": h.mcpURL})
}
