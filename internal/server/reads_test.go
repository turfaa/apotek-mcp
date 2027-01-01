package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/fakebackend"
)

// callTool calls a tool that must succeed and decodes its result.
func (e *env) callTool(token, name string, args map[string]any) map[string]any {
	e.t.Helper()
	text, isErr := toolText(e.t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
	if isErr {
		e.t.Fatalf("%s %v: %s", name, args, text)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("%s %v: %v: %s", name, args, err, text)
	}
	return out
}

func items(result map[string]any) []map[string]any {
	var out []map[string]any
	for _, it := range result["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

// apotek-hris gives one month at a time: a period over two of them is read
// from both and cut to its dates.
func TestAttendanceOverTwoMonths(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	e.fake.SetFunc("hris", "GET /api/v1/attendances", func(q url.Values) string {
		var days []string
		for _, day := range []string{"-01", "-02", "-15", "-30"} {
			date := q.Get("month") + day
			var rows []string
			for _, id := range []int{1, 2} {
				rows = append(rows, fmt.Sprintf(`{"id":%d,"employeeID":%d,"date":%q,"type":{"id":1,"name":"Masuk","payableType":"working","hasQuota":false,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"},"overtimeHours":"1.5","createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}`, id, id, date))
			}
			days = append(days, fmt.Sprintf(`{"date":%q,"attendances":[%s]}`, date, strings.Join(rows, ",")))
		}
		return `{"dailyAttendances":[` + strings.Join(days, ",") + `],"employeeSummaries":[]}`
	})

	got := e.callTool(token, "get_attendance", map[string]any{"from": "2026-11-15", "until": "2026-12-02", "employeeId": 1})
	var dates []string
	for _, it := range items(got) {
		dates = append(dates, it["date"].(string))
		if it["employeeID"] != 1.0 || it["employeeName"] != "Karyawan Satu" || it["overtimeHours"] != "1.5" || it["attendanceType"].(map[string]any)["name"] != "Masuk" {
			t.Errorf("row: %v", it)
		}
	}
	if want := []string{"2026-11-15", "2026-11-30", "2026-12-01", "2026-12-02"}; !slices.Equal(dates, want) || got["total"] != 4.0 {
		t.Errorf("got %v, total %v, want %v", dates, got["total"], want)
	}
}

// More candidates than one request returns: total says how many, and the
// pages reach all of them.
func TestEDCandidatesPaging(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	const n = 230
	e.fake.SetFunc("hris", "GET /api/v1/ed-sales/candidates", func(q url.Values) string {
		limit, offset := 50, 0
		if v := q.Get("limit"); v != "" {
			limit, _ = strconv.Atoi(v)
		}
		if v := q.Get("offset"); v != "" {
			offset, _ = strconv.Atoi(v)
		}
		var lines []string
		for i := offset; i < min(offset+limit, n); i++ {
			lines = append(lines, fmt.Sprintf(`{"invoiceNumber":"FJ-1","idInSale":%d,"soldAt":"2026-12-01T03:00:00Z"}`, i+1))
		}
		return fmt.Sprintf(`{"rate":"0","total":%d,"lines":[%s],"lockedMonths":[]}`, n, strings.Join(lines, ","))
	})

	seen := map[float64]bool{}
	args := map[string]any{"view": "candidates", "from": "2026-12-01", "until": "2026-12-28", "pageSize": 200}
	for range 20 {
		got := e.callTool(token, "get_ed_sales", args)
		if got["total"] != float64(n) {
			t.Fatalf("total %v, want %d", got["total"], n)
		}
		for _, it := range items(got) {
			seen[it["idInSale"].(float64)] = true
		}
		if got["nextPage"] == nil {
			break
		}
		args["page"], args["pageSize"] = got["nextPage"], got["pageSize"]
	}
	if len(seen) != n {
		t.Errorf("the pages gave %d different lines, want %d", len(seen), n)
	}

	// vmedis-proxy-api searches at most 31 days, so the tool says so itself.
	text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_ed_sales",
		"arguments": map[string]any{"view": "candidates", "from": "2026-10-01", "until": "2026-12-28"}}))
	if !isErr || !strings.Contains(text, "at most 31 days") {
		t.Errorf("89 days: %v %s", isErr, text)
	}
}

