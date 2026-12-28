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
	} {
		if got := GrantedScopes(tc.chosen, tc.requested); got != tc.want {
			t.Errorf("GrantedScopes(%q, %q) = %q, want %q", tc.chosen, tc.requested, got, tc.want)
		}
	}
}
