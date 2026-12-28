package connection

import (
	"slices"
	"strings"
)

// Scopes.
const (
	ScopeRead  = "apotek.read"
	ScopeWrite = "apotek.write"
	// ScopePayroll adds salary, bonus, financial journal and bank account
	// data to either access level (FR-23).
	ScopePayroll       = "apotek.payroll"
	ScopeOfflineAccess = "offline_access"
)

// AllScopes are every scope a client may ask for, as the authorization
// server's metadata and every client's allowed scopes list them.
var AllScopes = []string{ScopeRead, ScopeWrite, ScopePayroll, ScopeOfflineAccess}

// GrantedScopes is what a connection gets: the admin's choice, never more
// than the client asked for, plus offline_access when the client asked for
// it. A client that asked for none of our scopes gets the admin's choice of
// access level. apotek.payroll is granted only if the client asked for it
// by name, and only with read access.
func GrantedScopes(chosen, requested string) string {
	req := strings.Fields(requested)
	askedForAny := slices.Contains(req, ScopeRead) || slices.Contains(req, ScopeWrite) || slices.Contains(req, ScopePayroll)
	ch := strings.Fields(chosen)
	var scopes []string
	for _, s := range ch {
		if s == ScopePayroll {
			if PayrollOffered(requested) && slices.Contains(ch, ScopeRead) {
				scopes = append(scopes, s)
			}
			continue
		}
		if s != ScopeRead && s != ScopeWrite {
			continue
		}
		if !askedForAny || slices.Contains(req, s) || (s == ScopeRead && (slices.Contains(req, ScopeWrite) || slices.Contains(req, ScopePayroll))) {
			scopes = append(scopes, s)
		}
	}
	if slices.Contains(req, ScopeOfflineAccess) {
		scopes = append(scopes, ScopeOfflineAccess)
	}
	return strings.Join(scopes, " ")
}

// PayrollOffered says whether the connect page may offer apotek.payroll:
// only when the client asked for it.
func PayrollOffered(requested string) bool {
	return slices.Contains(strings.Fields(requested), ScopePayroll)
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
