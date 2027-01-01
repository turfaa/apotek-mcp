// Package vmedis is the client of vmedis-proxy-api that tools read pharmacy
// data with (Client, GET only), and changes it with (Writer).
package vmedis

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Client calls vmedis-proxy-api as the connection's admin.
type Client struct{ *mcpserver.Backend }

// NewClient: baseURL is vmedis-proxy-api's /api base. The timeout covers
// live Vmedis reads (NFR-1: 30 seconds or fail clearly).
func NewClient(baseURL string) *Client {
	return &Client{mcpserver.NewBackend("inventory service (vmedis-proxy-api)", baseURL, "vmedis.Client.Get", 30*time.Second)}
}

// Explorer reads vmedis through vmedis-proxy-api's Riset Vmedis endpoints:
// it GETs, and POSTs only to the read endpoint, which runs endpoints the
// proxy classes as reads. It can't send anything else: calls that need
// approval go through a Writer, after approval.
type Explorer struct{ w *mcpserver.Writer }

// ExplorerReadPath is the only path an Explorer POSTs to.
const ExplorerReadPath = "/v1/vmedis/explorer/read"

// NewExplorer: the proxy gives vmedis 30 seconds (NFR-2).
func NewExplorer(baseURL string) *Explorer {
	return &Explorer{mcpserver.NewWriter("inventory service (vmedis-proxy-api)", baseURL, "vmedis.Explorer.Call", 45*time.Second)}
}

// Get reads an explorer endpoint, e.g. the pages of vmedis' menu.
func (e *Explorer) Get(ctx context.Context, caller mcpserver.Caller, path string, query url.Values, out any) (http.Header, error) {
	return e.w.Get(ctx, caller, path, query, out)
}

// Read runs an endpoint the proxy classes as a read, once.
func (e *Explorer) Read(ctx context.Context, caller mcpserver.Caller, body any, out any) error {
	_, err := e.w.Query(ctx, caller, ExplorerReadPath, body, out)
	return err
}

// Writer changes data in vmedis-proxy-api. Only write tools and approved
// actions get one.
type Writer struct{ *mcpserver.Writer }

// NewWriter: a longer timeout, because a change waits for Vmedis.
func NewWriter(baseURL string) *Writer {
	return &Writer{mcpserver.NewWriter("inventory service (vmedis-proxy-api)", baseURL, "vmedis.Writer.Send", 60*time.Second)}
}
