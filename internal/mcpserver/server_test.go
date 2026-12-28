package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/turfaa/apotek-mcp/internal/activity"
	"github.com/turfaa/apotek-mcp/internal/connection"
)

const resource = "https://mcp.example/mcp"

type fakeStore struct {
	access connection.Access
	recent int
	live   int
	logged []activity.ToolCall
}

func (f *fakeStore) AccessToken(_ context.Context, v string) (connection.Access, error) {
	f.access.ExpiresAt = time.Now().Add(time.Hour)
	if v != "good" {
		return connection.Access{}, connection.ErrNotFound
	}
	return f.access, nil
}

func (f *fakeStore) RecentCalls(_ context.Context, _ string, _ time.Time, liveOnly bool) (int, error) {
	if liveOnly {
		return f.live, nil
	}
	return f.recent, nil
}

func (f *fakeStore) LogToolCall(_ context.Context, c activity.ToolCall) error {
	f.logged = append(f.logged, c)
	return nil
}

func (f *fakeStore) Touch(context.Context, string, time.Time) error { return nil }

type fakeRoles map[string]string

func (f fakeRoles) Role(_ context.Context, email string) (string, error) {
	if r, ok := f[email]; ok {
		return r, nil
	}
	return "", errors.New("down")
}

func TestVerifyRefusesAnotherAudience(t *testing.T) {
	st := &fakeStore{access: connection.Access{ConnectionID: "c", AdminEmail: "a@example.com", Scopes: []string{connection.ScopeRead}, Resources: []string{"https://other.example/mcp"}}}
	s := New(resource, st, st, fakeRoles{}, nil)
	if _, err := s.verify(context.Background(), "good", nil); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("token for another resource: %v", err)
	}
	st.access.Resources = nil
	if _, err := s.verify(context.Background(), "good", nil); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("token without a resource: %v", err)
	}
	if _, err := s.verify(context.Background(), "bad", nil); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("unknown token: %v", err)
	}
	st.access.Resources = []string{resource}
	if _, err := s.verify(context.Background(), "good", nil); err != nil {
		t.Fatalf("good token: %v", err)
	}
}

// callTool runs a tool's wrapped handler as the connection st.access.
func callTool(t *testing.T, s *Server, st *fakeStore, tool Tool) (*mcp.CallToolResult, bool) {
	t.Helper()
	ran := false
	h := Run(s, tool, func(context.Context, Caller, struct{}) (any, error) {
		ran = true
		return map[string]string{"ok": "yes"}, nil
	})
	// The context the bearer middleware gives a request with a good token.
	var ctx context.Context
	req := httptest.NewRequest("POST", resource, nil)
	req.Header.Set("Authorization", "Bearer good")
	auth.RequireBearerToken(s.verify, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() })).ServeHTTP(httptest.NewRecorder(), req)
	if ctx == nil {
		t.Fatal("token refused")
	}
	res, _, err := h(ctx, &mcp.CallToolRequest{}, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	return res, ran
}

func TestReadOnlyConnectionCantWrite(t *testing.T) {
	st := &fakeStore{access: connection.Access{ConnectionID: "c", AdminEmail: "a@example.com", Scopes: []string{connection.ScopeRead}, Resources: []string{resource}}}
	s := New(resource, st, st, fakeRoles{"a@example.com": "admin"}, nil)
	write := Tool{Name: "update_something", Scope: connection.ScopeWrite, Write: true}
	res, ran := callTool(t, s, st, write)
	if ran || !res.IsError {
		t.Fatalf("read-only connection ran a write tool")
	}
	if got := st.logged[len(st.logged)-1]; got.Outcome != activity.OutcomeRefused || got.Kind != "write" {
		t.Fatalf("logged %+v", got)
	}
}

func TestToolCallRefusals(t *testing.T) {
	read := Tool{Name: "search_drugs", Scope: connection.ScopeRead, Live: true}
	for name, tc := range map[string]struct {
		role         fakeRoles
		recent, live int
		outcome      string
	}{
		"admin":            {fakeRoles{"a@example.com": "admin"}, 0, 0, activity.OutcomeOK},
		"staff":            {fakeRoles{"a@example.com": "staff"}, 0, 0, activity.OutcomeRefused},
		"role unavailable": {fakeRoles{}, 0, 0, activity.OutcomeRefused},
		"rate limited":     {fakeRoles{"a@example.com": "admin"}, 60, 0, activity.OutcomeRateLimited},
		"live limited":     {fakeRoles{"a@example.com": "admin"}, 10, 10, activity.OutcomeRateLimited},
	} {
		t.Run(name, func(t *testing.T) {
			st := &fakeStore{recent: tc.recent, live: tc.live, access: connection.Access{ConnectionID: "c", AdminEmail: "a@example.com", Scopes: []string{connection.ScopeRead}, Resources: []string{resource}}}
			s := New(resource, st, st, tc.role, nil)
			_, ran := callTool(t, s, st, read)
			if ran != (tc.outcome == activity.OutcomeOK) {
				t.Fatalf("ran = %v", ran)
			}
			if len(st.logged) != 1 || st.logged[0].Outcome != tc.outcome {
				t.Fatalf("logged %+v, want outcome %s", st.logged, tc.outcome)
			}
		})
	}
}
