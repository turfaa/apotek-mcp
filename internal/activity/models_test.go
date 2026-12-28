package activity

import (
	"strings"
	"testing"
)

func TestMaskInputs(t *testing.T) {
	got := string(MaskInputs([]byte(`{"accountNumber":"123456","patientName":"Pasien Contoh","lines":[{"patientName":"Lain"}],"id":41,"code":"OBT2208220005","note":"rek 1234567890"}`)))
	for _, leak := range []string{"123456\"", "Pasien Contoh", "Lain", "1234567890"} {
		if strings.Contains(got, leak) {
			t.Errorf("%s kept: %s", leak, got)
		}
	}
	for _, keep := range []string{`"**3456"`, `"id":41`, "OBT2208220005", "******7890"} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s lost: %s", keep, got)
		}
	}
}
