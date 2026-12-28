// Package debt holds the tools about paying suppliers: unpaid invoices,
// the payment files made for OCBC, and saved bank accounts.
package debt

import (
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

type SupplierDebtsInput struct {
	Supplier string `json:"supplier,omitempty" jsonschema:"Part of the supplier's name. Default all."`
	mcpserver.PageInput
}

type supplierRef struct {
	VmedisID int    `json:"vmedisId"`
	Name     string `json:"name"`
}

type bankAccount struct {
	BankBIC       string `json:"bankBIC"`
	BankName      string `json:"bankName"`
	AccountNumber string `json:"accountNumber"`
	AccountName   string `json:"accountName"`
}

type earlierFile struct {
	FileID    int       `json:"fileId"`
	Filename  string    `json:"filename"`
	CreatedAt time.Time `json:"createdAt"`
}

type debtRow struct {
	VmedisID      int           `json:"vmedisId"`
	InvoiceNumber string        `json:"invoiceNumber"`
	PONumber      string        `json:"poNumber,omitempty"`
	InvoiceDate   time.Time     `json:"invoiceDate"`
	Supplier      supplierRef   `json:"supplier"`
	DebtTotal     string        `json:"debtTotal"`
	PaidTotal     string        `json:"paidTotal"`
	ReturnTotal   string        `json:"returnTotal"`
	Outstanding   string        `json:"outstanding"`
	InEarlierFile []earlierFile `json:"inEarlierFiles"`
}

type debtSupplier struct {
	VmedisID int    `json:"vmedisId"`
	Name     string `json:"name"`
	// BankAccount and VmedisAccountHint are payroll data.
	BankAccount                 *bankAccount `json:"bankAccount,omitempty"`
	VmedisAccountHint           string       `json:"vmedisAccountHint,omitempty"`
	AccountChangedSinceLastFile bool         `json:"accountChangedSinceLastFile"`
}

type supplierDebtsResult struct {
	FetchedAt time.Time `json:"fetchedAt"`
	mcpserver.List[debtRow]
	Suppliers      []debtSupplier       `json:"suppliers"`
	DebitAccountNo string               `json:"debitAccountNo,omitempty"`
	Omitted        []mcpserver.Omission `json:"omitted,omitempty"`
	Note           string               `json:"note"`
}

type PaymentFilesInput struct {
	ID int `json:"id,omitempty" jsonschema:"Open one file, with its transfers. The other filters are then ignored."`
	mcpserver.PeriodInput
	CreatedBy string `json:"createdBy,omitempty" jsonschema:"Email of who made it."`
	Query     string `json:"query,omitempty" jsonschema:"Part of the file name, a payee or an invoice number."`
	mcpserver.PageInput
}

type fileSummary struct {
	ID             int       `json:"id"`
	Filename       string    `json:"filename"`
	CreatedAt      time.Time `json:"createdAt"`
	CreatedByEmail string    `json:"createdByEmail"`
	ValueDate      string    `json:"valueDate"`
	TransferCount  int       `json:"transferCount"`
	InvoiceCount   int       `json:"invoiceCount"`
	Total          string    `json:"total"`
	Payees         []string  `json:"payees"`
}

type transfer struct {
	Position     int          `json:"position"`
	CustomerRef  string       `json:"customerRef,omitempty"`
	Supplier     *supplierRef `json:"supplier"`
	PayeeID      int          `json:"payeeId,omitempty"`
	Manual       bool         `json:"manual"`
	PayeeName    string       `json:"payeeName"`
	BankAccount  *bankAccount `json:"bankAccount,omitempty"`
	AccountSrc   string       `json:"accountSource"`
	Amount       string       `json:"amount,omitempty"`
	Outstanding  string       `json:"outstandingTotal,omitempty"`
	Remark       string       `json:"remark,omitempty"`
	AmountEdited bool         `json:"amountEdited"`
	RemarkEdited bool         `json:"remarkEdited"`
	Invoices     []struct {
		VmedisID      int       `json:"vmedisId"`
		InvoiceNumber string    `json:"invoiceNumber"`
		InvoiceDate   time.Time `json:"invoiceDate"`
		DebtTotal     string    `json:"debtTotal"`
		Outstanding   string    `json:"outstanding"`
	} `json:"invoices"`
}

type fileDetail struct {
	fileSummary
	Transfers []transfer           `json:"transfers"`
	Omitted   []mcpserver.Omission `json:"omitted,omitempty"`
	Note      string               `json:"note"`
}

type paymentFilesResult struct {
	mcpserver.List[fileSummary]
	Period *mcpserver.Period `json:"period,omitempty"`
	Note   string            `json:"note"`
}

type BankAccountsInput struct {
	Kind string `json:"kind,omitempty" jsonschema:"suppliers: suppliers' saved accounts. payees: saved payees. employees: employees' salary accounts. Default all three."`
}

type supplierAccount struct {
	SupplierVmedisID int         `json:"supplierVmedisId"`
	SupplierName     string      `json:"supplierName,omitempty"`
	BankAccount      bankAccount `json:"bankAccount"`
	UpdatedByEmail   string      `json:"updatedByEmail"`
	UpdatedAt        time.Time   `json:"updatedAt"`
}

type payee struct {
	ID             int         `json:"id"`
	Name           string      `json:"name"`
	BankAccount    bankAccount `json:"bankAccount"`
	UpdatedByEmail string      `json:"updatedByEmail"`
	UpdatedAt      time.Time   `json:"updatedAt"`
}

type employeeAccount struct {
	EmployeeID    int       `json:"employeeID"`
	EmployeeName  string    `json:"employeeName,omitempty"`
	BankBIC       string    `json:"bankBIC"`
	BankName      string    `json:"bankName"`
	AccountNumber string    `json:"accountNumber"`
	AccountName   string    `json:"accountName"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type bankAccountsResult struct {
	Suppliers []supplierAccount `json:"suppliers,omitempty"`
	Payees    []payee           `json:"payees,omitempty"`
	Employees []employeeAccount `json:"employees,omitempty"`
}
