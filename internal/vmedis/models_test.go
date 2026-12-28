package vmedis

import (
	"errors"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

var cols = Columns{
	{Header: "No. Faktur", Key: "invoiceNumber"},
	{Header: "Pasien", Key: "patient", Patient: true},
	{Header: "Token", Key: "token", Secret: true},
}

func TestRecordsMatchesHeaders(t *testing.T) {
	tbl := Table{Header: []string{"Pasien", "No. Faktur", "Token"}, Rows: []TableRow{{ID: "1", Columns: []string{"P", "F1", "T"}}}}
	rows, err := tbl.Records(cols, "id", false)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0]["invoiceNumber"] != "F1" || rows[0]["id"] != "1" || rows[0]["patient"] != "" || rows[0]["token"] != "" || len(rows[0]) != 2 {
		t.Errorf("without patients: %v", rows[0])
	}
	rows, _ = tbl.Records(cols, "", true)
	if rows[0]["patient"] != "P" || rows[0]["token"] != "" {
		t.Errorf("with patients: %v", rows[0])
	}
}

// A renamed, new or missing column fails the call instead of passing on
// data nobody checked.
func TestRecordsFailsClosed(t *testing.T) {
	for name, header := range map[string][]string{
		"renamed":   {"Nama Pasien", "No. Faktur", "Token"},
		"new":       {"Pasien", "No. Faktur", "Token", "Alamat"},
		"missing":   {"No. Faktur", "Token"},
		"duplicate": {"Pasien", "Pasien", "Token"},
	} {
		row := make([]string, len(header))
		_, err := Table{Header: header, Rows: []TableRow{{Columns: row}}}.Records(cols, "", false)
		var ue mcpserver.UserError
		if !errors.As(err, &ue) {
			t.Errorf("%s header: got %v, want a format error", name, err)
		}
	}
	if _, err := Values([]LabeledValue{{Label: "Alamat Pasien", Value: "x"}}, cols, false); err == nil {
		t.Error("unknown label: no error")
	}
	if _, err := (Table{Rows: []TableRow{{Columns: []string{"Alamat", "x"}}}}).Fields(cols, false); err == nil {
		t.Error("unknown detail label: no error")
	}
}
