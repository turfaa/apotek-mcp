package employee

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// noPayrollWrite refuses a change to payroll data from a connection
// without apotek.payroll.
var noPayrollWrite = mcpserver.UserError{Message: "Setting shiftFee needs salary, journal and bank data (apotek.payroll) on this connection."}

type CreateEmployeeInput struct {
	Name              string `json:"name"`
	ShiftFee          string `json:"shiftFee" jsonschema:"Pay per shift, decimal rupiah. Needs apotek.payroll."`
	ShowInAttendances *bool  `json:"showInAttendances,omitempty" jsonschema:"Default true."`
	mcpserver.WriteInput
}

func (e employee) forCaller(c mcpserver.Caller) any {
	if !c.Payroll {
		e.ShiftFee = ""
		return map[string]any{"employee": e, "omitted": c.OmitPayroll("shiftFee")}
	}
	return e
}

// CreateEmployee is create_employee.
func CreateEmployee(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[CreateEmployeeInput]{
		Name:        "create_employee",
		Title:       "Tambah karyawan",
		Description: "Add an employee, active, with their pay per shift.",
		Payroll:     true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreateEmployeeInput) (any, error) {
			if strings.TrimSpace(in.Name) == "" || in.ShiftFee == "" {
				return nil, mcpserver.UserError{Message: "Give name and shiftFee."}
			}
			body := map[string]any{"name": in.Name, "shiftFee": in.ShiftFee, "isActive": true, "showInAttendances": in.ShowInAttendances == nil || *in.ShowInAttendances}
			var e employee
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/employees", nil, body, nil, &e); err != nil {
				return nil, err
			}
			return e.forCaller(caller), nil
		},
	}.Tool()
}

type UpdateEmployeeInput struct {
	ID                    int64   `json:"id"`
	Name                  *string `json:"name,omitempty"`
	ShiftFee              *string `json:"shiftFee,omitempty" jsonschema:"Pay per shift, decimal rupiah. Needs apotek.payroll."`
	ShowInAttendances     *bool   `json:"showInAttendances,omitempty"`
	IsActive              *bool   `json:"isActive,omitempty" jsonschema:"false when the employee left."`
	VmedisSalesmanName    *string `json:"vmedisSalesmanName,omitempty" jsonschema:"Their salesman name in Vmedis, for ED sales."`
	VmedisCashierUsername *string `json:"vmedisCashierUsername,omitempty" jsonschema:"Their cashier username in Vmedis."`
	mcpserver.WriteInput
}

// UpdateEmployee is update_employee. It changes only the fields given.
func UpdateEmployee(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[UpdateEmployeeInput]{
		Name:        "update_employee",
		Title:       "Ubah karyawan",
		Description: "Change an employee: name, whether active or shown in attendance, their Vmedis salesman and cashier names, or (with apotek.payroll) pay per shift. Only the fields given change.",
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in UpdateEmployeeInput) (any, error) {
			if in.ShiftFee != nil && !caller.Payroll {
				return nil, noPayrollWrite
			}
			var cur employee
			if in.ID <= 0 {
				return nil, mcpserver.UserError{Message: "Give the employee's id (get_employees lists them)."}
			}
			if _, err := w.Get(ctx, caller, "/v1/employees/"+strconv.FormatInt(in.ID, 10), nil, &cur); err != nil {
				return nil, err
			}
			body := map[string]any{"name": cur.Name, "shiftFee": cur.ShiftFee, "showInAttendances": cur.ShowInAttendances, "isActive": cur.IsActive}
			if cur.VmedisSalesmanName != nil {
				body["vmedisSalesmanName"] = *cur.VmedisSalesmanName
			}
			if cur.VmedisCashierUsername != nil {
				body["vmedisCashierUsername"] = *cur.VmedisCashierUsername
			}
			set := func(k string, v any, ok bool) {
				if ok {
					body[k] = v
				}
			}
			set("name", deref(in.Name), in.Name != nil)
			set("shiftFee", deref(in.ShiftFee), in.ShiftFee != nil)
			set("showInAttendances", in.ShowInAttendances != nil && *in.ShowInAttendances, in.ShowInAttendances != nil)
			set("isActive", in.IsActive != nil && *in.IsActive, in.IsActive != nil)
			set("vmedisSalesmanName", deref(in.VmedisSalesmanName), in.VmedisSalesmanName != nil)
			set("vmedisCashierUsername", deref(in.VmedisCashierUsername), in.VmedisCashierUsername != nil)
			var e employee
			if _, err := w.Send(ctx, caller, http.MethodPut, "/v1/employees/"+strconv.FormatInt(in.ID, 10), nil, body, nil, &e); err != nil {
				return nil, err
			}
			return e.forCaller(caller), nil
		},
	}.Tool()
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

type SetAttendanceInput struct {
	EmployeeID       int64  `json:"employeeId"`
	Date             string `json:"date" jsonschema:"YYYY-MM-DD."`
	AttendanceTypeID int64  `json:"attendanceTypeId" jsonschema:"From get_attendance view types."`
	OvertimeHours    string `json:"overtimeHours,omitempty" jsonschema:"Overtime hours that day, decimal, e.g. 1.5. Replaces what was there: left out, it becomes 0."`
	mcpserver.WriteInput
}

