package salary

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

type AddComponentInput struct {
	Kind        string  `json:"kind" jsonschema:"static: paid every month until removed. additional: only for month."`
	EmployeeIDs []int64 `json:"employeeIds" jsonschema:"One or more employees. Static components are added to each."`
	Month       string  `json:"month,omitempty" jsonschema:"For additional: YYYY-MM."`
	Description string  `json:"description"`
	Amount      string  `json:"amount" jsonschema:"Decimal rupiah; negative for a deduction (e.g. a debt)."`
	Multiplier  string  `json:"multiplier,omitempty" jsonschema:"Default 1."`
	mcpserver.WriteInput
}

// AddSalaryComponent is add_salary_component.
func AddSalaryComponent(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[AddComponentInput]{
		Name:  "add_salary_component",
		Title: "Tambah komponen gaji",
		Description: "Add a salary component to employees: static (every month, like a fixed allowance) or additional (one month only, like a bonus or a deduction). " +
			"Amount times multiplier is added to the salary.",
		Payroll: true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in AddComponentInput) (any, error) {
			if strings.TrimSpace(in.Description) == "" || in.Amount == "" || len(in.EmployeeIDs) == 0 || len(in.EmployeeIDs) > 100 {
				return nil, mcpserver.UserError{Message: "Give description, amount and 1 to 100 employeeIds."}
			}
			mult := in.Multiplier
			if mult == "" {
				mult = "1"
			}
			comp := map[string]any{"description": in.Description, "amount": in.Amount, "multiplier": mult}
			var out []component
			switch in.Kind {
			case "static":
				for _, id := range in.EmployeeIDs {
					var c component
					if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/"+strconv.FormatInt(id, 10)+"/static-components", nil, comp, nil, &c); err != nil {
						if len(out) > 0 {
							// Some were added: a result, so a repeat replays it
							// instead of adding them twice.
							return map[string]any{"added": out, "failedFor": id, "error": mcpserver.UserMessage(err),
								"note": fmt.Sprintf("Added for %d employees, then failed for employee %d; the rest weren't tried. Call again with only the remaining employees.", len(out), id)}, nil
						}
						return nil, err
					}
					out = append(out, c)
				}
			case "additional":
				if _, err := mcpserver.Month(in.Month, time.Now()); err != nil || in.Month == "" {
					return nil, mcpserver.UserError{Message: "For additional, give month as YYYY-MM."}
				}
				if len(in.EmployeeIDs) == 1 {
					var c component
					if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/"+in.Month+"/"+strconv.FormatInt(in.EmployeeIDs[0], 10)+"/additional-components", nil, comp, nil, &c); err != nil {
						return nil, err
					}
					out = append(out, c)
				} else if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/"+in.Month+"/additional-components/bulk", nil,
					map[string]any{"month": in.Month, "employeeIDs": in.EmployeeIDs, "component": comp}, nil, &out); err != nil {
					return nil, err
				}
			default:
				return nil, mcpserver.UserError{Message: "kind must be static or additional."}
			}
			return map[string]any{"added": out}, nil
		},
	}.Tool()
}

