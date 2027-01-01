// Package fakebackend fakes vmedis-proxy-api and apotek-hris for tests. It
// serves the fixtures, and checks every request and response against the
// backends' OpenAPI specs (NFR-7): an undeclared parameter, a wrong type or
// a field the spec doesn't have fails the test. It also fails the test on
// any request with a method other than GET, unless the test allows writes:
// then the body is checked against the spec too, and the answer is a
// fixture or an example generated from the spec.
//
// The specs in openapi/ are copies; CI replaces them with the backends'
// latest before testing (scripts/update-specs.sh).
package fakebackend

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

//go:embed openapi/*.yaml
var specs embed.FS

// Specs loads both specs: "vmedis" and "hris".
func Specs() (map[string]*Spec, error) {
	out := map[string]*Spec{}
	for name, file := range map[string]string{"vmedis": "openapi/vmedis-proxy-api.yaml", "hris": "openapi/apotek-hris.yaml"} {
		data, err := specs.ReadFile(file)
		if err != nil {
			return nil, err
		}
		s, err := LoadSpec(name, data)
		if err != nil {
			return nil, err
		}
		out[name] = s
	}
	return out, nil
}

// ExplorerRead is the one POST read tools may send: the Riset Vmedis read
// endpoint, which runs only what vmedis-proxy-api classes as reads. Its
// body is checked, and it is answered with its fixture, like a GET.
const ExplorerRead = "/api/v1/vmedis/explorer/read"

// Fixtures of a backend.
func Fixtures(backend string) map[string]string {
	if backend == "hris" {
		return HRIS
	}
	return Vmedis
}

// Request is one request a backend received.
type Request struct {
	Backend   string
	Operation string
	Header    http.Header
	Query     url.Values
	Body      []byte
}

// Server runs both fakes.
type Server struct {
	Vmedis *httptest.Server
	HRIS   *httptest.Server

	t     testing.TB
	roles func(email string) string

	mu        sync.Mutex
	requests  []Request
	writes    bool
	overrides map[string]func(url.Values) string
	// failures answer a write with a status and body that break the spec
	// on purpose: a 5xx, or a 200 nobody can read.
	failures map[string]failure
}

type failure struct {
	status int
	body   string
}

// Fail makes a backend answer an operation, after checking the request, with
// this status and body, unchecked.
func (s *Server) Fail(backend, op string, status int, body string) {
	s.mu.Lock()
	if s.failures == nil {
		s.failures = map[string]failure{}
	}
	s.failures[backend+" "+op] = failure{status, body}
	s.mu.Unlock()
}

// AllowWrites lets tools send writes.
func (s *Server) AllowWrites() {
	s.mu.Lock()
	s.writes = true
	s.mu.Unlock()
}

// Set makes a backend ("vmedis", "hris") answer an operation ("PUT
// /api/v1/...") with body instead of its fixture. The body must still
// follow the spec.
func (s *Server) Set(backend, op, body string) {
	s.SetFunc(backend, op, func(url.Values) string { return body })
}

// SetFunc is Set with a body made for each request's query, for operations
// whose filters or paging matter to the test.
func (s *Server) SetFunc(backend, op string, body func(query url.Values) string) {
	s.mu.Lock()
	if s.overrides == nil {
		s.overrides = map[string]func(url.Values) string{}
	}
	s.overrides[backend+" "+op] = body
	s.mu.Unlock()
}

// Writes are the requests other than GET received so far, besides the role
// check.
func (s *Server) Writes() []Request {
	var out []Request
	for _, r := range s.Requests() {
		if !strings.HasPrefix(r.Operation, "GET ") && r.Operation != "POST /api/v1/users/login" {
			out = append(out, r)
		}
	}
	return out
}

// New starts both fakes. roles gives the role vmedis-proxy-api's login
// answers for an email; "ERR" answers 500.
func New(t testing.TB, roles func(email string) string) *Server {
	t.Helper()
	sp, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{t: t, roles: roles}
	s.Vmedis = httptest.NewServer(s.handler(sp["vmedis"], Vmedis))
	s.HRIS = httptest.NewServer(s.handler(sp["hris"], HRIS))
	t.Cleanup(s.Vmedis.Close)
	t.Cleanup(s.HRIS.Close)
	return s
}

