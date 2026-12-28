package connection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luikyv/go-oidc/pkg/goidc"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Database keeps connect requests, connections and token hashes in Postgres.
type Database struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewDatabase(pool *pgxpool.Pool) *Database {
	return &Database{pool: pool, now: time.Now}
}

// ConnectRequest returns a pending, unexpired connect request.
func (d *Database) ConnectRequest(ctx context.Context, id string) (_ ConnectRequest, err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.ConnectRequest")
	defer telemetry.EndSpan(span, &err)

	var (
		data []byte
		r    = ConnectRequest{ID: id}
	)
	err = d.pool.QueryRow(ctx, `
		SELECT client_id, decision, session, created_at, expires_at FROM oauth_requests
		WHERE id = $1 AND status = 'pending' AND expires_at > $2`,
		id, d.now()).Scan(&r.ClientID, &r.Decision, &data, &r.CreatedAt, &r.ExpiresAt)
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
func (d *Database) Decide(ctx context.Context, id string, dec Decision) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.Decide", attribute.String("apotek.decision", dec.Decision))
	defer telemetry.EndSpan(span, &err)

	tag, err := d.pool.Exec(ctx, `
		UPDATE oauth_requests
		SET decision = $2, decided_by_email = $3, decided_by_name = $4, granted_scopes = $5, decided_at = $6, completion_hash = $7
		WHERE id = $1 AND status = 'pending' AND decision = '' AND expires_at > $6`,
		id, dec.Decision, dec.Email, dec.Name, dec.GrantedScopes, d.now(), dec.CompletionHash)
	if err != nil {
		return fmt.Errorf("decide connect request: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := d.ConnectRequest(ctx, id); err != nil {
			return err
		}
		return ErrDecided
	}
	return nil
}

// Connections lists the connections that are still active, plus the ones that
// ended in the last 30 days, newest first.
func (d *Database) Connections(ctx context.Context) (_ []Connection, err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.Connections")
	defer telemetry.EndSpan(span, &err)

	// A connection whose code was never redeemed is not shown: the
	// assistant never finished connecting.
	rows, err := d.pool.Query(ctx, `
		SELECT c.id, c.client_id, c.client_name, c.admin_email, c.admin_name, c.scopes,
		       c.created_at, c.last_used_at, c.ended_at, c.end_reason
		FROM connections c
		WHERE (c.ended_at IS NULL OR c.ended_at > $1)
		  AND (c.grant_data->>'auth_code_consumed_at') IS NOT NULL
		ORDER BY c.ended_at IS NOT NULL, c.created_at DESC`,
		d.now().Add(-30*24*time.Hour))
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
func (d *Database) EndConnection(ctx context.Context, id, reason, by string) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.EndConnection", attribute.String("apotek.end_reason", reason))
	defer telemetry.EndSpan(span, &err)

	tag, err := d.pool.Exec(ctx, `
		UPDATE connections SET ended_at = COALESCE(ended_at, $2),
			end_reason = CASE WHEN ended_at IS NULL THEN $3 ELSE end_reason END,
			ended_by = CASE WHEN ended_at IS NULL THEN $4 ELSE ended_by END
		WHERE id = $1`, id, d.now(), reason, by)
	if err != nil {
		return fmt.Errorf("end connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Touch records that a connection was used.
func (d *Database) Touch(ctx context.Context, id string, at time.Time) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.Touch")
	defer telemetry.EndSpan(span, &err)

	if _, err := d.pool.Exec(ctx, `UPDATE connections SET last_used_at = $2 WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("touch connection: %w", err)
	}
	return nil
}

// AccessToken checks an access token: it must exist, be unexpired and
// unrevoked, and its connection must not have ended.
func (d *Database) AccessToken(ctx context.Context, value string) (_ Access, err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.AccessToken")
	defer telemetry.EndSpan(span, &err)

	var (
		a       Access
		data    []byte
		endedAt *time.Time
	)
	err = d.pool.QueryRow(ctx, `
		SELECT t.token_data, t.expires_at, c.id, c.client_id, c.client_name, c.admin_email, c.admin_name, c.ended_at
		FROM tokens t JOIN connections c ON c.id = t.connection_id
		WHERE t.hash = $1 AND t.kind = 'access_token'`, Hash(value)).
		Scan(&data, &a.ExpiresAt, &a.ConnectionID, &a.ClientID, &a.ClientName, &a.AdminEmail, &a.AdminName, &endedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Access{}, ErrNotFound
	}
	if err != nil {
		return Access{}, fmt.Errorf("load access token: %w", err)
	}
	if endedAt != nil || !d.now().Before(a.ExpiresAt) {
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

// Purge deletes what is no longer needed: expired connect requests, codes and
// access tokens a day after they expired, and tokens of connections that
// ended a day ago.
func (d *Database) Purge(ctx context.Context) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "connection.Database.Purge")
	defer telemetry.EndSpan(span, &err)

	now := d.now()
	for _, q := range []struct {
		name, sql string
		arg       time.Time
	}{
		{"connect requests", `DELETE FROM oauth_requests WHERE expires_at < $1`, now},
		{"expired tokens", `DELETE FROM tokens WHERE kind <> 'refresh_token' AND expires_at < $1`, now.Add(-24 * time.Hour)},
		{"tokens of ended connections", `DELETE FROM tokens WHERE connection_id IN (SELECT id FROM connections WHERE ended_at < $1)`, now.Add(-24 * time.Hour)},
	} {
		tag, err := d.pool.Exec(ctx, q.sql, q.arg)
		if err != nil {
			return fmt.Errorf("purge %s: %w", q.name, err)
		}
		if n := tag.RowsAffected(); n > 0 {
			slog.InfoContext(ctx, "Purged", "what", q.name, "rows", n)
		}
	}
	return nil
}
