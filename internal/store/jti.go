package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// ErrJTIUsed is returned for a JWT ID that was already presented.
var ErrJTIUsed = errors.New("the JWT was already used")

// jtiRetention is how long a JWT ID is remembered. It must outlast any JWT
// the OAuth library accepts: at most 10 minutes plus clock leeway.
const jtiRetention = time.Hour

// ConsumeJTI records a JWT's ID and refuses one that was already recorded,
// so a JWT can't be replayed against either replica.
func (s *Store) ConsumeJTI(ctx context.Context, jti string) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.ConsumeJTI")
	defer telemetry.EndSpan(span, &err)

	if jti == "" {
		return errors.New("the JWT has no ID")
	}
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO used_jtis (jti_hash, expires_at) VALUES ($1, $2) ON CONFLICT (jti_hash) DO NOTHING`,
		hash(jti), s.now().Add(jtiRetention))
	if err != nil {
		return fmt.Errorf("record jti: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrJTIUsed
	}
	return nil
}
