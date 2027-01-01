package system

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/procurement"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type RunSyncInput struct {
	What string `json:"what" jsonschema:"sales, sales_returns, purchases, shifts, drugs, suppliers, stock_opnames or reorder_recommendations."`
	mcpserver.PeriodInput
	Stop bool `json:"stop,omitempty" jsonschema:"For sales, sales_returns and purchases: stop the running on-demand sync instead."`
	mcpserver.WriteInput
}

var syncs = []string{"sales", "sales_returns", "purchases", "shifts", "drugs", "suppliers", "stock_opnames", "reorder_recommendations"}

// RunSync is run_sync: copy data from Vmedis now.
func RunSync(w *vmedis.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[RunSyncInput]{
		Name:  "run_sync",
		Title: "Sinkronkan dari Vmedis",
		Description: "Copy data from Vmedis now instead of waiting for the regular sync: sales, sales returns (by the date they were made) or purchases of some dates (up to 31 days, default today), " +
			"shifts, drugs, suppliers, today's stock opnames, or reorder recommendations. It runs in the background: check get_sync_status.",
		Live: true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RunSyncInput) (any, error) {
			if !slices.Contains(syncs, in.What) {
				return nil, mcpserver.UserError{Message: "what must be one of " + strings.Join(syncs, ", ") + "."}
			}
			if in.Stop && in.What != "sales" && in.What != "sales_returns" && in.What != "purchases" {
				return nil, mcpserver.UserError{Message: "Only sales, sales_returns and purchases syncs can be stopped."}
			}
			period, err := in.PeriodInput.Resolve(time.Now(), 1, 31)
			if err != nil {
				return nil, err
			}
			dates := url.Values{"from": {period.From}, "until": {period.Until}}
			var out any
			switch in.What {
			case "sales", "sales_returns", "purchases":
				path := map[string]string{"sales": "/v1/sales/dump", "sales_returns": "/v1/sales/returns/dump", "purchases": "/v1/procurements/dump"}[in.What]
				var st struct {
					Running      bool       `json:"running"`
					From         string     `json:"from"`
					Until        string     `json:"until"`
					LastSyncedAt *time.Time `json:"lastSyncedAt"`
				}
				method, q := http.MethodPost, dates
				if in.Stop {
					method, q = http.MethodDelete, nil
				}
				if _, err := w.Send(ctx, caller, method, path, q, nil, nil, &st); err != nil {
					return nil, err
				}
				out = st
			case "shifts":
				var m struct{ Message string }
				if _, err := w.Send(ctx, caller, http.MethodPost, "/v2/shifts/dump", nil, map[string]any{"from": period.From, "to": period.Until}, nil, &m); err != nil {
					return nil, err
				}
				out = map[string]any{"message": m.Message, "period": period}
			default:
				path := map[string]string{"drugs": "/v1/drugs/dump", "suppliers": "/v1/suppliers/dump", "stock_opnames": "/v1/stock-opnames/dump", "reorder_recommendations": "/v1/procurements/recommendations/dump"}[in.What]
				var m struct{ Message string }
				if _, err := w.Send(ctx, caller, http.MethodPost, path, nil, nil, nil, &m); err != nil {
					return nil, err
				}
				out = map[string]any{"message": m.Message}
			}
			return map[string]any{"what": in.What, "status": out, "note": "Runs in the background. Check get_sync_status."}, nil
		},
	}.Tool()
}

type RefreshTokensInput struct {
	mcpserver.WriteInput
}

// RefreshVmedisTokens is refresh_vmedis_tokens.
func RefreshVmedisTokens(w *vmedis.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[RefreshTokensInput]{
		Name:        "refresh_vmedis_tokens",
		Title:       "Periksa token Vmedis",
		Description: "Check now whether each saved Vmedis session (token) still works, and update their statuses. A new token can only be entered in the dashboard (Token Vmedis).",
		Live:        true,
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, _ RefreshTokensInput) (any, error) {
			var m struct{ Message string }
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v2/vmedis/tokens/refresh", nil, nil, nil, &m); err != nil {
				return nil, err
			}
			return map[string]any{"message": m.Message, "note": "Check get_vmedis_tokens for the statuses."}, nil
		},
	}.Tool()
}

