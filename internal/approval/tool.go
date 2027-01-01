package approval

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/turfaa/apotek-mcp/internal/connection"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Store is where tools keep approvals.
type Store interface {
	Create(ctx context.Context, a Approval) error
	Get(ctx context.Context, id string) (Approval, error)
}

// Actions are the high-risk actions, by tool name, for the dashboard's
// endpoints to check and run.
type Actions map[string]runner

// WithoutPayroll is the actions that don't need payroll data: with
// payroll_tools off, even pending payroll approvals can't run.
func (as Actions) WithoutPayroll() Actions {
	out := Actions{}
	for name, a := range as {
		if !a.payroll() {
			out[name] = a
		}
	}
	return out
}

// WithoutExplore is the actions that aren't Riset Vmedis calls: with
// explorer_write_tools off, even pending ones can't run.
func (as Actions) WithoutExplore() Actions {
	out := Actions{}
	for name, a := range as {
		if !a.explore() {
			out[name] = a
		}
	}
	return out
}

// Tools turns actions into tools, and registers them in Actions.
type Tools struct {
	Store        Store
	DashboardURL string
	Actions      Actions
	now          func() time.Time
}

func NewTools(store Store, dashboardURL string) *Tools {
	return &Tools{Store: store, DashboardURL: dashboardURL, Actions: Actions{}, now: time.Now}
}

// Result of a high-risk tool.
type requested struct {
	Status      string         `json:"status"`
	ApprovalID  string         `json:"approval_id"`
	ApprovalURL string         `json:"approval_url"`
	ExpiresAt   time.Time      `json:"expires_at"`
	Summary     map[string]any `json:"summary"`
	Note        string         `json:"note"`
}

const approvalNote = " Nothing happens until the admin approves: this returns an approval link for the admin to open in the dashboard, check and approve within 15 minutes. You can't approve it. Check the outcome with get_approval_status."

// Add registers an action and returns its tool.
func Add[In any](t *Tools, a Action[In]) mcpserver.Tool {
	t.Actions[a.Name] = a
	tool := mcpserver.Tool{Name: a.Name, Scope: connection.ScopeWrite, Write: true, Approval: true, Payroll: a.Payroll, PayrollData: a.Payroll || a.Explore, Explore: a.Explore}
	f, tr := false, true
	handle := func(ctx context.Context, caller mcpserver.Caller, in In) (any, error) {
		c, err := a.Check(ctx, caller, in)
		if err != nil {
			return nil, err
		}
		inputs, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		summary := map[string]any{"action": a.Name}
		for k, v := range c.Summary {
			summary[k] = v
		}
		summaryJSON, _ := json.Marshal(summary)
		now := t.now()
		ap := Approval{
			ID:           rand.Text(),
			ConnectionID: caller.ConnectionID,
			ClientID:     caller.ClientID,
			AdminEmail:   caller.Email,
			AdminName:    caller.Name,
			Tool:         a.Name,
			Inputs:       inputs,
			Summary:      summaryJSON,
			Fingerprint:  c.Details.fingerprint(),
			CreatedAt:    now,
			ExpiresAt:    now.Add(Lifetime),
		}
		if err := t.Store.Create(ctx, ap); err != nil {
			return nil, err
		}
		return requested{
			Status:      "approval_required",
			ApprovalID:  ap.ID,
			ApprovalURL: t.DashboardURL + "/assistant/approvals/" + ap.ID,
			ExpiresAt:   ap.ExpiresAt,
			Summary:     summary,
			Note:        "Nothing has been done yet. Give the admin this link: they check the details there and approve or refuse, within 15 minutes.",
		}, nil
	}
	tool.Add = func(server *mcp.Server, s *mcpserver.Server) {
		mcp.AddTool(server, &mcp.Tool{
			Name:        a.Name,
			Title:       a.Title,
			Description: a.Description + approvalNote,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &tr, IdempotentHint: false, OpenWorldHint: &f},
		}, mcpserver.Run(s, tool, handle))
	}
	return tool
}

type StatusInput struct {
	ID string `json:"id" jsonschema:"The approval_id a high-risk tool returned."`
}

type status struct {
	ID        string          `json:"id"`
	Tool      string          `json:"tool"`
	Status    string          `json:"status"`
	Meaning   string          `json:"meaning"`
	CreatedAt time.Time       `json:"createdAt"`
	ExpiresAt time.Time       `json:"expiresAt"`
	DecidedAt *time.Time      `json:"decidedAt,omitempty"`
	Outcome   string          `json:"outcome,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

var meanings = map[string]string{
	StatusPending:   "Waiting for the admin to approve or refuse it in the dashboard.",
	StatusApproved:  "Approved; it is running now.",
	StatusRejected:  "The admin refused it. Nothing was done.",
	StatusExpired:   "Not decided within 15 minutes. Nothing was done; ask again if it's still wanted.",
	StatusSucceeded: "Approved and done.",
	StatusFailed:    "Approved, but it failed. Nothing was done; see outcome.",
	StatusUnknown:   "Approved and sent, but not confirmed: it may or may not have been done (\"perlu dicek\"). The admin must check before asking again. It is never retried on its own.",
}

// StatusTool is get_approval_status. A connection sees only the approvals
// it asked for: another connection of the same admin may lack payroll.
func StatusTool(store Store) mcpserver.Tool {
	return mcpserver.ReadTool[StatusInput]{
		Name:        "get_approval_status",
		Title:       "Get an approval's status",
		Description: "Whether a high-risk action (a bank file, a bank account change, a journal post, a purchase order cancellation, a deletion) was approved, refused or done, and its outcome. Files it made go only to the admin's browser.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in StatusInput) (any, error) {
			a, err := store.Get(ctx, in.ID)
			if errors.Is(err, ErrNotFound) || (err == nil && (a.AdminEmail != caller.Email || a.ConnectionID != caller.ConnectionID)) {
				return nil, fmt.Errorf("approval %q: %w", in.ID, mcpserver.UserError{Message: "There's no approval with that ID for your account."})
			}
			if err != nil {
				return nil, err
			}
			return status{ID: a.ID, Tool: a.Tool, Status: a.Status, Meaning: meanings[a.Status], CreatedAt: a.CreatedAt,
				ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt, Outcome: a.Outcome, Result: a.Result}, nil
		},
	}.Tool()
}