// SetAttendance is set_attendance.
func SetAttendance(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[SetAttendanceInput]{
		Name:        "set_attendance",
		Title:       "Isi kehadiran",
		Description: "Set an employee's attendance on a date (present, leave, sick, …), replacing what was there.",
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SetAttendanceInput) (any, error) {
			if _, err := time.Parse(time.DateOnly, in.Date); err != nil || in.EmployeeID <= 0 || in.AttendanceTypeID <= 0 {
				return nil, mcpserver.UserError{Message: "Give employeeId, date (YYYY-MM-DD) and attendanceTypeId."}
			}
			body := map[string]any{"typeID": in.AttendanceTypeID}
			if in.OvertimeHours != "" {
				body["overtimeHours"] = in.OvertimeHours
			}
			var a attendanceRecord
			if _, err := w.Send(ctx, caller, http.MethodPut, "/v1/attendances/"+strconv.FormatInt(in.EmployeeID, 10)+"/"+in.Date, nil,
				body, nil, &a); err != nil {
				return nil, err
			}
			return a.row(), nil
		},
	}.Tool()
}

type CreateAttendanceTypeInput struct {
	Name        string `json:"name"`
	PayableType string `json:"payableType" jsonschema:"working (paid as a shift), benefit (paid leave) or none."`
	HasQuota    bool   `json:"hasQuota,omitempty" jsonschema:"Count it against a quota per employee, like annual leave."`
	mcpserver.WriteInput
}

// CreateAttendanceType is create_attendance_type.
func CreateAttendanceType(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[CreateAttendanceTypeInput]{
		Name:        "create_attendance_type",
		Title:       "Tambah jenis kehadiran",
		Description: "Add an attendance type (e.g. a kind of leave): how it is paid, and whether it uses a quota.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreateAttendanceTypeInput) (any, error) {
			if strings.TrimSpace(in.Name) == "" || !slices.Contains([]string{"working", "benefit", "none"}, in.PayableType) {
				return nil, mcpserver.UserError{Message: "Give name, and payableType working, benefit or none."}
			}
			var t attendanceType
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/attendances/types", nil,
				map[string]any{"name": in.Name, "payableType": in.PayableType, "hasQuota": in.HasQuota}, nil, &t); err != nil {
				return nil, err
			}
			return t, nil
		},
	}.Tool()
}

type SetAttendanceQuotaInput struct {
	EmployeeID       int64 `json:"employeeId"`
	AttendanceTypeID int64 `json:"attendanceTypeId"`
	RemainingQuota   int   `json:"remainingQuota" jsonschema:"Days left."`
	EnableQuota      bool  `json:"enableQuota,omitempty" jsonschema:"First turn on quotas for this attendance type, if it has none."`
	mcpserver.WriteInput
}

// SetAttendanceQuota is set_attendance_quota.
func SetAttendanceQuota(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[SetAttendanceQuotaInput]{
		Name:        "set_attendance_quota",
		Title:       "Atur kuota kehadiran",
		Description: "Set how many days of an attendance type (like annual leave) an employee has left. The change is kept in the quota history.",
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SetAttendanceQuotaInput) (any, error) {
			if in.EmployeeID <= 0 || in.AttendanceTypeID <= 0 || in.RemainingQuota < 0 {
				return nil, mcpserver.UserError{Message: "Give employeeId, attendanceTypeId and remainingQuota (0 or more)."}
			}
			typeID := strconv.FormatInt(in.AttendanceTypeID, 10)
			if in.EnableQuota {
				if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/attendances/types/"+typeID+"/enable-quota", nil, nil, nil, nil); err != nil {
					return nil, err
				}
			}
			var q quota
			if _, err := w.Send(ctx, caller, http.MethodPut, "/v1/attendances/quotas/"+strconv.FormatInt(in.EmployeeID, 10)+"/"+typeID, nil,
				map[string]any{"remainingQuota": in.RemainingQuota}, nil, &q); err != nil {
				return nil, err
			}
			return q, nil
		},
	}.Tool()
}

type CreateWorkTypeInput struct {
	Name        string `json:"name"`
	OutcomeUnit string `json:"outcomeUnit,omitempty" jsonschema:"Unit of the result recorded, e.g. mg/dL."`
	Multiplier  string `json:"multiplier" jsonschema:"How much one counts, decimal, e.g. 1.5."`
	Notes       string `json:"notes,omitempty"`
	mcpserver.WriteInput
}

// CreateWorkType is create_work_type.
func CreateWorkType(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[CreateWorkTypeInput]{
		Name:        "create_work_type",
		Title:       "Tambah jenis pekerjaan",
		Description: "Add a work type for work logs (e.g. a blood sugar test): its result unit and multiplier.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreateWorkTypeInput) (any, error) {
			if strings.TrimSpace(in.Name) == "" || in.Multiplier == "" {
				return nil, mcpserver.UserError{Message: "Give name and multiplier."}
			}
			body := map[string]any{"name": in.Name, "multiplier": in.Multiplier}
			if in.OutcomeUnit != "" {
				body["outcomeUnit"] = in.OutcomeUnit
			}
			if in.Notes != "" {
				body["notes"] = in.Notes
			}
			var t workType
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/work-types", nil, body, nil, &t); err != nil {
				return nil, err
			}
			return t, nil
		},
	}.Tool()
}