// Every value in filterOptions works as the filter it is listed for.
func TestFilterOptionsWorkAsFilters(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", false)
	for _, tc := range []struct {
		tool, op string
		filters  []string
	}{
		{"find_sales_invoices", "GET /api/v2/sales/invoices", []string{"payment", "shift", "cashier", "salesman"}},
		{"find_sales_returns", "GET /api/v2/sales/returns", []string{"payment", "shift", "cashier"}},
		{"find_purchase_invoices", "GET /api/v2/procurements/invoices", []string{"supplier", "paymentType", "account", "operator"}},
	} {
		options := e.callTool(token, tc.tool, map[string]any{})["filterOptions"].(map[string]any)
		for _, filter := range tc.filters {
			list, _ := options[filter].([]any)
			if len(list) == 0 {
				t.Errorf("%s: no options for %s", tc.tool, filter)
			}
			for _, o := range list {
				option, ok := o.(map[string]any)
				if !ok {
					t.Errorf("%s %s: option %v isn't a value and label", tc.tool, filter, o)
					continue
				}
				e.fake.Reset()
				e.callTool(token, tc.tool, map[string]any{filter: []any{option["value"]}})
				var sent []string
				for _, r := range e.fake.Requests() {
					if r.Operation == tc.op {
						sent = r.Query[filter]
					}
				}
				// The fixtures' options are the values the backend filters by.
				if len(sent) != 1 || !strings.Contains(fakebackend.Vmedis[tc.op], `{"value":"`+sent[0]+`"`) {
					t.Errorf("%s %s: option %v was sent as %q", tc.tool, filter, option, sent)
				}
			}
		}
	}
}

func TestReadToolDetails(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", true)

	t.Run("reorder recommendation has one stock", func(t *testing.T) {
		row := items(e.callTool(token, "get_reorder_recommendations", map[string]any{}))[0]
		if _, ok := row["drug"].(map[string]any)["stocks"]; ok || row["stock"] != "3 TABLET" {
			t.Errorf("got %v", row)
		}
	})

	t.Run("rejected drug resolution as the filter takes it", func(t *testing.T) {
		row := items(e.callTool(token, "find_rejected_drugs", map[string]any{}))[0]
		one := e.callTool(token, "find_rejected_drugs", map[string]any{"id": 41})
		if row["resolution"] != "UNRESOLVED" || one["resolution"] != "UNRESOLVED" || row["status"] != "Belum Diselesaikan" {
			t.Errorf("list %v, one %v", row, one)
		}
	})

	t.Run("sale returns", func(t *testing.T) {
		// A returned invoice is marked in the list and lists its returns
		// when opened, whatever day they were made.
		row := items(e.callTool(token, "find_sales_invoices", map[string]any{}))[0]
		if row["returned"] != "Retur Rp 500" {
			t.Errorf("invoice row: %v", row)
		}
		invoice := e.callTool(token, "find_sales_invoices", map[string]any{"invoiceNumber": "FJ-0001"})
		returns, _ := invoice["returns"].([]any)
		if len(returns) != 1 {
			t.Fatalf("invoice returns: %v", invoice["returns"])
		}
		ret := returns[0].(map[string]any)
		if ret["returnId"] != "31" || ret["details"].(map[string]any)["payment"] != "TUNAI" || len(ret["lines"].([]any)) != 1 {
			t.Errorf("invoice return: %v", ret)
		}

		// A list starting before coverage says so; one return links its sale.
		list := e.callTool(token, "find_sales_returns", map[string]any{"from": "2025-12-01", "until": "2026-01-31"})
		if list["coveredSince"] != "2026-01-01" || !strings.Contains(list["note"].(string), "before 2026-01-01") {
			t.Errorf("list before coverage: %v %v", list["coveredSince"], list["note"])
		}
		if r := items(list)[0]; r["returnId"] != "31" || r["invoiceNumber"] != "FJ-0001" || r["soldAt"] == nil || r["patient"] != nil {
			t.Errorf("return row: %v", r)
		}
		one := e.callTool(token, "find_sales_returns", map[string]any{"returnId": 31})
		if one["invoiceNumber"] != "FJ-0001" || one["details"].(map[string]any)["returnNumber"] != "RPJ0001" {
			t.Errorf("one return: %v", one)
		}
		if within := e.callTool(token, "find_sales_returns", map[string]any{"from": "2026-12-01", "until": "2026-12-28"}); strings.Contains(within["note"].(string), "before") {
			t.Errorf("a covered period has the coverage note: %v", within["note"])
		}
	})

	t.Run("codes not found", func(t *testing.T) {
		got := e.callTool(token, "search_drugs", map[string]any{"codes": []string{"OB1", "NOPE", " NOPE ", ""}})
		if fmt.Sprint(got["notFoundCodes"]) != "[NOPE]" {
			t.Errorf("got %v", got["notFoundCodes"])
		}
		// A code left out by another filter exists.
		e.fake.SetFunc("vmedis", "GET /api/v1/drugs", func(q url.Values) string {
			if q.Get("stock") != "" {
				return `{"drugs":[],"total":0,"page":1,"pageSize":50}`
			}
			return `{"drugs":[{"vmedisCode":"OB1","name":"Paracetamol 500"}],"total":1,"page":1,"pageSize":200}`
		})
		got = e.callTool(token, "search_drugs", map[string]any{"codes": []string{"OB1", "NOPE"}, "stock": "out"})
		if fmt.Sprint(got["notFoundCodes"]) != "[NOPE]" {
			t.Errorf("with stock: got %v", got["notFoundCodes"])
		}
		if got := e.callTool(token, "search_drugs", map[string]any{"query": "para"}); got["notFoundCodes"] != nil {
			t.Errorf("without codes: got %v", got["notFoundCodes"])
		}
	})

	t.Run("salary of an unknown employee", func(t *testing.T) {
		text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_salary", "arguments": map[string]any{"employeeId": 999}}))
		if !isErr || !strings.Contains(text, "Employee 999 not found") || strings.Contains(text, "sql") {
			t.Errorf("got %v %s", isErr, text)
		}
	})
}

