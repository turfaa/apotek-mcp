package auth

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/turfaa/apotek-mcp/internal/httpjson"
)

// SecretHeader carries the shared secret.
const SecretHeader = "X-Internal-Secret"

// Admin is the admin a request to the internal API acts as.
type Admin struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// Guard protects the internal API, which only the dashboard calls. Every
// request needs the shared secret, and the admin's identity, which the
// dashboard's proxy sets from its session (X-Email, X-Name). The role is
// never taken from the dashboard: every request checks it live.
type Guard struct {
	secret []byte
	roles  Checker
}

func NewGuard(secret string, rc Checker) *Guard {
	return &Guard{secret: []byte(secret), roles: rc}
}

// Admin checks the shared secret, then that the caller is an admin now.
func (g *Guard) Admin(next func(http.ResponseWriter, *http.Request, Admin)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get(SecretHeader))
		if len(g.secret) == 0 || subtle.ConstantTimeCompare(got, g.secret) != 1 {
			httpjson.WriteError(w, http.StatusUnauthorized, "unauthorized", "Missing or wrong internal secret.")
			return
		}

		a := Admin{Email: strings.TrimSpace(r.Header.Get("X-Email"))}
		if name, err := url.QueryUnescape(r.Header.Get("X-Name")); err == nil {
			a.Name = name
		}
		if a.Email == "" {
			httpjson.WriteError(w, http.StatusUnauthorized, "signed_out", "Sign in first.")
			return
		}

		ok, err := IsAdmin(r.Context(), g.roles, a.Email)
		if err != nil {
			slog.WarnContext(r.Context(), "Checking the admin role", "error", err)
			httpjson.WriteError(w, http.StatusServiceUnavailable, "role_unavailable", "Your role could not be checked. Try again in a moment.")
			return
		}
		if !ok {
			httpjson.WriteError(w, http.StatusForbidden, "not_admin", "Only admins can connect an assistant.")
			return
		}
		next(w, r, a)
	}
}
