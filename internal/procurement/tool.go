package procurement

import (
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

func addNote(note, more string) string { return strings.TrimSpace(note + " " + more) }

// GetReorderRecommendations is get_reorder_recommendations.
func GetReorderRecommendations(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[RecommendationsInput]{
		Name:  "get_reorder_recommendations",
		Title: "Rekomendasi pembelian",
		Description: "The drugs to reorder, as the dashboard's Rekomendasi Pembelian shows them: current stock, how much to order " +
			"(procurement), the supplier to order from, and alternatives: other quantities to order instead, in other units (not other suppliers). " +
			"Computed periodically, not live: computedAt says when.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RecommendationsInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
			if s := strings.TrimSpace(in.Query); s != "" {
				q.Set("q", s)
			}
			var resp struct {
				Recommendations []recommendation `json:"recommendations"`
				ComputedAt      *time.Time       `json:"computedAt"`
				Total           int              `json:"total"`
			}
			if _, err := v.Get(ctx, caller, "/v1/procurements/recommendations", q, &resp); err != nil {
				return nil, err
			}
			rows := make([]recommendationRow, len(resp.Recommendations))
			for i, r := range resp.Recommendations {
				rows[i] = recommendationRow{
					Drug:  recommendedDrug{VmedisCode: r.Drug.VmedisCode, Name: r.Drug.Name, Manufacturer: r.Drug.Manufacturer, MinimumStock: r.Drug.MinimumStock},
					Stock: r.Stock, FromSupplier: r.FromSupplier, Procurement: r.Procurement, Alternatives: orEmpty(r.Alternatives),
				}
			}
			r := recommendationsResult{List: mcpserver.BackendPage(rows, resp.Total, page, pageSize), ComputedAt: resp.ComputedAt, Note: "computedAt is when the list was last computed from Vmedis data."}
			r.Note = addNote(r.Note, r.List.Fit(mcpserver.ListBudget))
			return r, nil
		},
	}.Tool()
}

// purchaseOrdersMaxPageSize is the most vmedis-proxy-api gives a page.
const purchaseOrdersMaxPageSize = 100

// FindPurchaseOrders is find_purchase_orders. dashboardURL makes the PDF
// links.
func FindPurchaseOrders(v *vmedis.Client, dashboardURL string) mcpserver.Tool {
	pdfURL := func(id int) string { return purchaseOrderPDF(dashboardURL, id) }
	return mcpserver.ReadTool[PurchaseOrdersInput]{
		Name:  "find_purchase_orders",
		Title: "Surat pesanan",
		Description: "Search purchase order letters (surat pesanan) made in the dashboard, newest first: by text, period " +
			"(when made, up to 366 days), supplier, template, who made it and status, at most 100 a page. Give id to open one with its items. " +
			"pdfUrl downloads the letter from the dashboard; it needs the admin to be signed in there.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in PurchaseOrdersInput) (any, error) {
			if in.ID != 0 {
				var po purchaseOrder
				if _, err := v.Get(ctx, caller, "/v1/procurements/purchase-orders/"+strconv.Itoa(in.ID), nil, &po); err != nil {
					return nil, err
				}
				po.PDFURL = pdfURL(po.ID)
				return po, nil
			}
			page, pageSize, err := in.PageInput.ResolveUpTo(purchaseOrdersMaxPageSize)
			if err != nil {
				return nil, err
			}
			q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
			var period *mcpserver.Period
			if in.From != "" || in.Until != "" {
				p, err := in.PeriodInput.Resolve(time.Now(), 30, 366)
				if err != nil {
					return nil, err
				}
				period = &p
				q.Set("from", p.From)
				q.Set("to", p.Until)
			}
			if s := strings.TrimSpace(in.Query); s != "" {
				q.Set("q", s)
			}
			if in.SupplierID != 0 {
				q.Set("supplierVmedisId", strconv.Itoa(in.SupplierID))
			}
			if in.TemplateID != "" {
				q.Set("templateId", in.TemplateID)
			}
			if in.CreatorID != 0 {
				q.Set("createdByEmployeeId", strconv.Itoa(in.CreatorID))
			}
			switch in.Status {
			case "":
			case "active", "cancelled":
				q.Set("status", in.Status)
			default:
				return nil, mcpserver.UserError{Message: `status must be "active", "cancelled" or left out.`}
			}
			var resp struct {
				PurchaseOrders []purchaseOrderSummary `json:"purchaseOrders"`
				Total          int                    `json:"total"`
			}
			if _, err := v.Get(ctx, caller, "/v1/procurements/purchase-orders", q, &resp); err != nil {
				return nil, err
			}
			for i := range resp.PurchaseOrders {
				resp.PurchaseOrders[i].PDFURL = pdfURL(resp.PurchaseOrders[i].ID)
			}
			r := purchaseOrdersResult{List: mcpserver.BackendPage(resp.PurchaseOrders, resp.Total, page, pageSize), Period: period}
			r.Note = r.List.Fit(mcpserver.ListBudget)
			return r, nil
		},
	}.Tool()
}

