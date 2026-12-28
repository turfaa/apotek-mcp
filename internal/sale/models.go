// Package sale holds the tools about sales: statistics, sold drugs,
// invoices and cashier shifts.
package sale

import (
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type SalesStatisticsInput struct {
	mcpserver.PeriodInput
	Intraday bool `json:"intraday,omitempty" jsonschema:"Also return the running totals recorded through each day (many rows). Default false."`
}

// statistics is the sales total at one moment: a day's total so far.
type statistics struct {
	PulledAt      time.Time `json:"pulledAt"`
	TotalSales    float64   `json:"totalSales"`
	NumberOfSales int       `json:"numberOfSales"`
}

type salesStatisticsResult struct {
	Period   mcpserver.Period `json:"period"`
	Daily    []statistics     `json:"daily"`
	Intraday []statistics     `json:"intraday,omitempty"`
	Note     string           `json:"note"`
}

type SoldDrugsInput struct {
	mcpserver.PeriodInput
	mcpserver.PageInput
}

type soldDrug struct {
	Drug        vmedis.Drug `json:"drug"`
	Occurrences int         `json:"occurrences"`
	TotalAmount float64     `json:"totalAmount"`
}

type soldDrugRow struct {
	vmedis.DrugBrief
	// Occurrences is how many sale lines had the drug.
	Occurrences int     `json:"occurrences"`
	TotalAmount float64 `json:"totalAmount"`
}

type soldDrugsResult struct {
	mcpserver.List[soldDrugRow]
	Period mcpserver.Period `json:"period"`
	Note   string           `json:"note"`
}

type FindSalesInvoicesInput struct {
	InvoiceNumber string `json:"invoiceNumber,omitempty" jsonschema:"Open one invoice, with its lines and totals. The other filters are then ignored."`
	mcpserver.PeriodInput
	Query               string   `json:"query,omitempty" jsonschema:"Part of the invoice number, patient or doctor name, or a drug name; or an exact drug code."`
	Payment             []string `json:"payment,omitempty" jsonschema:"Payment types (Jenis): values from the result's filterOptions."`
	Shift               []string `json:"shift,omitempty" jsonschema:"Shift values: values from the result's filterOptions."`
	Cashier             []string `json:"cashier,omitempty" jsonschema:"Cashiers (Kasir): values from the result's filterOptions."`
	Salesman            []string `json:"salesman,omitempty" jsonschema:"Salesmen (Sales): values from the result's filterOptions."`
	IncludePatientNames bool     `json:"includePatientNames,omitempty" jsonschema:"Return patient names. Only when the question needs them."`
	mcpserver.PageInput
}

type invoicesResult struct {
	mcpserver.List[map[string]string]
	Period        mcpserver.Period                 `json:"period"`
	Summary       []vmedis.Stat                    `json:"summary"`
	FilterOptions map[string][]vmedis.FilterOption `json:"filterOptions,omitempty"`
	LastUpdatedAt *time.Time                       `json:"lastUpdatedAt,omitempty"`
	Stale         bool                             `json:"stale,omitempty"`
	Omitted       []mcpserver.Omission             `json:"omitted,omitempty"`
	Note          string                           `json:"note"`
}

type invoiceResult struct {
	InvoiceNumber string                `json:"invoiceNumber"`
	Date          string                `json:"date,omitempty"`
	Details       map[string]string     `json:"details"`
	Lines         []map[string]string   `json:"lines"`
	Totals        []vmedis.LabeledValue `json:"totals"`
	Omitted       []mcpserver.Omission  `json:"omitted,omitempty"`
}

type ShiftsInput struct {
	mcpserver.PeriodInput
	mcpserver.PageInput
}

type shiftsResult struct {
	mcpserver.List[map[string]string]
	Period mcpserver.Period `json:"period"`
	Note   string           `json:"note"`
}
