package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type row struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func rows(n, from int) []row {
	out := make([]row, n)
	for i := range out {
		out[i] = row{Code: fmt.Sprintf("OB%04d", from+i), Name: strings.Repeat("x", 400)}
	}
	return out
}

// A page too big for one result is shortened, and page/pageSize still point
// at its first row, so nextPage continues right after the last one shown.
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
		l := BackendPage(rows(tc.pageSize, offset), 1000, tc.page, tc.pageSize)
		l.Fit(tc.budget)

		b, _ := json.Marshal(l.Items)
		if len(b) > tc.budget {
			t.Errorf("%+v: %d characters left", tc, len(b))
		}
		if l.Items[0].Code != fmt.Sprintf("OB%04d", offset) {
			t.Errorf("%+v: starts at %s", tc, l.Items[0].Code)
		}
		if (l.Page-1)*l.PageSize != offset || len(l.Items) != l.PageSize {
			t.Errorf("%+v: page %d pageSize %d with %d rows doesn't start at %d", tc, l.Page, l.PageSize, len(l.Items), offset)
		}
		if tc.wantPage != 0 && l.Page != tc.wantPage || tc.wantSize != 0 && l.PageSize != tc.wantSize {
			t.Errorf("%+v: got page %d pageSize %d", tc, l.Page, l.PageSize)
		}
		if l.NextPage != l.Page+1 {
			t.Errorf("%+v: nextPage %d after page %d of 1000 rows", tc, l.NextPage, l.Page)
		}
	}
}

func TestPageOf(t *testing.T) {
	all := rows(5, 0)
	if l := PageOf(all, 2, 2); len(l.Items) != 2 || l.Items[0].Code != "OB0002" || l.Total != 5 {
		t.Errorf("page 2: %+v", l)
	}
	if l := PageOf(all, 4, 2); len(l.Items) != 0 || l.Items == nil {
		t.Errorf("past the end: %+v", l)
	}
	l := PageOf(all, 3, 2)
	l.Fit(ListBudget)
	if l.NextPage != 0 {
		t.Errorf("last page has nextPage %d", l.NextPage)
	}
}
