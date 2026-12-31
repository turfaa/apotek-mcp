// Package system holds the tools about the app itself: how fresh the data
// synced from Vmedis is, and the state of the Vmedis sessions.
package system

import (
	"context"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type SyncStatusInput struct{}

type dumpRun struct {
	Running       bool       `json:"running"`
	From          string     `json:"from,omitempty"`
	Until         string     `json:"until,omitempty"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	StopRequested bool       `json:"stopRequested,omitempty"`
	LastSyncedAt  *time.Time `json:"lastSyncedAt,omitempty"`
	LastRun       *struct {
		From       string     `json:"from"`
		Until      string     `json:"until"`
		StartedAt  time.Time  `json:"startedAt"`
		FinishedAt *time.Time `json:"finishedAt"`
		Outcome    string     `json:"outcome"`
		Error      string     `json:"error,omitempty"`
	} `json:"lastRun,omitempty"`
}

type status struct {
	Status string `json:"status"`
}

type syncStatusResult struct {
	Sales                  dumpRun `json:"sales"`
	SalesReturns           dumpRun `json:"salesReturns"`
	Purchases              dumpRun `json:"purchases"`
	Suppliers              string  `json:"suppliers"`
	Shifts                 string  `json:"shifts"`
	ReorderRecommendations string  `json:"reorderRecommendations"`
	VmedisTokenRefresh     string  `json:"vmedisTokenRefresh"`
	Note                   string  `json:"note"`
}

// GetSyncStatus is get_sync_status.
func GetSyncStatus(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SyncStatusInput]{
		Name:  "get_sync_status",
		Title: "Status sinkronisasi",
		Description: "How fresh the data copied from Vmedis is: when sales, sales returns and purchases last synced and how the last on-demand sync went, " +
			"and whether suppliers, shifts, reorder recommendations or Vmedis sessions are being refreshed right now.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, _ SyncStatusInput) (any, error) {
			var r syncStatusResult
			if _, err := v.Get(ctx, caller, "/v1/sales/dump", nil, &r.Sales); err != nil {
				return nil, err
			}
			if _, err := v.Get(ctx, caller, "/v1/sales/returns/dump", nil, &r.SalesReturns); err != nil {
				return nil, err
			}
			if _, err := v.Get(ctx, caller, "/v1/procurements/dump", nil, &r.Purchases); err != nil {
				return nil, err
			}
			for path, dst := range map[string]*string{
				"/v1/suppliers/dump/status":               &r.Suppliers,
				"/v2/shifts/dump/status":                  &r.Shifts,
				"/v1/procurements/recommendations/status": &r.ReorderRecommendations,
				"/v2/vmedis/tokens/refresh/status":        &r.VmedisTokenRefresh,
			} {
				var s status
				if _, err := v.Get(ctx, caller, path, nil, &s); err != nil {
					return nil, err
				}
				*dst = s.Status
			}
			r.Note = "lastSyncedAt is when the regular sync last finished. Drugs and stock sync continuously; stock opnames sync daily."
			return r, nil
		},
	}.Tool()
}

type TokensInput struct{}

var tokenColumns = vmedis.Columns{
	{Header: "No", Key: "no"},
	{Header: "Diinput", Key: "enteredAt"},
	{Header: "Terakhir Diperbarui", Key: "updatedAt"},
	// The token itself is a working Vmedis session: never returned.
	{Header: "Token", Key: "token", Secret: true},
	{Header: "Status", Key: "status"},
	{Header: "Versi", Key: "version"},
}

// GetVmedisTokens is get_vmedis_tokens: status only, never the token.
func GetVmedisTokens(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[TokensInput]{
		Name:  "get_vmedis_tokens",
		Title: "Token Vmedis",
		Description: "The Vmedis sessions (tokens) the app uses to read Vmedis: when each was entered and last refreshed, its status and version. " +
			"Never the token itself. If none is active, Vmedis can't be read: a new token is entered in the dashboard under Token Vmedis.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, _ TokensInput) (any, error) {
			var t vmedis.Table
			if _, err := v.Get(ctx, caller, "/v2/vmedis/tokens", nil, &t); err != nil {
				return nil, err
			}
			rows, err := t.Records(tokenColumns, "id", false)
			if err != nil {
				return nil, err
			}
			return map[string]any{"tokens": rows}, nil
		},
	}.Tool()
}