var (
	purchaseInvoiceColumns = vmedis.Columns{
		{Header: "Tgl. Faktur", Key: "invoiceDate"},
		{Header: "No. Faktur", Key: "invoiceNumber"},
		{Header: "Supplier", Key: "supplier"},
		{Header: "Jenis", Key: "paymentType"},
		{Header: "Akun", Key: "account"},
		{Header: "Petugas", Key: "operator"},
		{Header: "Diinput", Key: "enteredAt"},
		{Header: "Item", Key: "items"},
		{Header: "Total", Key: "total"},
	}
	purchaseInvoiceMeta = vmedis.Columns{
		{Header: "Supplier", Key: "supplier"},
		{Header: "Tgl. Faktur", Key: "invoiceDate"},
		{Header: "Diinput", Key: "enteredAt"},
		{Header: "Jenis", Key: "paymentType"},
		{Header: "Akun", Key: "account"},
		{Header: "Gudang", Key: "warehouse"},
		{Header: "Petugas", Key: "operator"},
		{Header: "Diskon tunai", Key: "cashDiscount"},
	}
	purchaseInvoiceLineColumns = vmedis.Columns{
		{Header: "Obat", Key: "drug"},
		{Header: "Batch / ED", Key: "batchAndExpiry"},
		{Header: "Jumlah", Key: "quantity"},
		{Header: "Harga Dasar", Key: "basePrice"},
		{Header: "Diskon 1/2/3", Key: "discounts"},
		{Header: "Total", Key: "total"},
	}
)

// FindPurchaseInvoices is find_purchase_invoices.
func FindPurchaseInvoices(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[PurchaseInvoicesInput]{
		Name:  "find_purchase_invoices",
		Title: "Faktur pembelian",
		Description: "Search purchase invoices (faktur pembelian) by invoice date, in a period of up to 366 days (default today), filtered in the database: " +
			"by text, supplier, payment type, account or who entered it. Returns the period's totals, the filter values to use and a page of invoices. " +
			"Give invoiceNumber to open one invoice with its lines and totals. Amounts are formatted text in rupiah.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in PurchaseInvoicesInput) (any, error) {
			if n := strings.TrimSpace(in.InvoiceNumber); n != "" {
				var rec vmedis.Record
				if _, err := v.Get(ctx, caller, "/v2/procurements/invoices/"+url.PathEscape(n), nil, &rec); err != nil {
					return nil, err
				}
				details, err := vmedis.Values(rec.Meta, purchaseInvoiceMeta, false)
				if err != nil {
					return nil, err
				}
				var lines []map[string]string
				if rec.Items != nil {
					if lines, err = rec.Items.Records(purchaseInvoiceLineColumns, "", false); err != nil {
						return nil, err
					}
				}
				return invoiceResult{InvoiceNumber: n, Date: rec.Date, Details: details, Lines: orEmpty(lines), Totals: orEmpty(rec.Totals)}, nil
			}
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
			for key, vals := range map[string][]string{"supplier": in.Supplier, "paymentType": in.PaymentType, "account": in.Account, "operator": in.Operator} {
				for _, val := range vals {
					q.Add(key, val)
				}
			}
			var fl vmedis.FilteredList
			if _, err := v.Get(ctx, caller, "/v2/procurements/invoices", q, &fl); err != nil {
				return nil, err
			}
			rows, err := fl.Table.Records(purchaseInvoiceColumns, "", false)
			if err != nil {
				return nil, err
			}
			r := invoicesResult{
				List: mcpserver.BackendPage(rows, fl.Pagination.Total, page, pageSize), Period: period, Summary: orEmpty(fl.Summary),
				FilterOptions: vmedis.FilterOptions(fl.Filters), LastUpdatedAt: fl.LastUpdatedAt, Stale: fl.Stale,
				Note: "lastUpdatedAt is when purchases last synced from Vmedis; stale means that is old.",
			}
			r.Note = addNote(r.Note, r.List.Fit(mcpserver.ListBudget-vmedis.FilterOptionsSize(r.FilterOptions)))
			return r, nil
		},
	}.Tool()
}

