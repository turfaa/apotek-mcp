package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

var (
	ErrNotFound = errors.New("approval not found")
	// ErrNotPending: already decided, expired, or its connection ended.
	ErrNotPending = errors.New("approval is not pending")
	// ErrNotYours: only the admin who asked can decide (FR-10).
	ErrNotYours = errors.New("approval belongs to another admin")
)

// Database keeps approvals in Postgres.
type Database struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewDatabase(pool *pgxpool.Pool) *Database {
	return &Database{pool: pool, now: time.Now}
}

const columns = `a.id, a.connection_id, a.client_id, c.client_name, a.admin_email, a.admin_name, a.tool, a.inputs, a.summary,
	a.fingerprint, a.status, a.created_at, a.expires_at, a.decided_at, a.decided_by, a.finished_at, a.outcome, a.outcome_link, a.result`

func scan(row pgx.Row) (Approval, error) {
	var a Approval
	err := row.Scan(&a.ID, &a.ConnectionID, &a.ClientID, &a.ClientName, &a.AdminEmail, &a.AdminName, &a.Tool, &a.Inputs,
		&a.Summary, &a.Fingerprint, &a.Status, &a.CreatedAt, &a.ExpiresAt, &a.DecidedAt, &a.DecidedBy, &a.FinishedAt,
		&a.Outcome, &a.OutcomeLink, &a.Result)
	return a, err
}

// Create stores a pending approval.
func (d *Database) Create(ctx context.Context, a Approval) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "approval.Database.Create")
	defer telemetry.EndSpan(span, &err)

	_, err = d.pool.Exec(ctx, `
		INSERT INTO approvals (id, connection_id, client_id, admin_email, admin_name, tool, inputs, summary, fingerprint, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', $10, $11)`,
		a.ID, a.ConnectionID, a.ClientID, a.AdminEmail, a.AdminName, a.Tool, a.Inputs, a.Summary, a.Fingerprint, a.CreatedAt, a.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	return nil
}

// Get returns an approval, with a pending one past its time shown as
// expired.
func (d *Database) Get(ctx context.Context, id string) (_ Approval, err error) {
	ctx, span := telemetry.StartSpan(ctx, "approval.Database.Get")
	defer telemetry.EndSpan(span, &err)

	a, err := scan(d.pool.QueryRow(ctx, `SELECT `+columns+` FROM approvals a JOIN connections c ON c.id = a.connection_id WHERE a.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Approval{}, ErrNotFound
	}
	if err != nil {
		return Approval{}, fmt.Errorf("get approval: %w", err)
	}
	d.expire(&a)
	return a, nil
}

func (d *Database) expire(a *Approval) {
	if a.Status == StatusPending && !d.now().Before(a.ExpiresAt) {
		a.Status = StatusExpired
	}
}

// List returns pending approvals and those of the last 30 days, newest
// first.
func (d *Database) List(ctx context.Context, limit int) (_ []Approval, err error) {
	ctx, span := telemetry.StartSpan(ctx, "approval.Database.List")
	defer telemetry.EndSpan(span, &err)

	rows, err := d.pool.Query(ctx, `
		SELECT `+columns+` FROM approvals a JOIN connections c ON c.id = a.connection_id
		WHERE a.status = 'pending' OR a.created_at > $1
		ORDER BY a.created_at DESC LIMIT $2`, d.now().AddDate(0, 0, -30), limit)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("scan approval: %w", err)
		}
		d.expire(&a)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Decide moves a pending approval to approved or rejected, once: only the
// admin who asked, before it expires, while its connection is active.
func (d *Database) Decide(ctx context.Context, id, adminEmail, status string) (_ Approval, err error) {
	ctx, span := telemetry.StartSpan(ctx, "approval.Database.Decide")
	defer telemetry.EndSpan(span, &err)

	now := d.now()
	a, err := scan(d.pool.QueryRow(ctx, `
		UPDATE approvals a SET status = $3, decided_at = $4, decided_by = $2
		FROM connections c
		WHERE a.id = $1 AND c.id = a.connection_id AND a.admin_email = $2 AND a.status = 'pending'
			AND a.expires_at > $4 AND c.ended_at IS NULL
		RETURNING `+columns, id, adminEmail, status, now))
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Approval{}, fmt.Errorf("decide approval: %w", err)
	}
	// Why not: tell the caller.
	cur, gerr := d.Get(ctx, id)
	if gerr != nil {
		return Approval{}, gerr
	}
	if cur.AdminEmail != adminEmail {
		return cur, ErrNotYours
	}
	return cur, ErrNotPending
}

// Finish stores how an approved action ended. link is a page to check it
// on, or "".
func (d *Database) Finish(ctx context.Context, id, status, outcome, link string, result any) error {
	var data []byte
	if result != nil {
		data, _ = json.Marshal(result)
	}
	_, err := d.pool.Exec(ctx, `
		UPDATE approvals SET status = $2, outcome = $3, result = $4, finished_at = $5, outcome_link = $6
		WHERE id = $1 AND status = 'approved'`, id, status, outcome, data, d.now(), link)
	if err != nil {
		return fmt.Errorf("finish approval: %w", err)
	}
	return nil
}

// Purge marks pending approvals past their time expired, and deletes
// approvals older than a year (FR-13).
func (d *Database) Purge(ctx context.Context) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "approval.Database.Purge")
	defer telemetry.EndSpan(span, &err)

	now := d.now()
	if _, err := d.pool.Exec(ctx, `UPDATE approvals SET status = 'expired' WHERE status = 'pending' AND expires_at <= $1`, now); err != nil {
		return fmt.Errorf("expire approvals: %w", err)
	}
	// Approved but never finished (the server stopped while running it):
	// whether it was done is unknown. Never run again.
	if _, err := d.pool.Exec(ctx, `UPDATE approvals SET status = 'unknown', finished_at = $1,
		outcome = 'The server stopped while running this, so it may or may not have been done. Check in the dashboard before asking again.'
		WHERE status = 'approved' AND decided_at <= $2`, now, now.Add(-5*time.Minute)); err != nil {
		return fmt.Errorf("mark stuck approvals: %w", err)
	}
	tag, err := d.pool.Exec(ctx, `DELETE FROM approvals WHERE created_at < $1`, now.AddDate(-1, 0, 0))
	if err != nil {
		return fmt.Errorf("purge approvals: %w", err)
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.InfoContext(ctx, "Purged", "what", "approvals", "rows", n)
	}
	return nil
}
