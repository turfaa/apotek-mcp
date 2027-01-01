package sale

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

var (
	returnColumns = vmedis.Columns{
		{Header: "Waktu Retur", Key: "returnedAt"},
		{Header: "No. Faktur", Key: "invoiceNumber"},
		{Header: "Tgl. Jual", Key: "soldAt"},
		{Header: "Shift", Key: "shift"},
		{Header: "Kasir", Key: "cashier"},
		{Header: "Pasien", Key: "patient", Patient: true},
		{Header: "Pembayaran", Key: "payment"},
		{Header: "Item", Key: "items"},
		{Header: "Total", Key: "total"},
	}
	returnMeta = vmedis.Columns{
		{Header: "Waktu Retur", Key: "returnedAt"},
		{Header: "No. Retur", Key: "returnNumber"},
		{Header: "No. Faktur", Key: "invoiceNumber"},
		{Header: "Tgl. Jual", Key: "soldAt"},
		{Header: "Shift", Key: "shift"},
		{Header: "Kasir", Key: "cashier"},
		{Header: "Pasien", Key: "patient", Patient: true},
		{Header: "Dokter", Key: "doctor"},
		{Header: "No. Resep", Key: "prescriptionNumber"},
		{Header: "Jenis Faktur", Key: "salePayment"},
		{Header: "Pembayaran Retur", Key: "payment"},
	}
	// invoiceReturnMeta is a return's header inside its sale invoice.
	invoiceReturnMeta = vmedis.Columns{
		{Header: "Waktu Retur", Key: "returnedAt"},
		{Header: "Shift", Key: "shift"},
		{Header: "Kasir", Key: "cashier"},
		{Header: "Pembayaran Retur", Key: "payment"},
	}
	returnLineColumns = vmedis.Columns{
		{Header: "Obat", Key: "drug"},
		{Header: "Batch", Key: "batch"},
		{Header: "Tgl. Expired", Key: "expiresAt"},
		{Header: "Kategori Harga", Key: "priceCategory"},
		{Header: "Jumlah", Key: "quantity"},
		{Header: "Harga Satuan", Key: "unitPrice"},
		{Header: "Potongan", Key: "discount"},
		// As vmedis' return report has it, which can differ from the sale.
		{Header: "Tuslah + Embalase", Key: "tuslahEmbalase", Optional: true},
		{Header: "Total", Key: "total"},
	}
)

type FindSalesReturnsInput struct {
	ReturnID int `json:"returnId,omitempty" jsonschema:"Open one return (its returnId from a list), with its drugs and totals. The other filters are then ignored."`
	mcpserver.PeriodInput
	Query               string   `json:"query,omitempty" jsonschema:"Part of the original invoice number, patient or doctor name, or a returned drug's name; or an exact drug code."`
	Payment             []string `json:"payment,omitempty" jsonschema:"How the money was given back (Pembayaran Retur): values from the result's filterOptions."`
	Shift               []string `json:"shift,omitempty" jsonschema:"The return's own shift: values from the result's filterOptions."`
	Cashier             []string `json:"cashier,omitempty" jsonschema:"The return's own cashier (Kasir): values from the result's filterOptions."`
	IncludePatientNames bool     `json:"includePatientNames,omitempty" jsonschema:"Return patient names. Only when the question needs them."`
	mcpserver.PageInput
}

type returnsResult struct {
	mcpserver.List[map[string]string]
	Period        mcpserver.Period                 `json:"period"`
	Summary       []vmedis.Stat                    `json:"summary"`
	FilterOptions map[string][]vmedis.FilterOption `json:"filterOptions,omitempty"`
	LastUpdatedAt *time.Time                       `json:"lastUpdatedAt,omitempty"`
	Stale         bool                             `json:"stale,omitempty"`
	CoveredSince  string                           `json:"coveredSince,omitempty"`
	Omitted       []mcpserver.Omission             `json:"omitted,omitempty"`
	Note          string                           `json:"note"`
}

type returnResult struct {
	ReturnID int                   `json:"returnId"`
	Date     string                `json:"date,omitempty"`
	Details  map[string]string     `json:"details"`
	Lines    []map[string]string   `json:"lines"`
	Totals   []vmedis.LabeledValue `json:"totals"`
	// InvoiceNumber opens the sale with find_sales_invoices.
	InvoiceNumber string               `json:"invoiceNumber,omitempty"`
	Omitted       []mcpserver.Omission `json:"omitted,omitempty"`
}

