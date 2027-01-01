package sale

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

const syncNote = "From the last sync from Vmedis (see get_sync_status)."

// GetSalesStatistics is get_sales_statistics.
func GetSalesStatistics(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SalesStatisticsInput]{
		Name:  "get_sales_statistics",
		Title: "Statistik penjualan",
		Description: "Total sales (omzet) and number of sales per day over a period of up to 366 days (default the last 7 days). " +
			"daily has each day's final total; for today it is the total so far. intraday adds the running totals recorded during each day. " +
			"totalSales is before returns. totalReturns and numberOfReturns are the returns made that day (Retur Penjualan), whatever the sale's date, " +
			"so net sales are totalSales minus totalReturns; they are null before 1 January 2026, whose returns aren't known.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SalesStatisticsInput) (any, error) {
			period, err := in.PeriodInput.Resolve(time.Now(), 7, 366)
			if err != nil {
				return nil, err
			}
			var resp struct {
				History      []statistics `json:"history"`
				DailyHistory []statistics `json:"dailyHistory"`
			}
			if _, err := v.Get(ctx, caller, "/v1/sales/statistics", url.Values{"from": {period.From}, "until": {period.Until}}, &resp); err != nil {
				return nil, err
			}
			r := salesStatisticsResult{Period: period, Daily: orEmpty(resp.DailyHistory), Note: "Totals are recorded through the day while sales sync from Vmedis; pulledAt is when."}
			if in.Intraday {
				r.Intraday = orEmpty(resp.History)
				if len(r.Intraday) > 2_000 {
					r.Intraday = r.Intraday[:2_000]
					r.Note += " intraday was cut to its first 2,000 rows: ask for a shorter period."
				}
			}
			return r, nil
		},
	}.Tool()
}

// GetSoldDrugs is get_sold_drugs.
func GetSoldDrugs(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SoldDrugsInput]{
		Name:  "get_sold_drugs",
		Title: "Obat terjual",
		Description: "The drugs sold in a period of up to 92 days (default today), most sold (by totalAmount, in rupiah) first, " +
			"with how many sale lines had each and its current stock. Use it for \"what sold well, and is it nearly out?\". " +
			"Services, and lines without a drug code, are included; their note says so. " +
			"totalAmount is before returns; returnOccurrences and returnAmount are the drug's return lines made in the period, whenever it was sold, " +
			"and netAmount is totalAmount minus returnAmount (can be negative: a drug only returned in the period is listed with totalAmount 0). " +
			"They are null when the period starts before 1 January 2026, whose returns aren't known.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SoldDrugsInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			period, err := in.PeriodInput.Resolve(time.Now(), 1, 92)
			if err != nil {
				return nil, err
			}
			var resp struct {
				Drugs []soldDrug `json:"drugs"`
			}
			if _, err := v.Get(ctx, caller, "/v1/sales/drugs", url.Values{"from": {period.From}, "until": {period.Until}, "saleLineNames": {"true"}}, &resp); err != nil {
				return nil, err
			}
			rows := make([]soldDrugRow, len(resp.Drugs))
			for i, d := range resp.Drugs {
				rows[i] = d.row()
			}
			// The backend's order isn't fixed: the code settles equal totals,
			// so that pages neither skip nor repeat a row.
			slices.SortFunc(rows, func(a, b soldDrugRow) int {
				return cmp.Or(cmp.Compare(b.TotalAmount, a.TotalAmount), cmp.Compare(a.VmedisCode, b.VmedisCode))
			})
			r := soldDrugsResult{List: mcpserver.PageOf(rows, page, pageSize), Period: period, Note: syncNote}
			r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget))
			return r, nil
		},
	}.Tool()
}

