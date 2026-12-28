package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/luikyv/go-oidc/pkg/goidc"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Keys in goidc.Grant.Store / goidc.AuthnSession.Store.
const (
	// StoreClientName is the client's name from its metadata document.
	StoreClientName = "client_name"
	// storePresentedRefresh is the hash of the refresh token the current
	// request presented, so SaveGrant can rotate it exactly once. Never
	// persisted.
	storePresentedRefresh = "_presented_refresh_hash"
	// storeEndReason says why a revoked grant ended. Never persisted.
	storeEndReason = "_end_reason"
)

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

// ---- goidc.AuthManager ----

// SaveSession stores a connect request. Once the flow completes (success or
// failure) the request can't be loaded again, so a callback URL can't be
// replayed to mint another code.
func (s *Store) SaveSession(ctx context.Context, as *goidc.AuthnSession) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.SaveSession")
	defer telemetry.EndSpan(span, &err)

	data, err := json.Marshal(as)
	if err != nil {
		return fmt.Errorf("marshal session: %w", err)
	}

	status := "pending"
	switch as.Status {
	case goidc.StatusSuccess:
		status = "done"
	case goidc.StatusFailure:
		status = "failed"
	}

	tag, err := s.pool.Exec(ctx, `
		INSERT INTO oauth_requests (id, client_id, status, session, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, session = EXCLUDED.session
		WHERE oauth_requests.status = 'pending'`,
		as.ID, as.ClientID, status, data, time.Unix(int64(as.ExpiresAt), 0))
	if err != nil {
		return fmt.Errorf("save session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("the connect request was already completed")
	}
	return nil
}

// Session returns a pending, unexpired connect request, with the admin's
// decision (if any) in its Store.
func (s *Store) Session(ctx context.Context, id string) (_ *goidc.AuthnSession, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Session")
	defer telemetry.EndSpan(span, &err)

	var (
		data []byte
		d    Decision
	)
	err = s.pool.QueryRow(ctx, `
		SELECT session, decision, decided_by_email, decided_by_name, granted_scopes, completion_hash
		FROM oauth_requests
		WHERE id = $1 AND status = 'pending' AND expires_at > $2`,
		id, s.now()).Scan(&data, &d.Decision, &d.Email, &d.Name, &d.GrantedScopes, &d.CompletionHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, goidc.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load session: %w", err)
	}

	var as goidc.AuthnSession
	if err := json.Unmarshal(data, &as); err != nil {
		return nil, fmt.Errorf("unmarshal session: %w", err)
	}
	SetDecision(&as, d)
	return &as, nil
}

// ---- goidc.GrantManager, RefreshTokenManager, AuthManager.GrantByAuthCode ----

