package salary

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

type LeaveConversionsInput struct {
	Month string `json:"month,omitempty" jsonschema:"The salary month, YYYY-MM, not a future one. Default this month."`
}

type leaveCandidate struct {
	EmployeeID         int64  `json:"employeeId"`
	EmployeeName       string `json:"employeeName,omitempty"`
	AttendanceTypeID   int64  `json:"attendanceTypeId"`
	AttendanceTypeName string `json:"attendanceTypeName"`
	RemainingDays      int    `json:"remainingDays"`
	CreditedAfterMonth int    `json:"creditedAfterMonth"`
	ConvertibleDays    int    `json:"convertibleDays"`
	ShiftFee           string `json:"shiftFee"`
	// SnapshotID: the month's salary is saved, so nothing can be converted.
	SnapshotID *int64 `json:"snapshotId,omitempty"`
}

type leaveConversion struct {
	ID                 int64     `json:"id"`
	EmployeeID         int64     `json:"employeeId"`
	EmployeeName       string    `json:"employeeName,omitempty"`
	AttendanceTypeID   int64     `json:"attendanceTypeId"`
	AttendanceTypeName string    `json:"attendanceTypeName,omitempty"`
	Days               int       `json:"days"`
	SnapshotID         *int64    `json:"snapshotId,omitempty"`
	CreatedByName      string    `json:"createdByName"`
	CreatedAt          time.Time `json:"createdAt"`
}

type leaveConversionsResult struct {
	Month       string            `json:"month"`
	Candidates  []leaveCandidate  `json:"candidates"`
	Conversions []leaveConversion `json:"conversions"`
	Note        string            `json:"note"`
}

func leaveConversionOf(c hris.LeaveConversion, names, types map[int64]string) leaveConversion {
	return leaveConversion{
		ID: c.ID, EmployeeID: c.EmployeeID, EmployeeName: names[c.EmployeeID],
		AttendanceTypeID: c.AttendanceTypeID, AttendanceTypeName: types[c.AttendanceTypeID],
		Days: c.Days, SnapshotID: c.SnapshotID, CreatedByName: c.CreatedByName, CreatedAt: c.CreatedAt,
	}
}

// GetLeaveConversions is get_leave_conversions, a payroll tool.
func GetLeaveConversions(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[LeaveConversionsInput]{
		Name:    "get_leave_conversions",
		Title:   "Uangkan cuti",
		Payroll: true,
		Description: "Leave that can be converted into a month's salary (uangkan cuti), per employee and leave type, and what is already converted into that month. " +
			"One day pays one shiftFee (decimal rupiah). convertibleDays is the remaining leave without what was credited after the month (creditedAfterMonth). " +
			"An employee with a snapshotId has a saved salary for the month: converting and cancelling are refused until that snapshot is deleted.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in LeaveConversionsInput) (any, error) {
			month, err := mcpserver.Month(in.Month, time.Now())
			if err != nil {
				return nil, err
			}
			names, err := employeeNames(ctx, h, caller)
			if err != nil {
				return nil, err
			}
			m, err := hris.LeaveConversions(ctx, h, caller, month)
			if err != nil {
				return nil, err
			}
			types := m.TypeNames()
			r := leaveConversionsResult{Month: month, Candidates: []leaveCandidate{}, Conversions: []leaveConversion{},
				Note: "Balances and fees are as of now. get_salary shows a month's conversions as the Cuti diuangkan component."}
			for _, c := range m.Candidates {
				r.Candidates = append(r.Candidates, leaveCandidate{
					EmployeeID: c.EmployeeID, EmployeeName: names[c.EmployeeID],
					AttendanceTypeID: c.AttendanceType.ID, AttendanceTypeName: c.AttendanceType.Name,
					RemainingDays: c.RemainingDays, CreditedAfterMonth: c.CreditedAfterMonth, ConvertibleDays: c.ConvertibleDays,
					ShiftFee: c.ShiftFee, SnapshotID: c.SnapshotID,
				})
			}
			for _, c := range m.Conversions {
				r.Conversions = append(r.Conversions, leaveConversionOf(c, names, types))
			}
			return r, nil
		},
	}.Tool()
}

type ConvertLeaveItem struct {
	EmployeeID       int64 `json:"employeeId"`
	AttendanceTypeID int64 `json:"attendanceTypeId" jsonschema:"The leave type, attendanceTypeId in get_leave_conversions."`
	Days             int   `json:"days" jsonschema:"Whole days, at most the employee's convertibleDays."`
}

type ConvertLeaveInput struct {
	Month string             `json:"month" jsonschema:"The salary month that pays it, YYYY-MM, not a future one."`
	Items []ConvertLeaveItem `json:"items" jsonschema:"1 to 100, one per employee and leave type."`
	mcpserver.WriteInput
}

// ConvertLeave is convert_leave.
func ConvertLeave(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[ConvertLeaveInput]{
		Name:  "convert_leave",
		Title: "Uangkan cuti",
		Description: "Convert employees' remaining leave into a month's salary (uangkan cuti): takes the days from their leave balance and pays one shift fee a day, " +
			"as the Cuti diuangkan component. Every item is converted or none. Check get_leave_conversions first. " +
			"Refused when an employee's salary for the month has a snapshot, the days exceed convertibleDays, or that leave is already converted into the month. " +
			"Cancel one with delete_record (kind leave_conversion).",
		Payroll: true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in ConvertLeaveInput) (any, error) {
			if _, err := mcpserver.Month(in.Month, time.Now()); err != nil || in.Month == "" {
				return nil, mcpserver.UserError{Message: "Give month as YYYY-MM."}
			}
			if len(in.Items) == 0 || len(in.Items) > 100 {
				return nil, mcpserver.UserError{Message: "Give 1 to 100 items."}
			}
			items := make([]map[string]any, 0, len(in.Items))
			for _, it := range in.Items {
				if it.EmployeeID <= 0 || it.AttendanceTypeID <= 0 || it.Days <= 0 {
					return nil, mcpserver.UserError{Message: "Every item needs employeeId, attendanceTypeId and days (at least 1)."}
				}
				items = append(items, map[string]any{"employeeID": it.EmployeeID, "attendanceTypeID": it.AttendanceTypeID, "days": it.Days})
			}
			names, err := employeeNames(ctx, w, caller)
			if err != nil {
				return nil, err
			}
			for _, it := range in.Items {
				if _, ok := names[it.EmployeeID]; !ok {
					return nil, mcpserver.UserError{Message: fmt.Sprintf("Employee %d not found: get_employees lists the IDs.", it.EmployeeID)}
				}
			}
			var out struct {
				Conversions []hris.LeaveConversion `json:"conversions"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPost, hris.LeaveConversionsPath, nil,
				map[string]any{"month": in.Month, "items": items}, nil, &out); err != nil {
				return nil, err
			}
			converted := []leaveConversion{}
			for _, c := range out.Conversions {
				converted = append(converted, leaveConversionOf(c, names, nil))
			}
			return map[string]any{"month": in.Month, "converted": converted}, nil
		},
	}.Tool()
}
