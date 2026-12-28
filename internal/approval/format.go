package approval

import (
	"math/big"
	"strings"
	"time"
)

// Sum adds decimal amounts exactly. An amount that isn't a number makes
// ok false.
func Sum(amounts ...string) (total string, ok bool) {
	t := new(big.Rat)
	for _, a := range amounts {
		r, good := new(big.Rat).SetString(strings.TrimSpace(a))
		if !good {
			return "", false
		}
		t.Add(t, r)
	}
	return t.FloatString(2), true
}

// Rupiah formats a decimal amount the Indonesian way, e.g. Rp 1.234.567,50.
func Rupiah(amount string) string {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(amount))
	if !ok {
		return amount
	}
	neg := r.Sign() < 0
	s := new(big.Rat).Abs(r).FloatString(2)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	out := "Rp " + b.String()
	if frac != "00" {
		out += "," + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

// ChangedRecently: a bank account changed in the last 30 days is flagged
// on approval pages.
func ChangedRecently(t time.Time, now time.Time) bool {
	return !t.IsZero() && now.Sub(t) < 30*24*time.Hour
}

// MaskAccount shows only an account number's last 4 digits, for what the
// assistant is told.
func MaskAccount(n string) string {
	if len(n) <= 4 {
		return n
	}
	return strings.Repeat("•", len(n)-4) + n[len(n)-4:]
}