// invoiceReturn is a return in its opened sale invoice.
type invoiceReturn struct {
	ReturnID string                `json:"returnId"`
	Details  map[string]string     `json:"details"`
	Lines    []map[string]string   `json:"lines"`
	Totals   []vmedis.LabeledValue `json:"totals"`
}

func invoiceReturnOf(section vmedis.RecordSection) (invoiceReturn, error) {
	details, err := vmedis.Values(section.Meta, invoiceReturnMeta, false)
	if err != nil {
		return invoiceReturn{}, err
	}
	var lines []map[string]string
	if section.Items != nil {
		if lines, err = section.Items.Records(returnLineColumns, "", false); err != nil {
			return invoiceReturn{}, err
		}
	}
	return invoiceReturn{ReturnID: section.ID, Details: details, Lines: orEmpty(lines), Totals: orEmpty(section.Totals)}, nil
}

// FindSalesReturns is find_sales_returns.
func FindSalesReturns(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[FindSalesReturnsInput]{
		Name:  "find_sales_returns",
		Title: "Retur penjualan",
		Description: "Search returned sales (retur penjualan: drugs a buyer brought back, and the money given back) by the date the return was MADE, " +
			"not the sale's date, in a period of up to 366 days (default the last 30 days), newest first: by text, refund payment, the return's shift or cashier. " +
			"Returns the period's totals (summary: Total Retur, refunded in cash and otherwise), the filter values to use, and a page of returns; " +
			"invoiceNumber is the original sale's, soldAt its date. Give returnId to open one return with its drugs and totals. " +
			"For \"was invoice X returned?\", open the invoice with find_sales_invoices instead: it lists its returns whenever they were made. " +
			"Returns are only copied since coveredSince: an earlier period isn't complete. " +
			"Patient names are left out unless includePatientNames is set; query still matches them. Amounts are formatted text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in FindSalesReturnsInput) (any, error) {
			if in.ReturnID != 0 {
				return salesReturn(ctx, v, caller, in.ReturnID, in.IncludePatientNames)
			}
			return salesReturns(ctx, v, caller, in)
		},
	}.Tool()
}

func salesReturns(ctx context.Context, v *vmedis.Client, caller mcpserver.Caller, in FindSalesReturnsInput) (any, error) {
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
	for key, vals := range map[string][]string{"payment": in.Payment, "shift": in.Shift, "cashier": in.Cashier} {
		for _, val := range vals {
			q.Add(key, val)
		}
	}
	var fl vmedis.FilteredList
	if _, err := v.Get(ctx, caller, "/v2/sales/returns", q, &fl); err != nil {
		return nil, err
	}
	rows, err := fl.Table.Records(returnColumns, "returnId", in.IncludePatientNames)
	if err != nil {
		return nil, err
	}
	r := returnsResult{
		List:          mcpserver.BackendPage(rows, fl.Pagination.Total, page, pageSize),
		Period:        period,
		Summary:       orEmpty(fl.Summary),
		FilterOptions: vmedis.FilterOptions(fl.Filters),
		LastUpdatedAt: fl.LastUpdatedAt,
		Stale:         fl.Stale,
		CoveredSince:  fl.CoveredSince,
		Omitted:       vmedis.PatientOmission(in.IncludePatientNames, "patient"),
		Note:          "lastUpdatedAt is when returns last synced from Vmedis; stale means that is old.",
	}
	if fl.CoveredSince != "" && period.From < fl.CoveredSince {
		r.Note += " The period starts before " + fl.CoveredSince + ", when returns started being copied: earlier returns are missing, not absent."
	}
	r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget-vmedis.FilterOptionsSize(r.FilterOptions)))
	return r, nil
}

func salesReturn(ctx context.Context, v *vmedis.Client, caller mcpserver.Caller, id int, patients bool) (any, error) {
	var rec vmedis.Record
	if _, err := v.Get(ctx, caller, "/v2/sales/returns/"+strconv.Itoa(id), nil, &rec); err != nil {
		return nil, err
	}
	details, err := vmedis.Values(rec.Meta, returnMeta, patients)
	if err != nil {
		return nil, err
	}
	var lines []map[string]string
	if rec.Items != nil {
		if lines, err = rec.Items.Records(returnLineColumns, "", false); err != nil {
			return nil, err
		}
	}
	r := returnResult{
		ReturnID: id, Date: rec.Date, Details: details, Lines: orEmpty(lines), Totals: orEmpty(rec.Totals),
		Omitted: vmedis.PatientOmission(patients, "patient"),
	}
	for _, l := range rec.Links {
		if l.Kind == "sale-invoice" {
			r.InvoiceNumber = l.ID
		}
	}
	return r, nil
}
