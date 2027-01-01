package salary

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// GetSalary is get_salary, a payroll tool.
func GetSalary(h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SalaryInput]{
		Name:    "get_salary",
		Title:   "Gaji",
		Payroll: true,
		Description: "An employee's salary for a month as the dashboard's salary calculator computes it now: each component " +
			"(amount × multiplier = total), the total, the total before debts, and notes. Also lists the employee's fixed (static) " +
			"components and the month's additional ones with their IDs. Amounts are decimal text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SalaryInput) (any, error) {
			month, err := mcpserver.Month(in.Month, time.Now())
			if err != nil {
				return nil, err
			}
			if in.EmployeeID <= 0 {
				return nil, mcpserver.UserError{Message: "employeeId is required: find it with get_employees."}
			}
			emp := strconv.FormatInt(in.EmployeeID, 10)
			names, err := employeeNames(ctx, h, caller)
			if err != nil {
				return nil, err
			}
			if _, ok := names[in.EmployeeID]; !ok {
				return nil, mcpserver.UserError{Message: "Employee " + emp + " not found: get_employees lists the IDs."}
			}
			r := salaryResult{Month: month, EmployeeID: in.EmployeeID,
				Note: "Calculated now from current data; a saved snapshot (get_salary_snapshots) is what was paid."}
			if _, err := h.Get(ctx, caller, "/v1/salary/"+month+"/"+emp, nil, &r.Salary); err != nil {
				return nil, err
			}
			if _, err := h.Get(ctx, caller, "/v1/salary/"+emp+"/static-components", nil, &r.StaticComponents); err != nil {
				return nil, err
			}
			if _, err := h.Get(ctx, caller, "/v1/salary/"+month+"/"+emp+"/additional-components", nil, &r.AdditionalComponents); err != nil {
				return nil, err
			}
			r.Salary.Components = orEmpty(r.Salary.Components)
			r.Salary.ExtraInfos = orEmpty(r.Salary.ExtraInfos)
			r.StaticComponents = orEmpty(r.StaticComponents)
			r.AdditionalComponents = orEmpty(r.AdditionalComponents)
			return r, nil
		},
	}.Tool()
}

// GetSalarySnapshots is get_salary_snapshots, a payroll tool.
func GetSalarySnapshots(h *hris.Client, dashboardURL string) mcpserver.Tool {
	return mcpserver.ReadTool[SnapshotsInput]{
		Name:    "get_salary_snapshots",
		Title:   "Slip gaji",
		Payroll: true,
		Description: "Saved salary snapshots (slip gaji), newest first: what each employee was paid for a month, with links to the slip PDF and the " +
			"dashboard page (both need the admin to be signed in there). view detail adds whether the snapshot is posted to the " +
			"Vmedis journal, line by line. Utang belanja lines are not to be posted there: they are repaid as sales credit payments, so " +
			"one without an entry is correct (settledElsewhere says so). view transfer_preview shows a month's OCBC salary transfers and which are eligible.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SnapshotsInput) (any, error) {
			names, err := employeeNames(ctx, h, caller)
			if err != nil {
				return nil, err
			}
			link := func(s *snapshot) {
				id := strconv.FormatInt(s.ID, 10)
				s.EmployeeName = names[s.EmployeeID]
				s.PDFURL = dashboardURL + "/api/salary/snapshots/" + id + "/pdf"
				s.PageURL = dashboardURL + "/salary/snapshots/" + id
			}
			switch in.View {
			case "", "list":
				page, pageSize, err := in.PageInput.Resolve()
				if err != nil {
					return nil, err
				}
				q := url.Values{}
				if in.Month != "" {
					m, err := mcpserver.Month(in.Month, time.Now())
					if err != nil {
						return nil, err
					}
					q.Set("month", m)
				}
				if in.EmployeeID != 0 {
					q.Set("employeeID", strconv.FormatInt(in.EmployeeID, 10))
				}
				var list []snapshot
				if _, err := h.Get(ctx, caller, "/v1/salary/snapshots", q, &list); err != nil {
					return nil, err
				}
				list = orEmpty(list)
				for i := range list {
					link(&list[i])
				}
				l := mcpserver.PageOf(list, page, pageSize)
				r := snapshotsResult{View: "list", Note: l.Fit(mcpserver.ListBudget)}
				r.Snapshots, r.Total, r.Page, r.PageSize, r.NextPage = l.Items, l.Total, l.Page, l.PageSize, l.NextPage
				return r, nil
			case "detail":
				if in.ID <= 0 {
					return nil, mcpserver.UserError{Message: "id is required for view detail."}
				}
				id := strconv.FormatInt(in.ID, 10)
				var d snapshotDetail
				if _, err := h.Get(ctx, caller, "/v1/salary/snapshots/"+id, nil, &d.snapshot); err != nil {
					return nil, err
				}
				link(&d.snapshot)
				j, err := snapshotJournalOf(ctx, h, caller, id)
				if err != nil {
					return nil, err
				}
				d.Journal = j
				d.Journal.Lines = orEmpty(d.Journal.Lines)
				return d, nil
			case "transfer_preview":
				month, err := mcpserver.Month(in.Month, time.Now())
				if err != nil {
					return nil, err
				}
				q := url.Values{"month": {month}}
				if in.EmployeeID != 0 {
					q.Set("employeeID", strconv.FormatInt(in.EmployeeID, 10))
				}
				var p transferPreview
				if _, err := h.Get(ctx, caller, "/v1/salary/snapshots/bifast/preview", q, &p); err != nil {
					return nil, err
				}
				return map[string]any{"view": "transfer_preview", "preview": p, "note": "A preview only. create_salary_transfer_file, if this connection has it, or the dashboard makes the transfer file."}, nil
			default:
				return nil, mcpserver.UserError{Message: `view must be "list", "detail" or "transfer_preview".`}
			}
		},
	}.Tool()
}

func employeeNames(ctx context.Context, h mcpserver.Getter, caller mcpserver.Caller) (map[int64]string, error) {
	var emps []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if _, err := h.Get(ctx, caller, "/v1/employees", nil, &emps); err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(emps))
	for _, e := range emps {
		names[e.ID] = e.Name
	}
	return names, nil
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
