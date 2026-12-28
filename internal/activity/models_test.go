package activity

import "testing"

func TestMaskInputs(t *testing.T) {
	for in, want := range map[string]string{
		``:                                     `{}`,
		`{"query":"para"}`:                     `{"query":"para"}`,
		`{"account":"1234567890"}`:             `{"account":"******7890"}`,
		`{"code":"1234567","n":12345678}`:      `{"code":"1234567","n":****5678}`,
		`{"a":"no 9876543210123 and 42"}`:      `{"a":"no *********0123 and 42"}`,
		`{"codes":["OBT2208220005","A00219"]}`: `{"codes":["OBT2208220005","A00219"]}`,
		`{"account":"0123-45678901"}`:          `{"account":"0123-****8901"}`,
	} {
		if got := string(MaskInputs([]byte(in))); got != want {
			t.Errorf("MaskInputs(%s) = %s, want %s", in, got, want)
		}
	}
}
