package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func page(n, from int) []drug {
	out := make([]drug, n)
	for i := range out {
		out[i] = drug{VmedisCode: fmt.Sprintf("OB%04d", from+i), Name: strings.Repeat("x", 400), Stocks: []string{"1 TABLET"}}
	}
	return out
}

// A page too big for one result is shortened, and page/pageSize still point
// at its first drug, so nextPage continues right after the last one shown.
func TestFitPage(t *testing.T) {
	for _, tc := range []struct {
		page, pageSize, budget int
		wantPage, wantSize     int
	}{
		{page: 1, pageSize: 200, budget: 30_000, wantPage: 1},
		{page: 3, pageSize: 200, budget: 30_000, wantPage: 9, wantSize: 50},
		// Offset 7 is prime: only pageSize 1 starts there.
		{page: 2, pageSize: 7, budget: 1_500, wantPage: 8, wantSize: 1},
		{page: 1, pageSize: 10, budget: 1_000_000, wantPage: 1, wantSize: 10},
	} {
		offset := (tc.page - 1) * tc.pageSize
		r := searchDrugsResult{Drugs: page(tc.pageSize, offset), Total: 1000, Page: tc.page, PageSize: tc.pageSize}
		fitPage(&r, tc.budget)

		b, _ := json.Marshal(r.Drugs)
		if len(b) > tc.budget {
			t.Errorf("%+v: %d characters left", tc, len(b))
		}
		if r.Drugs[0].VmedisCode != fmt.Sprintf("OB%04d", offset) {
			t.Errorf("%+v: starts at %s", tc, r.Drugs[0].VmedisCode)
		}
		if (r.Page-1)*r.PageSize != offset || len(r.Drugs) != r.PageSize {
			t.Errorf("%+v: page %d pageSize %d with %d drugs doesn't start at %d", tc, r.Page, r.PageSize, len(r.Drugs), offset)
		}
		if tc.wantPage != 0 && r.Page != tc.wantPage || tc.wantSize != 0 && r.PageSize != tc.wantSize {
			t.Errorf("%+v: got page %d pageSize %d", tc, r.Page, r.PageSize)
		}
	}
}
