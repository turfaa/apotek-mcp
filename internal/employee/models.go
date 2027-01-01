// Package employee holds the tools about employees: the list, attendance,
// work logs and ED sales bonuses. All of it comes from apotek-hris.
package employee

import (
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

type EmployeesInput struct {
	IncludeInactive bool `json:"includeInactive,omitempty" jsonschema:"Also list employees who left. Default false."`
}

type employee struct {
	ID                    int64     `json:"id"`
	Name                  string    `json:"name"`
	ShiftFee              string    `json:"shiftFee,omitempty"`
	ShowInAttendances     bool      `json:"showInAttendances"`
	IsActive              bool      `json:"isActive"`
	VmedisSalesmanName    *string   `json:"vmedisSalesmanName,omitempty"`
	VmedisCashierUsername *string   `json:"vmedisCashierUsername,omitempty"`
	CreatedAt             time.Time `json:"createdAt"`
}

type employeesResult struct {
	Employees []employee           `json:"employees"`
	Omitted   []mcpserver.Omission `json:"omitted,omitempty"`
}

type AttendanceInput struct {
	View string `json:"view,omitempty" jsonschema:"attendance: each employee's attendance per day in the period (the default). types: the attendance types. quotas: remaining leave quotas. quota_changes: the history of quota changes."`
	mcpserver.PeriodInput
	EmployeeID int64 `json:"employeeId,omitempty" jsonschema:"Only this employee (from get_employees)."`
	mcpserver.PageInput
}

type attendanceType struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	PayableType string `json:"payableType"`
	HasQuota    bool   `json:"hasQuota"`
}

type attendance struct {
	EmployeeID     int64          `json:"employeeID"`
	EmployeeName   string         `json:"employeeName,omitempty"`
	Date           string         `json:"date"`
	AttendanceType attendanceType `json:"attendanceType"`
	OvertimeHours  string         `json:"overtimeHours"`
}

// attendanceRecord is an attendance as apotek-hris gives it.
type attendanceRecord struct {
	EmployeeID    int64          `json:"employeeID"`
	Date          string         `json:"date"`
	Type          attendanceType `json:"type"`
	OvertimeHours string         `json:"overtimeHours"`
}

func (r attendanceRecord) row() attendance {
	return attendance{EmployeeID: r.EmployeeID, Date: r.Date, AttendanceType: r.Type, OvertimeHours: r.OvertimeHours}
}

type quota struct {
	EmployeeID     int64          `json:"employeeID"`
	EmployeeName   string         `json:"employeeName,omitempty"`
	AttendanceType attendanceType `json:"attendanceType"`
	RemainingQuota int            `json:"remainingQuota"`
	UpdatedAt      time.Time      `json:"updatedAt"`
}

type quotaChange struct {
	EmployeeID     int64          `json:"employeeID"`
	EmployeeName   string         `json:"employeeName,omitempty"`
	AttendanceType attendanceType `json:"attendanceType"`
	PreviousQuota  int            `json:"previousQuota"`
	NewQuota       int            `json:"newQuota"`
	Reason         string         `json:"reason"`
	CreatedAt      time.Time      `json:"createdAt"`
}

type listResult[T any] struct {
	View string `json:"view"`
	mcpserver.List[T]
	Period *mcpserver.Period `json:"period,omitempty"`
	Note   string            `json:"note,omitempty"`
}

type WorkLogsInput struct {
	View string `json:"view,omitempty" jsonschema:"logs: the work logs (the default). types: the work types."`
	mcpserver.PeriodInput
	EmployeeID          int64 `json:"employeeId,omitempty" jsonschema:"Only this employee's logs."`
	IncludePatientNames bool  `json:"includePatientNames,omitempty" jsonschema:"Return patient names. Only when the question needs them."`
	mcpserver.PageInput
}

type workType struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	OutcomeUnit string `json:"outcomeUnit"`
	Multiplier  string `json:"multiplier"`
	Notes       string `json:"notes,omitempty"`
}

