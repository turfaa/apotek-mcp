package employee

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// GetEmployees is get_employees. Shift fees are payroll data.
func GetEmployees(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[EmployeesInput]{
		Name:  "get_employees",
		Title: "Karyawan",
		Description: "The pharmacy's employees: ID, name, whether active and shown in attendance, and their Vmedis salesman and cashier names. " +
			"Other tools take the IDs.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in EmployeesInput) (any, error) {
			emps, err := employees(ctx, h, caller)
			if err != nil {
				return nil, err
			}
			if !in.IncludeInactive {
				emps = slices.DeleteFunc(emps, func(e employee) bool { return !e.IsActive })
			}
			r := employeesResult{Employees: emps}
			if !caller.Payroll {
				for i := range r.Employees {
					r.Employees[i].ShiftFee = ""
				}
				r.Omitted = caller.OmitPayroll("shiftFee")
			}
			return r, nil
		},
	}.Tool()
}

func employees(ctx context.Context, h *hris.Client, caller mcpserver.Caller) ([]employee, error) {
	var emps []employee
	if _, err := h.Get(ctx, caller, "/v1/employees", nil, &emps); err != nil {
		return nil, err
	}
	return orEmpty(emps), nil
}

func employeeNames(ctx context.Context, h *hris.Client, caller mcpserver.Caller) (map[int64]string, error) {
	emps, err := employees(ctx, h, caller)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(emps))
	for _, e := range emps {
		names[e.ID] = e.Name
	}
	return names, nil
}

// GetAttendance is get_attendance.
func GetAttendance(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[AttendanceInput]{
		Name:  "get_attendance",
		Title: "Absensi",
		Description: "Attendance (absensi): each employee's attendance type per day over a period of up to 92 days (default the last 7), " +
			"the attendance types, remaining leave quotas, or the history of quota changes.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in AttendanceInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			view := in.View
			if view == "" {
				view = "attendance"
			}
			names := map[int64]string{}
			if view != "types" {
				if names, err = employeeNames(ctx, h, caller); err != nil {
					return nil, err
				}
			}
			byEmployee := func(id int64) bool { return in.EmployeeID == 0 || id == in.EmployeeID }
			switch view {
			case "attendance":
				period, err := in.PeriodInput.Resolve(time.Now(), 7, 92)
				if err != nil {
					return nil, err
				}
				all, err := attendances(ctx, h, caller, period)
				if err != nil {
					return nil, err
				}
				rows := slices.DeleteFunc(all, func(a attendance) bool { return !byEmployee(a.EmployeeID) })
				for i := range rows {
					rows[i].EmployeeName = names[rows[i].EmployeeID]
				}
				r := listResult[attendance]{View: view, List: mcpserver.PageOf(rows, page, pageSize), Period: &period, Note: "A day with no row has no attendance recorded."}
				r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget))
				return r, nil
			case "types":
				var types []attendanceType
				if _, err := h.Get(ctx, caller, "/v1/attendances/types", nil, &types); err != nil {
					return nil, err
				}
				r := listResult[attendanceType]{View: view, List: mcpserver.PageOf(orEmpty(types), page, pageSize)}
				r.Note = r.List.Fit(mcpserver.ListBudget)
				return r, nil
			case "quotas":
				var rows []quota
				if in.EmployeeID != 0 {
					if _, err := h.Get(ctx, caller, "/v1/attendances/quotas/"+strconv.FormatInt(in.EmployeeID, 10), nil, &rows); err != nil {
						return nil, err
					}
				} else {
					var pages []struct {
						Quotas []quota `json:"quotas"`
					}
					if _, err := h.Get(ctx, caller, "/v1/attendances/quotas", nil, &pages); err != nil {
						return nil, err
					}
					for _, p := range pages {
						rows = append(rows, p.Quotas...)
					}
				}
				rows = orEmpty(rows)
				for i := range rows {
					rows[i].EmployeeName = names[rows[i].EmployeeID]
				}
				r := listResult[quota]{View: view, List: mcpserver.PageOf(rows, page, pageSize)}
				r.Note = r.List.Fit(mcpserver.ListBudget)
				return r, nil
			case "quota_changes":
				path := "/v1/attendances/quotas/audit-logs"
				if in.EmployeeID != 0 {
					path += "/" + strconv.FormatInt(in.EmployeeID, 10)
				}
				var rows []quotaChange
				if _, err := h.Get(ctx, caller, path, nil, &rows); err != nil {
					return nil, err
				}
				rows = orEmpty(rows)
				for i := range rows {
					rows[i].EmployeeName = names[rows[i].EmployeeID]
				}
				r := listResult[quotaChange]{View: view, List: mcpserver.PageOf(rows, page, pageSize)}
				r.Note = r.List.Fit(mcpserver.ListBudget)
				return r, nil
			default:
				return nil, mcpserver.UserError{Message: `view must be "attendance", "types", "quotas" or "quota_changes".`}
			}
		},
	}.Tool()
}

