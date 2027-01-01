// Package sale holds the tools about sales: statistics, sold drugs,
// invoices and cashier shifts.
package sale

import (
	"strings"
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
	// The returns made (Retur Penjualan), null before 2026-01-01, whose
	// returns aren't known.
	TotalReturns    *float64 `json:"totalReturns"`
	NumberOfReturns *int     `json:"numberOfReturns"`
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
	// The drug's returned lines, of the returns made in the period; null
	// before 2026-01-01.
	ReturnOccurrences *int     `json:"returnOccurrences"`
	ReturnAmount      *float64 `json:"returnAmount"`
	// SaleLine identifies a drug that isn't in the drug list, whose Drug is
	// empty.
	SaleLine *struct {
		DrugCode  string   `json:"drugCode"`
		DrugNames []string `json:"drugNames"`
	} `json:"saleLine"`
}

// row is the drug as the tool returns it.
func (d soldDrug) row() soldDrugRow {
	r := soldDrugRow{DrugBrief: d.Drug.Brief(), Occurrences: d.Occurrences, TotalAmount: d.TotalAmount,
		ReturnOccurrences: d.ReturnOccurrences, ReturnAmount: d.ReturnAmount}
	if d.ReturnAmount != nil {
		net := d.TotalAmount - *d.ReturnAmount
		r.NetAmount = &net
	}
	if d.SaleLine == nil {
		return r
	}
	r.VmedisCode, r.Name, r.MinimumStock = d.SaleLine.DrugCode, strings.Join(d.SaleLine.DrugNames, " / "), ""
	r.Note = "Not in the drug list (a service, for example), so its stock is unknown."
	switch {
	case r.VmedisCode == "" && r.Name == "":
		r.Note += " Its sale lines have no drug code or name."
	case r.VmedisCode == "":
		r.Note += " Its sale lines have no drug code."
	case r.Name == "":
		r.Note += " Its sale lines have no drug name."
	}
	return r
}

type soldDrugRow struct {
	vmedis.DrugBrief
	// Occurrences is how many sale lines had the drug.
	Occurrences int     `json:"occurrences"`
	TotalAmount float64 `json:"totalAmount"`
	// ReturnOccurrences is how many return lines had the drug,
	// ReturnAmount their value and NetAmount TotalAmount minus it; null when
	// the period's returns aren't known.
	ReturnOccurrences *int     `json:"returnOccurrences"`
	ReturnAmount      *float64 `json:"returnAmount"`
	NetAmount         *float64 `json:"netAmount"`
	Note              string   `json:"note,omitempty"`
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
	// Returns are the invoice's returns, whenever made, oldest first.
	Returns []invoiceReturn      `json:"returns,omitempty"`
	Omitted []mcpserver.Omission `json:"omitted,omitempty"`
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
