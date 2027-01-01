package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

// Refusals say what to do: reconnect with write access, reconnect with the
// payroll permission, or wait until payroll data is switched on.
func TestRefusalMessages(t *testing.T) {
	read := connection.Access{Scopes: []string{connection.ScopeRead}}
	payroll := connection.Access{Scopes: []string{connection.ScopeRead, connection.ScopePayroll}}
	write := Tool{Name: "create_x", Scope: connection.ScopeWrite, Write: true}
	risky := Tool{Name: "delete_record", Scope: connection.ScopeWrite, Write: true, Approval: true}
	readWrite := connection.Access{Scopes: []string{connection.ScopeRead, connection.ScopeWrite}}
	writesOn := New(resource, nil, nil, nil, nil).WithWrites(true, false, nil)
	allOn := New(resource, nil, nil, nil, nil).WithWrites(true, true, nil)
	salary := Tool{Name: "get_salary", Scope: connection.ScopeRead, Payroll: true}
	plain := Tool{Name: "search_drugs", Scope: connection.ScopeRead}

	on := New(resource, nil, nil, nil, nil).WithPayroll(true)
	off := New(resource, nil, nil, nil, nil)
	explore := connection.Access{Scopes: []string{connection.ScopeRead, connection.ScopeExplore}}
	exploreWrite := connection.Access{Scopes: []string{connection.ScopeRead, connection.ScopeWrite, connection.ScopeExplore}}
	exploreRead := Tool{Name: "call_vmedis", Scope: connection.ScopeRead, Live: true, Explore: true}
	exploreRequest := Tool{Name: "request_vmedis_call", Scope: connection.ScopeWrite, Write: true, Approval: true, Explore: true}
	exploreOn := New(resource, nil, nil, nil, nil).WithWrites(true, true, nil).WithExplorer(true, true)
	exploreReadsOnly := New(resource, nil, nil, nil, nil).WithWrites(true, true, nil).WithExplorer(true, false)
	for _, tc := range []struct {
		s    *Server
		a    connection.Access
		t    Tool
		want string
	}{
		{on, read, write, "Baca dan ubah"},
		// Writes need their switch, and actions needing approval theirs.
		{on, readWrite, write, "can't make changes yet"},
		{writesOn, readWrite, write, ""},
		{writesOn, readWrite, risky, "need approval"},
		{allOn, readWrite, risky, ""},
		{allOn, read, risky, "Baca dan ubah"},
		{on, read, salary, "Sertakan gaji, jurnal, dan rekening bank"},
		{off, payroll, salary, "switched off"},
		{on, payroll, salary, ""},
		{off, read, plain, ""},
		// Journals that don't need the scope still need payroll data on.
		{off, read, Tool{Name: "search_journals", Scope: connection.ScopeRead, PayrollData: true}, "switched off"},
		{on, read, Tool{Name: "search_journals", Scope: connection.ScopeRead, PayrollData: true}, ""},
		// Riset Vmedis needs apotek.explore and its switches.
		{exploreOn, read, exploreRead, "Sertakan Riset Vmedis"},
		{allOn, explore, exploreRead, "Riset Vmedis isn't available"},
		{exploreOn, explore, exploreRead, ""},
		{exploreReadsOnly, exploreWrite, exploreRequest, "Riset Vmedis isn't available"},
		{exploreOn, exploreWrite, exploreRequest, ""},
		{exploreOn, explore, exploreRequest, "Baca dan ubah"},
	} {
		got := tc.s.refusal(tc.a, tc.t)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("payroll on %v, scopes %v, tool %s: got %q, want %q", tc.s.payroll, tc.a.Scopes, tc.t.Name, got, tc.want)
		}
	}

	for _, tc := range []struct {
		s    *Server
		a    connection.Access
		want bool
	}{{on, payroll, true}, {on, read, false}, {off, payroll, false}} {
		ok, why := tc.s.payrollFor(tc.a)
		c := Caller{Payroll: ok, noPayroll: why}
		if ok != tc.want || (len(c.OmitPayroll("shiftFee")) == 0) != tc.want {
			t.Errorf("payroll on %v, scopes %v: Payroll %v, omissions %v", tc.s.payroll, tc.a.Scopes, ok, c.OmitPayroll("shiftFee"))
		}
	}
}