type workLog struct {
	ID       int64 `json:"id"`
	Employee struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		ShiftFee string `json:"shiftFee,omitempty"`
	} `json:"employee"`
	PatientName string `json:"patientName,omitempty"`
	Units       []struct {
		WorkType       workType   `json:"workType"`
		WorkOutcome    string     `json:"workOutcome"`
		WorkMultiplier string     `json:"workMultiplier"`
		DeletedAt      *time.Time `json:"deletedAt,omitempty"`
	} `json:"units"`
	CreatedAt time.Time  `json:"createdAt"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

type workLogsResult struct {
	View string `json:"view"`
	mcpserver.List[workLog]
	Period  mcpserver.Period     `json:"period"`
	Omitted []mcpserver.Omission `json:"omitted,omitempty"`
	Note    string               `json:"note,omitempty"`
}

type EDSalesInput struct {
	View       string `json:"view,omitempty" jsonschema:"recorded: the ED sales recorded for a salary month (the default). candidates: sale lines that could be recorded, in a period."`
	Month      string `json:"month,omitempty" jsonschema:"For recorded: the salary month, YYYY-MM. Default this month."`
	EmployeeID int64  `json:"employeeId,omitempty" jsonschema:"For recorded: only this employee."`
	mcpserver.PeriodInput
	Query      string `json:"query,omitempty" jsonschema:"For candidates: part of the drug name or invoice number."`
	Discounted *bool  `json:"discounted,omitempty" jsonschema:"For candidates: true (the default) gives only discounted lines; false gives every line, discounted or not."`
	mcpserver.PageInput
}

type edEmployee struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type edSale struct {
	ID              int64       `json:"id"`
	Employee        *edEmployee `json:"employee"`
	RecipientSource string      `json:"recipientSource"`
	InvoiceNumber   string      `json:"invoiceNumber"`
	SoldAt          time.Time   `json:"soldAt"`
	SaleMonth       string      `json:"saleMonth"`
	SalaryMonth     string      `json:"salaryMonth"`
	DrugCode        string      `json:"drugCode"`
	DrugName        string      `json:"drugName"`
	Batch           string      `json:"batch,omitempty"`
	Amount          string      `json:"amount"`
	Unit            string      `json:"unit"`
	UnitPrice       string      `json:"unitPrice"`
	Discount        string      `json:"discount"`
	Base            string      `json:"base"`
	// ReturnedAmount and ReturnedBase are what came back of the line
	// (Retur Penjualan) as last checked; the bonus is EffectiveBase × rate.
	ReturnedAmount        string    `json:"returnedAmount"`
	ReturnedBase          string    `json:"returnedBase"`
	EffectiveBase         string    `json:"effectiveBase"`
	ReturnedAfterSnapshot bool      `json:"returnedAfterSnapshot"`
	BonusRate             string    `json:"bonusRate,omitempty"`
	Bonus                 string    `json:"bonus,omitempty"`
	VmedisSalesman        string    `json:"vmedisSalesman,omitempty"`
	VmedisCashier         string    `json:"vmedisCashier,omitempty"`
	CreatedByName         string    `json:"createdByName,omitempty"`
	CreatedAt             time.Time `json:"createdAt"`
	Locked                bool      `json:"locked"`
}

type edSummary struct {
	Employee    *edEmployee `json:"employee"`
	Lines       int         `json:"lines"`
	Base        string      `json:"base,omitempty"`
	Bonus       string      `json:"bonus,omitempty"`
	Snapshotted bool        `json:"snapshotted"`
}

type edTotal struct {
	Base  string `json:"base,omitempty"`
	Bonus string `json:"bonus,omitempty"`
}

type edSalesResult struct {
	View  string `json:"view"`
	Month string `json:"month"`
	Rate  string `json:"rate,omitempty"`
	mcpserver.List[edSale]
	Summary []edSummary `json:"summary"`
	Total   edTotal     `json:"total"`
	// ReturnsUnchecked: the returns couldn't be checked just now, so the
	// records show the last checked values.
	ReturnsUnchecked bool                 `json:"returnsUnchecked"`
	Omitted          []mcpserver.Omission `json:"omitted,omitempty"`
	Note             string               `json:"note,omitempty"`
}

type edCandidate struct {
	InvoiceNumber string `json:"invoiceNumber"`
	// IDInSale and InvoiceNumber name the line for record_ed_sales.
	IDInSale        int         `json:"idInSale"`
	SoldAt          time.Time   `json:"soldAt"`
	DrugCode        string      `json:"drugCode"`
	DrugName        string      `json:"drugName"`
	Batch           string      `json:"batch,omitempty"`
	Amount          string      `json:"amount"`
	Unit            string      `json:"unit"`
	UnitPrice       string      `json:"unitPrice"`
	Discount        string      `json:"discount"`
	Base            string      `json:"base"`
	Bonus           string      `json:"bonus,omitempty"`
	Salesman        string      `json:"salesman,omitempty"`
	Cashier         string      `json:"cashier,omitempty"`
	Recipient       *edEmployee `json:"recipient"`
	RecipientSource string      `json:"recipientSource"`
	AlreadyRecorded bool        `json:"alreadyRecorded"`
	// ReturnedAmount is how much of the line came back so far, nil when
	// unknown. A FullyReturned line can't be recorded.
	ReturnedAmount *string `json:"returnedAmount"`
	FullyReturned  bool    `json:"fullyReturned"`
	SaleMonth      string  `json:"saleMonth"`
	SalaryMonth    string  `json:"salaryMonth"`
}

type edCandidatesResult struct {
	View string `json:"view"`
	Rate string `json:"rate,omitempty"`
	mcpserver.List[edCandidate]
	Period  mcpserver.Period     `json:"period"`
	Omitted []mcpserver.Omission `json:"omitted,omitempty"`
	Note    string               `json:"note,omitempty"`
}
