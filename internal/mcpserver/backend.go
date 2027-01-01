package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Backend is one of the pharmacy's JSON APIs inside the cluster. Tools read
// it with GET only: it has no other method, so no read tool can change data.
type Backend struct {
	// Name is how errors name the service, e.g. "inventory service
	// (vmedis-proxy-api)".
	Name    string
	baseURL string
	http    *http.Client
	span    string
}

// NewBackend: span names the client's spans, e.g. "vmedis.Client.Get".
func NewBackend(name, baseURL, span string, timeout time.Duration) *Backend {
	return &Backend{
		Name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: timeout, Transport: otelhttp.NewTransport(http.DefaultTransport)},
		span:    span,
	}
}

// Get sends GET path?query with the caller's identity, the way the
// dashboard's proxy sends it: X-Email, and X-Name percent-encoded as
// encodeURIComponent does (a space is %20, never +, because apotek-hris
// decodes it with url.PathUnescape). It decodes a 200 into out and returns
// the response headers.
//
// 400 and 404 become a UserError with the service's own message, which is
// about the request (an unknown invoice number, a bad date). Other failures
// name the service without its address (FR-16).
func (b *Backend) Get(ctx context.Context, caller Caller, path string, query url.Values, out any) (http.Header, error) {
	return b.do(ctx, caller, http.MethodGet, path, query, nil, nil, out)
}

// do sends one request. out may be *[]byte for a body that isn't JSON.
func (b *Backend) do(ctx context.Context, caller Caller, method, path string, query url.Values, body []byte, headers map[string]string, out any) (_ http.Header, err error) {
	return b.send(ctx, caller, method, method == http.MethodGet, path, query, body, headers, out)
}

