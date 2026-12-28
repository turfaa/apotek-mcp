// Package hris is the client of apotek-hris that tools read employee,
// attendance and salary data with (Client, GET only), and changes it with
// (Writer).
//
// apotek-hris checks no roles at all: apotek-mcp's own checks (the admin
// role, and the payroll permission for salary and bank data) are the only
// ones in front of it.
package hris

import (
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Client calls apotek-hris as the connection's admin.
type Client struct{ *mcpserver.Backend }

// NewClient: baseURL is apotek-hris's /api base.
func NewClient(baseURL string) *Client {
	return &Client{mcpserver.NewBackend("HR service (apotek-hris)", baseURL, "hris.Client.Get", 15*time.Second)}
}

// Writer changes data in apotek-hris. Only write tools and approved actions
// get one.
type Writer struct{ *mcpserver.Writer }

// NewWriter: posting a salary journal waits for Vmedis, so the timeout is
// longer than reads'.
func NewWriter(baseURL string) *Writer {
	return &Writer{mcpserver.NewWriter("HR service (apotek-hris)", baseURL, "hris.Writer.Send", 60*time.Second)}
}
