// Package salary holds the payroll tools about salaries: the calculation
// for a month and the saved snapshots (slip gaji). They need
// apotek.payroll.
package salary

import (
	"context"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

type SalaryInput struct {
	Month      string `json:"month,omitempty" jsonschema:"The salary month, YYYY-MM. Default this month."`
	EmployeeID int64  `json:"employeeId" jsonschema:"The employee (from get_employees)."`
}

type component struct {
	ID          int64     `json:"id,omitempty"`
	Description string    `json:"description"`
	Amount      string    `json:"amount"`
	Multiplier  string    `json:"multiplier"`
	Total       string    `json:"total"`
	CreatedAt   time.Time `json:"createdAt,omitzero"`
}

type extraInfo struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type calculation struct {
	Components       []component `json:"components"`
	Total            string      `json:"total"`
	TotalWithoutDebt string      `json:"totalWithoutDebt"`
	ExtraInfos       []extraInfo `json:"extraInfos"`
}

type salaryResult struct {
	Month                string      `json:"month"`
	EmployeeID           int64       `json:"employeeId"`
	Salary               calculation `json:"salary"`
	StaticComponents     []component `json:"staticComponents"`
	AdditionalComponents []component `json:"additionalComponents"`
	Note                 string      `json:"note"`
}

type SnapshotsInput struct {
	View       string `json:"view,omitempty" jsonschema:"list: saved snapshots (the default). detail: one snapshot with its journal status (needs id). transfer_preview: the month's OCBC salary transfers (needs month)."`
	ID         int64  `json:"id,omitempty" jsonschema:"For detail: the snapshot ID."`
	Month      string `json:"month,omitempty" jsonschema:"YYYY-MM. For list: only this month. For transfer_preview: default this month."`
	EmployeeID int64  `json:"employeeId,omitempty" jsonschema:"Only this employee."`
	// PageInput pages view list.
	mcpserver.PageInput
}

type snapshot struct {
	ID            int64       `json:"id"`
	EmployeeID    int64       `json:"employeeID"`
	EmployeeName  string      `json:"employeeName,omitempty"`
	Month         string      `json:"month"`
	Salary        calculation `json:"salary"`
	CreatedAt     time.Time   `json:"createdAt"`
	JournalStatus string      `json:"journalStatus"`
	// PDFURL is the dashboard link that downloads the slip (FR-18).
	PDFURL string `json:"pdfUrl"`
	// PageURL is the snapshot's page in the dashboard.
	PageURL string `json:"pageUrl"`
}

// snapshotsResult is a page of view list.
type snapshotsResult struct {
	View      string     `json:"view"`
	Snapshots []snapshot `json:"snapshots"`
	Total     int        `json:"total"`
	Page      int        `json:"page"`
	PageSize  int        `json:"pageSize"`
	NextPage  int        `json:"nextPage,omitempty"`
	Note      string     `json:"note,omitempty"`
}

type journalLine struct {
	Kind string `json:"kind"`
	// ComponentIndex names a debt line for post_salary_journal.
	ComponentIndex       *int    `json:"componentIndex,omitempty"`
	ComponentDescription *string `json:"componentDescription,omitempty"`
	Description          string  `json:"description"`
	CreditAccount        string  `json:"creditAccount"`
	DebitAccount         string  `json:"debitAccount"`
	Amount               string  `json:"amount"`
	Postable             bool    `json:"postable"`
	// SettledElsewhere says why a debt line must not be posted.
	SettledElsewhere string  `json:"settledElsewhere,omitempty"`
	Warning          *string `json:"warning,omitempty"`
	Entry            *struct {
		Status    string     `json:"status"`
		VoucherNo *string    `json:"voucherNo,omitempty"`
		Error     *string    `json:"error,omitempty"`
		PostedAt  *time.Time `json:"postedAt,omitempty"`
	} `json:"entry,omitempty"`
}

type snapshotJournal struct {
	Status        string        `json:"status"`
	PostedByName  *string       `json:"postedByName,omitempty"`
	PostedAt      *time.Time    `json:"postedAt,omitempty"`
	JournalDate   string        `json:"journalDate"`
	CanPost       bool          `json:"canPost"`
	BlockedReason *string       `json:"blockedReason,omitempty"`
	Lines         []journalLine `json:"lines"`
}

// shoppingDebtSettled is why utang belanja lines are not posted.
const shoppingDebtSettled = "Utang belanja is repaid as a sales credit payment in Vmedis, which already records it. A journal entry would record it twice."

// isShoppingDebt tells an utang belanja line (what an employee bought on
// credit) from an utang kasbon one (a cash loan). apotek-hris keeps no type
// for debt components, only the description, e.g. "Utang belanja" or "Bayar
// utang belanja".
func (l journalLine) isShoppingDebt() bool {
	if l.Kind != "debt" || l.ComponentDescription == nil {
		return false
	}
	return strings.Contains(strings.Join(strings.Fields(strings.ToLower(*l.ComponentDescription)), " "), "utang belanja")
}

// snapshotJournalOf reads a snapshot's journal, with utang belanja lines
// marked as settled and not postable.
func snapshotJournalOf(ctx context.Context, g mcpserver.Getter, caller mcpserver.Caller, snapshotID string) (snapshotJournal, error) {
	var j snapshotJournal
	if _, err := g.Get(ctx, caller, "/v1/salary/snapshots/"+snapshotID+"/journal", nil, &j); err != nil {
		return snapshotJournal{}, err
	}
	for i := range j.Lines {
		if j.Lines[i].isShoppingDebt() {
			j.Lines[i].Postable, j.Lines[i].SettledElsewhere = false, shoppingDebtSettled
		}
	}
	return j, nil
}

type snapshotDetail struct {
	snapshot
	Journal snapshotJournal `json:"journal"`
}

type transferPreview struct {
	Month          string `json:"month"`
	ValueDate      string `json:"valueDate"`
	DebitAccountNo string `json:"debitAccountNo"`
	Duplicates     []struct {
		EmployeeID   int64  `json:"employeeID"`
		EmployeeName string `json:"employeeName"`
		Count        int    `json:"count"`
	} `json:"duplicates"`
	Rows []transferRow `json:"rows"`
}

type transferRow struct {
	EmployeeID    int64   `json:"employeeID"`
	SnapshotID    int64   `json:"snapshotID"`
	EmployeeName  string  `json:"employeeName"`
	Amount        string  `json:"amount"`
	BankBIC       string  `json:"bankBIC"`
	BankName      string  `json:"bankName"`
	AccountNumber string  `json:"accountNumber"`
	AccountName   string  `json:"accountName"`
	Eligible      bool    `json:"eligible"`
	Reason        *string `json:"reason"`
}
