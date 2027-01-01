package connection

import "testing"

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
		// Payroll only when asked for by name, and always with read.
		{"apotek.read apotek.payroll", "apotek.read apotek.write apotek.payroll offline_access", "apotek.read apotek.payroll offline_access"},
		{"apotek.read apotek.write apotek.payroll", "apotek.read apotek.write apotek.payroll", "apotek.read apotek.write apotek.payroll"},
		{"apotek.read apotek.payroll", "apotek.read apotek.write offline_access", "apotek.read offline_access"},
		{"apotek.read apotek.payroll", "", "apotek.read"},
		{"apotek.payroll", "apotek.payroll", ""},
		{"apotek.read apotek.payroll", "apotek.payroll", "apotek.read apotek.payroll"},
		// Riset Vmedis likewise: only when asked for by name, with read.
		{"apotek.read apotek.explore", "apotek.read apotek.write apotek.explore offline_access", "apotek.read apotek.explore offline_access"},
		{"apotek.read apotek.write apotek.explore apotek.payroll", "apotek.read apotek.write apotek.payroll apotek.explore", "apotek.read apotek.write apotek.explore apotek.payroll"},
		{"apotek.read apotek.explore", "apotek.read apotek.payroll", "apotek.read"},
		{"apotek.explore", "apotek.explore", ""},
		{"apotek.read apotek.explore", "apotek.explore", "apotek.read apotek.explore"},
		// The admin's choice can't add scopes that don't exist.
		{"apotek.read openid", "apotek.read openid", "apotek.read"},
	} {
		if got := GrantedScopes(tc.chosen, tc.requested); got != tc.want {
			t.Errorf("GrantedScopes(%q, %q) = %q, want %q", tc.chosen, tc.requested, got, tc.want)
		}
	}
}
