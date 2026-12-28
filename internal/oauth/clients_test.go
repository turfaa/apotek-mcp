package oauth

import (
	"context"
	"net/http"
	"testing"

	"github.com/luikyv/go-oidc/pkg/goidc"
)

func TestAllowedClientHost(t *testing.T) {
	for id, want := range map[string]bool{
		"https://claude.ai/oauth/claude-code-client-metadata": true,
		"https://chatgpt.com/oauth/client.json":               true,
		"http://claude.ai/oauth/x":                            false,
		"https://claude.ai.evil.example/x":                    false,
		"https://evil.example/claude.ai":                      false,
		"https://sub.claude.ai/x":                             false,
		"https://claude.ai:443/x":                             false,
		"https://u:p@claude.ai/x":                             false,
		"https://CLAUDE.AI/x":                                 false,
		"claude.ai/x":                                         false,
		"":                                                    false,
	} {
		if got := AllowedClientHost(id); got != want {
			t.Errorf("AllowedClientHost(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestDocumentClientRefusesOtherHostsAndRedirects(t *testing.T) {
	called := 0
	c := documentClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called++
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://evil.example/doc"}}, Body: http.NoBody, Request: r}, nil
	}))
	if _, err := c.Get("https://evil.example/doc"); err == nil || called != 0 {
		t.Fatalf("fetched from a host that isn't allowed: err=%v calls=%d", err, called)
	}
	resp, err := c.Get("https://claude.ai/doc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || called != 1 {
		t.Fatalf("followed a redirect: status=%d calls=%d", resp.StatusCode, called)
	}
}

func TestLoopbackRedirect(t *testing.T) {
	native := &goidc.Client{RedirectURIs: []string{"http://localhost/callback"}}
	web := &goidc.Client{RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}}
	for _, tc := range []struct {
		c    *goidc.Client
		ru   string
		want string
	}{
		{native, "http://localhost:5555/callback", "http://localhost:5555/callback"},
		{native, "http://localhost:5555/callback/x", ""},
		{native, "http://localhost:5555/callback?x=1", ""},
		{native, "http://localhost.evil.example:5555/callback", ""},
		{native, "https://localhost:5555/callback", ""},
		{native, "http://localhost:123456/callback", ""},
		{web, "http://localhost:5555/callback", ""},
	} {
		ctx := context.WithValue(context.Background(), redirectKey{}, tc.ru)
		if got := loopbackRedirect(ctx, tc.c); got != tc.want {
			t.Errorf("loopbackRedirect(%q) = %q, want %q", tc.ru, got, tc.want)
		}
	}
}

func TestHandleClientKeepsOnlyAllowedRedirects(t *testing.T) {
	c := &goidc.Client{ID: "https://chatgpt.com/oauth/client.json"}
	c.RedirectURIs = []string{"https://chatgpt.com/connector_platform_oauth_redirect", "https://evil.example/cb"}
	c.GrantTypes = []goidc.GrantType{goidc.GrantAuthorizationCode, goidc.GrantRefreshToken, goidc.GrantClientCredentials}
	if err := handleClient(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(c.RedirectURIs) != 1 || c.RedirectURIs[0] != "https://chatgpt.com/connector_platform_oauth_redirect" {
		t.Fatalf("redirects: %v", c.RedirectURIs)
	}
	if len(c.GrantTypes) != 2 {
		t.Fatalf("grant types: %v", c.GrantTypes)
	}
	if c.ScopeIDs != "apotek.read apotek.write offline_access" {
		t.Fatalf("scopes: %q", c.ScopeIDs)
	}
}

func TestGrantedScopes(t *testing.T) {
	if got := GrantedScopes("apotek.read", "apotek.read apotek.write offline_access"); got != "apotek.read offline_access" {
		t.Errorf("got %q", got)
	}
	if got := GrantedScopes("apotek.read apotek.write", "apotek.read"); got != "apotek.read" {
		t.Errorf("got %q", got)
	}
}

func TestGrantedScopesCappedByRequest(t *testing.T) {
	for _, tc := range []struct{ chosen, requested, want string }{
		{"apotek.read apotek.write", "apotek.read apotek.write offline_access", "apotek.read apotek.write offline_access"},
		{"apotek.read apotek.write", "apotek.write", "apotek.read apotek.write"},
		{"apotek.read", "apotek.write", "apotek.read"},
		{"apotek.read apotek.write", "", "apotek.read apotek.write"},
	} {
		if got := GrantedScopes(tc.chosen, tc.requested); got != tc.want {
			t.Errorf("GrantedScopes(%q, %q) = %q, want %q", tc.chosen, tc.requested, got, tc.want)
		}
	}
}
