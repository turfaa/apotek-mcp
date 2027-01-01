package approval

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/turfaa/apotek-mcp/internal/activity"
	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/httpjson"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Log is where decisions are recorded, as writes (FR-13).
type Log interface {
	LogToolCall(ctx context.Context, c activity.ToolCall) error
}

// Handler serves the dashboard's approval endpoints, on the cluster-only
// port. Every route goes through guard.
type Handler struct {
	guard   *auth.Guard
	db      *Database
	actions Actions
	log     Log
	now     func() time.Time
}

func NewHandler(guard *auth.Guard, db *Database, actions Actions, log Log) *Handler {
	return &Handler{guard: guard, db: db, actions: actions, log: log, now: time.Now}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/approvals", h.guard.Admin(h.list))
	mux.HandleFunc("GET /internal/v1/approvals/{id}", h.guard.Admin(h.get))
	mux.HandleFunc("POST /internal/v1/approvals/{id}/approve", h.guard.Admin(h.approve))
	mux.HandleFunc("POST /internal/v1/approvals/{id}/reject", h.guard.Admin(h.reject))
	return mux
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, _ auth.Admin) {
	as, err := h.db.List(r.Context(), 100)
	if err != nil {
		internalError(w, r, "Listing approvals", err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"approvals": as})
}

type shown struct {
	Approval
	// CanDecide: the signed-in admin asked for it, and it is pending.
	CanDecide bool `json:"canDecide"`
	// Details are fetched now, for a pending approval.
	Details *Details `json:"details,omitempty"`
	// Changed: the data differs from when the assistant asked, so it can't
	// be approved.
	Changed bool `json:"changed"`
	// DetailsError: the details couldn't be fetched.
	DetailsError string `json:"detailsError,omitempty"`
}

// caller runs an approval as the admin who asked, as their connection knows
// them (FR-7). The page is the dashboard's, so payroll data is included.
func caller(ap Approval) mcpserver.Caller {
	return mcpserver.Caller{Email: ap.AdminEmail, Name: ap.AdminName, ConnectionID: ap.ConnectionID, ClientID: ap.ClientID, Payroll: true}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	ap, err := h.db.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		httpjson.WriteError(w, http.StatusNotFound, "not_found", "No such approval.")
		return
	}
	if err != nil {
		internalError(w, r, "Getting an approval", err)
		return
	}
	out := shown{Approval: ap, CanDecide: ap.Status == StatusPending && ap.AdminEmail == a.Email}
	if ap.Status == StatusPending {
		act, ok := h.actions[ap.Tool]
		if !ok {
			out.DetailsError = "This action is switched off on this server."
			out.CanDecide = false
		} else if c, err := act.check(r.Context(), caller(ap), ap.Inputs); err != nil {
			out.DetailsError = message(err)
			out.CanDecide = false
		} else {
			out.Details = &c.Details
			out.Changed = c.Details.fingerprint() != ap.Fingerprint
			out.CanDecide = out.CanDecide && !out.Changed
		}
	}
	httpjson.Write(w, http.StatusOK, out)
}

