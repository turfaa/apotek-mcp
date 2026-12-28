package debt

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type PaymentFileInput struct {
	InvoiceIDs []int  `json:"invoiceIds" jsonschema:"The vmedisId of each unpaid invoice to pay, from get_supplier_debts."`
	ValueDate  string `json:"valueDate,omitempty" jsonschema:"When the transfers go out, YYYY-MM-DD. Default today."`
}

type previewTransfer struct {
	Supplier supplierRef `json:"supplier"`
	Invoices []struct {
		VmedisID      int    `json:"vmedisId"`
		InvoiceNumber string `json:"invoiceNumber"`
		Outstanding   string `json:"outstanding"`
	} `json:"invoices"`
	OutstandingTotal            string       `json:"outstandingTotal"`
	Amount                      string       `json:"amount"`
	DefaultRemark               string       `json:"defaultRemark"`
	BankAccount                 *bankAccount `json:"bankAccount"`
	AccountChangedSinceLastFile bool         `json:"accountChangedSinceLastFile"`
}

func preview(ctx context.Context, w *vmedis.Writer, caller mcpserver.Caller, ids []int) ([]previewTransfer, error) {
	var p struct {
		Transfers []previewTransfer `json:"transfers"`
	}
	// A POST that only reads: it works out the transfers without saving.
	if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/debt-payments/preview", nil, map[string]any{"invoiceIds": ids}, nil, &p); err != nil {
		return nil, err
	}
	return p.Transfers, nil
}