// SaveGrant stores a connection. Its authorization code and refresh token are
// stored only as hashes. Redeeming a code and rotating a refresh token are
// compare-and-set: of two concurrent requests with the same code or refresh
// token, only one succeeds.
func (s *Store) SaveGrant(ctx context.Context, g *goidc.Grant) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.SaveGrant")
	defer telemetry.EndSpan(span, &err)

	presented, _ := g.Store[storePresentedRefresh].(string)
	endReason, _ := g.Store[storeEndReason].(string)
	clientName, _ := g.Store[StoreClientName].(string)

	stored := *g
	stored.AuthCode = ""
	stored.RefreshToken = ""
	stored.Store = map[string]any{}
	for k, v := range g.Store {
		if k != storePresentedRefresh && k != storeEndReason {
			stored.Store[k] = v
		}
	}
	data, err := json.Marshal(&stored)
	if err != nil {
		return fmt.Errorf("marshal grant: %w", err)
	}

	now := s.now()
	var endedAt *time.Time
	if g.RevokedAt != 0 {
		endedAt = &now
		if endReason == "" {
			endReason = "revoked"
		}
	}

	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO connections (id, client_id, client_name, admin_email, admin_name, scopes, grant_data, created_at, ended_at, end_reason)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (id) DO UPDATE SET
				scopes = EXCLUDED.scopes,
				grant_data = EXCLUDED.grant_data,
				ended_at = COALESCE(connections.ended_at, EXCLUDED.ended_at),
				end_reason = CASE WHEN connections.ended_at IS NULL THEN EXCLUDED.end_reason ELSE connections.end_reason END`,
			g.ID, g.ClientID, clientName, g.Subject, g.Username, g.Scopes, data, now, endedAt, endReason); err != nil {
			return fmt.Errorf("save connection: %w", err)
		}

		if g.AuthCode != "" {
			codeHash := hash(g.AuthCode)
			if _, err := tx.Exec(ctx, `
				INSERT INTO tokens (hash, kind, connection_id, expires_at)
				VALUES ($1, 'auth_code', $2, $3)
				ON CONFLICT (hash) DO NOTHING`,
				codeHash, g.ID, time.Unix(int64(g.AuthCodeExpiresAt), 0)); err != nil {
				return fmt.Errorf("save auth code: %w", err)
			}
			if g.AuthCodeConsumedAt != 0 && g.RevokedAt == 0 {
				tag, err := tx.Exec(ctx, `UPDATE tokens SET used_at = $2 WHERE hash = $1 AND used_at IS NULL`, codeHash, now)
				if err != nil {
					return fmt.Errorf("redeem auth code: %w", err)
				}
				if tag.RowsAffected() == 0 {
					return errors.New("the authorization code was redeemed concurrently")
				}
			}
		}

		if g.RefreshToken != "" {
			newHash := hash(g.RefreshToken)
			if presented != "" && presented != hex.EncodeToString(newHash) {
				old, err := hex.DecodeString(presented)
				if err != nil {
					return fmt.Errorf("decode presented refresh token hash: %w", err)
				}
				tag, err := tx.Exec(ctx, `UPDATE tokens SET used_at = $2 WHERE hash = $1 AND used_at IS NULL`, old, now)
				if err != nil {
					return fmt.Errorf("rotate refresh token: %w", err)
				}
				if tag.RowsAffected() == 0 {
					return errors.New("the refresh token was used concurrently")
				}
			}
			var expiresAt *time.Time
			if g.RefreshTokenExpiresAt != 0 {
				t := time.Unix(int64(g.RefreshTokenExpiresAt), 0)
				expiresAt = &t
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO tokens (hash, kind, connection_id, expires_at)
				VALUES ($1, 'refresh_token', $2, $3)
				ON CONFLICT (hash) DO NOTHING`,
				newHash, g.ID, expiresAt); err != nil {
				return fmt.Errorf("save refresh token: %w", err)
			}
		}
		return nil
	})
}

// Grant returns a connection's grant, without its code or refresh token.
func (s *Store) Grant(ctx context.Context, id string) (_ *goidc.Grant, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Grant")
	defer telemetry.EndSpan(span, &err)

	g, _, err := s.grantWhere(ctx, `c.id = $1`, id)
	return g, err
}

// GrantByAuthCode returns the connection an authorization code was issued
// for. The library rejects (and revokes the grant on) a code redeemed twice.
func (s *Store) GrantByAuthCode(ctx context.Context, code string) (_ *goidc.Grant, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.GrantByAuthCode")
	defer telemetry.EndSpan(span, &err)

	g, _, err := s.grantByToken(ctx, "auth_code", code)
	if err != nil {
		return nil, err
	}
	if g.RevokedAt != 0 {
		return nil, goidc.ErrNotFound
	}
	g.AuthCode = code
	return g, nil
}

// GrantByRefreshToken returns the connection of a current refresh token.
// A refresh token that was already rotated away is a sign it leaked: the
// connection is ended, and the request fails with invalid_grant.
func (s *Store) GrantByRefreshToken(ctx context.Context, token string) (_ *goidc.Grant, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.GrantByRefreshToken")
	defer telemetry.EndSpan(span, &err)

	g, used, err := s.grantByToken(ctx, "refresh_token", token)
	if err != nil {
		return nil, err
	}
	if used {
		if err := s.EndConnection(ctx, g.ID, "refresh_token_reused", ""); err != nil {
			return nil, err
		}
		return nil, goidc.ErrNotFound
	}
	if g.RevokedAt != 0 {
		return nil, goidc.ErrNotFound
	}

	g.RefreshToken = token
	if g.Store == nil {
		g.Store = map[string]any{}
	}
	g.Store[storePresentedRefresh] = hex.EncodeToString(hash(token))
	return g, nil
}

