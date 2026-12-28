package debt

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

// GetSupplierDebts is get_supplier_debts. Bank accounts are payroll data.
func GetSupplierDebts(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SupplierDebtsInput]{
		Name:  "get_supplier_debts",
		Title: "Hutang supplier",
		Live:  true,
		Description: "The unpaid supplier invoices (hutang), read live from Vmedis: invoice, supplier, debt, paid, returns and outstanding, " +
			"and the payment files that already included each one. Amounts are decimal text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SupplierDebtsInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			var resp struct {
				FetchedAt      time.Time      `json:"fetchedAt"`
				Debts          []debtRow      `json:"debts"`
				Suppliers      []debtSupplier `json:"suppliers"`
				DebitAccountNo string         `json:"debitAccountNo"`
			}
			if _, err := v.Get(ctx, caller, "/v1/debt-payments/debts", nil, &resp); err != nil {
				return nil, err
			}
			debts, suppliers := resp.Debts, resp.Suppliers
			// One live list with no filters of its own: filtered here.
			if s := strings.ToLower(strings.TrimSpace(in.Supplier)); s != "" {
				debts = slices.DeleteFunc(debts, func(d debtRow) bool { return !strings.Contains(strings.ToLower(d.Supplier.Name), s) })
				suppliers = slices.DeleteFunc(suppliers, func(d debtSupplier) bool { return !strings.Contains(strings.ToLower(d.Name), s) })
			}
			r := supplierDebtsResult{FetchedAt: resp.FetchedAt, List: mcpserver.PageOf(orEmpty(debts), page, pageSize), Suppliers: orEmpty(suppliers), DebitAccountNo: resp.DebitAccountNo,
				Note: "Live from Vmedis at fetchedAt."}
			if !caller.Payroll {
				for i := range r.Suppliers {
					r.Suppliers[i].BankAccount = nil
					r.Suppliers[i].VmedisAccountHint = ""
				}
				r.DebitAccountNo = ""
				r.Omitted = caller.OmitPayroll("suppliers[].bankAccount", "suppliers[].vmedisAccountHint", "debitAccountNo")
			}
			sup, _ := json.Marshal(r.Suppliers)
			r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(max(mcpserver.ListBudget-len(sup), 2_000)))
			return r, nil
		},
	}.Tool()
}

// paymentFilesMaxPageSize is the most vmedis-proxy-api gives a page.
const paymentFilesMaxPageSize = 100

// GetPaymentFiles is get_payment_files. The file itself is never returned.
func GetPaymentFiles(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[PaymentFilesInput]{
		Name:  "get_payment_files",
		Title: "File pembayaran hutang",
		Description: "The OCBC BI-FAST payment files made in the dashboard to pay suppliers, newest first: who made it, value date, " +
			"number of transfers and invoices, total and payees. Give id to see its transfers and the invoices each pays. " +
			"At most 100 a page. The file itself is never returned: download it in the dashboard.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in PaymentFilesInput) (any, error) {
			if in.ID != 0 {
				var d fileDetail
				if _, err := v.Get(ctx, caller, "/v1/debt-payments/files/"+strconv.Itoa(in.ID), nil, &d); err != nil {
					return nil, err
				}
				d.Transfers = orEmpty(d.Transfers)
				if !caller.Payroll {
					for i := range d.Transfers {
						d.Transfers[i].BankAccount = nil
						// A manual transfer can pay anyone (a staff
						// reimbursement, say), and its remark is free text.
						if d.Transfers[i].Manual {
							d.Transfers[i].Amount, d.Transfers[i].Outstanding = "", ""
							d.Transfers[i].Remark, d.Transfers[i].CustomerRef = "", ""
						}
					}
					d.Omitted = caller.OmitPayroll("transfers[].bankAccount", "amount, outstandingTotal, remark and customerRef of manual transfers")
				}
				d.Note = "Download the file itself in the dashboard (Pembayaran Hutang)."
				return d, nil
			}
			page, pageSize, err := in.PageInput.ResolveUpTo(paymentFilesMaxPageSize)
			if err != nil {
				return nil, err
			}
			q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
			var period *mcpserver.Period
			if in.From != "" || in.Until != "" {
				p, err := in.PeriodInput.Resolve(time.Now(), 30, 366)
				if err != nil {
					return nil, err
				}
				period = &p
				q.Set("from", p.From)
				q.Set("to", p.Until)
			}
			if in.CreatedBy != "" {
				q.Set("createdBy", in.CreatedBy)
			}
			if s := strings.TrimSpace(in.Query); s != "" {
				q.Set("q", s)
			}
			var resp struct {
				Files []fileSummary `json:"files"`
				Total int           `json:"total"`
			}
			if _, err := v.Get(ctx, caller, "/v1/debt-payments/files", q, &resp); err != nil {
				return nil, err
			}
			r := paymentFilesResult{List: mcpserver.BackendPage(resp.Files, resp.Total, page, pageSize), Period: period}
			r.Note = r.List.Fit(mcpserver.ListBudget)
			return r, nil
		},
	}.Tool()
}

// GetBankAccounts is get_bank_accounts, a payroll tool.
func GetBankAccounts(v *vmedis.Client, h *hris.Client) mcpserver.Tool {
	return mcpserver.ReadTool[BankAccountsInput]{
		Name:    "get_bank_accounts",
		Title:   "Rekening bank",
		Payroll: true,
		Description: "Saved bank accounts: suppliers' accounts and saved payees used for debt payments, and employees' salary accounts. " +
			"Full account numbers: share them only as the admin asks.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in BankAccountsInput) (any, error) {
			kind := in.Kind
			if kind != "" && kind != "suppliers" && kind != "payees" && kind != "employees" {
				return nil, mcpserver.UserError{Message: `kind must be "suppliers", "payees", "employees" or left out.`}
			}
			var r bankAccountsResult
			if kind == "" || kind == "suppliers" {
				var accounts []supplierAccount
				if _, err := v.Get(ctx, caller, "/v1/debt-payments/bank-accounts", nil, &accounts); err != nil {
					return nil, err
				}
				var sup struct {
					Suppliers []struct {
						VmedisID int    `json:"vmedisId"`
						Name     string `json:"name"`
					} `json:"suppliers"`
				}
				if _, err := v.Get(ctx, caller, "/v1/suppliers", nil, &sup); err != nil {
					return nil, err
				}
				names := map[int]string{}
				for _, s := range sup.Suppliers {
					names[s.VmedisID] = s.Name
				}
				for i := range accounts {
					accounts[i].SupplierName = names[accounts[i].SupplierVmedisID]
				}
				r.Suppliers = orEmpty(accounts)
			}
			if kind == "" || kind == "payees" {
				var payees []payee
				if _, err := v.Get(ctx, caller, "/v1/debt-payments/payees", nil, &payees); err != nil {
					return nil, err
				}
				r.Payees = orEmpty(payees)
			}
			if kind == "" || kind == "employees" {
				var accounts []employeeAccount
				if _, err := h.Get(ctx, caller, "/v1/salary/bank-accounts", nil, &accounts); err != nil {
					return nil, err
				}
				var emps []struct {
					ID   int    `json:"id"`
					Name string `json:"name"`
				}
				if _, err := h.Get(ctx, caller, "/v1/employees", nil, &emps); err != nil {
					return nil, err
				}
				names := map[int]string{}
				for _, e := range emps {
					names[e.ID] = e.Name
				}
				for i := range accounts {
					accounts[i].EmployeeName = names[accounts[i].EmployeeID]
				}
				r.Employees = orEmpty(accounts)
			}
			return r, nil
		},
	}.Tool()
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
