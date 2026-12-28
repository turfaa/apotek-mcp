package activity

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Database keeps the tool call log in Postgres.
type Database struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewDatabase(pool *pgxpool.Pool) *Database {
	return &Database{pool: pool, now: time.Now}
}

// LogToolCall records a call. Inputs are masked before they are stored.
func (d *Database) LogToolCall(ctx context.Context, c ToolCall) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "activity.Database.LogToolCall",
		attribute.String("apotek.tool", c.Tool), attribute.String("apotek.outcome", c.Outcome))
	defer telemetry.EndSpan(span, &err)

	inputs := MaskInputs(c.Inputs)
	if !json.Valid(inputs) {
		inputs = json.RawMessage(`{}`)
	}
	_, err = d.pool.Exec(ctx, `
		INSERT INTO tool_calls (called_at, connection_id, admin_email, client_id, tool, kind, live, inputs, outcome, message, duration_ms, trace_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		c.CalledAt, c.ConnectionID, c.AdminEmail, c.ClientID, c.Tool, c.Kind, c.Live, inputs, c.Outcome,
		truncate(c.Message, 500), c.DurationMS, c.TraceID)
	if err != nil {
		return fmt.Errorf("log tool call: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// RecentCalls counts a connection's calls since a time, all of them or only
// those of live (Vmedis) tools. Calls refused by the rate limit count too, so
// a client that keeps hammering stays limited.
func (d *Database) RecentCalls(ctx context.Context, connectionID string, since time.Time, liveOnly bool) (_ int, err error) {
	ctx, span := telemetry.StartSpan(ctx, "activity.Database.RecentCalls")
	defer telemetry.EndSpan(span, &err)

	var n int
	err = d.pool.QueryRow(ctx, `
		SELECT count(*) FROM tool_calls
		WHERE connection_id = $1 AND called_at > $2 AND (NOT $3 OR live)`,
		connectionID, since, liveOnly).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count recent calls: %w", err)
	}
	return n, nil
}

// Activity lists the latest tool calls, newest first.
func (d *Database) Activity(ctx context.Context, limit int) (_ []ToolCall, err error) {
	ctx, span := telemetry.StartSpan(ctx, "activity.Database.Activity")
	defer telemetry.EndSpan(span, &err)

	rows, err := d.pool.Query(ctx, `
		SELECT id, called_at, connection_id, admin_email, client_id, tool, kind, live, inputs, outcome, message, duration_ms, trace_id
		FROM tool_calls ORDER BY called_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list activity: %w", err)
	}
	defer rows.Close()

	var calls []ToolCall
	for rows.Next() {
		var c ToolCall
		if err := rows.Scan(&c.ID, &c.CalledAt, &c.ConnectionID, &c.AdminEmail, &c.ClientID, &c.Tool, &c.Kind,
			&c.Live, &c.Inputs, &c.Outcome, &c.Message, &c.DurationMS, &c.TraceID); err != nil {
			return nil, fmt.Errorf("scan activity: %w", err)
		}
		calls = append(calls, c)
	}
	return calls, rows.Err()
}

// Purge deletes reads logged more than 90 days ago and writes more than a year
// ago (FR-13).
func (d *Database) Purge(ctx context.Context) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "activity.Database.Purge")
	defer telemetry.EndSpan(span, &err)

	now := d.now()
	for _, q := range []struct {
		name, sql string
		arg       time.Time
	}{
		{"reads", `DELETE FROM tool_calls WHERE kind = 'read' AND called_at < $1`, now.AddDate(0, 0, -90)},
		{"writes", `DELETE FROM tool_calls WHERE kind = 'write' AND called_at < $1`, now.AddDate(-1, 0, 0)},
		// Results of recent writes are kept only to answer a repeat (FR-8).
		{"recent writes", `DELETE FROM recent_writes WHERE started_at < $1`, now.Add(-10 * time.Minute)},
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