func (s *Store) grantByToken(ctx context.Context, kind, value string) (*goidc.Grant, bool, error) {
	return s.grantWhere(ctx, `c.id = (SELECT connection_id FROM tokens WHERE hash = $1 AND kind = '`+kind+`')`, hash(value), kind)
}

// grantWhere loads one grant. For a token lookup it also says whether the
// token was already used.
func (s *Store) grantWhere(ctx context.Context, where string, arg any, tokenKind ...string) (*goidc.Grant, bool, error) {
	usedExpr := "FALSE"
	if len(tokenKind) > 0 {
		usedExpr = `EXISTS (SELECT 1 FROM tokens t WHERE t.hash = $1 AND t.used_at IS NOT NULL)`
	}

	var (
		data    []byte
		endedAt *time.Time
		used    bool
	)
	err := s.pool.QueryRow(ctx, `SELECT c.grant_data, c.ended_at, `+usedExpr+` FROM connections c WHERE `+where, arg).
		Scan(&data, &endedAt, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, goidc.ErrNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("load grant: %w", err)
	}

	var g goidc.Grant
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, false, fmt.Errorf("unmarshal grant: %w", err)
	}
	if endedAt != nil && g.RevokedAt == 0 {
		g.RevokedAt = int(endedAt.Unix())
	}
	return &g, used, nil
}

// ---- goidc.OpaqueTokenManager ----

// SaveToken stores an access token by hash. The value is the token's ID.
func (s *Store) SaveToken(ctx context.Context, t *goidc.Token) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.SaveToken")
	defer telemetry.EndSpan(span, &err)

	stored := *t
	stored.ID = ""
	data, err := json.Marshal(&stored)
	if err != nil {
		return fmt.Errorf("marshal token: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO tokens (hash, kind, connection_id, token_data, expires_at)
		VALUES ($1, 'access_token', $2, $3, $4)
		ON CONFLICT (hash) DO UPDATE SET token_data = EXCLUDED.token_data`,
		hash(t.ID), t.GrantID, data, time.Unix(int64(t.ExpiresAt), 0))
	if err != nil {
		return fmt.Errorf("save token: %w", err)
	}
	return nil
}

func (s *Store) Token(ctx context.Context, value string) (_ *goidc.Token, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Token")
	defer telemetry.EndSpan(span, &err)

	var data []byte
	err = s.pool.QueryRow(ctx, `SELECT token_data FROM tokens WHERE hash = $1 AND kind = 'access_token'`, hash(value)).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, goidc.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load token: %w", err)
	}
	var t goidc.Token
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("unmarshal token: %w", err)
	}
	t.ID = value
	return &t, nil
}

// SetDecision copies the admin's decision into a session's Store, where the
// sign-in policy reads it.
func SetDecision(as *goidc.AuthnSession, d Decision) {
	if as.Store == nil {
		as.Store = map[string]any{}
	}
	as.Store["decision"] = d.Decision
	as.Store["decided_by_email"] = d.Email
	as.Store["decided_by_name"] = d.Name
	as.Store["granted_scopes"] = d.GrantedScopes
	as.Store["completion_hash"] = hex.EncodeToString(d.CompletionHash)
}

// DecisionOf reads what SetDecision stored.
func DecisionOf(as *goidc.AuthnSession) Decision {
	str := func(k string) string { v, _ := as.Store[k].(string); return v }
	return Decision{
		Decision:      str("decision"),
		Email:         str("decided_by_email"),
		Name:          str("decided_by_name"),
		GrantedScopes: str("granted_scopes"),
		CompletionHash: func() []byte {
			b, _ := hex.DecodeString(str("completion_hash"))
			return b
		}(),
	}
}

// Hash is how one-time secrets are compared: SHA-256.
func Hash(value string) []byte { return hash(value) }