type AddExtraInfoInput struct {
	Month       string `json:"month" jsonschema:"YYYY-MM."`
	EmployeeID  int64  `json:"employeeId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	mcpserver.WriteInput
}

// AddSalaryExtraInfo is add_salary_extra_info.
func AddSalaryExtraInfo(w *hris.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[AddExtraInfoInput]{
		Name:        "add_salary_extra_info",
		Title:       "Tambah informasi tambahan gaji",
		Description: "Add a note to an employee's salary slip for a month (informasi tambahan), e.g. remaining leave.",
		Payroll:     true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in AddExtraInfoInput) (any, error) {
			if in.EmployeeID <= 0 || strings.TrimSpace(in.Title) == "" || in.Month == "" {
				return nil, mcpserver.UserError{Message: "Give month (YYYY-MM), employeeId, title and description."}
			}
			if _, err := mcpserver.Month(in.Month, time.Now()); err != nil {
				return nil, err
			}
			var e extraInfo
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/"+in.Month+"/"+strconv.FormatInt(in.EmployeeID, 10)+"/extra-infos", nil,
				map[string]any{"title": in.Title, "description": in.Description}, nil, &e); err != nil {
				return nil, err
			}
			return e, nil
		},
	}.Tool()
}

type CreateSnapshotInput struct {
	EmployeeID int64  `json:"employeeId"`
	Month      string `json:"month" jsonschema:"YYYY-MM."`
	mcpserver.WriteInput
}

// CreateSalarySnapshot is create_salary_snapshot.
func CreateSalarySnapshot(w *hris.Writer, dashboardURL string) mcpserver.Tool {
	return mcpserver.WriteTool[CreateSnapshotInput]{
		Name:  "create_salary_snapshot",
		Title: "Simpan snapshot gaji",
		Description: "Save an employee's salary for a month as it stands now (snapshot): the slip, and what transfer files and journal posts use. " +
			"Returns pdfUrl (the slip) and pageUrl, dashboard links.",
		Payroll: true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreateSnapshotInput) (any, error) {
			if in.EmployeeID <= 0 || in.Month == "" {
				return nil, mcpserver.UserError{Message: "Give employeeId and month (YYYY-MM)."}
			}
			if _, err := mcpserver.Month(in.Month, time.Now()); err != nil {
				return nil, err
			}
			var s snapshot
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/snapshots", nil,
				map[string]any{"employeeID": in.EmployeeID, "month": in.Month}, nil, &s); err != nil {
				return nil, err
			}
			id := strconv.FormatInt(s.ID, 10)
			s.PDFURL = dashboardURL + "/api/salary/snapshots/" + id + "/pdf"
			s.PageURL = dashboardURL + "/salary/snapshots/" + id
			return s, nil
		},
	}.Tool()
}

type TransferFileInput struct {
	Month       string  `json:"month" jsonschema:"YYYY-MM: the salary month, from its snapshots."`
	EmployeeIDs []int64 `json:"employeeIds" jsonschema:"Whose salaries to pay, from get_salary_snapshots view transfer_preview."`
}

type bankAccount struct {
	EmployeeID int64     `json:"employeeID"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// CreateSalaryTransferFile is create_salary_transfer_file: needs approval.
// The file goes to the admin's browser only: HRIS doesn't keep it.
func CreateSalaryTransferFile(t *approval.Tools, w *hris.Writer) mcpserver.Tool {
	return approval.Add(t, approval.Action[TransferFileInput]{
		Name:  "create_salary_transfer_file",
		Title: "Buat file transfer gaji",
		Description: "Make the OCBC BI-FAST file that pays a month's salaries (from snapshots) to employees' bank accounts. " +
			"The file is downloaded by the admin on the approval page and never returned to the assistant; it sends no money until uploaded and authorised in OCBC Business.",
		Payroll: true,
		Check: func(ctx context.Context, caller mcpserver.Caller, in TransferFileInput) (approval.Check, error) {
			if _, err := mcpserver.Month(in.Month, time.Now()); err != nil || in.Month == "" {
				return approval.Check{}, mcpserver.UserError{Message: "Give month as YYYY-MM."}
			}
			if len(in.EmployeeIDs) == 0 {
				return approval.Check{}, mcpserver.UserError{Message: "Give the employeeIds to pay."}
			}
			var p transferPreview
			if _, err := w.Get(ctx, caller, "/v1/salary/snapshots/bifast/preview", url.Values{"month": {in.Month}}, &p); err != nil {
				return approval.Check{}, err
			}
			var accounts []bankAccount
			if _, err := w.Get(ctx, caller, "/v1/salary/bank-accounts", nil, &accounts); err != nil {
				return approval.Check{}, err
			}
			changed := map[int64]bool{}
			for _, a := range accounts {
				changed[a.EmployeeID] = approval.ChangedRecently(a.UpdatedAt, time.Now())
			}
			d := approval.Details{
				Title:        "File transfer gaji " + in.Month,
				ApproveLabel: "Setujui dan buat file",
				Fields:       []approval.Field{{Label: "Bulan gaji", Value: p.Month}, {Label: "Tanggal transfer", Value: p.ValueDate}, {Label: "Rekening sumber", Value: p.DebitAccountNo}},
			}
			table := approval.Table{Title: "Transfer", Headers: []string{"Karyawan", "Bank", "No. rekening", "Nama rekening", "Jumlah"}}
			var amounts []string
			for _, id := range in.EmployeeIDs {
				i := slices.IndexFunc(p.Rows, func(r transferRow) bool {
					return r.EmployeeID == id
				})
				if i < 0 {
					return approval.Check{}, mcpserver.UserError{Message: fmt.Sprintf("Employee %d has no salary snapshot for %s.", id, in.Month)}
				}
				r := p.Rows[i]
				if !r.Eligible {
					reason := "can't be paid"
					if r.Reason != nil {
						reason = map[string]string{"missing_bank_account": "has no bank account", "non_positive_total": "has nothing to pay", "bank_not_participant": "has a bank that isn't in BI-FAST"}[*r.Reason]
					}
					return approval.Check{}, mcpserver.UserError{Message: fmt.Sprintf("%s %s in %s.", r.EmployeeName, reason, in.Month)}
				}
				table.Rows = append(table.Rows, approval.Row{Cells: []string{r.EmployeeName, r.BankName, r.AccountNumber, r.AccountName, approval.Rupiah(r.Amount)}, Flag: changed[id]})
				if changed[id] {
					d.Warnings = append(d.Warnings, r.EmployeeName+": rekening bank diubah dalam 30 hari terakhir.")
				}
				amounts = append(amounts, r.Amount)
			}
			for _, dup := range p.Duplicates {
				if slices.Contains(in.EmployeeIDs, dup.EmployeeID) {
					d.Warnings = append(d.Warnings, fmt.Sprintf("%s punya %d snapshot di bulan ini.", dup.EmployeeName, dup.Count))
				}
			}
			total, _ := approval.Sum(amounts...)
			d.Tables = []approval.Table{table}
			d.Fields = append(d.Fields, approval.Field{Label: "Total", Value: approval.Rupiah(total)})
			return approval.Check{Details: d, Summary: map[string]any{"month": in.Month, "transfers": len(amounts), "total": total}}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in TransferFileInput, _ string) (approval.Outcome, error) {
			var file []byte
			h, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/snapshots/bifast.txt", nil,
				map[string]any{"month": in.Month, "employeeIDs": in.EmployeeIDs}, nil, &file)
			if err != nil {
				return approval.Outcome{}, err
			}
			name := "OCBC_BIFAST_GAJI_" + strings.ReplaceAll(in.Month, "-", "") + ".txt"
			if _, params, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil && params["filename"] != "" {
				name = params["filename"]
			}
			return approval.Outcome{
				Message: fmt.Sprintf("File %s dibuat untuk %d transfer. Unggah dan otorisasi di OCBC Business.", name, len(in.EmployeeIDs)),
				Result:  map[string]any{"filename": name, "transfers": len(in.EmployeeIDs)},
				File:    &approval.File{Name: name, ContentType: "text/plain", Content: file},
			}, nil
		},
	})
}