type DeleteInput struct {
	Kind       string `json:"kind" jsonschema:"rejected_drug, vmedis_token, expired_vmedis_tokens, work_log, ed_sale, debt_payee, employee_bank_account, salary_snapshot, static_component, additional_component, extra_info or leave_conversion."`
	ID         int64  `json:"id,omitempty" jsonschema:"The record's id (not for expired_vmedis_tokens or employee_bank_account)."`
	EmployeeID int64  `json:"employeeId,omitempty" jsonschema:"For employee_bank_account, static_component, additional_component and extra_info."`
	Month      string `json:"month,omitempty" jsonschema:"YYYY-MM. For additional_component and extra_info; for ed_sale and leave_conversion, its salary month."`
	Date       string `json:"date,omitempty" jsonschema:"For work_log: the day it was recorded, YYYY-MM-DD."`
	DeletedBy  int64  `json:"deletedByEmployeeId,omitempty" jsonschema:"For work_log: the employee deleting it, as the dashboard asks (get_employees lists them). Ask the user who it is."`
}

// payrollKinds hold salary or bank data: deleting them needs
// apotek.payroll.
var payrollKinds = []string{"debt_payee", "employee_bank_account", "salary_snapshot", "static_component", "additional_component", "extra_info", "leave_conversion"}

type deletion struct {
	label   string
	fields  []approval.Field
	backend string // vmedis or hris
	path    string
	headers map[string]string
}

