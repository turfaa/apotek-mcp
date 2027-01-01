package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/fakebackend"
)

const leaveConversions = "GET /api/v1/salary/leave-conversions"

// get_leave_conversions names the employees and leave types, so the
// assistant can say whose leave it is.
func TestGetLeaveConversions(t *testing.T) {
	e := setupWith(t, writesOn)
	token, _ := e.connectWith("read", true)
	got := e.callTool(token, "get_leave_conversions", map[string]any{"month": "2026-12"})

	c := got["candidates"].([]any)[0].(map[string]any)
	for field, want := range map[string]any{"employeeId": 1.0, "employeeName": "Karyawan Satu", "attendanceTypeId": 3.0, "attendanceTypeName": "Cuti Tahunan",
		"remainingDays": 5.0, "creditedAfterMonth": 1.0, "convertibleDays": 4.0, "shiftFee": "PLANTEDPAY-leave-fee"} {
		if c[field] != want {
			t.Errorf("candidate %s = %v, want %v", field, c[field], want)
		}
	}
	v := got["conversions"].([]any)[0].(map[string]any)
	for field, want := range map[string]any{"id": 31.0, "employeeId": 1.0, "employeeName": "Karyawan Satu", "attendanceTypeName": "Cuti Tahunan", "days": 2.0, "createdByName": "Admin Satu"} {
		if v[field] != want {
			t.Errorf("conversion %s = %v, want %v", field, v[field], want)
		}
	}
}

// Requests that can't be right are refused before anything is sent, and
// HRIS's refusals reach the assistant with their reason.
func TestConvertLeaveRefusals(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	token, _ := e.connectWith("read_write", true)
	item := func(emp, typ, days int) []map[string]any {
		return []map[string]any{{"employeeId": emp, "attendanceTypeId": typ, "days": days}}
	}
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"no month":         {map[string]any{"month": "", "items": item(1, 3, 1)}, "month"},
		"bad month":        {map[string]any{"month": "Desember", "items": item(1, 3, 1)}, "month"},
		"no items":         {map[string]any{"month": "2026-12", "items": []any{}}, "items"},
		"no days":          {map[string]any{"month": "2026-12", "items": item(1, 3, 0)}, "days"},
		"no leave type":    {map[string]any{"month": "2026-12", "items": item(1, 0, 1)}, "attendanceTypeId"},
		"unknown employee": {map[string]any{"month": "2026-12", "items": item(999, 3, 1)}, "999"},
	} {
		before := len(e.fake.Writes())
		text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "convert_leave", "arguments": c.args}))
		if !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s: %s", name, text)
		}
		if len(e.fake.Writes()) != before {
			t.Errorf("%s: a change was sent", name)
		}
	}

	e.fake.Fail("hris", "POST /api/v1/salary/leave-conversions", http.StatusConflict, `{"error":"balance_changed","message":"sisa cuti berubah","employeeID":1}`)
	text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "convert_leave", "arguments": map[string]any{"month": "2026-12", "items": item(1, 3, 4)}}))
	if !isErr || !strings.Contains(text, "sisa cuti berubah") || !strings.Contains(text, "balance_changed") {
		t.Errorf("a refusal of HRIS isn't explained: %s", text)
	}
}

// Cancelling a conversion asks for approval, and is refused when it can't
// be done.
func TestDeleteLeaveConversionRefusals(t *testing.T) {
	e := setupWith(t, writesOn)
	e.fake.AllowWrites()
	refused := func(token, name, want string, args map[string]any) {
		t.Helper()
		args["kind"] = "leave_conversion"
		if text, isErr := toolText(t, e.mcp(token, "tools/call", map[string]any{"name": "delete_record", "arguments": args})); !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: %s", name, text)
		}
	}
	token, _ := e.connectWith("read_write", true)
	refused(token, "no month", "month", map[string]any{"id": 31})
	refused(token, "no id", "id", map[string]any{"month": "2026-12"})
	refused(token, "unknown id", "No leave conversion", map[string]any{"id": 32, "month": "2026-12"})

	e.fake.Set("hris", leaveConversions, strings.Replace(fakebackend.HRIS[leaveConversions], `"days":2,"snapshotID":null`, `"days":2,"snapshotID":7`, 1))
	refused(token, "snapshotted", "snapshot", map[string]any{"id": 31, "month": "2026-12"})

	token, _ = e.connectWith("read_write", false)
	refused(token, "no payroll", "apotek.payroll", map[string]any{"id": 31, "month": "2026-12"})
	if n := len(e.fake.Writes()); n != 0 {
		t.Errorf("%d changes sent", n)
	}
}
