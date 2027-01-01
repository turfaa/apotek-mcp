package server_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/fakebackend"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// followPages calls a tool from its first page, following nextPage with the
// pageSize it reports, and returns the field of every row under key.
func (e *env) followPages(token, name, key, field string, args map[string]any) []string {
	e.t.Helper()
	args = maps.Clone(args)
	var out []string
	for range 50 {
		got := e.callTool(token, name, args)
		rows := got[key].([]any)
		for _, r := range rows {
			out = append(out, fmt.Sprint(r.(map[string]any)[field]))
		}
		if got["nextPage"] == nil {
			return out
		}
		if got["pageSize"] != float64(len(rows)) {
			e.t.Errorf("%s: pageSize %v on a page of %d rows that isn't the last", name, got["pageSize"], len(rows))
		}
		args["page"], args["pageSize"] = got["nextPage"], got["pageSize"]
	}
	e.t.Fatalf("%s: nextPage never ends", name)
	return nil
}

func wantIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strconv.Itoa(i + 1)
	}
	return out
}

// vmedis-proxy-api gives at most 100 of these a page, whatever pageSize asks
// for: following nextPage must still reach every row once.
func TestPagingPastTheBackendsCap(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	const n, backendCap = 230, 100
	for _, tc := range []struct{ tool, op, key string }{
		{"find_purchase_orders", "GET /api/v1/procurements/purchase-orders", "purchaseOrders"},
		{"get_payment_files", "GET /api/v1/debt-payments/files", "files"},
	} {
		var fixture map[string]any
		if err := json.Unmarshal([]byte(fakebackend.Vmedis[tc.op]), &fixture); err != nil {
			t.Fatal(err)
		}
		row := fixture[tc.key].([]any)[0].(map[string]any)
		e.fake.SetFunc("vmedis", tc.op, func(q url.Values) string {
			page, _ := strconv.Atoi(q.Get("page"))
			pageSize, _ := strconv.Atoi(q.Get("pageSize"))
			pageSize = min(pageSize, backendCap)
			rows := []any{}
			for i := (page - 1) * pageSize; i < min(page*pageSize, n); i++ {
				r := maps.Clone(row)
				r["id"] = i + 1
				rows = append(rows, r)
			}
			b, _ := json.Marshal(map[string]any{tc.key: rows, "total": n, "page": page, "pageSize": pageSize})
			return string(b)
		})
		for _, pageSize := range []int{100, 101, 200} {
			if got := e.followPages(token, tc.tool, "items", "id", map[string]any{"pageSize": pageSize}); !slices.Equal(got, wantIDs(n)) {
				t.Errorf("%s with pageSize %d: %d rows, want each of the %d once", tc.tool, pageSize, len(got), n)
			}
		}
	}
}

// inputProperties are the input fields of every tool the token lists.
func (e *env) inputProperties(token string) map[string]map[string]any {
	e.t.Helper()
	r := e.mcp(token, "tools/list", map[string]any{})
	if r.status != http.StatusOK {
		e.t.Fatalf("tools/list: %d", r.status)
	}
	out := map[string]map[string]any{}
	for _, tool := range r.body["result"].(map[string]any)["tools"].([]any) {
		tool := tool.(map[string]any)
		props, _ := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		out[tool["name"].(string)] = props
	}
	return out
}

// Every paged tool takes the largest pageSize without asking a backend for
// more than its spec allows: the fake fails the test if one does.
func TestLargestPageFitsTheBackends(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", true)
	for name, props := range e.inputProperties(token) {
		if props["pageSize"] == nil {
			continue
		}
		for _, args := range toolCases[name] {
			args = maps.Clone(args)
			args["pageSize"] = 200
			e.callTool(token, name, args)
		}
	}
}

// A tool that shortens a page tells the caller which page and pageSize to
// continue with, so it must take both.
func TestShortenedPagesCanBeContinued(t *testing.T) {
	budget := mcpserver.ListBudget
	t.Cleanup(func() { mcpserver.ListBudget = budget })
	mcpserver.ListBudget = 1

	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", true)
	props := e.inputProperties(token)
	shortened := 0
	for name, cases := range toolCases {
		if slices.Contains(failingCases, name) || props[name] == nil {
			continue
		}
		for _, args := range cases {
			got := e.callTool(token, name, args)
			if note, _ := got["note"].(string); !strings.Contains(note, "The page was shortened") {
				continue
			}
			shortened++
			if props[name]["page"] == nil || props[name]["pageSize"] == nil {
				t.Errorf("%s %v says to continue with another page, but takes no page and pageSize", name, args)
			}
		}
	}
	if shortened < 10 {
		t.Errorf("only %d calls shortened their page: the test no longer reaches the lists", shortened)
	}
}

func TestSalarySnapshotPages(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", true)
	const n = 112
	var list []map[string]any
	if err := json.Unmarshal([]byte(fakebackend.HRIS["GET /api/v1/salary/snapshots"]), &list); err != nil {
		t.Fatal(err)
	}
	var rows []any
	for i := range n {
		r := maps.Clone(list[0])
		r["id"] = i + 1
		rows = append(rows, r)
	}
	b, _ := json.Marshal(rows)
	e.fake.Set("hris", "GET /api/v1/salary/snapshots", string(b))
	for _, args := range []map[string]any{{}, {"pageSize": 200}} {
		if got := e.followPages(token, "get_salary_snapshots", "snapshots", "id", args); !slices.Equal(got, wantIDs(n)) {
			t.Errorf("%v: %d snapshots, want each of the %d once", args, len(got), n)
		}
	}
}

