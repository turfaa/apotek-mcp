// Package fakebackend fakes vmedis-proxy-api and apotek-hris for tests. It
// serves the fixtures, and checks every request and response against the
// backends' OpenAPI specs (NFR-7): an undeclared parameter, a wrong type or
// a field the spec doesn't have fails the test. It also fails the test on
// any request a tool makes with a method other than GET.
//
// The specs in openapi/ are copies; CI replaces them with the backends'
// latest before testing (scripts/update-specs.sh).
package fakebackend

import (
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
}

// Server runs both fakes.
type Server struct {
	Vmedis *httptest.Server
	HRIS   *httptest.Server

	t     testing.TB
	roles func(email string) string

	mu       sync.Mutex
	requests []Request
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
		s.mu.Lock()
		s.requests = append(s.requests, Request{Backend: spec.Name, Operation: op.String(), Header: r.Header.Clone()})
		s.mu.Unlock()

		// The only non-GET request allowed: the role check, which isn't a
		// tool and changes nothing.
		if op.String() == "POST /api/v1/users/login" && spec.Name == "vmedis" {
			var body struct{ Email string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			role := s.roles(body.Email)
			if role == "ERR" {
				http.Error(w, `{"error":"down"}`, http.StatusInternalServerError)
				return
			}
			if role == "" {
				role = "guest"
			}
			s.answer(w, spec, op, fmt.Sprintf(`{"email":%q,"role":%q}`, body.Email, role), nil)
			return
		}
		if r.Method != http.MethodGet {
			s.t.Errorf("%s fake: a tool sent %s: read tools may only GET", spec.Name, op)
			http.Error(w, `{"error":"read only"}`, http.StatusMethodNotAllowed)
			return
		}
		for _, e := range spec.CheckRequest(op, vars, r.URL.Query(), r.Header) {
			s.t.Errorf("%s fake: request doesn't follow the spec: %s", spec.Name, e)
		}
		body, ok := fixtures[op.String()]
		if !ok {
			s.t.Errorf("%s fake: no fixture for %s", spec.Name, op)
			http.NotFound(w, r)
			return
		}
		s.answer(w, spec, op, body, ResponseHeaders[spec.Name+" "+op.String()])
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
