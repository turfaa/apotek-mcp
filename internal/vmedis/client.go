// Package vmedis is the client of vmedis-proxy-api that tools read pharmacy
// data with.
package vmedis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

// Client calls vmedis-proxy-api as the connection's admin.
type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 30 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)},
	}
}

// Get sends GET path?query with X-Email and X-Name set from the caller, the
// way the dashboard's proxy sets them (the name percent-encoded).
func (c *Client) Get(ctx context.Context, caller mcpserver.Caller, path string, query url.Values, out any) (err error) {
	ctx, span := telemetry.StartSpan(ctx, "vmedis.Client.Get", attribute.String("apotek.path", path))
	defer telemetry.EndSpan(span, &err)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Email", caller.Email)
	req.Header.Set("X-Name", url.QueryEscape(caller.Name))

	resp, err := c.http.Do(req)
	if err != nil {
		return mcpserver.UserError{Message: "The pharmacy's inventory service (vmedis-proxy-api) could not be reached. Try again later."}
	}
	defer resp.Body.Close()

	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("vmedis-proxy-api answered %d: %s: %w", resp.StatusCode, body,
			mcpserver.UserError{Message: fmt.Sprintf("The pharmacy's inventory service (vmedis-proxy-api) answered with an error (%d).", resp.StatusCode)})
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out); err != nil {
		return fmt.Errorf("decode vmedis-proxy-api response: %w", err)
	}
	return nil
}