// vmedis-proxy-api returns shifts, and sold drugs with equal totals, in no
// fixed order: the tools order them, so pages neither skip nor repeat.
func TestPagesOfUnorderedLists(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	const n = 25
	calls := 0
	// Each call starts the list at another row.
	rotated := func(row func(id int) string) string {
		calls++
		var rows []string
		for i := range n {
			rows = append(rows, row((i+calls*7)%n+1))
		}
		return strings.Join(rows, ",")
	}
	e.fake.SetFunc("vmedis", "GET /api/v2/shifts", func(url.Values) string {
		return `{"header":["Kode","Kasir","Mulai","Selesai","Kas Awal","Kas Akhir Seharusnya","Kas Akhir Sebenarnya","Selisih","Catatan"],"rows":[` +
			rotated(func(id int) string {
				return fmt.Sprintf(`{"id":"%d","columns":["SH-%d","kasir1","a","b","Rp0","Rp0","Rp0","Rp0",""]}`, id, id)
			}) + `]}`
	})
	e.fake.SetFunc("vmedis", "GET /api/v1/sales/drugs", func(url.Values) string {
		return `{"drugs":[` + rotated(func(id int) string {
			return fmt.Sprintf(`{"drug":{"vmedisCode":"%d","name":"Obat"},"occurrences":1,"totalAmount":1000}`, id)
		}) + `]}`
	})

	want := wantIDs(n)
	slices.Reverse(want)
	if got := e.followPages(token, "get_shifts", "items", "vmedisId", map[string]any{"pageSize": 10}); !slices.Equal(got, want) {
		t.Errorf("shifts: got %v, want newest first: %v", got, want)
	}
	got := e.followPages(token, "get_sold_drugs", "items", "vmedisCode", map[string]any{"pageSize": 10})
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("sold drugs: got %v, want each once", got)
	}
}

// A sale line whose drug isn't in the drug list (a service, say) is named
// from the sale line, and says why it has no stock.
func TestSoldDrugsNotInTheDrugList(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	e.fake.SetFunc("vmedis", "GET /api/v1/sales/drugs", func(q url.Values) string {
		if q.Get("saleLineNames") != "true" {
			t.Error("the tool didn't ask for the sale lines' names")
		}
		unlisted := func(line string, total int) string {
			return fmt.Sprintf(`{"drug":{"vmedisCode":"","name":"","minimumStock":"0"},"occurrences":1,"totalAmount":%d,"saleLine":%s}`, total, line)
		}
		return `{"drugs":[{"drug":{"vmedisCode":"OB1","name":"Paracetamol 500"},"occurrences":4,"totalAmount":500},` +
			unlisted(`{"drugCode":"SVC1","drugNames":["Jasa A","Jasa B"]}`, 400) + `,` +
			unlisted(`{"drugCode":"","drugNames":["Tanpa kode"]}`, 300) + `,` +
			unlisted(`{"drugCode":"SVC2","drugNames":[]}`, 200) + `,` +
			unlisted(`{"drugCode":"","drugNames":[]}`, 0) + `]}`
	})
	rows := items(e.callTool(token, "get_sold_drugs", map[string]any{}))
	if len(rows) != 5 {
		t.Fatalf("got %d rows, want 5", len(rows))
	}
	if rows[0]["note"] != nil {
		t.Errorf("a listed drug has a note: %v", rows[0])
	}
	for i, want := range []struct{ code, name, note string }{
		{"SVC1", "Jasa A / Jasa B", ""},
		{"", "Tanpa kode", "no drug code"},
		{"SVC2", "", "no drug name"},
		{"", "", "no drug code or name"},
	} {
		row := rows[i+1]
		note, _ := row["note"].(string)
		if row["vmedisCode"] != want.code || row["name"] != want.name || !strings.Contains(note, "Not in the drug list") || !strings.Contains(note, want.note) {
			t.Errorf("row %d: got %v, want %+v", i+1, row, want)
		}
		if row["minimumStock"] != nil {
			t.Errorf("row %d has a minimum stock nobody set: %v", i+1, row)
		}
	}
}

// get_sold_drugs passes the period's returns on per drug, with the net: a
// drug only returned has a negative net, and before 2026 all are null.
func TestSoldDrugsWithReturns(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	e.fake.SetFunc("vmedis", "GET /api/v1/sales/drugs", func(q url.Values) string {
		return `{"drugs":[{"drug":{"vmedisCode":"OB1","name":"Paracetamol 500"},"occurrences":4,"totalAmount":500,"returnOccurrences":1,"returnAmount":100},` +
			`{"drug":{"vmedisCode":"OB2","name":"Obat Diretur"},"occurrences":0,"totalAmount":0,"returnOccurrences":1,"returnAmount":250},` +
			`{"drug":{"vmedisCode":"OB3","name":"Obat Lama"},"occurrences":1,"totalAmount":300,"returnOccurrences":null,"returnAmount":null}]}`
	})
	rows := items(e.callTool(token, "get_sold_drugs", map[string]any{}))
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	for _, want := range []struct {
		code                 string
		times, returned, net any
	}{
		{"OB1", 1.0, 100.0, 400.0},
		{"OB3", nil, nil, nil},
		{"OB2", 1.0, 250.0, -250.0},
	} {
		var row map[string]any
		for _, r := range rows {
			if r["vmedisCode"] == want.code {
				row = r
			}
		}
		if row == nil || row["returnOccurrences"] != want.times || row["returnAmount"] != want.returned || row["netAmount"] != want.net {
			t.Errorf("%s: got %v, want %+v", want.code, row, want)
		}
	}
}