// Shopping debts (utang belanja) are repaid as sales credit payments, so a
// journal entry would record them twice: they are marked, and refused.
// Cash loans (utang kasbon) can be posted.
func TestShoppingDebtIsNotPosted(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)

	line := func(kind, index, component, entry string) string {
		return fmt.Sprintf(`{"kind":%q,"componentIndex":%s,"componentDescription":%s,"description":"Baris","creditAccount":"1-100","debitAccount":"6-100","amount":"1000","postable":true,"warning":null,"entry":%s}`, kind, index, component, entry)
	}
	journal := func(status string, lines ...string) {
		e.fake.Set("hris", "GET /api/v1/salary/snapshots/{id}/journal",
			`{"snapshotID":7,"status":"`+status+`","journalDate":"2026-11-30","snapshotCreatedAt":"2026-12-01T00:00:00Z","canPost":true,"lines":[`+strings.Join(lines, ",")+`]}`)
	}
	salary := line("salary", "null", "null", "null")
	journal("none", salary,
		line("debt", "1", `"Utang Kasbon"`, "null"),
		line("debt", "2", `"Utang belanja"`, "null"),
		line("debt", "3", `"Bayar  utang Belanja"`, "null"),
		line("debt", "4", `"Bayar utang kasbon"`, "null"))

	detail := e.callTool(token, "get_salary_snapshots", map[string]any{"view": "detail", "id": 7})
	for i, l := range detail["journal"].(map[string]any)["lines"].([]any) {
		l := l.(map[string]any)
		shopping := i == 2 || i == 3
		if l["postable"] != !shopping || (l["settledElsewhere"] != nil) != shopping {
			t.Errorf("line %d: %v", i, l)
		}
	}

	post := func(indexes ...int) (string, bool) {
		e.forgetCalls()
		return toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "post_salary_journal", "arguments": map[string]any{"snapshotId": 7, "debtComponentIndexes": indexes}}))
	}
	for _, indexes := range [][]int{{2}, {3}, {1, 2}} {
		if text, isErr := post(indexes...); !isErr || !strings.Contains(text, "sales credit payment") {
			t.Errorf("%v: want a refusal, got %v %s", indexes, isErr, text)
		}
	}
	if text, isErr := post(9); !isErr || !strings.Contains(text, "9") {
		t.Errorf("an index that is no debt line: want a refusal, got %v %s", isErr, text)
	}

	id := e.requestApproval(token, "post_salary_journal", map[string]any{"snapshotId": 7, "debtComponentIndexes": []int{1, 4}})
	if status, out := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusOK || out["approval"].(map[string]any)["status"] != "succeeded" {
		t.Fatalf("approve utang kasbon: %d %v", status, out)
	}
	sent := e.fake.Writes()
	if len(sent) != 1 || !strings.Contains(string(sent[0].Body), `"debtComponentIndexes":[1,4]`) {
		t.Errorf("sent %v", sent)
	}

	// apotek-hris sends failed entries again, whichever components are asked for.
	journal("partial", salary, line("debt", "2", `"Utang belanja"`, `{"status":"failed","voucherNo":null,"error":"x","postedAt":null}`))
	if text, isErr := post(); !isErr || !strings.Contains(text, "sales credit payment") {
		t.Errorf("resending a failed utang belanja entry: want a refusal, got %v %s", isErr, text)
	}
}

