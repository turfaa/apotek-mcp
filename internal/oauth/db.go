package oauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/turfaa/apotek-mcp/internal/connection"
	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Database keeps the JWT IDs that were already used in Postgres.
type Database struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewDatabase(pool *pgxpool.Pool) *Database {
	return &Database{pool: pool, now: time.Now}
}

// ErrJTIUsed is returned for a JWT ID that was already presented.
var ErrJTIUsed = errors.New("the JWT was already used")

// jtiRetention is how long a JWT ID is remembered. It must outlast any JWT
// the OAuth library accepts: at most 10 minutes plus clock leeway.
const jtiRetention = time.Hour

// ConsumeJTI records a JWT's ID and refuses one that was already recorded,
// so a JWT can't be replayed against either replica.
func (d *Database) ConsumeJTI(ctx context.Context, jti string) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "oauth.Database.ConsumeJTI")
	defer telemetry.EndSpan(span, &err)

	if jti == "" {
		return errors.New("the JWT has no ID")
	}
	tag, err := d.pool.Exec(ctx,
		`INSERT INTO used_jtis (jti_hash, expires_at) VALUES ($1, $2) ON CONFLICT (jti_hash) DO NOTHING`,
		connection.Hash(jti), d.now().Add(jtiRetention))
	if err != nil {
		return fmt.Errorf("record jti: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrJTIUsed
	}
	return nil
}

// Purge deletes the JWT IDs past their retention.
func (d *Database) Purge(ctx context.Context) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "oauth.Database.Purge")
	defer telemetry.EndSpan(span, &err)

	tag, err := d.pool.Exec(ctx, `DELETE FROM used_jtis WHERE expires_at < $1`, d.now())
	if err != nil {
		return fmt.Errorf("purge used JWT IDs: %w", err)
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.InfoContext(ctx, "Purged", "what", "used JWT IDs", "rows", n)
	}
	return nil
}