// attendances reads the period's attendances, oldest first. apotek-hris
// gives them a month at a time.
func attendances(ctx context.Context, h *hris.Client, caller mcpserver.Caller, period mcpserver.Period) ([]attendance, error) {
	from, err := time.Parse(time.DateOnly, period.From)
	if err != nil {
		return nil, err
	}
	rows := []attendance{}
	for m := from.AddDate(0, 0, 1-from.Day()); m.Format(time.DateOnly) <= period.Until; m = m.AddDate(0, 1, 0) {
		var month struct {
			DailyAttendances []struct {
				Date        string             `json:"date"`
				Attendances []attendanceRecord `json:"attendances"`
			} `json:"dailyAttendances"`
		}
		if _, err := h.Get(ctx, caller, "/v1/attendances", url.Values{"month": {m.Format("2006-01")}}, &month); err != nil {
			return nil, err
		}
		for _, day := range month.DailyAttendances {
			if day.Date < period.From || day.Date > period.Until {
				continue
			}
			for _, a := range day.Attendances {
				rows = append(rows, a.row())
			}
		}
	}
	return rows, nil
}

// GetWorkLogs is get_work_logs.
func GetWorkLogs(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[WorkLogsInput]{
		Name:  "get_work_logs",
		Title: "Catatan kerja",
		Description: "Work logs (catatan kerja) in a period of up to 92 days (default today), filtered and paged by apotek-hris: who, " +
			"what work (type, outcome and multiplier) and when. view types lists the work types. " +
			"Patient names are left out unless includePatientNames is set.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in WorkLogsInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			switch in.View {
			case "types":
				var types []workType
				if _, err := h.Get(ctx, caller, "/v1/work-types", nil, &types); err != nil {
					return nil, err
				}
				return map[string]any{"view": "types", "workTypes": orEmpty(types)}, nil
			case "", "logs":
			default:
				return nil, mcpserver.UserError{Message: `view must be "logs" or "types".`}
			}
			period, err := in.PeriodInput.Resolve(time.Now(), 1, 92)
			if err != nil {
				return nil, err
			}
			q := url.Values{"from": {period.From}, "to": {period.Until}, "page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
			if in.EmployeeID != 0 {
				q.Set("employeeID", strconv.FormatInt(in.EmployeeID, 10))
			}
			var logs []workLog
			header, err := h.Get(ctx, caller, "/v1/work-logs", q, &logs)
			if err != nil {
				return nil, err
			}
			total, err := strconv.Atoi(header.Get("X-Total-Count"))
			if err != nil {
				total = len(logs)
			}
			var omitted []mcpserver.Omission
			for i := range logs {
				if !in.IncludePatientNames {
					logs[i].PatientName = ""
				}
				if !caller.Payroll {
					logs[i].Employee.ShiftFee = ""
				}
			}
			if !in.IncludePatientNames {
				omitted = append(omitted, mcpserver.Omission{Fields: []string{"patientName"}, Reason: "Patient names are left out unless the call sets includePatientNames."})
			}
			omitted = append(omitted, caller.OmitPayroll("employee.shiftFee")...)
			r := workLogsResult{View: "logs", List: mcpserver.BackendPage(logs, total, page, pageSize), Period: period, Omitted: omitted}
			r.Note = r.List.Fit(mcpserver.ListBudget)
			return r, nil
		},
	}.Tool()
}

