package activity

import "testing"

func TestMaskInputs(t *testing.T) {
	for in, want := range map[string]string{
		``:                                `{}`,
		`{"query":"para"}`:                `{"query":"para"}`,
		`{"account":"1234567890"}`:        `{"account":"******7890"}`,
		`{"code":"1234567","n":12345678}`: `{"code":"1234567","n":****5678}`,
		`{"a":"no 9876543210123 and 42"}`: `{"a":"no *********0123 and 42"}`,
	} {
		if got := string(MaskInputs([]byte(in))); got != want {
			t.Errorf("MaskInputs(%s) = %s, want %s", in, got, want)
		}
	}
}
