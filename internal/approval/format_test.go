package approval

import "testing"

func TestRupiahAndSum(t *testing.T) {
	for in, want := range map[string]string{"1234567": "Rp 1.234.567", "100": "Rp 100", "1000.5": "Rp 1.000,50", "-2500": "-Rp 2.500", "x": "x"} {
		if got := Rupiah(in); got != want {
			t.Errorf("Rupiah(%q) = %q, want %q", in, got, want)
		}
	}
	if s, ok := Sum("1000.10", "2000.20", "3"); !ok || s != "3003.30" {
		t.Errorf("Sum = %q %v", s, ok)
	}
	if _, ok := Sum("1", "x"); ok {
		t.Error("Sum accepted x")
	}
	if MaskAccount("1234567890") != "••••••7890" {
		t.Error(MaskAccount("1234567890"))
	}
}