// citedFields says where a tool's input that names a read tool as its source
// comes from: the call to make, and the field of its result.
var citedFields = map[string]struct {
	tool  string
	args  map[string]any
	field string
}{
	"cancel_purchase_order.cancelledByEmployeeId": {"get_employees", nil, "id"},
	"cancel_purchase_order.id":                    {"find_purchase_orders", nil, "id"},
	"delete_record.deletedByEmployeeId":           {"get_employees", nil, "id"},
	"create_debt_payment_file.invoiceIds":         {"get_supplier_debts", nil, "vmedisId"},
	"create_purchase_order.createdByEmployeeId":   {"get_employees", nil, "id"},
	"create_purchase_order.items.drugCode":        {"search_drugs", nil, "vmedisCode"},
	"create_salary_transfer_file.employeeIds":     {"get_salary_snapshots", map[string]any{"view": "transfer_preview"}, "employeeID"},
	"create_purchase_order.supplierVmedisId":      {"get_suppliers", nil, "vmedisId"},
	"create_purchase_order.templateId":            {"get_purchase_order_options", nil, "id"},
	"convert_leave.items.attendanceTypeId":        {"get_leave_conversions", map[string]any{"month": "2026-12"}, "attendanceTypeId"},
	"create_work_log.units.workTypeId":            {"get_work_logs", map[string]any{"view": "types"}, "id"},
	"post_salary_journal.debtComponentIndexes":    {"get_salary_snapshots", map[string]any{"view": "detail", "id": 7}, "componentIndex"},
	"record_ed_sales.lines.idInSale":              {"get_ed_sales", map[string]any{"view": "candidates"}, "idInSale"},
	"set_attendance.attendanceTypeId":             {"get_attendance", map[string]any{"view": "types"}, "id"},
}

var readToolName = regexp.MustCompile(`\b(?:get|find|search)_[a-z_]+\b`)

// Every input a write tool says comes from a read tool is in that tool's
// result, so the assistant can really get it there.
func TestCitedFieldsExist(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read_write", true)
	r := e.mcp(token, "tools/list", map[string]any{})
	if r.status != http.StatusOK {
		t.Fatalf("tools/list: %d", r.status)
	}
	writes := writeTools()

	cited := map[string]string{}
	var walk func(path string, schema map[string]any)
	walk = func(path string, schema map[string]any) {
		if d, _ := schema["description"].(string); readToolName.MatchString(d) {
			cited[path] = d
		}
		if it, ok := schema["items"].(map[string]any); ok {
			walk(path, it)
		}
		props, _ := schema["properties"].(map[string]any)
		for name, p := range props {
			if p, ok := p.(map[string]any); ok {
				walk(path+"."+name, p)
			}
		}
	}
	for _, tool := range r.body["result"].(map[string]any)["tools"].([]any) {
		tool := tool.(map[string]any)
		if name := tool["name"].(string); writes[name] {
			walk(name, tool["inputSchema"].(map[string]any))
		}
	}

	for path, description := range cited {
		c, ok := citedFields[path]
		if !ok {
			t.Errorf("%s says %q: add it to citedFields", path, description)
			continue
		}
		if !strings.Contains(description, c.tool) {
			t.Errorf("%s says %q, not %s", path, description, c.tool)
		}
		e.forgetCalls()
		if !hasField(e.callTool(token, c.tool, c.args), c.field) {
			t.Errorf("%s comes from %s, whose result has no %s", path, c.tool, c.field)
		}
	}
	for path := range citedFields {
		if _, ok := cited[path]; !ok {
			t.Errorf("%s names no read tool in its description", path)
		}
	}
}

func hasField(v any, field string) bool {
	switch v := v.(type) {
	case map[string]any:
		if _, ok := v[field]; ok {
			return true
		}
		for _, x := range v {
			if hasField(x, field) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if hasField(x, field) {
				return true
			}
		}
	}
	return false
}