var supplierTotalsColumns = vmedis.Columns{
	{Header: "No", Key: "no"},
	{Header: "Supplier", Key: "supplier"},
	{Header: "Jumlah Faktur", Key: "invoices"},
	{Header: "Total Pembelian", Key: "total"},
}

// GetSuppliers is get_suppliers. Without apotek.payroll, suppliers' bank
// account numbers are left out.
func GetSuppliers(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[SuppliersInput]{
		Name:  "get_suppliers",
		Title: "Supplier",
		Description: "The suppliers (PBF), searchable by name or code: contact and tax number, and lead time and rating when they are filled in in Vmedis " +
			"(as of December 2026 no supplier has either). " +
			"view purchase_totals gives the number of invoices and total bought per supplier in a period of up to 366 days (default this month so far).",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in SuppliersInput) (any, error) {
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			switch in.View {
			case "", "list":
				q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
				if s := strings.TrimSpace(in.Query); s != "" {
					q.Set("q", s)
				}
				var resp struct {
					Suppliers []supplier `json:"suppliers"`
					Total     int        `json:"total"`
				}
				if _, err := v.Get(ctx, caller, "/v1/suppliers", q, &resp); err != nil {
					return nil, err
				}
				var omitted []mcpserver.Omission
				if !caller.Payroll {
					for i := range resp.Suppliers {
						resp.Suppliers[i].BankAccountNumber = ""
					}
					omitted = caller.OmitPayroll("bankAccountNumber")
				}
				r := suppliersResult{View: "list", List: mcpserver.BackendPage(resp.Suppliers, resp.Total, page, pageSize), Omitted: omitted, Note: syncNote}
				r.Note = addNote(r.Note, r.List.Fit(mcpserver.ListBudget))
				return r, nil
			case "purchase_totals":
				now := time.Now()
				pin := in.PeriodInput
				if pin.From == "" && pin.Until == "" {
					pin.From = mcpserver.Today(now).Format("2006-01") + "-01"
				}
				period, err := pin.Resolve(now, 31, 366)
				if err != nil {
					return nil, err
				}
				var t vmedis.Table
				if _, err := v.Get(ctx, caller, "/v2/procurements/suppliers/recap", url.Values{"from": {period.From}, "until": {period.Until}}, &t); err != nil {
					return nil, err
				}
				rows, err := t.Records(supplierTotalsColumns, "", false)
				if err != nil {
					return nil, err
				}
				r := supplierTotalsResult{View: in.View, List: mcpserver.PageOf(rows, page, pageSize), Period: period, Totals: t.Footer, Note: syncNote}
				r.Note = addNote(r.Note, r.List.Fit(mcpserver.ListBudget))
				return r, nil
			default:
				return nil, mcpserver.UserError{Message: `view must be "list" or "purchase_totals".`}
			}
		},
	}.Tool()
}

// GetInvoiceCalculators is get_invoice_calculators.
func GetInvoiceCalculators(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[InvoiceCalculatorsInput]{
		Name:  "get_invoice_calculators",
		Title: "Kalkulator faktur",
		Description: "How each supplier's invoice total is calculated, as the dashboard's Kalkulator Faktur does: the components " +
			"(for example discount and tax) with their multipliers, and whether the total is rounded.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in InvoiceCalculatorsInput) (any, error) {
			var resp struct {
				Calculators []invoiceCalculator `json:"calculators"`
			}
			if _, err := v.Get(ctx, caller, "/v1/procurements/invoice-calculators", nil, &resp); err != nil {
				return nil, err
			}
			// A short fixed list (FR-21's exception), filtered here.
			out := orEmpty(resp.Calculators)
			if s := strings.ToLower(strings.TrimSpace(in.Supplier)); s != "" {
				out = slices.DeleteFunc(out, func(c invoiceCalculator) bool { return !strings.Contains(strings.ToLower(c.Supplier), s) })
			}
			return map[string]any{"calculators": out}, nil
		},
	}.Tool()
}

