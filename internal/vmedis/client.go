// Package vmedis is the client of vmedis-proxy-api that tools read pharmacy
// data with: GET only.
package vmedis

import (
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
