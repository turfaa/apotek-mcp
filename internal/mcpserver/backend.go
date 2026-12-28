package mcpserver

import (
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
func (b *Backend) Get(ctx context.Context, caller Caller, path string, query url.Values, out any) (_ http.Header, err error) {
	ctx, span := telemetry.StartSpan(ctx, b.span, attribute.String("apotek.path", path))
	defer telemetry.EndSpan(span, &err)

	u := b.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Email", caller.Email)
	req.Header.Set("X-Name", url.PathEscape(caller.Name))

	resp, err := b.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout") {
			return nil, fmt.Errorf("%s: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " took too long to answer. Try again later, or ask for less (a shorter period)."})
		}
		return nil, fmt.Errorf("%s: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " could not be reached. Try again later."})
	}
	defer resp.Body.Close()

	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		msg := fmt.Sprintf("The pharmacy's %s answered with an error (%d).", b.Name, resp.StatusCode)
		if m := errorMessage(body); m != "" && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound) {
			msg = fmt.Sprintf("The pharmacy's %s refused the request (%d): %s", b.Name, resp.StatusCode, m)
		}
		return nil, fmt.Errorf("%s answered %d: %s: %w", b.Name, resp.StatusCode, body, UserError{Message: msg})
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return nil, fmt.Errorf("decode %s response: %w: %w", b.Name, err, UserError{Message: "The pharmacy's " + b.Name + " answered in a form this server doesn't understand, so nothing is shown rather than a guess. Tell the developer."})
	}
	return resp.Header, nil
}

// errorMessage is the "error" or "message" of a JSON error body, cut short.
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
		m = s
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