var (
	rejectedDrugColumns = vmedis.Columns{
		{Header: "Nama Obat", Key: "drugName"},
		{Header: "Status", Key: "status"},
		{Header: "Catatan", Key: "notes"},
		{Header: "Waktu Dicatat", Key: "recordedAt"},
	}
	// RejectedDrugFields are one rejected drug's labels.
	RejectedDrugFields = vmedis.Columns{
		{Header: "Nama Obat", Key: "drugName"},
		{Header: "Status", Key: "status"},
		{Header: "Catatan", Key: "notes"},
		{Header: "Dicatat Oleh", Key: "recordedBy"},
		{Header: "Waktu Dicatat", Key: "recordedAt"},
		{Header: "Diselesaikan Oleh", Key: "resolvedBy"},
		{Header: "Waktu Diselesaikan", Key: "resolvedAt"},
	}
	resolutions = []string{"UNRESOLVED", "ORDERED", "STOCKED", "SUBSTITUTED", "WILL_NOT_STOCK"}
	// resolutionByStatus maps vmedis-proxy-api's labels to resolutions.
	resolutionByStatus = map[string]string{
		"Belum Diselesaikan": "UNRESOLVED",
		"Sudah Dipesan":      "ORDERED",
		"Sudah Distok":       "STOCKED",
		"Diganti Obat Lain":  "SUBSTITUTED",
		"Tidak Akan Distok":  "WILL_NOT_STOCK",
	}
)

func purchaseOrderPDF(dashboardURL string, id int) string {
	return dashboardURL + "/api/procurements/purchase-orders/" + strconv.Itoa(id) + "/pdf"
}

// addResolution adds the status as the resolutions filter takes it. A status
// this server doesn't know is left as text only.
func addResolution(row map[string]string) {
	if r, ok := resolutionByStatus[row["status"]]; ok {
		row["resolution"] = r
	}
}

// FindRejectedDrugs is find_rejected_drugs.
func FindRejectedDrugs(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[RejectedDrugsInput]{
		Name:  "find_rejected_drugs",
		Title: "Obat tertolak",
		Description: "Drugs customers asked for that the pharmacy couldn't sell (obat tertolak), newest first, filtered in the database: " +
			"by text, resolution, who recorded or resolved it, and the dates recorded (from/until, up to 366 days) or resolved. Default: everything. " +
			"Give id to open one with who recorded and resolved it.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RejectedDrugsInput) (any, error) {
			if in.ID != 0 {
				var t vmedis.Table
				if _, err := v.Get(ctx, caller, "/v2/rejected-drugs/"+strconv.Itoa(in.ID), nil, &t); err != nil {
					return nil, err
				}
				f, err := t.Fields(RejectedDrugFields, false)
				if err != nil {
					return nil, err
				}
				f["id"] = strconv.Itoa(in.ID)
				addResolution(f)
				return f, nil
			}
			page, pageSize, err := in.PageInput.Resolve()
			if err != nil {
				return nil, err
			}
			q := url.Values{}
			now := time.Now()
			var period *mcpserver.Period
			if in.From != "" || in.Until != "" {
				p, err := in.PeriodInput.Resolve(now, 30, 366)
				if err != nil {
					return nil, err
				}
				period = &p
				q.Set("from", p.From)
				q.Set("until", p.Until)
			}
			if in.ResolvedFrom != "" || in.ResolvedUntil != "" {
				p, err := mcpserver.PeriodInput{From: in.ResolvedFrom, Until: in.ResolvedUntil}.Resolve(now, 30, 366)
				if err != nil {
					return nil, err
				}
				q.Set("resolved_from", p.From)
				q.Set("resolved_until", p.Until)
			}
			if s := strings.TrimSpace(in.Query); s != "" {
				q.Set("query", s)
			}
			for _, r := range in.Resolutions {
				if !slices.Contains(resolutions, r) {
					return nil, mcpserver.UserError{Message: "resolutions must be among " + strings.Join(resolutions, ", ") + "."}
				}
				q.Add("resolutions", r)
			}
			if in.CreatedBy != "" {
				q.Set("created_by", in.CreatedBy)
			}
			if in.ResolvedBy != "" {
				q.Set("resolved_by", in.ResolvedBy)
			}
			var t vmedis.Table
			if _, err := v.Get(ctx, caller, "/v2/rejected-drugs", q, &t); err != nil {
				return nil, err
			}
			rows, err := t.Records(rejectedDrugColumns, "id", false)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				addResolution(row)
			}
			// The endpoint filters in the database but doesn't page.
			r := rejectedDrugsResult{List: mcpserver.PageOf(rows, page, pageSize), Period: period}
			r.Note = r.List.Fit(mcpserver.ListBudget)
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
