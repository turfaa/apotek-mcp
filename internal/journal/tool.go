// Package journal holds the tools that read the financial journal (Jurnal
// Keuangan) live from Vmedis, through vmedis-proxy-api. Entries for posted
// salaries carry the amounts, so by default these are payroll tools.
package journal

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type SearchInput struct {
	mcpserver.PeriodInput
	Query     string `json:"query,omitempty" jsonschema:"Part of the description (keterangan), ignoring case."`
	VoucherNo string `json:"voucherNo,omitempty" jsonschema:"The voucher number (No. Bukti)."`
	Username  string `json:"username,omitempty" jsonschema:"The Vmedis username who recorded it (Petugas)."`
	Status    string `json:"status,omitempty" jsonschema:"active (the default), inactive or all."`
	mcpserver.PageInput
}

type entry struct {
	VmedisID    int       `json:"vmedisId"`
	VoucherNo   string    `json:"voucherNo"`
	Time        time.Time `json:"time"`
	Description string    `json:"description"`
	Amount      string    `json:"amount"`
	Username    string    `json:"username"`
	Status      string    `json:"status"`
}

type account struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type entryDetail struct {
	entry
	DebitAccount  account `json:"debitAccount"`
	CreditAccount account `json:"creditAccount"`
	Lines         []struct {
		Account account `json:"account"`
		Debit   string  `json:"debit"`
		Credit  string  `json:"credit"`
	} `json:"lines"`
}

type searchResult struct {
	mcpserver.List[entry]
	Period mcpserver.Period `json:"period"`
	Note   string           `json:"note"`
}

// SearchJournals is search_journals. payroll: whether it needs
// apotek.payroll (config journals_need_payroll). Either way it holds posted
// salaries, so it is off while payroll data is switched off.
func SearchJournals(v *vmedis.Client, payroll bool) mcpserver.Tool {
	return mcpserver.ReadTool[SearchInput]{
		Name:        "search_journals",
		Title:       "Cari jurnal keuangan",
		Live:        true,
		Payroll:     payroll,
		PayrollData: true,
		Description: "Search the financial journal (Jurnal Keuangan) in Vmedis, live, by entry date: a period of up to 366 days (default the last 30), " +
			"part of the description, voucher number (No. Bukti), who recorded it (username) and status. " +
			"Results are ordered by when they were recorded, most recent first, not by their date: an entry recorded today but dated last week comes first. " +
			"Returns date, voucher number, description, amount and who recorded it, with the total found. Open one with get_journal for its accounts. " +
			"An empty result means nothing matched in that period only.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SearchInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			period, err := in.PeriodInput.Resolve(time.Now(), 30, 366)
			if err != nil {
				return nil, err
			}
			q := url.Values{"from": {period.From}, "until": {period.Until}, "page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
			if s := strings.TrimSpace(in.Query); s != "" {
				q.Set("q", s)
			}
			if s := strings.TrimSpace(in.VoucherNo); s != "" {
				q.Set("voucherNo", s)
			}
			if s := strings.TrimSpace(in.Username); s != "" {
				q.Set("username", s)
			}
			switch in.Status {
			case "":
			case "active", "inactive", "all":
				q.Set("status", in.Status)
			default:
				return nil, mcpserver.UserError{Message: `status must be "active", "inactive" or "all".`}
			}
			var resp struct {
				Entries []entry `json:"entries"`
				Total   int     `json:"total"`
			}
			if _, err := v.Get(ctx, caller, "/v1/vmedis/journal-entries", q, &resp); err != nil {
				return nil, err
			}
			r := searchResult{List: mcpserver.BackendPage(resp.Entries, resp.Total, page, pageSize), Period: period,
				Note: "Live from Vmedis. Most recently recorded first. An entry recorded between the count and the page can shift the page by one."}
			r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget))
			return r, nil
		},
	}.Tool()
}

type GetInput struct {
	ID int `json:"id" jsonschema:"The entry's Vmedis ID (vmedisId from search_journals)."`
}

// GetJournal is get_journal.
func GetJournal(v *vmedis.Client, payroll bool) mcpserver.Tool {
	return mcpserver.ReadTool[GetInput]{
		Name:        "get_journal",
		Title:       "Jurnal keuangan",
		Live:        true,
		Payroll:     payroll,
		PayrollData: true,
		Description: "One financial journal entry from Vmedis, live: date, voucher number, description, amount, " +
			"its debit and credit accounts, and each line's account, debit and credit.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in GetInput) (any, error) {
			if in.ID <= 0 {
				return nil, mcpserver.UserError{Message: "id is required: find it with search_journals."}
			}
			var d entryDetail
			if _, err := v.Get(ctx, caller, "/v1/vmedis/journal-entries/"+strconv.Itoa(in.ID), nil, &d); err != nil {
				return nil, err
			}
			return d, nil
		},
	}.Tool()
}
