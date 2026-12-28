package activity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// repeatWindow: the same write within this long runs once (FR-8).
const repeatWindow = 2 * time.Minute

// WriteClaim is BeginWrite's answer: ID when the write may run, otherwise
// the earlier call, running or with its result.
type WriteClaim struct {
	ID        int64
	StartedAt time.Time
	Running   bool
	Result    json.RawMessage
}

// BeginWrite claims a write, or returns the same one made in the last 2
// minutes. A claim older than that, finished or not, is replaced.
func (d *Database) BeginWrite(ctx context.Context, connectionID, tool string, inputHash []byte, now time.Time) (_ WriteClaim, err error) {
	ctx, span := telemetry.StartSpan(ctx, "activity.Database.BeginWrite", attribute.String("apotek.tool", tool))
	defer telemetry.EndSpan(span, &err)

	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return WriteClaim{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		DELETE FROM recent_writes
		WHERE connection_id = $1 AND tool = $2 AND input_hash = $3 AND started_at <= $4`,
		connectionID, tool, inputHash, now.Add(-repeatWindow)); err != nil {
		return WriteClaim{}, fmt.Errorf("drop old write: %w", err)
	}
	var c WriteClaim
	err = tx.QueryRow(ctx, `
		INSERT INTO recent_writes (connection_id, tool, input_hash, started_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (connection_id, tool, input_hash) DO NOTHING
		RETURNING id, started_at`,
		connectionID, tool, inputHash, now).Scan(&c.ID, &c.StartedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var finished *time.Time
		err = tx.QueryRow(ctx, `
			SELECT started_at, finished_at, result FROM recent_writes
			WHERE connection_id = $1 AND tool = $2 AND input_hash = $3`,
			connectionID, tool, inputHash).Scan(&c.StartedAt, &finished, &c.Result)
		c.Running = finished == nil
	}
	if err != nil {
		return WriteClaim{}, fmt.Errorf("claim write: %w", err)
	}
	return c, tx.Commit(ctx)
}

func (d *Database) FinishWrite(ctx context.Context, id int64, result json.RawMessage, now time.Time) error {
	if !json.Valid(result) {
		result = json.RawMessage(`null`)
	}
	_, err := d.pool.Exec(ctx, `UPDATE recent_writes SET finished_at = $2, result = $3 WHERE id = $1`, id, now, result)
	if err != nil {
		return fmt.Errorf("finish write: %w", err)
	}
	return nil
}

func (d *Database) AbandonWrite(ctx context.Context, id int64) error {
	if _, err := d.pool.Exec(ctx, `DELETE FROM recent_writes WHERE id = $1`, id); err != nil {
		return fmt.Errorf("abandon write: %w", err)
	}
	return nil
}