// CreateDebtPaymentFile is create_debt_payment_file: needs approval.
func CreateDebtPaymentFile(t *approval.Tools, w *vmedis.Writer) mcpserver.Tool {
	return approval.Add(t, approval.Action[PaymentFileInput]{
		Name:  "create_debt_payment_file",
		Title: "Buat file pembayaran hutang",
		Description: "Make the OCBC BI-FAST file that pays suppliers' unpaid invoices, one transfer per supplier, to the supplier's saved bank account. " +
			"The file is downloaded by the admin on the approval page and never returned to the assistant; it sends no money until uploaded and authorised in OCBC Business.",
		Check: func(ctx context.Context, caller mcpserver.Caller, in PaymentFileInput) (approval.Check, error) {
			if len(in.InvoiceIDs) == 0 || len(in.InvoiceIDs) > 500 {
				return approval.Check{}, mcpserver.UserError{Message: "Give 1 to 500 invoiceIds."}
			}
			if in.ValueDate != "" {
				if _, err := time.Parse(time.DateOnly, in.ValueDate); err != nil {
					return approval.Check{}, mcpserver.UserError{Message: "valueDate must be YYYY-MM-DD."}
				}
			}
			transfers, err := preview(ctx, w, caller, in.InvoiceIDs)
			if err != nil {
				return approval.Check{}, err
			}
			valueDate := in.ValueDate
			if valueDate == "" {
				valueDate = "hari ini"
			}
			d := approval.Details{
				Title:        "File pembayaran hutang",
				ApproveLabel: "Setujui dan buat file",
				Fields:       []approval.Field{{Label: "Tanggal transfer", Value: valueDate}},
			}
			table := approval.Table{Title: "Transfer", Headers: []string{"Supplier", "Bank", "No. rekening", "Nama rekening", "Faktur", "Jumlah"}}
			var amounts []string
			invoices := 0
			for _, tr := range transfers {
				if tr.BankAccount == nil {
					return approval.Check{}, mcpserver.UserError{Message: tr.Supplier.Name + " has no saved bank account. Save one first (set_bank_account)."}
				}
				var numbers []string
				for _, inv := range tr.Invoices {
					numbers = append(numbers, inv.InvoiceNumber)
				}
				invoices += len(tr.Invoices)
				flag := tr.AccountChangedSinceLastFile
				var acct struct {
					Changes []struct {
						ChangedAt time.Time `json:"changedAt"`
					} `json:"changes"`
				}
				if _, err := w.Get(ctx, caller, "/v1/debt-payments/suppliers/"+strconv.Itoa(tr.Supplier.VmedisID)+"/bank-account", nil, &acct); err != nil {
					return approval.Check{}, err
				}
				for _, c := range acct.Changes {
					flag = flag || approval.ChangedRecently(c.ChangedAt, time.Now())
				}
				if flag {
					d.Warnings = append(d.Warnings, tr.Supplier.Name+": rekening bank berubah dalam 30 hari terakhir atau sejak file terakhir. Pastikan rekeningnya benar.")
				}
				table.Rows = append(table.Rows, approval.Row{Cells: []string{tr.Supplier.Name, tr.BankAccount.BankName, tr.BankAccount.AccountNumber,
					tr.BankAccount.AccountName, strings.Join(numbers, ", "), approval.Rupiah(tr.Amount)}, Flag: flag})
				amounts = append(amounts, tr.Amount)
			}
			if len(transfers) == 0 {
				return approval.Check{}, mcpserver.UserError{Message: "None of those invoices has anything left to pay."}
			}
			total, _ := approval.Sum(amounts...)
			d.Tables = []approval.Table{table}
			d.Fields = append(d.Fields, approval.Field{Label: "Total", Value: approval.Rupiah(total)})
			return approval.Check{Details: d, Summary: map[string]any{"transfers": len(transfers), "invoices": invoices, "total": total}}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in PaymentFileInput, key string) (approval.Outcome, error) {
			transfers, err := preview(ctx, w, caller, in.InvoiceIDs)
			if err != nil {
				return approval.Outcome{}, err
			}
			body := map[string]any{"requestId": key}
			if in.ValueDate != "" {
				body["valueDate"] = in.ValueDate
			}
			var list []map[string]any
			for _, tr := range transfers {
				invs := make([]map[string]any, len(tr.Invoices))
				for i, inv := range tr.Invoices {
					invs[i] = map[string]any{"vmedisId": inv.VmedisID, "outstanding": inv.Outstanding}
				}
				list = append(list, map[string]any{"supplierVmedisId": tr.Supplier.VmedisID, "invoices": invs, "amount": tr.Amount, "remark": tr.DefaultRemark})
			}
			body["transfers"] = list
			var file []byte
			h, err := w.Send(ctx, caller, http.MethodPost, "/v1/debt-payments/files", nil, body, nil, &file)
			if err != nil {
				return approval.Outcome{}, err
			}
			name := "OCBC_BIFAST_HUTANG.txt"
			if _, params, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil && params["filename"] != "" {
				name = params["filename"]
			}
			fileID, _ := strconv.Atoi(h.Get("X-File-Id"))
			return approval.Outcome{
				Message: fmt.Sprintf("File %s dibuat untuk %d transfer. Unggah dan otorisasi di OCBC Business.", name, len(list)),
				Result:  map[string]any{"fileId": fileID, "filename": name, "transfers": len(list)},
				File:    &approval.File{Name: name, ContentType: "text/plain", Content: file},
			}, nil
		},
	})
}

type BankAccountInput struct {
	Target           string `json:"target" jsonschema:"supplier, employee or payee (a saved recipient for manual transfers)."`
	SupplierVmedisID int    `json:"supplierVmedisId,omitempty" jsonschema:"For supplier."`
	EmployeeID       int64  `json:"employeeId,omitempty" jsonschema:"For employee."`
	PayeeID          int    `json:"payeeId,omitempty" jsonschema:"For payee: the saved payee to change. Leave out to save a new one."`
	PayeeName        string `json:"payeeName,omitempty" jsonschema:"For payee: the payee's name."`
	BankBIC          string `json:"bankBIC" jsonschema:"The bank's BI-FAST code (BIC), e.g. CENAIDJA."`
	AccountNumber    string `json:"accountNumber"`
	AccountName      string `json:"accountName" jsonschema:"The account holder's name, as the bank has it."`
}

