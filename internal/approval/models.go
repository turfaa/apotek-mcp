// Package approval holds high-risk actions: bank files, bank accounts,
// journal posts, purchase order cancellations and deletions. Their tools
// never act (FR-9): they store the exact request and return a link, and
// only the admin who asked can approve it in the dashboard, once, within 15
// minutes (FR-10). Approving checks the data again, then runs the stored
// request, never anything the assistant sends later.
package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Lifetime of a pending approval (FR-10).
const Lifetime = 15 * time.Minute

// Statuses: pending → approved → succeeded, failed or unknown; or pending →
// rejected or expired.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusExpired   = "expired"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	// StatusUnknown: the action was sent but not confirmed ("perlu dicek").
	// Never retried on its own.
	StatusUnknown = "unknown"
)

// Approval is one stored request.
type Approval struct {
	ID           string          `json:"id"`
	ConnectionID string          `json:"connectionId"`
	ClientID     string          `json:"clientId"`
	ClientName   string          `json:"clientName"`
	AdminEmail   string          `json:"adminEmail"`
	AdminName    string          `json:"adminName"`
	Tool         string          `json:"tool"`
	Inputs       json.RawMessage `json:"-"`
	Summary      json.RawMessage `json:"summary"`
	Fingerprint  string          `json:"-"`
	Status       string          `json:"status"`
	CreatedAt    time.Time       `json:"createdAt"`
	ExpiresAt    time.Time       `json:"expiresAt"`
	DecidedAt    *time.Time      `json:"decidedAt"`
	DecidedBy    string          `json:"decidedBy,omitempty"`
	FinishedAt   *time.Time      `json:"finishedAt"`
	Outcome      string          `json:"outcome,omitempty"`
	// OutcomeLink is a page to check the outcome on, e.g. the Vmedis page of
	// a Riset Vmedis call.
	OutcomeLink string          `json:"outcomeLink,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
}

// Details are what the approval page shows: fetched by the server, never
// text written by the assistant, except fields marked FromAssistant (a
// reason the admin typed through it, say).
type Details struct {
	Title string `json:"title"`
	// ApproveLabel names the approve button, e.g. "Setujui dan buat file".
	ApproveLabel string   `json:"approveLabel"`
	Fields       []Field  `json:"fields"`
	Tables       []Table  `json:"tables,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

type Field struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Flag: worth a second look, e.g. a bank account changed in the last
	// 30 days.
	Flag          bool `json:"flag,omitempty"`
	FromAssistant bool `json:"fromAssistant,omitempty"`
}

type Table struct {
	Title   string   `json:"title"`
	Headers []string `json:"headers"`
	Rows    []Row    `json:"rows"`
}

type Row struct {
	Cells []string `json:"cells"`
	Flag  bool     `json:"flag,omitempty"`
}

// Check is what an action finds when it checks a request: what the admin
// approves, and what the assistant is told.
type Check struct {
	Details Details
	// Summary is told to the assistant: counts and totals, never account
	// numbers.
	Summary map[string]any
}

func (d Details) fingerprint() string {
	data, _ := json.Marshal(d)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// File is made by an approved action and goes only to the admin's browser,
// never to the assistant or the database.
type File struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Content     []byte `json:"content"`
}

// Outcome of an approved action.
type Outcome struct {
	Message string `json:"message"`
	// Result is stored and told to the assistant (get_approval_status).
	Result any   `json:"result,omitempty"`
	File   *File `json:"-"`
	// Link is a page to check the outcome on, e.g. the Vmedis page the
	// call belongs to.
	Link string `json:"-"`
}

// Action is a high-risk action.
type Action[In any] struct {
	Name        string
	Title       string
	Description string
	// Payroll: needs apotek.payroll (FR-23).
	Payroll bool
	// Explore: a Riset Vmedis call. Needs apotek.explore, and
	// explorer_write_tools switched on.
	Explore bool
	// Check validates a request and fetches what the admin approves, live.
	// It must give the same Details for the same data: no timestamps of
	// when it fetched.
	Check func(ctx context.Context, caller mcpserver.Caller, in In) (Check, error)
	// Execute runs the request once. key is the approval's ID, sent as the
	// backend's idempotency key or request ID where it takes one.
	Execute func(ctx context.Context, caller mcpserver.Caller, in In, key string) (Outcome, error)
}

// runner is an Action without its input type.
type runner interface {
	name() string
	payroll() bool
	explore() bool
	// logged is what of the inputs the activity log keeps.
	logged(inputs json.RawMessage) json.RawMessage
	check(ctx context.Context, caller mcpserver.Caller, inputs json.RawMessage) (Check, error)
	execute(ctx context.Context, caller mcpserver.Caller, inputs json.RawMessage, key string) (Outcome, error)
}

func (a Action[In]) name() string  { return a.Name }
func (a Action[In]) payroll() bool { return a.Payroll }
func (a Action[In]) explore() bool { return a.Explore }

func (a Action[In]) logged(inputs json.RawMessage) json.RawMessage {
	in, err := a.decode(inputs)
	if err != nil {
		return inputs
	}
	l, ok := any(in).(mcpserver.InputLogger)
	if !ok {
		return inputs
	}
	out, err := json.Marshal(l.LoggedInputs())
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func (a Action[In]) decode(inputs json.RawMessage) (In, error) {
	var in In
	err := json.Unmarshal(inputs, &in)
	return in, err
}

func (a Action[In]) check(ctx context.Context, caller mcpserver.Caller, inputs json.RawMessage) (Check, error) {
	in, err := a.decode(inputs)
	if err != nil {
		return Check{}, err
	}
	return a.Check(ctx, caller, in)
}

func (a Action[In]) execute(ctx context.Context, caller mcpserver.Caller, inputs json.RawMessage, key string) (Outcome, error) {
	in, err := a.decode(inputs)
	if err != nil {
		return Outcome{}, err
	}
	return a.Execute(ctx, caller, in, key)
}
