// Package vmedis is the client of vmedis-proxy-api that tools read pharmacy
// data with (Client, GET only), and changes it with (Writer).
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

// Writer changes data in vmedis-proxy-api. Only write tools and approved
// actions get one.
type Writer struct{ *mcpserver.Writer }

// NewWriter: a longer timeout, because a change waits for Vmedis.
func NewWriter(baseURL string) *Writer {
	return &Writer{mcpserver.NewWriter("inventory service (vmedis-proxy-api)", baseURL, "vmedis.Writer.Send", 60*time.Second)}
}
