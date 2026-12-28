package connection

import (
	"slices"
	"strings"
)

// Scopes.
const (
	ScopeRead          = "apotek.read"
	ScopeWrite         = "apotek.write"
	ScopeOfflineAccess = "offline_access"
)

// GrantedScopes is what a connection gets: the admin's choice, never more
// than the client asked for, plus offline_access when the client asked for
// it. A client that asked for none of our scopes gets the admin's choice.
func GrantedScopes(chosen, requested string) string {
	req := strings.Fields(requested)
	askedForAny := slices.Contains(req, ScopeRead) || slices.Contains(req, ScopeWrite)
	var scopes []string
	for _, s := range strings.Fields(chosen) {
		if !askedForAny || slices.Contains(req, s) || (s == ScopeRead && slices.Contains(req, ScopeWrite)) {
			scopes = append(scopes, s)
		}
	}
	if slices.Contains(req, ScopeOfflineAccess) {
		scopes = append(scopes, ScopeOfflineAccess)
	}
	return strings.Join(scopes, " ")
}

func splitScopes(s string) []string {
	var out []string
	start := -1
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ' ' {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	return slices.Compact(out)
}
