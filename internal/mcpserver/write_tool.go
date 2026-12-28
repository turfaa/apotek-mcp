package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/turfaa/apotek-mcp/internal/connection"
)

// WriteInput is embedded in every write tool's input.
type WriteInput struct {
	AllowDuplicate bool `json:"allowDuplicate,omitempty" jsonschema:"Make the change even if the same call was made less than 2 minutes ago. Leave false unless the user asked for the same change twice on purpose."`
}

func (w WriteInput) duplicateAllowed() bool { return w.AllowDuplicate }

// WriteTool describes a tool that changes data (FR-5). The change is saved
// under the connection's admin (FR-7) and runs once when repeated within 2
// minutes (FR-8).
type WriteTool[In any] struct {
	Name        string
	Title       string
	Description string
	// Payroll: needs apotek.payroll (FR-23).
	Payroll bool
	// Live: reaches Vmedis, under the lower rate limit (NFR-2).
	Live bool
	// Idempotent: repeating the call leaves the same state (a set, not an
	// add).
	Idempotent bool
	Handle     func(ctx context.Context, caller Caller, in In) (any, error)
}

const writeNote = " Saved under your name, as from the dashboard. The same call repeated within 2 minutes isn't made again."

func (w WriteTool[In]) Tool() Tool {
	t := Tool{Name: w.Name, Scope: connection.ScopeWrite, Write: true, Live: w.Live, Payroll: w.Payroll, PayrollData: w.Payroll}
	desc := w.Description + writeNote
	if w.Live {
		desc += " Reaches Vmedis: at most 10 such calls a minute."
	}
	desc += dataNote
	f := false
	t.Add = func(server *mcp.Server, s *Server) {
		mcp.AddTool(server, &mcp.Tool{
			Name:        w.Name,
			Title:       w.Title,
			Description: desc,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &f, IdempotentHint: w.Idempotent, OpenWorldHint: &f},
		}, Run(s, t, w.Handle))
	}
	return t
}
