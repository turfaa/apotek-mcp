// Package connection owns the assistants that admins connect: the pending
// connect requests, the connections (OAuth grants) with their tokens and
// scopes, and the dashboard's endpoints for them. Package oauth runs the
// protocol on top of it, and is never imported here.
package connection

import (
	"crypto/sha256"
	"errors"
	"net/url"
	"time"

	"github.com/luikyv/go-oidc/pkg/goidc"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrDecided is returned when a connect request was already decided.
	ErrDecided = errors.New("the connect request was already decided")
)

// ConnectRequest is a pending connect request, as the connect page shows it.
type ConnectRequest struct {
	ID              string
	ClientID        string
	RedirectURI     string
	RequestedScopes string
	Decision        string
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

// Decision is the admin's answer on the connect page, read back into the
// session when the browser returns to /authorize/{id}.
type Decision struct {
	Decision      string // approved or refused
	Email         string
	Name          string
	GrantedScopes string
	// CompletionHash is the SHA-256 of the secret only the deciding admin's
	// browser gets: /authorize/{id} must present it.
	CompletionHash []byte
}

const (
	DecisionApproved = "approved"
	DecisionRefused  = "refused"
)

// Connection is an assistant connected by an admin.
type Connection struct {
	ID         string     `json:"id"`
	ClientID   string     `json:"clientId"`
	ClientName string     `json:"clientName"`
	AdminEmail string     `json:"adminEmail"`
	AdminName  string     `json:"adminName"`
	Scopes     string     `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	EndedAt    *time.Time `json:"endedAt"`
	EndReason  string     `json:"endReason"`
}

// Access is what a valid access token grants.
type Access struct {
	ConnectionID string
	ClientID     string
	ClientName   string
	AdminEmail   string
	AdminName    string
	Scopes       []string
	Resources    []string
	ExpiresAt    time.Time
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

// Hash is how codes, tokens and one-time secrets are kept: SHA-256 of the
// value. They are long random strings, so a plain hash can't be reversed by
// guessing.
func Hash(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}