type decided struct {
	Approval Approval `json:"approval"`
	// File goes to the admin's browser only.
	File *File `json:"file,omitempty"`
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	ctx := r.Context()
	id := r.PathValue("id")
	ap, err := h.db.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		httpjson.WriteError(w, http.StatusNotFound, "not_found", "No such approval.")
		return
	}
	if err != nil {
		internalError(w, r, "Getting an approval", err)
		return
	}
	act, ok := h.actions[ap.Tool]
	if !ok {
		httpjson.WriteError(w, http.StatusConflict, "switched_off", "This action is switched off on this server.")
		return
	}

	ap, err = h.db.Decide(ctx, id, a.Email, StatusApproved)
	if !h.decideError(w, r, ap, err) {
		return
	}
	// From here it runs to the end even if the browser goes away.
	ctx = context.WithoutCancel(ctx)
	started := h.now()
	c := caller(ap)
	finish := func(status, outcome, link string, result any) {
		if err := h.db.Finish(ctx, ap.ID, status, outcome, link, result); err != nil {
			slog.ErrorContext(ctx, "Recording an approval's outcome", "error", err, "approval_id", ap.ID)
		}
		ap.Status, ap.Outcome, ap.OutcomeLink = status, outcome, link
		h.record(ctx, ap, act, started, status, outcome)
	}

	// Check the data again (the PRD's "data changed since the request").
	check, err := act.check(ctx, c, ap.Inputs)
	if err != nil {
		finish(StatusFailed, "Couldn't check the data again, so nothing was done: "+message(err), "", nil)
		httpjson.Write(w, http.StatusOK, decided{Approval: ap})
		return
	}
	if check.Details.fingerprint() != ap.Fingerprint {
		finish(StatusFailed, "The data changed after the assistant asked, so nothing was done. Ask the assistant again.", "", nil)
		httpjson.Write(w, http.StatusOK, decided{Approval: ap})
		return
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := act.execute(runCtx, c, ap.Inputs, ap.ID)
	var unknown mcpserver.ErrUnknownOutcome
	switch {
	case errors.As(err, &unknown):
		finish(StatusUnknown, unknown.Error(), unknown.Link, nil)
	case err != nil:
		finish(StatusFailed, message(err), out.Link, out.Result)
	default:
		finish(StatusSucceeded, out.Message, out.Link, out.Result)
		ap.Result = nil
		httpjson.Write(w, http.StatusOK, decided{Approval: ap, File: out.File})
		return
	}
	httpjson.Write(w, http.StatusOK, decided{Approval: ap})
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request, a auth.Admin) {
	ap, err := h.db.Decide(r.Context(), r.PathValue("id"), a.Email, StatusRejected)
	if !h.decideError(w, r, ap, err) {
		return
	}
	h.record(r.Context(), ap, h.actions[ap.Tool], h.now(), StatusRejected, "")
	httpjson.Write(w, http.StatusOK, decided{Approval: ap})
}

// decideError answers a failed decision and reports whether to go on.
func (h *Handler) decideError(w http.ResponseWriter, r *http.Request, ap Approval, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrNotFound):
		httpjson.WriteError(w, http.StatusNotFound, "not_found", "No such approval.")
	case errors.Is(err, ErrNotYours):
		httpjson.WriteError(w, http.StatusForbidden, "not_yours", "Only the admin who asked for this can decide it.")
	case errors.Is(err, ErrNotPending):
		msg := "This approval was already decided."
		switch ap.Status {
		case StatusExpired:
			msg = "This approval expired: nothing was done. Ask the assistant again."
		case StatusPending:
			msg = "The assistant's connection has ended, so this can't be approved."
		}
		httpjson.WriteError(w, http.StatusConflict, "not_pending", msg)
	default:
		internalError(w, r, "Deciding an approval", err)
	}
	return false
}

// record logs a decision as a write of the tool, under the connection that
// asked (FR-13).
func (h *Handler) record(ctx context.Context, ap Approval, act runner, started time.Time, status, outcome string) {
	result := activity.OutcomeOK
	switch status {
	case StatusFailed, StatusUnknown:
		result = activity.OutcomeError
	case StatusRejected:
		result = activity.OutcomeRefused
	}
	msg := "approval " + status
	// A Riset Vmedis outcome can repeat vmedis' answer, and with it a
	// parameter's value: the log keeps only the status (FR-17).
	if outcome != "" && (act == nil || !act.explore()) {
		msg += ": " + outcome
	}
	err := h.log.LogToolCall(context.WithoutCancel(ctx), activity.ToolCall{
		CalledAt:     started,
		ConnectionID: ap.ConnectionID,
		AdminEmail:   ap.AdminEmail,
		ClientID:     ap.ClientID,
		Tool:         ap.Tool,
		Kind:         "write",
		Inputs:       logged(act, ap.Inputs),
		Outcome:      result,
		Message:      msg,
		DurationMS:   int(h.now().Sub(started).Milliseconds()),
		TraceID:      trace.SpanFromContext(ctx).SpanContext().TraceID().String(),
	})
	if err != nil {
		slog.ErrorContext(ctx, "Logging an approval", "error", err, "approval_id", ap.ID)
	}
}

// logged is what of an approval's inputs the activity log keeps. An action
// that isn't known here (switched off) keeps nothing.
func logged(act runner, inputs json.RawMessage) json.RawMessage {
	if act == nil {
		return json.RawMessage(`{}`)
	}
	return act.logged(inputs)
}

func message(err error) string { return mcpserver.UserMessage(err) }

func internalError(w http.ResponseWriter, r *http.Request, what string, err error) {
	slog.ErrorContext(r.Context(), what, "error", err)
	httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
}
