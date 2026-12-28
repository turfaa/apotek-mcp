// Package auth decides who may do what: it asks vmedis-proxy-api for a user's
// current role, and guards the internal API. Every tool
// call and every connect decision checks it live (FR-1): a role is never
// taken from a token, a session or a request header.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

const roleAdmin = "admin"

// ErrUnavailable means the role couldn't be checked; the caller must refuse.
var ErrUnavailable = errors.New("the user's role could not be checked")

type Checker interface {
	Role(ctx context.Context, email string) (string, error)
}

type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient talks to vmedis-proxy-api at baseURL, its /api base.
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 5 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)},
	}
}

// Role returns the user's current role. vmedis-proxy-api caches roles for a
// minute, so a demoted admin is refused at most about a minute later.
func (c *Client) Role(ctx context.Context, email string) (_ string, err error) {
	ctx, span := telemetry.StartSpan(ctx, "auth.Client.Role")
	defer telemetry.EndSpan(span, &err)

	if email == "" {
		return "", fmt.Errorf("%w: no email", ErrUnavailable)
	}

	body, err := json.Marshal(map[string]string{"email": email})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/users/login", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: vmedis-proxy-api answered %d", ErrUnavailable, resp.StatusCode)
	}

	var user struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&user); err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !strings.EqualFold(user.Email, email) || user.Role == "" {
		return "", fmt.Errorf("%w: unexpected answer", ErrUnavailable)
	}
	return user.Role, nil
}

// IsAdmin says whether the user is an admin right now. It is false, with an
// error, when the role can't be checked.
func IsAdmin(ctx context.Context, c Checker, email string) (bool, error) {
	role, err := c.Role(ctx, email)
	if err != nil {
		return false, err
	}
	return role == roleAdmin, nil
}
