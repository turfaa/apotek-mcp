package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/luikyv/go-oidc/pkg/goidc"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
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

// ConnectRequest returns a pending, unexpired connect request.
func (s *Store) ConnectRequest(ctx context.Context, id string) (_ ConnectRequest, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.ConnectRequest")
	defer telemetry.EndSpan(span, &err)

	var (
		data []byte
		r    = ConnectRequest{ID: id}
	)
	err = s.pool.QueryRow(ctx, `
		SELECT client_id, decision, session, created_at, expires_at FROM oauth_requests
		WHERE id = $1 AND status = 'pending' AND expires_at > $2`,
		id, s.now()).Scan(&r.ClientID, &r.Decision, &data, &r.CreatedAt, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectRequest{}, ErrNotFound
	}
	if err != nil {
		return ConnectRequest{}, fmt.Errorf("load connect request: %w", err)
	}

	var as goidc.AuthnSession
	if err := json.Unmarshal(data, &as); err != nil {
		return ConnectRequest{}, fmt.Errorf("unmarshal session: %w", err)
	}
	r.RedirectURI = as.RedirectURI
	r.RequestedScopes = as.Scopes
	return r, nil
}

// Decide records the admin's answer to a pending connect request, once.
func (s *Store) Decide(ctx context.Context, id string, d Decision) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Decide", attribute.String("apotek.decision", d.Decision))
	defer telemetry.EndSpan(span, &err)

	tag, err := s.pool.Exec(ctx, `
		UPDATE oauth_requests
		SET decision = $2, decided_by_email = $3, decided_by_name = $4, granted_scopes = $5, decided_at = $6, completion_hash = $7
		WHERE id = $1 AND status = 'pending' AND decision = '' AND expires_at > $6`,
		id, d.Decision, d.Email, d.Name, d.GrantedScopes, s.now(), d.CompletionHash)
	if err != nil {
		return fmt.Errorf("decide connect request: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.ConnectRequest(ctx, id); err != nil {
			return err
		}
		return ErrDecided
	}
	return nil
}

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

// Connections lists the connections that are still active, plus the ones that
// ended in the last 30 days, newest first.
func (s *Store) Connections(ctx context.Context) (_ []Connection, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Connections")
	defer telemetry.EndSpan(span, &err)

	// A connection whose code was never redeemed is not shown: the
	// assistant never finished connecting.
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.client_id, c.client_name, c.admin_email, c.admin_name, c.scopes,
		       c.created_at, c.last_used_at, c.ended_at, c.end_reason
		FROM connections c
		WHERE (c.ended_at IS NULL OR c.ended_at > $1)
		  AND (c.grant_data->>'auth_code_consumed_at') IS NOT NULL
		ORDER BY c.ended_at IS NOT NULL, c.created_at DESC`,
		s.now().Add(-30*24*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	conns, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Connection, error) {
		var c Connection
		err := row.Scan(&c.ID, &c.ClientID, &c.ClientName, &c.AdminEmail, &c.AdminName, &c.Scopes,
			&c.CreatedAt, &c.LastUsedAt, &c.EndedAt, &c.EndReason)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan connections: %w", err)
	}
	span.SetAttributes(attribute.Int("apotek.connections", len(conns)))
	return conns, nil
}

// EndConnection ends a connection now: its tokens stop working at once.
// Ending one that already ended changes nothing.
func (s *Store) EndConnection(ctx context.Context, id, reason, by string) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.EndConnection", attribute.String("apotek.end_reason", reason))
	defer telemetry.EndSpan(span, &err)

	tag, err := s.pool.Exec(ctx, `
		UPDATE connections SET ended_at = COALESCE(ended_at, $2),
			end_reason = CASE WHEN ended_at IS NULL THEN $3 ELSE end_reason END,
			ended_by = CASE WHEN ended_at IS NULL THEN $4 ELSE ended_by END
		WHERE id = $1`, id, s.now(), reason, by)
	if err != nil {
		return fmt.Errorf("end connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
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

// AccessToken checks an access token: it must exist, be unexpired and
// unrevoked, and its connection must not have ended.
func (s *Store) AccessToken(ctx context.Context, value string) (_ Access, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.AccessToken")
	defer telemetry.EndSpan(span, &err)

	var (
		a       Access
		data    []byte
		endedAt *time.Time
	)
	err = s.pool.QueryRow(ctx, `
		SELECT t.token_data, t.expires_at, c.id, c.client_id, c.client_name, c.admin_email, c.admin_name, c.ended_at
		FROM tokens t JOIN connections c ON c.id = t.connection_id
		WHERE t.hash = $1 AND t.kind = 'access_token'`, hash(value)).
		Scan(&data, &a.ExpiresAt, &a.ConnectionID, &a.ClientID, &a.ClientName, &a.AdminEmail, &a.AdminName, &endedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Access{}, ErrNotFound
	}
	if err != nil {
		return Access{}, fmt.Errorf("load access token: %w", err)
	}
	if endedAt != nil || !s.now().Before(a.ExpiresAt) {
		return Access{}, ErrNotFound
	}

	var t goidc.Token
	if err := json.Unmarshal(data, &t); err != nil {
		return Access{}, fmt.Errorf("unmarshal token: %w", err)
	}
	if t.RevokedAt != 0 {
		return Access{}, ErrNotFound
	}
	a.Scopes = splitScopes(t.Scopes)
	a.Resources = t.Resources
	span.SetAttributes(attribute.String("apotek.connection_id", a.ConnectionID))
	return a, nil
}

func splitScopes(s string) []string {
	var out []string
	start := -1
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ' ' {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	return slices.Compact(out)
}