type WorkUnitInput struct {
	WorkTypeID  int64  `json:"workTypeId" jsonschema:"From get_work_logs view types."`
	WorkOutcome string `json:"workOutcome" jsonschema:"The result, e.g. 120."`
}

type CreateWorkLogInput struct {
	EmployeeID  int64           `json:"employeeId"`
	PatientName string          `json:"patientName" jsonschema:"The patient the work was for."`
	Units       []WorkUnitInput `json:"units" jsonschema:"At least one."`
	mcpserver.WriteInput
}

// CreateWorkLog is create_work_log.
func CreateWorkLog(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[CreateWorkLogInput]{
		Name:        "create_work_log",
		Title:       "Catat pekerjaan",
		Description: "Record work an employee did for a patient (catatan kerja): one or more work types with their results.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreateWorkLogInput) (any, error) {
			if in.EmployeeID <= 0 || strings.TrimSpace(in.PatientName) == "" || len(in.Units) == 0 {
				return nil, mcpserver.UserError{Message: "Give employeeId, patientName and at least one unit."}
			}
			units := make([]map[string]any, len(in.Units))
			for i, u := range in.Units {
				units[i] = map[string]any{"workTypeID": u.WorkTypeID, "workOutcome": u.WorkOutcome}
			}
			var l workLog
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/work-logs", nil,
				map[string]any{"employeeID": in.EmployeeID, "patientName": in.PatientName, "units": units}, nil, &l); err != nil {
				return nil, err
			}
			l.Employee.ShiftFee = ""
			l.PatientName = ""
			return l, nil
		},
	}.Tool()
}

type EDLineInput struct {
	InvoiceNumber string `json:"invoiceNumber"`
	IDInSale      int    `json:"idInSale" jsonschema:"The line's idInSale, from get_ed_sales view candidates."`
	EmployeeID    int64  `json:"employeeId,omitempty" jsonschema:"Who gets the bonus. Default: the sale's salesman, else its cashier."`
}

type RecordEDSalesInput struct {
	Lines []EDLineInput `json:"lines" jsonschema:"1 to 100 sale lines."`
	mcpserver.WriteInput
}

func edForCaller(sales []edSale, c mcpserver.Caller) map[string]any {
	if !c.Payroll {
		for i := range sales {
			sales[i].BonusRate, sales[i].Bonus = "", ""
		}
	}
	return map[string]any{"records": sales, "omitted": c.OmitPayroll("bonusRate", "bonus")}
}

// RecordEDSales is record_ed_sales.
func RecordEDSales(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[RecordEDSalesInput]{
		Name:        "record_ed_sales",
		Title:       "Catat penjualan barang ED",
		Description: "Record sale lines of drugs near expiry (ED) for the bonus, from get_ed_sales candidates.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RecordEDSalesInput) (any, error) {
			if len(in.Lines) == 0 || len(in.Lines) > 100 {
				return nil, mcpserver.UserError{Message: "Give 1 to 100 lines."}
			}
			lines := make([]map[string]any, len(in.Lines))
			for i, l := range in.Lines {
				lines[i] = map[string]any{"invoiceNumber": l.InvoiceNumber, "idInSale": l.IDInSale}
				if l.EmployeeID > 0 {
					lines[i]["employeeId"] = l.EmployeeID
				}
			}
			var resp struct {
				Records []edSale `json:"records"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/ed-sales", nil, map[string]any{"lines": lines}, nil, &resp); err != nil {
				return nil, err
			}
			return edForCaller(resp.Records, caller), nil
		},
	}.Tool()
}

type ChangeEDRecipientInput struct {
	ID         int64 `json:"id" jsonschema:"The recorded ED sale's id."`
	EmployeeID int64 `json:"employeeId"`
	mcpserver.WriteInput
}

// ChangeEDSaleRecipient is change_ed_sale_recipient.
func ChangeEDSaleRecipient(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[ChangeEDRecipientInput]{
		Name:        "change_ed_sale_recipient",
		Title:       "Ganti penerima bonus ED",
		Description: "Give a recorded ED sale's bonus to another employee. Not possible once the salary month is snapshotted (locked).",
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in ChangeEDRecipientInput) (any, error) {
			if in.ID <= 0 || in.EmployeeID <= 0 {
				return nil, mcpserver.UserError{Message: "Give id and employeeId."}
			}
			var s edSale
			if _, err := w.Send(ctx, caller, http.MethodPut, "/v1/ed-sales/"+strconv.FormatInt(in.ID, 10)+"/recipient", nil,
				map[string]any{"employeeId": in.EmployeeID}, nil, &s); err != nil {
				return nil, err
			}
			return edForCaller([]edSale{s}, caller), nil
		},
	}.Tool()
}