type savedPayee struct {
	ID          int         `json:"id"`
	Name        string      `json:"name"`
	BankAccount bankAccount `json:"bankAccount"`
}

type participant struct {
	BIC  string `json:"bic"`
	Name string `json:"name"`
}

func bankName(ctx context.Context, g mcpserver.Getter, caller mcpserver.Caller, path, bic string) (string, error) {
	var ps []participant
	if _, err := g.Get(ctx, caller, path, nil, &ps); err != nil {
		return "", err
	}
	i := slices.IndexFunc(ps, func(p participant) bool { return strings.EqualFold(p.BIC, bic) })
	if i < 0 {
		return "", mcpserver.UserError{Message: "No bank with BIC " + bic + " takes BI-FAST transfers. Check the code."}
	}
	return ps[i].Name, nil
}

func describe(a *bankAccount) string {
	if a == nil || a.AccountNumber == "" {
		return "—"
	}
	return a.BankName + " · " + a.AccountNumber + " · " + a.AccountName
}

// SetBankAccount is set_bank_account: needs approval.
func SetBankAccount(t *approval.Tools, v *vmedis.Writer, h *hris.Writer) mcpserver.Tool {
	return approval.Add(t, approval.Action[BankAccountInput]{
		Name:  "set_bank_account",
		Title: "Ubah rekening bank",
		Description: "Save the bank account a supplier, an employee or a saved payee is paid to. Payment files use it, so the admin checks it on the approval page. " +
			"Banks: the BI-FAST participants.",
		Payroll: true,
		Check: func(ctx context.Context, caller mcpserver.Caller, in BankAccountInput) (approval.Check, error) {
			in.BankBIC = strings.ToUpper(strings.TrimSpace(in.BankBIC))
			if in.BankBIC == "" || strings.TrimSpace(in.AccountNumber) == "" || strings.TrimSpace(in.AccountName) == "" {
				return approval.Check{}, mcpserver.UserError{Message: "Give bankBIC, accountNumber and accountName."}
			}
			if strings.Trim(in.AccountNumber, "0123456789") != "" {
				return approval.Check{}, mcpserver.UserError{Message: "accountNumber must be digits only."}
			}
			var owner, kind string
			// newName is the payee name the assistant typed, shown as its words.
			var newName string
			var current *bankAccount
			var bank string
			var err error
			switch in.Target {
			case "supplier":
				kind = "Supplier"
				var resp struct {
					Supplier    supplierRef  `json:"supplier"`
					BankAccount *bankAccount `json:"bankAccount"`
				}
				if _, err := v.Get(ctx, caller, "/v1/debt-payments/suppliers/"+strconv.Itoa(in.SupplierVmedisID)+"/bank-account", nil, &resp); err != nil {
					return approval.Check{}, err
				}
				owner, current = resp.Supplier.Name, resp.BankAccount
				bank, err = bankName(ctx, v, caller, "/v1/debt-payments/bank-participants", in.BankBIC)
			case "payee":
				kind = "Penerima"
				if strings.TrimSpace(in.PayeeName) == "" {
					return approval.Check{}, mcpserver.UserError{Message: "Give payeeName."}
				}
				owner, newName = "baru", in.PayeeName
				if in.PayeeID != 0 {
					var payees []savedPayee
					if _, err := v.Get(ctx, caller, "/v1/debt-payments/payees", nil, &payees); err != nil {
						return approval.Check{}, err
					}
					i := slices.IndexFunc(payees, func(p savedPayee) bool {
						return p.ID == in.PayeeID
					})
					if i < 0 {
						return approval.Check{}, mcpserver.UserError{Message: "No saved payee with that id."}
					}
					current = &payees[i].BankAccount
					owner = payees[i].Name
					if payees[i].Name == in.PayeeName {
						newName = ""
					}
				}
				bank, err = bankName(ctx, v, caller, "/v1/debt-payments/bank-participants", in.BankBIC)
			case "employee":
				kind = "Karyawan"
				emp, err2 := hris.EmployeeByID(ctx, h, caller, in.EmployeeID)
				if err2 != nil {
					return approval.Check{}, err2
				}
				owner = emp.Name
				var accounts []struct {
					EmployeeID int64 `json:"employeeID"`
					bankAccount
				}
				if _, err := h.Get(ctx, caller, "/v1/salary/bank-accounts", nil, &accounts); err != nil {
					return approval.Check{}, err
				}
				for _, a := range accounts {
					if a.EmployeeID == in.EmployeeID {
						current = &a.bankAccount
					}
				}
				bank, err = bankName(ctx, h, caller, "/v1/salary/bifast/participants", in.BankBIC)
			default:
				return approval.Check{}, mcpserver.UserError{Message: "target must be supplier, employee or payee."}
			}
			if err != nil {
				return approval.Check{}, err
			}
			next := &bankAccount{BankBIC: in.BankBIC, BankName: bank, AccountNumber: in.AccountNumber, AccountName: in.AccountName}
			title := "Ubah rekening bank " + strings.ToLower(kind) + " " + owner
			if in.Target == "payee" && in.PayeeID == 0 {
				title = "Tambah penerima baru"
			}
			d := approval.Details{
				Title:        title,
				ApproveLabel: "Setujui perubahan rekening",
				Fields:       []approval.Field{{Label: kind, Value: owner}},
			}
			if newName != "" {
				d.Fields = append(d.Fields, approval.Field{Label: "Nama penerima baru", Value: newName, Flag: true, FromAssistant: true})
			}
			d.Fields = append(d.Fields,
				approval.Field{Label: "Rekening sekarang", Value: describe(current)},
				approval.Field{Label: "Rekening baru", Value: describe(next), Flag: true, FromAssistant: true},
			)
			d.Warnings = []string{"Nomor rekening baru diketik lewat asisten. Cocokkan dengan dokumen dari pemilik rekening sebelum menyetujui."}
			if newName != "" {
				owner = newName
			}
			return approval.Check{Details: d, Summary: map[string]any{"target": in.Target, "owner": owner, "bank": bank, "accountNumber": approval.MaskAccount(in.AccountNumber)}}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in BankAccountInput, _ string) (approval.Outcome, error) {
			acct := map[string]any{"bankBIC": strings.ToUpper(strings.TrimSpace(in.BankBIC)), "accountNumber": in.AccountNumber, "accountName": in.AccountName}
			var err error
			switch in.Target {
			case "supplier":
				_, err = v.Send(ctx, caller, http.MethodPut, "/v1/debt-payments/suppliers/"+strconv.Itoa(in.SupplierVmedisID)+"/bank-account", nil, acct, nil, nil)
			case "payee":
				body := map[string]any{"name": in.PayeeName, "bankAccount": acct}
				if in.PayeeID != 0 {
					_, err = v.Send(ctx, caller, http.MethodPut, "/v1/debt-payments/payees/"+strconv.Itoa(in.PayeeID), nil, body, nil, nil)
				} else {
					_, err = v.Send(ctx, caller, http.MethodPost, "/v1/debt-payments/payees", nil, body, nil, nil)
				}
			case "employee":
				_, err = h.Send(ctx, caller, http.MethodPut, "/v1/salary/bank-accounts/"+strconv.FormatInt(in.EmployeeID, 10), nil, acct, nil, nil)
			}
			if err != nil {
				return approval.Outcome{}, err
			}
			return approval.Outcome{Message: "Rekening bank disimpan.", Result: map[string]any{"target": in.Target, "accountNumber": approval.MaskAccount(in.AccountNumber)}}, nil
		},
	})
}