// DeleteRecord is delete_record: every delete the dashboard offers, each
// after approval.
func DeleteRecord(t *approval.Tools, v *vmedis.Writer, h *hris.Writer) mcpserver.Tool {
	find := func(ctx context.Context, caller mcpserver.Caller, in DeleteInput) (deletion, error) {
		id := strconv.FormatInt(in.ID, 10)
		emp := strconv.FormatInt(in.EmployeeID, 10)
		needID := func() error {
			if in.ID <= 0 {
				return mcpserver.UserError{Message: "Give id."}
			}
			return nil
		}
		needMonth := func() error {
			if _, err := mcpserver.Month(in.Month, time.Now()); err != nil || in.Month == "" {
				return mcpserver.UserError{Message: "Give month as YYYY-MM."}
			}
			return nil
		}
		employeeName := func() (string, error) {
			e, err := hris.EmployeeByID(ctx, h, caller, in.EmployeeID)
			return e.Name, err
		}
		switch in.Kind {
		case "rejected_drug":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			var tbl vmedis.Table
			if _, err := v.Get(ctx, caller, "/v2/rejected-drugs/"+id, nil, &tbl); err != nil {
				return deletion{}, err
			}
			f, err := tbl.Fields(procurement.RejectedDrugFields, false)
			if err != nil {
				return deletion{}, err
			}
			return deletion{label: "obat tertolak " + f["drugName"], backend: "vmedis", path: "/v2/rejected-drugs/" + id,
				fields: []approval.Field{{Label: "Obat", Value: f["drugName"]}, {Label: "Status", Value: f["status"]}, {Label: "Dicatat", Value: f["recordedAt"] + " oleh " + f["recordedBy"]}}}, nil
		case "vmedis_token", "expired_vmedis_tokens":
			var tbl vmedis.Table
			if _, err := v.Get(ctx, caller, "/v2/vmedis/tokens", nil, &tbl); err != nil {
				return deletion{}, err
			}
			rows, err := tbl.Records(tokenColumns, "id", false)
			if err != nil {
				return deletion{}, err
			}
			if in.Kind == "expired_vmedis_tokens" {
				n := 0
				for _, r := range rows {
					if !active(r["status"]) {
						n++
					}
				}
				return deletion{label: "token Vmedis yang kedaluwarsa", backend: "vmedis", path: "/v2/vmedis/tokens/expired",
					fields: []approval.Field{{Label: "Token tidak aktif", Value: strconv.Itoa(n)}, {Label: "Token total", Value: strconv.Itoa(len(rows))}}}, nil
			}
			if err := needID(); err != nil {
				return deletion{}, err
			}
			for _, r := range rows {
				if r["id"] == id {
					d := deletion{label: "token Vmedis #" + id, backend: "vmedis", path: "/v2/vmedis/tokens/" + id,
						fields: []approval.Field{{Label: "Diinput", Value: r["enteredAt"]}, {Label: "Status", Value: r["status"], Flag: active(r["status"])}}}
					return d, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No Vmedis token with that id."}
		case "work_log":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			if _, err := time.Parse(time.DateOnly, in.Date); err != nil {
				return deletion{}, mcpserver.UserError{Message: "Give date, the day the work log was recorded (YYYY-MM-DD)."}
			}
			if in.DeletedBy <= 0 {
				return deletion{}, mcpserver.UserError{Message: "Give deletedByEmployeeId, the employee deleting the work log, as the dashboard asks (get_employees lists them)."}
			}
			deleter, err := hris.EmployeeByID(ctx, h, caller, in.DeletedBy)
			if err != nil {
				return deletion{}, err
			}
			var logs []struct {
				ID       int64 `json:"id"`
				Employee struct {
					Name string `json:"name"`
				} `json:"employee"`
				Units []struct {
					WorkType struct {
						Name string `json:"name"`
					} `json:"workType"`
					WorkOutcome string `json:"workOutcome"`
				} `json:"units"`
				CreatedAt time.Time `json:"createdAt"`
			}
			if _, err := h.Get(ctx, caller, "/v1/work-logs", url.Values{"from": {in.Date}, "to": {in.Date}, "page": {"1"}, "pageSize": {"200"}}, &logs); err != nil {
				return deletion{}, err
			}
			for _, l := range logs {
				if l.ID == in.ID {
					var work []string
					for _, u := range l.Units {
						work = append(work, u.WorkType.Name+" "+u.WorkOutcome)
					}
					// HRIS records who deleted it: X-Employee-ID, as the
					// dashboard's delete dialog sends.
					return deletion{label: "catatan kerja #" + id, backend: "hris", path: "/v1/work-logs/" + id,
						headers: map[string]string{"X-Employee-ID": strconv.FormatInt(in.DeletedBy, 10)},
						fields: []approval.Field{{Label: "Karyawan", Value: l.Employee.Name}, {Label: "Pekerjaan", Value: strings.Join(work, ", ")}, {Label: "Dicatat", Value: l.CreatedAt.In(mcpserver.Jakarta).Format("2 Jan 2006 15:04")},
							{Label: "Dihapus oleh", Value: deleter.Name, FromAssistant: true}}}, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No work log with that id on " + in.Date + "."}
		case "ed_sale":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			if err := needMonth(); err != nil {
				return deletion{}, err
			}
			var resp struct {
				Records []struct {
					ID       int64 `json:"id"`
					Employee *struct {
						Name string `json:"name"`
					} `json:"employee"`
					InvoiceNumber string `json:"invoiceNumber"`
					DrugName      string `json:"drugName"`
					Locked        bool   `json:"locked"`
				} `json:"records"`
			}
			if _, err := h.Get(ctx, caller, "/v1/ed-sales", url.Values{"month": {in.Month}}, &resp); err != nil {
				return deletion{}, err
			}
			for _, s := range resp.Records {
				if s.ID == in.ID {
					if s.Locked {
						return deletion{}, mcpserver.UserError{Message: "That ED sale is locked: its salary month is snapshotted."}
					}
					who := "—"
					if s.Employee != nil {
						who = s.Employee.Name
					}
					return deletion{label: "penjualan ED #" + id, backend: "hris", path: "/v1/ed-sales/" + id,
						fields: []approval.Field{{Label: "Faktur", Value: s.InvoiceNumber}, {Label: "Obat", Value: s.DrugName}, {Label: "Penerima bonus", Value: who}}}, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No ED sale with that id in " + in.Month + "."}
		case "debt_payee":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			var payees []struct {
				ID          int64  `json:"id"`
				Name        string `json:"name"`
				BankAccount struct {
					BankName      string `json:"bankName"`
					AccountNumber string `json:"accountNumber"`
				} `json:"bankAccount"`
			}
			if _, err := v.Get(ctx, caller, "/v1/debt-payments/payees", nil, &payees); err != nil {
				return deletion{}, err
			}
			for _, p := range payees {
				if p.ID == in.ID {
					return deletion{label: "penerima " + p.Name, backend: "vmedis", path: "/v1/debt-payments/payees/" + id,
						fields: []approval.Field{{Label: "Penerima", Value: p.Name}, {Label: "Rekening", Value: p.BankAccount.BankName + " · " + p.BankAccount.AccountNumber}}}, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No saved payee with that id."}
		case "employee_bank_account":
			name, err := employeeName()
			if err != nil {
				return deletion{}, err
			}
			var a struct {
				BankName      string `json:"bankName"`
				AccountNumber string `json:"accountNumber"`
				AccountName   string `json:"accountName"`
			}
			if _, err := h.Get(ctx, caller, "/v1/salary/bank-accounts/"+emp, nil, &a); err != nil {
				return deletion{}, err
			}
			return deletion{label: "rekening bank " + name, backend: "hris", path: "/v1/salary/bank-accounts/" + emp,
				fields: []approval.Field{{Label: "Karyawan", Value: name}, {Label: "Rekening", Value: a.BankName + " · " + a.AccountNumber + " · " + a.AccountName}}}, nil
		case "salary_snapshot":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			var s struct {
				EmployeeID int64  `json:"employeeID"`
				Month      string `json:"month"`
				Salary     struct {
					Total string `json:"total"`
				} `json:"salary"`
				JournalStatus string `json:"journalStatus"`
			}
			if _, err := h.Get(ctx, caller, "/v1/salary/snapshots/"+id, nil, &s); err != nil {
				return deletion{}, err
			}
			e, err := hris.EmployeeByID(ctx, h, caller, s.EmployeeID)
			if err != nil {
				return deletion{}, err
			}
			return deletion{label: "snapshot gaji " + e.Name + " " + s.Month, backend: "hris", path: "/v1/salary/snapshots/" + id,
				fields: []approval.Field{{Label: "Karyawan", Value: e.Name}, {Label: "Bulan", Value: s.Month}, {Label: "Total", Value: approval.Rupiah(s.Salary.Total)},
					{Label: "Jurnal", Value: s.JournalStatus, Flag: s.JournalStatus != "none"}}}, nil
		case "leave_conversion":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			if err := needMonth(); err != nil {
				return deletion{}, err
			}
			m, err := hris.LeaveConversions(ctx, h, caller, in.Month)
			if err != nil {
				return deletion{}, err
			}
			for _, c := range m.Conversions {
				if c.ID == in.ID {
					if c.SnapshotID != nil {
						return deletion{}, mcpserver.UserError{Message: "That leave conversion is locked: the employee's salary for " + in.Month + " has a snapshot."}
					}
					e, err := hris.EmployeeByID(ctx, h, caller, c.EmployeeID)
					if err != nil {
						return deletion{}, err
					}
					return deletion{label: "penguangan cuti " + e.Name + " " + in.Month, backend: "hris", path: hris.LeaveConversionsPath + "/" + id,
						fields: []approval.Field{{Label: "Karyawan", Value: e.Name}, {Label: "Jenis cuti", Value: m.TypeNames()[c.AttendanceTypeID]},
							{Label: "Jumlah", Value: fmt.Sprintf("%d hari, kembali ke sisa cuti", c.Days)}, {Label: "Diuangkan oleh", Value: c.CreatedByName}}}, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No leave conversion with that id in " + in.Month + "."}
		case "static_component", "additional_component", "extra_info":
			if err := needID(); err != nil {
				return deletion{}, err
			}
			name, err := employeeName()
			if err != nil {
				return deletion{}, err
			}
			var list []struct {
				ID          int64  `json:"id"`
				Description string `json:"description"`
				Title       string `json:"title"`
				Total       string `json:"total"`
			}
			var path, label string
			switch in.Kind {
			case "static_component":
				path, label = "/v1/salary/"+emp+"/static-components", "komponen statis"
			case "additional_component":
				if err := needMonth(); err != nil {
					return deletion{}, err
				}
				path, label = "/v1/salary/"+in.Month+"/"+emp+"/additional-components", "komponen tambahan "+in.Month
			default:
				if err := needMonth(); err != nil {
					return deletion{}, err
				}
				path, label = "/v1/salary/"+in.Month+"/"+emp+"/extra-infos", "informasi tambahan "+in.Month
			}
			if _, err := h.Get(ctx, caller, path, nil, &list); err != nil {
				return deletion{}, err
			}
			for _, c := range list {
				if c.ID == in.ID {
					f := []approval.Field{{Label: "Karyawan", Value: name}, {Label: "Keterangan", Value: c.Title + c.Description}}
					if c.Total != "" {
						f = append(f, approval.Field{Label: "Total", Value: approval.Rupiah(c.Total)})
					}
					return deletion{label: label + " " + name, backend: "hris", path: path + "/" + id, fields: f}, nil
				}
			}
			return deletion{}, mcpserver.UserError{Message: "No " + label + " with that id for this employee."}
		}
		return deletion{}, mcpserver.UserError{Message: "Unknown kind " + strconv.Quote(in.Kind) + "."}
	}
	return approval.Add(t, approval.Action[DeleteInput]{
		Name:  "delete_record",
		Title: "Hapus data",
		Description: "Delete a record, as the dashboard's delete buttons do: a rejected drug, a Vmedis token (or all expired ones), a work log, a recorded ED sale, " +
			"or, with apotek.payroll, a saved payee, an employee's bank account, a salary snapshot, a salary component or note, or a leave conversion (uangkan cuti), whose days return to the leave balance. Deleting can't be undone.",
		Check: func(ctx context.Context, caller mcpserver.Caller, in DeleteInput) (approval.Check, error) {
			if slices.Contains(payrollKinds, in.Kind) && !caller.Payroll {
				return approval.Check{}, mcpserver.UserError{Message: "Deleting a " + strings.ReplaceAll(in.Kind, "_", " ") + " needs salary, journal and bank data (apotek.payroll) on this connection."}
			}
			d, err := find(ctx, caller, in)
			if err != nil {
				return approval.Check{}, err
			}
			return approval.Check{
				Details: approval.Details{
					Title:        "Hapus " + d.label,
					ApproveLabel: "Setujui dan hapus",
					Fields:       d.fields,
					Warnings:     []string{"Data yang dihapus tidak bisa dikembalikan."},
				},
				Summary: map[string]any{"kind": in.Kind, "what": d.label},
			}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in DeleteInput, _ string) (approval.Outcome, error) {
			d, err := find(ctx, caller, in)
			if err != nil {
				return approval.Outcome{}, err
			}
			w := v.Writer
			if d.backend == "hris" {
				w = h.Writer
			}
			if _, err := w.Send(ctx, caller, http.MethodDelete, d.path, nil, nil, d.headers, nil); err != nil {
				return approval.Outcome{}, err
			}
			return approval.Outcome{Message: fmt.Sprintf("Dihapus: %s.", d.label), Result: map[string]any{"kind": in.Kind, "deleted": d.label}}, nil
		},
	})
}

func active(status string) bool {
	return strings.EqualFold(status, "ACTIVE") || strings.EqualFold(status, "Aktif")
}