// send sends one request. read: it changes nothing, so a failure is never
// an unknown outcome.
func (b *Backend) send(ctx context.Context, caller Caller, method string, read bool, path string, query url.Values, body []byte, headers map[string]string, out any) (_ http.Header, err error) {
	ctx, span := telemetry.StartSpan(ctx, b.span, attribute.String("apotek.path", path), attribute.String("http.request.method", method))
	// The span records an error answer by its status only: the service's
	// message may repeat the request (Riset Vmedis' parameters, for one).
	var spanErr error
	defer func() {
		if spanErr == nil {
			spanErr = err
		}
		telemetry.EndSpan(span, &spanErr)
	}()

	u := b.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("X-Email", caller.Email)
	req.Header.Set("X-Name", url.PathEscape(caller.Name))

	resp, err := b.http.Do(req)
	if err != nil {
		if !read {
			// The request may have reached the service: whether the change
			// was made is unknown.
			return nil, fmt.Errorf("%s: %w: %w", b.Name, err, ErrUnknownOutcome{Service: b.Name})
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout") {
			return nil, fmt.Errorf("%s: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " took too long to answer. Try again later, or ask for less (a shorter period)."})
		}
		return nil, fmt.Errorf("%s: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " could not be reached. Try again later."})
	}
	defer resp.Body.Close()

	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		spanErr = fmt.Errorf("%s answered %d", b.Name, resp.StatusCode)
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		msg := fmt.Sprintf("The pharmacy's %s answered with an error (%d).", b.Name, resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusForbidden,
			http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
			if m := errorMessage(body); m != "" {
				msg = fmt.Sprintf("The pharmacy's %s refused the request (%d): %s", b.Name, resp.StatusCode, m)
			}
		default:
			if read && resp.StatusCode == http.StatusGatewayTimeout {
				if m := errorMessage(body); m != "" {
					msg = fmt.Sprintf("The pharmacy's %s gave up waiting (%d): %s", b.Name, resp.StatusCode, m)
				}
			}
			if !read && resp.StatusCode >= 500 {
				return nil, fmt.Errorf("%s answered %d: %q: %w", b.Name, resp.StatusCode, errorMessage(body), ErrUnknownOutcome{Service: b.Name, Detail: errorMessage(body)})
			}
		}
		// Only the service's message, never its whole body, which may echo
		// the request.
		return nil, fmt.Errorf("%s answered %d: %q: %w", b.Name, resp.StatusCode, errorMessage(body), UserError{Message: msg})
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return resp.Header, nil
	}
	if raw, ok := out.(*[]byte); ok {
		*raw, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil && !read {
			return nil, fmt.Errorf("read %s response: %w: %w", b.Name, err, ErrUnknownOutcome{Service: b.Name})
		}
		return resp.Header, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		if !read {
			// Accepted, but what was done can't be read: never "nothing
			// was done", which would invite a second try.
			return nil, fmt.Errorf("decode %s response: %w: %w", b.Name, err, ErrUnknownOutcome{Service: b.Name})
		}
		return nil, fmt.Errorf("decode %s response: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " answered in a form this server doesn't understand, so nothing is shown rather than a guess. Tell the developer."})
	}
	return resp.Header, nil
}

// UserMessage is what an error says to an assistant: a UserError's or an
// unknown outcome's message, never the error's details.
func UserMessage(err error) string {
	var ue UserError
	if errors.As(err, &ue) {
		return ue.Message
	}
	var unknown ErrUnknownOutcome
	if errors.As(err, &unknown) {
		return unknown.Error()
	}
	return "Something went wrong."
}

// ErrUnknownOutcome: a change was sent but its answer never came, or the
// service failed while handling it. It may or may not have been made.
type ErrUnknownOutcome struct {
	Service string
	// CheckIn is where to check, e.g. "Vmedis"; the dashboard when empty.
	CheckIn string
	// Link is the page to check on, shown on the approval page.
	Link string
	// Detail is the service's own message, if it sent one. It may repeat the
	// request, so Error leaves it out.
	Detail string
	// Reason is why it wasn't confirmed, which Error does say: only for
	// outcomes kept out of the logs, such as Riset Vmedis'.
	Reason string
}

func (e ErrUnknownOutcome) Error() string {
	where := e.CheckIn
	if where == "" {
		where = "the dashboard"
	}
	msg := "The pharmacy's " + e.Service + " didn't confirm the change, so it may or may not have been made. Check in " + where + " before trying again."
	if e.Reason != "" {
		msg += " Its answer: " + e.Reason
	}
	return msg
}

// Writer changes data in one backend. Only write tools and approved
// actions get one; read tools get the Backend, which can only GET.
type Writer struct{ b *Backend }

// NewWriter: like NewBackend, for changes.
func NewWriter(name, baseURL, span string, timeout time.Duration) *Writer {
	return &Writer{b: NewBackend(name, baseURL, span, timeout)}
}

// Get reads, e.g. to check data before changing it.
func (w *Writer) Get(ctx context.Context, caller Caller, path string, query url.Values, out any) (http.Header, error) {
	return w.b.Get(ctx, caller, path, query, out)
}

// Send sends method path with body as JSON (nil: no body) and decodes a
// 2xx answer into out (nil: ignored; *[]byte: raw). headers are extra
// request headers, e.g. Idempotency-Key.
func (w *Writer) Send(ctx context.Context, caller Caller, method, path string, query url.Values, body any, headers map[string]string, out any) (http.Header, error) {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	return w.b.do(ctx, caller, method, path, query, data, headers, out)
}

// Query POSTs a request that changes nothing, such as a search whose
// filters are a JSON body: a failure is an error to show, never an unknown
// outcome.
func (w *Writer) Query(ctx context.Context, caller Caller, path string, body any, out any) (http.Header, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return w.b.send(ctx, caller, http.MethodPost, true, path, nil, data, nil, out)
}

// errorMessage is the "error" or "message" of a JSON error body, cut short.
// With both, "error" is a code and "message" explains it: both are kept.
func errorMessage(body []byte) string {
	var e struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	m := e.Message
	if s, ok := e.Error.(string); ok && s != "" {
		if m == "" || m == s {
			m = s
		} else {
			m += " (" + s + ")"
		}
	} else if obj, ok := e.Error.(map[string]any); ok {
		if s, ok := obj["message"].(string); ok {
			m = s
		}
	}
	m = strings.TrimSpace(m)
	if len(m) > 300 {
		m = m[:300] + "…"
	}
	return m
}

// Getter reads from a backend: a Backend or a Writer.
type Getter interface {
	Get(ctx context.Context, caller Caller, path string, query url.Values, out any) (http.Header, error)
}