var (
	invoiceColumns = vmedis.Columns{
		{Header: "Waktu", Key: "time"},
		{Header: "No. Faktur", Key: "invoiceNumber"},
		{Header: "Shift", Key: "shift"},
		{Header: "Kasir", Key: "cashier"},
		{Header: "Sales", Key: "salesman"},
		{Header: "Pasien", Key: "patient", Patient: true},
		{Header: "Dokter", Key: "doctor"},
		{Header: "Jenis", Key: "payment"},
		{Header: "Item", Key: "items"},
		{Header: "Total", Key: "total"},
	}
	invoiceMeta = vmedis.Columns{
		{Header: "Waktu", Key: "time"},
		{Header: "Shift", Key: "shift"},
		{Header: "Kasir", Key: "cashier"},
		{Header: "Sales", Key: "salesman"},
		{Header: "Pasien", Key: "patient", Patient: true},
		{Header: "Dokter", Key: "doctor"},
		{Header: "Jenis Pembayaran", Key: "payment"},
	}
	invoiceLineColumns = vmedis.Columns{
		{Header: "Obat", Key: "drug"},
		{Header: "Batch", Key: "batch"},
		{Header: "Kategori Harga", Key: "priceCategory"},
		{Header: "Jumlah", Key: "quantity"},
		{Header: "Harga Satuan", Key: "unitPrice"},
		{Header: "Diskon", Key: "discount"},
		{Header: "Tuslah + Embalase", Key: "tuslahEmbalase"},
		{Header: "Total", Key: "total"},
	}
)

// FindSalesInvoices is find_sales_invoices.
func FindSalesInvoices(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[FindSalesInvoicesInput]{
		Name:  "find_sales_invoices",
		Title: "Faktur penjualan",
		Description: "Search sales invoices (faktur penjualan) in a period of up to 366 days (default today), newest first, filtered in the database: " +
			"by text, payment type, shift, cashier or salesman. Returns the period's totals (summary), the filter values to use, and a page of invoices. " +
			"Give invoiceNumber to open one invoice with its lines and totals. " +
			"Invoices only have a shift since 10 December 2026: earlier ones show \"—\", aren't found by the shift filter and add no shift to filterOptions " +
			"(get_shifts has those shifts, by cashier and time). " +
			"The summary's Retur and Penjualan Bersih count the returns made in the period (filtered alike), whatever the sale's date; " +
			"Total Penjualan is before returns. An invoice with returns, whenever made, has returned (e.g. \"Retur Rp 12.000\" or \"Diretur semua\"), " +
			"and an opened invoice lists them in returns. find_sales_returns searches returns by the date they were made. " +
			"Patient names are left out unless includePatientNames is set; query still matches them. Amounts are formatted text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in FindSalesInvoicesInput) (any, error) {
			if n := strings.TrimSpace(in.InvoiceNumber); n != "" {
				return salesInvoice(ctx, v, caller, n, in.IncludePatientNames)
			}
			return salesInvoices(ctx, v, caller, in)
		},
	}.Tool()
}

func salesInvoices(ctx context.Context, v *vmedis.Client, caller mcpserver.Caller, in FindSalesInvoicesInput) (any, error) {
	page, pageSize, err := in.PageInput.Resolve()
	if err != nil {
		return nil, err
	}
	period, err := in.PeriodInput.Resolve(time.Now(), 1, 366)
	if err != nil {
		return nil, err
	}
	q := url.Values{"from": {period.From}, "until": {period.Until}, "page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
	if s := strings.TrimSpace(in.Query); s != "" {
		q.Set("q", s)
	}
	for key, vals := range map[string][]string{"payment": in.Payment, "shift": in.Shift, "cashier": in.Cashier, "salesman": in.Salesman} {
		for _, val := range vals {
			q.Add(key, val)
		}
	}
	var fl vmedis.FilteredList
	if _, err := v.Get(ctx, caller, "/v2/sales/invoices", q, &fl); err != nil {
		return nil, err
	}
	rows, err := fl.Table.Records(invoiceColumns, "", in.IncludePatientNames)
	if err != nil {
		return nil, err
	}
	for i, row := range fl.Table.Rows {
		if b := row.BadgeLabels(); b != "" {
			rows[i]["returned"] = b
		}
	}
	r := invoicesResult{
		List:          mcpserver.BackendPage(rows, fl.Pagination.Total, page, pageSize),
		Period:        period,
		Summary:       orEmpty(fl.Summary),
		FilterOptions: vmedis.FilterOptions(fl.Filters),
		LastUpdatedAt: fl.LastUpdatedAt,
		Stale:         fl.Stale,
		Omitted:       vmedis.PatientOmission(in.IncludePatientNames, "patient"),
		Note:          "lastUpdatedAt is when sales last synced from Vmedis; stale means that is old.",
	}
	r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget-vmedis.FilterOptionsSize(r.FilterOptions)))
	return r, nil
}