// GetEDSales is get_ed_sales. Bonus amounts and rates are payroll data.
func GetEDSales(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[EDSalesInput]{
		Name:  "get_ed_sales",
		Title: "Penjualan ED",
		Description: "ED sales: sales of drugs near their expiry date (ED) that earn the employee who made them a bonus. " +
			"view recorded lists what was recorded for a salary month, per line and per employee. " +
			"view candidates lists sale lines in a period (up to 31 days, default today) that could be recorded, most recent first, and whether " +
			"they already are: only discounted lines, unless discounted is false. total counts all that match. " +
			"Returns (Retur Penjualan) lower the bonus: a record's base is the line as sold, effectiveBase is base minus returnedBase (never below 0), " +
			"and the bonus and the summary's and total's base are on effectiveBase. A return after the salary month's snapshot changes nothing paid: " +
			"returnedAfterSnapshot marks it. returnsUnchecked means the returns couldn't be checked just now. " +
			"A candidate with fullyReturned can't be recorded.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in EDSalesInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			now := time.Now()
			switch in.View {
			case "", "recorded":
				month, err := mcpserver.Month(in.Month, now)
				if err != nil {
					return nil, err
				}
				q := url.Values{"month": {month}}
				if in.EmployeeID != 0 {
					q.Set("employeeID", strconv.FormatInt(in.EmployeeID, 10))
				}
				var resp struct {
					Month            string      `json:"month"`
					Rate             string      `json:"rate"`
					Records          []edSale    `json:"records"`
					Summary          []edSummary `json:"summary"`
					Total            edTotal     `json:"total"`
					ReturnsUnchecked bool        `json:"returnsUnchecked"`
				}
				if _, err := h.Get(ctx, caller, "/v1/ed-sales", q, &resp); err != nil {
					return nil, err
				}
				r := edSalesResult{View: "recorded", Month: month, Rate: resp.Rate, List: mcpserver.PageOf(orEmpty(resp.Records), page, pageSize), Summary: orEmpty(resp.Summary), Total: resp.Total, ReturnsUnchecked: resp.ReturnsUnchecked}
				if !caller.Payroll {
					// Each employee's base times the one rate is their bonus,
					// so per-employee and total bases go too. A line's base is
					// sale data that the sales tools show anyway.
					r.Rate, r.Total.Bonus, r.Total.Base = "", "", ""
					for i := range r.Items {
						r.Items[i].BonusRate, r.Items[i].Bonus = "", ""
					}
					for i := range r.Summary {
						r.Summary[i].Bonus, r.Summary[i].Base = "", ""
					}
					r.Omitted = caller.OmitPayroll("rate", "items[].bonusRate", "items[].bonus", "summary[].bonus", "summary[].base", "total.bonus", "total.base")
				}
				r.Note = r.List.Fit(mcpserver.ListBudget - 6_000)
				return r, nil
			case "candidates":
				// vmedis-proxy-api searches at most 31 days of sale lines.
				period, err := in.PeriodInput.Resolve(now, 1, 31)
				if err != nil {
					return nil, err
				}
				q := url.Values{"from": {period.From}, "until": {period.Until},
					"limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa((page - 1) * pageSize)}}
				if s := strings.TrimSpace(in.Query); s != "" {
					q.Set("q", s)
				}
				if in.Discounted != nil {
					q.Set("discounted", strconv.FormatBool(*in.Discounted))
				}
				var resp struct {
					Rate  string        `json:"rate"`
					Total int           `json:"total"`
					Lines []edCandidate `json:"lines"`
				}
				if _, err := h.Get(ctx, caller, "/v1/ed-sales/candidates", q, &resp); err != nil {
					return nil, err
				}
				r := edCandidatesResult{View: "candidates", Rate: resp.Rate, List: mcpserver.BackendPage(resp.Lines, resp.Total, page, pageSize), Period: period}
				if !caller.Payroll {
					r.Rate = ""
					for i := range r.Items {
						r.Items[i].Bonus = ""
					}
					r.Omitted = caller.OmitPayroll("rate", "items[].bonus")
				}
				r.Note = r.List.Fit(mcpserver.ListBudget)
				return r, nil
			default:
				return nil, mcpserver.UserError{Message: `view must be "recorded" or "candidates".`}
			}
		},
	}.Tool()
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
