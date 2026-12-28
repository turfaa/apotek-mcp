package store

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// ToolCall is one entry of the activity log.
type ToolCall struct {
	ID           int64           `json:"id"`
	CalledAt     time.Time       `json:"calledAt"`
	ConnectionID string          `json:"connectionId"`
	AdminEmail   string          `json:"adminEmail"`
	ClientID     string          `json:"clientId"`
	Tool         string          `json:"tool"`
	Kind         string          `json:"kind"`
	Live         bool            `json:"live"`
	Inputs       json.RawMessage `json:"inputs"`
	Outcome      string          `json:"outcome"`
	Message      string          `json:"message"`
	DurationMS   int             `json:"durationMs"`
	TraceID      string          `json:"traceId"`
}

// Tool call outcomes.
const (
	OutcomeOK          = "ok"
	OutcomeError       = "error"
	OutcomeRefused     = "refused"
	OutcomeRateLimited = "rate_limited"
)

// longDigits are standalone runs of 8 or more digits: bank account numbers
// and the like. Digits joined to letters, as in the Vmedis drug code
// OBT2208220005, are codes, not account numbers, and stay readable.
var longDigits = regexp.MustCompile(`\b\d{8,}\b`)

// MaskInputs masks every standalone run of 8 or more digits but its last 4,
// e.g. an account number 1234567890 becomes ******7890.
func MaskInputs(inputs json.RawMessage) json.RawMessage {
	if len(inputs) == 0 {
		return json.RawMessage(`{}`)
	}
	return longDigits.ReplaceAllFunc(inputs, func(b []byte) []byte {
		out := make([]byte, len(b))
		for i := range b {
			if i < len(b)-4 {
				out[i] = '*'
			} else {
				out[i] = b[i]
			}
		}
		return out
	})
}

// LogToolCall records a call. Inputs are masked before they are stored.
func (s *Store) LogToolCall(ctx context.Context, c ToolCall) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.LogToolCall",
		attribute.String("apotek.tool", c.Tool), attribute.String("apotek.outcome", c.Outcome))
	defer telemetry.EndSpan(span, &err)

	inputs := MaskInputs(c.Inputs)
	if !json.Valid(inputs) {
		inputs = json.RawMessage(`{}`)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO tool_calls (called_at, connection_id, admin_email, client_id, tool, kind, live, inputs, outcome, message, duration_ms, trace_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		c.CalledAt, c.ConnectionID, c.AdminEmail, c.ClientID, c.Tool, c.Kind, c.Live, inputs, c.Outcome,
		truncate(c.Message, 500), c.DurationMS, c.TraceID)
	if err != nil {
		return fmt.Errorf("log tool call: %w", err)
	}

	if _, err := s.pool.Exec(ctx, `UPDATE connections SET last_used_at = $2 WHERE id = $1`, c.ConnectionID, c.CalledAt); err != nil {
		return fmt.Errorf("touch connection: %w", err)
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
func (s *Store) RecentCalls(ctx context.Context, connectionID string, since time.Time, liveOnly bool) (_ int, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.RecentCalls")
	defer telemetry.EndSpan(span, &err)

	var n int
	err = s.pool.QueryRow(ctx, `
		SELECT count(*) FROM tool_calls
		WHERE connection_id = $1 AND called_at > $2 AND (NOT $3 OR live)`,
		connectionID, since, liveOnly).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count recent calls: %w", err)
	}
	return n, nil
}

// Activity lists the latest tool calls, newest first.
func (s *Store) Activity(ctx context.Context, limit int) (_ []ToolCall, err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Activity")
	defer telemetry.EndSpan(span, &err)

	rows, err := s.pool.Query(ctx, `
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

// Purge deletes what is no longer needed: reads logged more than 90 days ago,
// writes more than a year ago (FR-13), connect requests and codes and access
// tokens a day after they expired, refresh tokens of connections that
// ended, and JWT IDs past their retention.
func (s *Store) Purge(ctx context.Context) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "store.Store.Purge")
	defer telemetry.EndSpan(span, &err)

	now := s.now()
	for _, q := range []struct {
		name, sql string
		arg       time.Time
	}{
		{"reads", `DELETE FROM tool_calls WHERE kind = 'read' AND called_at < $1`, now.AddDate(0, 0, -90)},
		{"writes", `DELETE FROM tool_calls WHERE kind = 'write' AND called_at < $1`, now.AddDate(-1, 0, 0)},
		{"connect requests", `DELETE FROM oauth_requests WHERE expires_at < $1`, now},
		{"expired tokens", `DELETE FROM tokens WHERE kind <> 'refresh_token' AND expires_at < $1`, now.Add(-24 * time.Hour)},
		{"used JWT IDs", `DELETE FROM used_jtis WHERE expires_at < $1`, now},
		{"tokens of ended connections", `DELETE FROM tokens WHERE connection_id IN (SELECT id FROM connections WHERE ended_at < $1)`, now.Add(-24 * time.Hour)},
	} {
		tag, err := s.pool.Exec(ctx, q.sql, q.arg)
		if err != nil {
			return fmt.Errorf("purge %s: %w", q.name, err)
		}
		if n := tag.RowsAffected(); n > 0 {
			slog.InfoContext(ctx, "Purged", "what", q.name, "rows", n)
		}
	}
	return nil
}