func salesInvoice(ctx context.Context, v *vmedis.Client, caller mcpserver.Caller, number string, patients bool) (any, error) {
	var rec vmedis.Record
	if _, err := v.Get(ctx, caller, "/v2/sales/invoices/"+url.PathEscape(number), nil, &rec); err != nil {
		return nil, err
	}
	details, err := vmedis.Values(rec.Meta, invoiceMeta, patients)
	if err != nil {
		return nil, err
	}
	var lines []map[string]string
	if rec.Items != nil {
		if lines, err = rec.Items.Records(invoiceLineColumns, "", false); err != nil {
			return nil, err
		}
	}
	returns := make([]invoiceReturn, len(rec.Returns))
	for i, section := range rec.Returns {
		if returns[i], err = invoiceReturnOf(section); err != nil {
			return nil, err
		}
	}
	return invoiceResult{
		InvoiceNumber: number, Date: rec.Date, Details: details, Lines: orEmpty(lines), Totals: orEmpty(rec.Totals),
		Returns: returns, Omitted: vmedis.PatientOmission(patients, "patient"),
	}, nil
}

var shiftColumns = vmedis.Columns{
	{Header: "Kode", Key: "code"},
	{Header: "Kasir", Key: "cashier"},
	{Header: "Mulai", Key: "startedAt"},
	{Header: "Selesai", Key: "endedAt"},
	{Header: "Kas Awal", Key: "initialCash"},
	{Header: "Kas Akhir Seharusnya", Key: "expectedFinalCash"},
	{Header: "Kas Akhir Sebenarnya", Key: "actualFinalCash"},
	{Header: "Selisih", Key: "difference"},
	{Header: "Catatan", Key: "notes"},
}

// GetShifts is get_shifts.
func GetShifts(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[ShiftsInput]{
		Name:  "get_shifts",
		Title: "Shift kasir",
		Description: "Cashier shifts in a period of up to 92 days (default today), newest first: cashier, start and end, opening cash, " +
			"the closing cash expected and counted, the difference (selisih) and notes. Amounts are formatted text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in ShiftsInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			period, err := in.PeriodInput.Resolve(time.Now(), 1, 92)
			if err != nil {
				return nil, err
			}
			var t vmedis.Table
			if _, err := v.Get(ctx, caller, "/v2/shifts", url.Values{"from": {period.From}, "until": {period.Until}}, &t); err != nil {
				return nil, err
			}
			rows, err := t.Records(shiftColumns, "vmedisId", false)
			if err != nil {
				return nil, err
			}
			// The backend's order isn't fixed. Vmedis numbers shifts as they start.
			slices.SortFunc(rows, func(a, b map[string]string) int {
				idA, _ := strconv.Atoi(a["vmedisId"])
				idB, _ := strconv.Atoi(b["vmedisId"])
				return cmp.Compare(idB, idA)
			})
			r := shiftsResult{List: mcpserver.PageOf(rows, page, pageSize), Period: period, Note: syncNote}
			r.Note = strings.TrimSpace(r.Note + " " + r.List.Fit(mcpserver.ListBudget))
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
