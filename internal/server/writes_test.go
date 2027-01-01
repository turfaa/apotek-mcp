package server_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/fakebackend"
	"github.com/turfaa/apotek-mcp/internal/server"
)

// connectWith connects Claude Code with an access level, and the payroll
// permission or not.
func (e *env) connectWith(access string, payroll bool) (token, connectionID string) {
	e.t.Helper()
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read apotek.write apotek.payroll offline_access"}))
	status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]any{"decision": "approve", "access": access, "payroll": payroll})
	if status != http.StatusOK {
		e.t.Fatalf("approve: %d %v", status, out)
	}
	cb := e.followBack(out["redirectTo"].(string))
	status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if status != http.StatusOK {
		e.t.Fatalf("token: %d %v", status, tok)
	}
	_, conns := e.internalDo("GET", "/internal/v1/connections", adminEmail, nil)
	list := conns["connections"].([]any)
	return tok["access_token"].(string), list[0].(map[string]any)["id"].(string)
}

// forgetCalls clears the call log, so a test's many calls stay under the
// rate limit.
func (e *env) forgetCalls() {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM tool_calls`); err != nil {
		e.t.Fatal(err)
	}
}

func writesOn(c *config.Config) {
	c.WriteTools, c.ApprovalTools, c.PayrollTools = true, true, true
}

// writeCases call every ordinary write tool, covering each endpoint it
// uses. The first case of each is also repeated (FR-8).
var writeCases = map[string][]map[string]any{
	"create_purchase_order": {{"templateId": "basic", "supplierVmedisId": 21, "createdByEmployeeId": 1,
		"items": []map[string]any{{"drugCode": "OB1", "drugName": "Paracetamol 500", "quantity": "10 box"}}}},
	"refresh_purchase_order_items": {{"templateId": "basic", "codes": []string{"OB1"}}},
	"record_rejected_drug":         {{"drugName": "Obat Contoh"}},
	"update_rejected_drug":         {{"id": 41, "resolution": "ORDERED", "resolutionNotes": "dipesan"}},
	"create_employee":              {{"name": "Karyawan Baru", "shiftFee": "100000"}},
	"update_employee":              {{"id": 1, "isActive": false}, {"id": 1, "shiftFee": "120000"}},
	"set_attendance":               {{"employeeId": 1, "date": "2026-12-01", "attendanceTypeId": 1}, {"employeeId": 1, "date": "2026-12-02", "attendanceTypeId": 1, "overtimeHours": "1.5"}},
	"create_attendance_type":       {{"name": "Cuti", "payableType": "benefit", "hasQuota": true}},
	"set_attendance_quota":         {{"employeeId": 1, "attendanceTypeId": 1, "remainingQuota": 12, "enableQuota": true}},
	"create_work_type":             {{"name": "Tes Contoh", "multiplier": "1.5", "outcomeUnit": "mg/dL"}},
	"create_work_log":              {{"employeeId": 1, "patientName": "Pasien Contoh", "units": []map[string]any{{"workTypeId": 1, "workOutcome": "120"}}}},
	"record_ed_sales":              {{"lines": []map[string]any{{"invoiceNumber": "FJ-0001", "idInSale": 1}}}},
	"change_ed_sale_recipient":     {{"id": 1, "employeeId": 2}},
	"add_salary_component": {
		{"kind": "additional", "employeeIds": []int{1, 2}, "month": "2026-12", "description": "Bonus", "amount": "50000"},
		{"kind": "additional", "employeeIds": []int{1}, "month": "2026-12", "description": "Potongan", "amount": "-10000"},
		{"kind": "static", "employeeIds": []int{1}, "description": "Tunjangan", "amount": "20000"},
	},
	"add_salary_extra_info":  {{"month": "2026-12", "employeeId": 1, "title": "Sisa cuti", "description": "5 hari"}},
	"convert_leave":          {{"month": "2026-12", "items": []map[string]any{{"employeeId": 1, "attendanceTypeId": 3, "days": 2}}}},
	"create_salary_snapshot": {{"employeeId": 1, "month": "2026-12"}},
	"run_sync": {
		{"what": "sales", "from": "2026-12-01", "until": "2026-12-02"}, {"what": "sales", "stop": true},
		{"what": "sales_returns", "from": "2026-12-01", "until": "2026-12-31"}, {"what": "sales_returns", "stop": true},
		{"what": "purchases"}, {"what": "purchases", "stop": true}, {"what": "shifts"}, {"what": "drugs"},
		{"what": "suppliers"}, {"what": "stock_opnames"}, {"what": "reorder_recommendations"},
	},
	"refresh_vmedis_tokens": {{}},
}

// approvalCases call every high-risk tool. Each is requested, checked on
// the approval page and approved.
var approvalCases = map[string][]map[string]any{
	"cancel_purchase_order":    {{"id": 11, "reason": "Salah supplier", "cancelledByEmployeeId": 1}},
	"create_debt_payment_file": {{"invoiceIds": []int{61}, "valueDate": "2026-12-29"}},
	"set_bank_account": {
		{"target": "supplier", "supplierVmedisId": 21, "bankBIC": "x", "accountNumber": "000111", "accountName": "PBF Contoh"},
		{"target": "employee", "employeeId": 1, "bankBIC": "x", "accountNumber": "000222", "accountName": "Karyawan Satu"},
		{"target": "payee", "payeeName": "Penerima Baru", "bankBIC": "x", "accountNumber": "000333", "accountName": "Penerima Baru"},
		{"target": "payee", "payeeId": 81, "payeeName": "Penerima Contoh", "bankBIC": "x", "accountNumber": "000444", "accountName": "Penerima Contoh"},
	},
	"create_salary_transfer_file": {{"month": "2026-11", "employeeIds": []int{1}}},
	"post_salary_journal":         {{"snapshotId": 7}},
	"delete_record": {
		{"kind": "rejected_drug", "id": 41}, {"kind": "vmedis_token", "id": 91}, {"kind": "expired_vmedis_tokens"},
		{"kind": "work_log", "id": 1, "date": "2026-12-01", "deletedByEmployeeId": 2}, {"kind": "ed_sale", "id": 1, "month": "2026-12"},
		{"kind": "debt_payee", "id": 81}, {"kind": "employee_bank_account", "employeeId": 1}, {"kind": "salary_snapshot", "id": 7},
		{"kind": "static_component", "employeeId": 1, "id": 1}, {"kind": "additional_component", "employeeId": 1, "month": "2026-12", "id": 2},
		{"kind": "extra_info", "employeeId": 1, "month": "2026-12", "id": 1}, {"kind": "leave_conversion", "month": "2026-12", "id": 31},
	},
}

// postableJournal lets post_salary_journal post: one salary line not
// posted yet.
const postableJournal = `{"snapshotID":7,"status":"none","journalDate":"2026-11-30","snapshotCreatedAt":"2026-12-01T00:00:00Z","canPost":true,` +
	`"lines":[{"kind":"salary","componentIndex":0,"description":"Gaji","creditAccount":"1-100","debitAccount":"6-100","amount":"1000","postable":true,"entry":null}]}`

// Every ordinary write tool sends what the backend's spec asks for, once,
// and a repeat within 2 minutes returns the first result (FR-8).
func TestWriteTools(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)

	listed := e.listTools(token)
	for name := range writeCases {
		if !slices.Contains(listed, name) {
			t.Errorf("%s isn't offered to a read and write connection", name)
		}
	}
	for name, cases := range writeCases {
		for i, args := range cases {
			e.forgetCalls()
			before := len(e.fake.Writes())
			text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
			if isErr {
				t.Errorf("%s %v failed: %s", name, args, text)
				continue
			}
			if len(e.fake.Writes()) == before {
				t.Errorf("%s %v sent no change", name, args)
			}
			if i > 0 {
				continue
			}
			// The same call again: the first result, nothing sent.
			before = len(e.fake.Writes())
			text, isErr = toolText(t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
			if isErr || !strings.Contains(text, `"repeated":true`) || len(e.fake.Writes()) != before {
				t.Errorf("%s repeated: sent %d, got %s", name, len(e.fake.Writes())-before, text)
			}
			// Unless the call says it means it.
			again := map[string]any{"allowDuplicate": true}
			for k, v := range args {
				again[k] = v
			}
			_, isErr = toolText(t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": again}))
			if isErr || len(e.fake.Writes()) == before {
				t.Errorf("%s with allowDuplicate wasn't sent again", name)
			}
		}
	}

	// Every endpoint a write tool is said to use was called, and so checked
	// against the spec.
	e.fake.Set("hris", "GET /api/v1/salary/snapshots/{id}/journal", postableJournal)
	for name, cases := range approvalCases {
		for _, args := range cases {
			e.forgetCalls()
			id := e.requestApproval(token, name, args)
			if status, out := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusOK ||
				out["approval"].(map[string]any)["status"] != "succeeded" {
				t.Errorf("%s %v: approve: %d %v", name, args, status, out)
			}
		}
	}
	called := map[string]bool{}
	for _, r := range e.fake.Requests() {
		called[r.Backend+" "+r.Operation] = true
		// HRIS records the deleter of a work log from X-Employee-ID.
		if r.Backend == "hris" && r.Operation == "DELETE /api/v1/work-logs/{workLogID}" && r.Header.Get("X-Employee-ID") != "2" {
			t.Errorf("work log deleted with X-Employee-ID %q, want the deletedByEmployeeId employee 2", r.Header.Get("X-Employee-ID"))
		}
	}
	writes := writeTools()
	explore := explorerTools()
	for tool, eps := range server.ToolEndpoints() {
		if !writes[tool] || explore[tool] {
			continue
		}
		for _, ep := range eps {
			if !called[ep] {
				t.Errorf("%s: %s was never called", tool, ep)
			}
		}
	}
}

// requestApproval calls a high-risk tool and returns the approval's ID. The
// same request repeated within 2 minutes returns the first approval.
func (e *env) requestApproval(token, name string, args map[string]any) string {
	e.t.Helper()
	text, isErr := toolText(e.t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
	var repeated struct {
		Repeated bool            `json:"repeated"`
		Result   json.RawMessage `json:"result"`
	}
	if json.Unmarshal([]byte(text), &repeated) == nil && repeated.Repeated {
		text = string(repeated.Result)
	}
	var out struct {
		Status      string `json:"status"`
		ApprovalID  string `json:"approval_id"`
		ApprovalURL string `json:"approval_url"`
	}
	if isErr || json.Unmarshal([]byte(text), &out) != nil || out.Status != "approval_required" || !strings.HasSuffix(out.ApprovalURL, "/assistant/approvals/"+out.ApprovalID) {
		e.t.Fatalf("%s %v: want approval_required, got %s", name, args, text)
	}
	return out.ApprovalID
}

// High-risk tools never act: they store the request, and only the admin
// who asked can approve it, once, within 15 minutes, while the connection
// lasts, and only if the data hasn't changed (FR-9, FR-10).
func TestApprovals(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	e.setRole("admin2@example.com", "admin")
	token, connID := e.connectWith("read_write", true)

	// Asking changes nothing: only reads (and the debt preview) reach the
	// backends.
	e.fake.Set("hris", "GET /api/v1/salary/snapshots/{id}/journal", postableJournal)
	for name, cases := range approvalCases {
		e.forgetCalls()
		before := len(e.fake.Writes())
		e.requestApproval(token, name, cases[0])
		for _, w := range e.fake.Writes()[before:] {
			if w.Operation != "POST /api/v1/debt-payments/preview" {
				t.Errorf("%s sent %s before approval", name, w.Operation)
			}
		}
	}
	if slices.ContainsFunc(e.listTools(token), func(n string) bool { return strings.Contains(n, "approve") }) {
		t.Error("an assistant can see a tool that approves")
	}

	id := e.requestApproval(token, "cancel_purchase_order", approvalCases["cancel_purchase_order"][0])

	// get_approval_status tells the assistant, without a file.
	text, _ := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_approval_status", "arguments": map[string]any{"id": id}}))
	if !strings.Contains(text, `"status":"pending"`) {
		t.Errorf("get_approval_status: %s", text)
	}

	// The page shows details fetched by the server.
	status, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil)
	if status != http.StatusOK || got["canDecide"] != true || got["changed"] != false || got["details"] == nil {
		t.Fatalf("approval page: %d %v", status, got)
	}
	if !strings.Contains(fmt.Sprint(got["details"]), "SP-0011") {
		t.Errorf("details don't name the letter: %v", got["details"])
	}

	// Another admin can see but not decide it.
	if status, got := e.internalDo("GET", "/internal/v1/approvals/"+id, "admin2@example.com", nil); status != http.StatusOK || got["canDecide"] != false {
		t.Errorf("other admin's page: %d %v", status, got)
	}
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", "admin2@example.com", nil); status != http.StatusForbidden {
		t.Errorf("other admin approved: %d", status)
	}
	// Staff can't even see it.
	e.setRole(staffEmail, "staff")
	if status, _ := e.internalDo("GET", "/internal/v1/approvals/"+id, staffEmail, nil); status != http.StatusForbidden {
		t.Errorf("staff saw an approval: %d", status)
	}

	// Approved once: the cancellation is sent once.
	sent := func(op string) int {
		n := 0
		for _, w := range e.fake.Writes() {
			if w.Operation == op {
				n++
			}
		}
		return n
	}
	before := sent("POST /api/v1/procurements/purchase-orders/{id}/cancel")
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	if status != http.StatusOK || got["approval"].(map[string]any)["status"] != "succeeded" {
		t.Fatalf("approve: %d %v", status, got)
	}
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("approved twice: %d", status)
	}
	if n := sent("POST /api/v1/procurements/purchase-orders/{id}/cancel") - before; n != 1 {
		t.Errorf("cancel sent %d times", n)
	}
	text, _ = toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_approval_status", "arguments": map[string]any{"id": id}}))
	if !strings.Contains(text, `"status":"succeeded"`) {
		t.Errorf("get_approval_status after approval: %s", text)
	}

	// Files go to the browser, never to the assistant or the database.
	id = e.requestApproval(token, "create_debt_payment_file", approvalCases["create_debt_payment_file"][0])
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	file, _ := got["file"].(map[string]any)
	if status != http.StatusOK || file == nil || file["content"] == "" || file["name"] != "fake.txt" {
		t.Fatalf("file approval: %d %v", status, got)
	}
	text, _ = toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_approval_status", "arguments": map[string]any{"id": id}}))
	if strings.Contains(text, "content") || strings.Contains(text, file["content"].(string)) {
		t.Errorf("the assistant got the file: %s", text)
	}
	var stored int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM approvals WHERE result::text LIKE '%' || $1 || '%'`, file["content"]).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("file stored in the database: %d %v", stored, err)
	}

	// Refused: nothing is done.
	id = e.requestApproval(token, "delete_record", map[string]any{"kind": "rejected_drug", "id": 41})
	before = sent("DELETE /api/v2/rejected-drugs/{id}")
	if status, got := e.internalDo("POST", "/internal/v1/approvals/"+id+"/reject", adminEmail, nil); status != http.StatusOK ||
		got["approval"].(map[string]any)["status"] != "rejected" {
		t.Errorf("reject: %d %v", status, got)
	}
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("approved after refusing: %d", status)
	}
	if sent("DELETE /api/v2/rejected-drugs/{id}") != before {
		t.Error("a refused deletion ran")
	}

	// Expired: nothing is done.
	id = e.requestApproval(token, "delete_record", map[string]any{"kind": "vmedis_token", "id": 91})
	if _, err := e.pool.Exec(context.Background(), `UPDATE approvals SET expires_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if status, got := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict || !strings.Contains(fmt.Sprint(got), "expired") {
		t.Errorf("approved after expiry: %d %v", status, got)
	}

	// The data changed after the assistant asked: refused, nothing sent.
	id = e.requestApproval(token, "cancel_purchase_order", map[string]any{"id": 11, "reason": "Lain", "cancelledByEmployeeId": 1})
	e.fake.Set("vmedis", "GET /api/v1/procurements/purchase-orders/{id}", strings.Replace(fixture("vmedis", "GET /api/v1/procurements/purchase-orders/{id}"), `"itemCount":1`, `"itemCount":2`, 1))
	if _, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil); got["changed"] != true || got["canDecide"] != false {
		t.Errorf("changed data not shown: %v", got)
	}
	before = sent("POST /api/v1/procurements/purchase-orders/{id}/cancel")
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	if a := got["approval"].(map[string]any); status != http.StatusOK || a["status"] != "failed" || !strings.Contains(fmt.Sprint(a["outcome"]), "changed") {
		t.Errorf("approved changed data: %d %v", status, got)
	}
	if sent("POST /api/v1/procurements/purchase-orders/{id}/cancel") != before {
		t.Error("ran on changed data")
	}

	// Its connection ended (Putuskan): can't be approved.
	id = e.requestApproval(token, "delete_record", map[string]any{"kind": "work_log", "id": 1, "date": "2026-12-01", "deletedByEmployeeId": 2})
	if status, _ := e.internalDo("DELETE", "/internal/v1/connections/"+connID, adminEmail, nil); status != http.StatusNoContent {
		t.Fatalf("end connection: %d", status)
	}
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("approved after the connection ended: %d", status)
	}

	// The list shows them, and the activity log has the decisions.
	if status, got := e.internalDo("GET", "/internal/v1/approvals", adminEmail, nil); status != http.StatusOK || len(got["approvals"].([]any)) < 5 {
		t.Errorf("approvals list: %d %v", status, got)
	}
	status, got = e.internalDo("GET", "/internal/v1/activity", adminEmail, nil)
	if status != http.StatusOK || !strings.Contains(fmt.Sprint(got), "approval succeeded") || !strings.Contains(fmt.Sprint(got), "approval rejected") {
		t.Errorf("activity: %d %v", status, got)
	}
}

// fixture is a fake backend's fixture, to change in a test.
func fixture(backend, op string) string {
	return fakebackend.Fixtures(backend)[op]
}

// What a connection sees of writes: nothing when read-only or switched
// off; payroll writes only with apotek.payroll.
func TestWriteRefusals(t *testing.T) {
	// Switched off: a read and write connection sees no write tools.
	e := setupWith(t, func(c *config.Config) { c.PayrollTools = true })
	token, _ := e.connectWith("read_write", true)
	listed := e.listTools(token)
	for name := range writeCases {
		if slices.Contains(listed, name) {
			t.Errorf("write_tools off, but %s is offered", name)
		}
	}
	for name := range approvalCases {
		if slices.Contains(listed, name) {
			t.Errorf("approval_tools off, but %s is offered", name)
		}
	}

	e = setupWith(t, writesOn)
	e.fake.AllowWrites()
	// Read-only: none (FR-6).
	token, _ = e.connectWith("read", true)
	listed = e.listTools(token)
	for name := range writeCases {
		if slices.Contains(listed, name) {
			t.Errorf("read-only connection is offered %s", name)
		}
	}
	// Without payroll: no salary writes, no shiftFee, no salary deletes.
	token, _ = e.connectWith("read_write", false)
	listed = e.listTools(token)
	for _, name := range []string{"add_salary_component", "add_salary_extra_info", "create_salary_snapshot", "convert_leave", "create_employee", "set_bank_account", "create_salary_transfer_file", "post_salary_journal"} {
		if slices.Contains(listed, name) {
			t.Errorf("connection without payroll is offered %s", name)
		}
	}
	for _, name := range []string{"update_employee", "set_attendance", "delete_record", "create_debt_payment_file"} {
		if !slices.Contains(listed, name) {
			t.Errorf("connection without payroll isn't offered %s", name)
		}
	}
	before := len(e.fake.Writes())
	if text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "update_employee", "arguments": map[string]any{"id": 1, "shiftFee": "1"}})); !isErr || !strings.Contains(text, "apotek.payroll") {
		t.Errorf("shiftFee changed without payroll: %s", text)
	}
	if text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "delete_record", "arguments": map[string]any{"kind": "salary_snapshot", "id": 7}})); !isErr || !strings.Contains(text, "apotek.payroll") {
		t.Errorf("salary snapshot deletion asked without payroll: %s", text)
	}
	if text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "delete_record", "arguments": map[string]any{"kind": "work_log", "id": 1, "date": "2026-12-01"}})); !isErr || !strings.Contains(text, "deletedByEmployeeId") {
		t.Errorf("work log deletion asked without who deletes it: %s", text)
	}
	// And a write result leaves payroll fields out.
	text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "update_employee", "arguments": map[string]any{"id": 1, "isActive": true}}))
	if isErr || strings.Contains(text, "shiftFee\":\"") || !strings.Contains(text, "omitted") {
		t.Errorf("update_employee result: %s", text)
	}
	if n := len(e.fake.Writes()) - before; n != 1 {
		t.Errorf("%d changes sent, want only the allowed one", n)
	}

	// A read-only connection's write calls never reach a backend, even
	// by name.
	token, _ = e.connectWith("read", false)
	r := e.mcp(token, "tools/call", map[string]any{"name": "record_rejected_drug", "arguments": map[string]any{"drugName": "x"}})
	if r.body["result"] != nil {
		t.Errorf("read-only call ran: %v", r.body)
	}
}

// A repeat is answered only from the same connection's earlier call: the
// same admin's other connection may lack apotek.payroll, and the first
// result can hold payroll fields.
func TestRepeatStaysInItsConnection(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	e.fake.Set("hris", "PUT /api/v1/employees/{employeeID}", `{"id":1,"name":"Karyawan Satu","shiftFee":"PLANTEDPAY-fee","showInAttendances":true,"isActive":true,"createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-01T00:00:00Z"}`)
	args := map[string]any{"name": "update_employee", "arguments": map[string]any{"id": 1, "isActive": true}}

	withPayroll, _ := e.connectWith("read_write", true)
	text, _ := toolText(t, e.mcp(withPayroll, "tools/call", args))
	if !strings.Contains(text, fakebackend.PlantedPayroll) {
		t.Fatalf("payroll connection: %s", text)
	}
	without, _ := e.connectWith("read_write", false)
	before := len(e.fake.Writes())
	text, _ = toolText(t, e.mcp(without, "tools/call", args))
	if strings.Contains(text, fakebackend.PlantedPayroll) || strings.Contains(text, `"repeated"`) {
		t.Errorf("another connection got the first result: %s", text)
	}
	if len(e.fake.Writes()) == before {
		t.Error("the other connection's call wasn't sent")
	}
}

// A change the backend may have made is never reported as not made, and
// never sent again: not on a timeout or a 5xx, and not when its answer
// can't be read (FR-8, step 5).
func TestUnknownOutcomes(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)
	sent := func(op string) int {
		n := 0
		for _, w := range e.fake.Writes() {
			if w.Operation == op {
				n++
			}
		}
		return n
	}

	for _, tc := range []struct {
		tool, op string
		status   int
		body     string
		args     map[string]any
	}{
		{"record_rejected_drug", "POST /api/v2/rejected-drugs", http.StatusOK, "not json", map[string]any{"drugName": "Obat Contoh"}},
		{"create_work_type", "POST /api/v1/work-types", http.StatusBadGateway, `{"error":"down"}`, map[string]any{"name": "Tes", "multiplier": "1"}},
	} {
		backend := "vmedis"
		if strings.Contains(tc.op, "/v1/work-types") {
			backend = "hris"
		}
		e.fake.Fail(backend, tc.op, tc.status, tc.body)
		text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": tc.tool, "arguments": tc.args}))
		if !isErr || !strings.Contains(text, "may or may not") {
			t.Errorf("%s answered %d: got %s", tc.tool, tc.status, text)
		}
		before := sent(tc.op)
		text, _ = toolText(t, e.mcp(token, "tools/call", map[string]any{"name": tc.tool, "arguments": tc.args}))
		if sent(tc.op) != before || !strings.Contains(text, `"repeated":true`) || !strings.Contains(text, "unknown") {
			t.Errorf("%s sent again after an unknown outcome: %s", tc.tool, text)
		}
	}

	// Approved: marked perlu dicek, sent once, never again.
	op := "DELETE /api/v2/rejected-drugs/{id}"
	e.fake.Fail("vmedis", op, http.StatusInternalServerError, `{"error":"down"}`)
	id := e.requestApproval(token, "delete_record", map[string]any{"kind": "rejected_drug", "id": 41})
	before := sent(op)
	status, got := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	if status != http.StatusOK || got["approval"].(map[string]any)["status"] != "unknown" {
		t.Errorf("approve with a 500: %d %v", status, got)
	}
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("approved again after an unknown outcome: %d", status)
	}
	if n := sent(op) - before; n != 1 {
		t.Errorf("sent %d times", n)
	}
}

// Two approvals at once run the action once (FR-10).
func TestConcurrentApprove(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)
	id := e.requestApproval(token, "cancel_purchase_order", approvalCases["cancel_purchase_order"][0])

	statuses := make(chan int, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
			statuses <- status
		})
	}
	wg.Wait()
	close(statuses)
	ok := 0
	for s := range statuses {
		if s == http.StatusOK {
			ok++
		} else if s != http.StatusConflict {
			t.Errorf("approve: %d", s)
		}
	}
	n := 0
	for _, w := range e.fake.Writes() {
		if w.Operation == "POST /api/v1/procurements/purchase-orders/{id}/cancel" {
			n++
		}
	}
	if ok != 1 || n != 1 {
		t.Errorf("%d approvals went through, %d cancellations sent", ok, n)
	}
}

// What an assistant typed is marked as its words, and an approval is told
// only to the connection that asked.
func TestApprovalBoundaries(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)

	name := "Nama Ketikan Asisten"
	id := e.requestApproval(token, "set_bank_account", map[string]any{"target": "payee", "payeeName": name, "bankBIC": "x", "accountNumber": "000333", "accountName": "Contoh"})
	_, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil)
	details := got["details"].(map[string]any)
	if strings.Contains(fmt.Sprint(details["title"]), name) {
		t.Errorf("the assistant's text is in the title: %v", details["title"])
	}
	for _, f := range details["fields"].([]any) {
		f := f.(map[string]any)
		if strings.Contains(fmt.Sprint(f["value"]), name) && f["fromAssistant"] != true {
			t.Errorf("assistant's text not marked: %v", f)
		}
	}

	// Another connection of the same admin doesn't see it.
	other, _ := e.connectWith("read", false)
	if text, isErr := toolText(t, e.mcp(other, "tools/call", map[string]any{"name": "get_approval_status", "arguments": map[string]any{"id": id}})); !isErr {
		t.Errorf("another connection saw the approval: %s", text)
	}

	// The activity log keeps no account number or patient name.
	e.forgetCalls()
	toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "create_work_log", "arguments": writeCases["create_work_log"][0]}))
	e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	_, got = e.internalDo("GET", "/internal/v1/activity", adminEmail, nil)
	if s := fmt.Sprint(got); strings.Contains(s, "Pasien Contoh") || strings.Contains(s, "000333") {
		t.Errorf("activity log keeps personal data: %s", s)
	}

	// An approval the server never finished is marked perlu dicek.
	stuck := e.requestApproval(token, "delete_record", map[string]any{"kind": "rejected_drug", "id": 41})
	if _, err := e.pool.Exec(context.Background(), `UPDATE approvals SET status = 'approved', decided_at = now() - interval '10 minutes' WHERE id = $1`, stuck); err != nil {
		t.Fatal(err)
	}
	if err := approval.NewDatabase(e.pool).Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	text, _ := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "get_approval_status", "arguments": map[string]any{"id": stuck}}))
	if !strings.Contains(text, `"status":"unknown"`) {
		t.Errorf("stuck approval: %s", text)
	}
}

// With payroll data switched off, a payroll approval can't run, even one
// asked for before.
func TestPayrollApprovalsSwitchedOff(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.WriteTools, c.ApprovalTools = true, true })
	e.fake.AllowWrites()
	_, connID := e.connectWith("read_write", false)
	id := rand.Text()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO approvals (id, connection_id, client_id, admin_email, admin_name, tool, inputs, summary, fingerprint, status, created_at, expires_at)
		VALUES ($4, $1, $2, $3, 'Admin', 'create_salary_transfer_file', '{"month":"2026-11"}', '{}', 'x', 'pending', now(), now() + interval '15 minutes')`, connID, claudeCode, adminEmail, id); err != nil {
		t.Fatal(err)
	}
	before := len(e.fake.Writes())
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("payroll approval ran with payroll off: %d", status)
	}
	if len(e.fake.Writes()) != before {
		t.Error("sent a change")
	}
}