type PostJournalInput struct {
	SnapshotID           int64 `json:"snapshotId"`
	DebtComponentIndexes []int `json:"debtComponentIndexes,omitempty" jsonschema:"Which debt lines to post too: the componentIndex of each, from get_salary_snapshots view detail. Default none."`
}

// checkDebtLines refuses to post utang belanja lines, and indexes that are no
// debt line.
func checkDebtLines(j snapshotJournal, indexes []int) error {
	for _, index := range indexes {
		i := slices.IndexFunc(j.Lines, func(l journalLine) bool {
			return l.Kind == "debt" && l.ComponentIndex != nil && *l.ComponentIndex == index
		})
		if i < 0 {
			return mcpserver.UserError{Message: fmt.Sprintf("debtComponentIndexes: %d is not a debt line of this snapshot.", index)}
		}
		if why := j.Lines[i].SettledElsewhere; why != "" {
			return mcpserver.UserError{Message: fmt.Sprintf("debtComponentIndexes: %d can't be posted. %s", index, why)}
		}
	}
	if j.Status == "none" {
		return nil
	}
	// Once something is posted, apotek-hris sends every failed entry again,
	// whichever lines are asked for.
	for _, l := range j.Lines {
		if l.SettledElsewhere != "" && l.Entry != nil && l.Entry.Status != "posted" {
			return mcpserver.UserError{Message: "Posting would send this snapshot's failed utang belanja entry again. " + l.SettledElsewhere +
				" Check it on the snapshot's page in the dashboard."}
		}
	}
	return nil
}

