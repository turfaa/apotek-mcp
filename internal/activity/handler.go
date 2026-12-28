package activity

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/httpjson"
)

// Handler serves the activity log to the dashboard (FR-11), on the
// cluster-only port.
type Handler struct {
	guard *auth.Guard
	db    *Database
}

func NewHandler(guard *auth.Guard, db *Database) *Handler {
	return &Handler{guard: guard, db: db}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/activity", h.guard.Admin(func(w http.ResponseWriter, r *http.Request, _ auth.Admin) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		calls, err := h.db.Activity(r.Context(), limit)
		if err != nil {
			slog.ErrorContext(r.Context(), "Listing activity", "error", err)
			httpjson.WriteError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
			return
		}
		if calls == nil {
			calls = []ToolCall{}
		}
		httpjson.Write(w, http.StatusOK, map[string]any{"activity": calls})
	}))
	return mux
}