// Requests returns what the fakes received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Reset forgets the requests received so far.
func (s *Server) Reset() {
	s.mu.Lock()
	s.requests = nil
	s.mu.Unlock()
}

func (s *Server) handler(spec *Spec, fixtures map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, vars, ok := spec.Match(r.Method, r.URL.Path)
		if !ok {
			s.t.Errorf("%s fake: %s %s isn't in the spec", spec.Name, r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, Request{Backend: spec.Name, Operation: op.String(), Header: r.Header.Clone(), Query: r.URL.Query(), Body: body})
		writes := s.writes
		overrideFunc, overridden := s.overrides[spec.Name+" "+op.String()]
		fail, failing := s.failures[spec.Name+" "+op.String()]
		s.mu.Unlock()
		var override string
		if overridden {
			override = overrideFunc(r.URL.Query())
		}

		// The only non-GET request allowed: the role check, which isn't a
		// tool and changes nothing.
		if op.String() == "POST /api/v1/users/login" && spec.Name == "vmedis" {
			var login struct{ Email string }
			_ = json.Unmarshal(body, &login)
			role := s.roles(login.Email)
			if role == "ERR" {
				http.Error(w, `{"error":"down"}`, http.StatusInternalServerError)
				return
			}
			if role == "" {
				role = "guest"
			}
			s.answer(w, spec, op, fmt.Sprintf(`{"email":%q,"role":%q}`, login.Email, role), nil)
			return
		}
		for _, e := range spec.CheckRequest(op, vars, r.URL.Query(), r.Header) {
			s.t.Errorf("%s fake: request doesn't follow the spec: %s", spec.Name, e)
		}
		if r.Method != http.MethodGet && !(spec.Name == "vmedis" && op.String() == "POST "+ExplorerRead) {
			if !writes {
				s.t.Errorf("%s fake: a tool sent %s: read tools may only GET", spec.Name, op)
				http.Error(w, `{"error":"read only"}`, http.StatusMethodNotAllowed)
				return
			}
			for _, e := range spec.CheckRequestBody(op, body) {
				s.t.Errorf("%s fake: %s", spec.Name, e)
			}
			if failing {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(fail.status)
				_, _ = w.Write([]byte(fail.body))
				return
			}
			status, media, out := spec.Success(op)
			if overridden {
				out = []byte(override)
			}
			if media == "application/json" {
				for _, e := range spec.CheckResponse(op, status, out) {
					s.t.Errorf("%s fake: answer doesn't follow the spec: %s", spec.Name, e)
				}
			}
			for _, h := range spec.ResponseHeaders(op, status) {
				switch h {
				case "Content-Disposition":
					w.Header().Set(h, `attachment; filename="fake.txt"`)
				default:
					w.Header().Set(h, "7")
				}
			}
			if media != "" {
				w.Header().Set("Content-Type", media)
			}
			w.WriteHeader(status)
			_, _ = w.Write(out)
			return
		}
		if r.Method != http.MethodGet {
			// The explorer's read: its body follows the spec too.
			for _, e := range spec.CheckRequestBody(op, body) {
				s.t.Errorf("%s fake: %s", spec.Name, e)
			}
			if failing {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(fail.status)
				_, _ = w.Write([]byte(fail.body))
				return
			}
		}
		fixture, ok := fixtures[op.String()]
		if overridden {
			fixture, ok = override, true
		}
		if !ok {
			// No fixture: an example generated from the spec.
			_, media, out := spec.Success(op)
			if media != "application/json" {
				s.t.Errorf("%s fake: no fixture for %s", spec.Name, op)
				http.NotFound(w, r)
				return
			}
			fixture = string(out)
		}
		s.answer(w, spec, op, fixture, ResponseHeaders[spec.Name+" "+op.String()])
	})
}

func (s *Server) answer(w http.ResponseWriter, spec *Spec, op Operation, body string, headers map[string]string) {
	for _, e := range spec.CheckResponse(op, http.StatusOK, []byte(body)) {
		s.t.Errorf("%s fake: fixture doesn't follow the spec: %s", spec.Name, e)
	}
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}