// PostSalaryJournal is post_salary_journal: needs approval.
func PostSalaryJournal(t *approval.Tools, w *hris.Writer) mcpserver.Tool {
	return approval.Add(t, approval.Action[PostJournalInput]{
		Name:  "post_salary_journal",
		Title: "Posting jurnal gaji",
		Description: "Post a salary snapshot to the Vmedis financial journal (Jurnal Keuangan), as the dashboard's snapshot page does. " +
			"Posting twice is prevented by apotek-hris. Debt lines are posted only when asked for. Utang belanja lines are refused: they are " +
			"repaid as sales credit payments, and a journal entry would record them twice.",
		Payroll: true,
		Check: func(ctx context.Context, caller mcpserver.Caller, in PostJournalInput) (approval.Check, error) {
			if in.SnapshotID <= 0 {
				return approval.Check{}, mcpserver.UserError{Message: "Give snapshotId."}
			}
			id := strconv.FormatInt(in.SnapshotID, 10)
			var s snapshot
			if _, err := w.Get(ctx, caller, "/v1/salary/snapshots/"+id, nil, &s); err != nil {
				return approval.Check{}, err
			}
			j, err := snapshotJournalOf(ctx, w, caller, id)
			if err != nil {
				return approval.Check{}, err
			}
			if err := checkDebtLines(j, in.DebtComponentIndexes); err != nil {
				return approval.Check{}, err
			}
			if !j.CanPost {
				reason := "it can't be posted now"
				if j.BlockedReason != nil {
					reason = *j.BlockedReason
				}
				return approval.Check{}, mcpserver.UserError{Message: "Snapshot " + id + " can't be posted: " + reason}
			}
			name, err := hris.EmployeeByID(ctx, w, caller, s.EmployeeID)
			if err != nil {
				return approval.Check{}, err
			}
			d := approval.Details{
				Title:        "Posting jurnal gaji " + name.Name + " " + s.Month,
				ApproveLabel: "Setujui dan posting",
				Fields:       []approval.Field{{Label: "Karyawan", Value: name.Name}, {Label: "Bulan", Value: s.Month}, {Label: "Tanggal jurnal", Value: j.JournalDate}},
			}
			table := approval.Table{Title: "Baris jurnal", Headers: []string{"Keterangan", "Debit", "Kredit", "Jumlah", "Diposting"}}
			var amounts []string
			for _, l := range j.Lines {
				post := l.Postable && (l.Kind == "salary" || (l.ComponentIndex != nil && slices.Contains(in.DebtComponentIndexes, *l.ComponentIndex)))
				if l.Entry != nil && l.Entry.Status == "posted" {
					post = false
				}
				yes := "tidak"
				if post {
					yes = "ya"
					amounts = append(amounts, l.Amount)
				}
				table.Rows = append(table.Rows, approval.Row{Cells: []string{l.Description, l.DebitAccount, l.CreditAccount, approval.Rupiah(l.Amount), yes}, Flag: l.Warning != nil})
				if l.Warning != nil {
					d.Warnings = append(d.Warnings, l.Description+": "+*l.Warning)
				}
			}
			if len(amounts) == 0 {
				return approval.Check{}, mcpserver.UserError{Message: "Snapshot " + id + " has nothing left to post."}
			}
			total, _ := approval.Sum(amounts...)
			d.Tables = []approval.Table{table}
			d.Fields = append(d.Fields, approval.Field{Label: "Total diposting", Value: approval.Rupiah(total)})
			return approval.Check{Details: d, Summary: map[string]any{"snapshotId": in.SnapshotID, "month": s.Month, "entries": len(amounts), "total": total}}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in PostJournalInput, _ string) (approval.Outcome, error) {
			body := map[string]any{}
			if len(in.DebtComponentIndexes) > 0 {
				body["debtComponentIndexes"] = in.DebtComponentIndexes
			}
			var j snapshotJournal
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/salary/snapshots/"+strconv.FormatInt(in.SnapshotID, 10)+"/journal", nil, body, nil, &j); err != nil {
				return approval.Outcome{}, err
			}
			var vouchers []string
			for _, l := range j.Lines {
				if l.Entry != nil && l.Entry.VoucherNo != nil {
					vouchers = append(vouchers, *l.Entry.VoucherNo)
				}
			}
			msg := "Jurnal diposting (" + j.Status + ")."
			if j.Status == "partial" {
				msg = "Sebagian jurnal diposting: periksa baris yang gagal di halaman snapshot."
			}
			return approval.Outcome{Message: msg, Result: map[string]any{"status": j.Status, "voucherNos": vouchers}}, nil
		},
	})
}
