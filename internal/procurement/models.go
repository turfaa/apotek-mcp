// Package procurement holds the tools about purchasing: reorder
// recommendations, purchase orders (surat pesanan), purchase invoices,
// suppliers, invoice calculators and rejected drugs (obat tertolak).
package procurement

import (
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type RecommendationsInput struct {
	Query string `json:"query,omitempty" jsonschema:"Part of the drug's name or code."`
	mcpserver.PageInput
}

type recommendation struct {
	Drug         vmedis.Drug `json:"drug"`
	Stock        string      `json:"stock"`
	FromSupplier string      `json:"fromSupplier"`
	Procurement  string      `json:"procurement"`
	Alternatives []string    `json:"alternatives"`
}

// recommendedDrug has no stocks: the recommendation's stock is the one it was
// computed from.
type recommendedDrug struct {
	VmedisCode   string `json:"vmedisCode"`
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer,omitempty"`
	MinimumStock string `json:"minimumStock,omitempty"`
}

type recommendationRow struct {
	Drug recommendedDrug `json:"drug"`
	// Stock is the current stock; Procurement is how much to order, and
	// Alternatives the same order in other units.
	Stock        string   `json:"stock"`
	FromSupplier string   `json:"fromSupplier"`
	Procurement  string   `json:"procurement"`
	Alternatives []string `json:"alternatives"`
}

type recommendationsResult struct {
	mcpserver.List[recommendationRow]
	ComputedAt *time.Time `json:"computedAt,omitempty"`
	Note       string     `json:"note"`
}

type PurchaseOrdersInput struct {
	ID int `json:"id,omitempty" jsonschema:"Open one purchase order, with its items. The other filters are then ignored."`
	mcpserver.PeriodInput
	Query      string `json:"query,omitempty" jsonschema:"Part of the number or supplier name, or a drug."`
	SupplierID int    `json:"supplierId,omitempty" jsonschema:"The supplier's Vmedis ID (from get_suppliers)."`
	TemplateID string `json:"templateId,omitempty" jsonschema:"The letter template's ID."`
	CreatorID  int    `json:"creatorEmployeeId,omitempty" jsonschema:"The ID of the employee who made it (from get_employees)."`
	Status     string `json:"status,omitempty" jsonschema:"active or cancelled. Default both."`
	mcpserver.PageInput
}

type employeeRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type purchaseOrderSummary struct {
	ID                         int    `json:"id"`
	Number                     string `json:"number"`
	TemplateID                 string `json:"templateId"`
	TemplateName               string `json:"templateName"`
	TemplateItemFields         string `json:"templateItemFields"`
	Status                     string `json:"status"`
	ItemCount                  int    `json:"itemCount"`
	IncludePharmacistSignature bool   `json:"includePharmacistSignature"`
	Supplier                   struct {
		VmedisID int    `json:"vmedisId"`
		Name     string `json:"name"`
	} `json:"supplier"`
	CreatedByEmployee employeeRef `json:"createdByEmployee"`
	CreatedByEmail    string      `json:"createdByEmail"`
	CreatedAt         time.Time   `json:"createdAt"`
	Cancellation      *struct {
		CancelledAt         time.Time   `json:"cancelledAt"`
		Reason              string      `json:"reason"`
		CancelledByEmployee employeeRef `json:"cancelledByEmployee"`
		CancelledByEmail    string      `json:"cancelledByEmail"`
	} `json:"cancellation"`
	// PDFURL is the dashboard link that downloads the letter (FR-18).
	PDFURL string `json:"pdfUrl"`
}

type purchaseOrder struct {
	purchaseOrderSummary
	Supplier struct {
		VmedisID int    `json:"vmedisId"`
		Name     string `json:"name"`
		Address  string `json:"address"`
		City     string `json:"city"`
		Phone    string `json:"phone"`
	} `json:"supplier"`
	Signer *struct {
		Name          string `json:"name"`
		LicenseNumber string `json:"licenseNumber"`
	} `json:"signer"`
	Items []struct {
		Position           int    `json:"position"`
		DrugVmedisCode     string `json:"drugVmedisCode"`
		DrugName           string `json:"drugName"`
		Quantity           string `json:"quantity"`
		ActiveIngredient   string `json:"activeIngredient,omitempty"`
		DosageFormStrength string `json:"dosageFormStrength,omitempty"`
		SmallestPackage    string `json:"smallestPackage,omitempty"`
		QuantityWords      string `json:"quantityWords,omitempty"`
		Note               string `json:"note,omitempty"`
	} `json:"items"`
}

type purchaseOrdersResult struct {
	mcpserver.List[purchaseOrderSummary]
	Period *mcpserver.Period `json:"period,omitempty"`
	Note   string            `json:"note,omitempty"`
}

type PurchaseInvoicesInput struct {
	InvoiceNumber string `json:"invoiceNumber,omitempty" jsonschema:"Open one invoice, with its lines and totals. The other filters are then ignored."`
	mcpserver.PeriodInput
	Query       string   `json:"query,omitempty" jsonschema:"Part of the invoice number, the supplier or a drug name; or an exact drug code."`
	Supplier    []string `json:"supplier,omitempty" jsonschema:"Suppliers: values from the result's filterOptions."`
	PaymentType []string `json:"paymentType,omitempty" jsonschema:"Payment types (Jenis): values from the result's filterOptions."`
	Account     []string `json:"account,omitempty" jsonschema:"Accounts (Akun): values from the result's filterOptions."`
	Operator    []string `json:"operator,omitempty" jsonschema:"Who entered it (Petugas): values from the result's filterOptions."`
	mcpserver.PageInput
}

type invoicesResult struct {
	mcpserver.List[map[string]string]
	Period        mcpserver.Period                 `json:"period"`
	Summary       []vmedis.Stat                    `json:"summary"`
	FilterOptions map[string][]vmedis.FilterOption `json:"filterOptions,omitempty"`
	LastUpdatedAt *time.Time                       `json:"lastUpdatedAt,omitempty"`
	Stale         bool                             `json:"stale,omitempty"`
	Note          string                           `json:"note"`
}

type invoiceResult struct {
	InvoiceNumber string                `json:"invoiceNumber"`
	Date          string                `json:"date,omitempty"`
	Details       map[string]string     `json:"details"`
	Lines         []map[string]string   `json:"lines"`
	Totals        []vmedis.LabeledValue `json:"totals"`
}

type SuppliersInput struct {
	View  string `json:"view,omitempty" jsonschema:"list: the suppliers (the default). purchase_totals: invoices and total bought per supplier in a period."`
	Query string `json:"query,omitempty" jsonschema:"For list: part of the supplier's name or code."`
	mcpserver.PeriodInput
	mcpserver.PageInput
}

type supplier struct {
	VmedisID          int        `json:"vmedisId"`
	Code              string     `json:"code"`
	Name              string     `json:"name"`
	Address           string     `json:"address,omitempty"`
	City              string     `json:"city,omitempty"`
	Phone             string     `json:"phone,omitempty"`
	MobilePhone       string     `json:"mobilePhone,omitempty"`
	BankAccountNumber string     `json:"bankAccountNumber,omitempty"`
	TaxNumber         string     `json:"taxNumber,omitempty"`
	Active            bool       `json:"active"`
	LeadTimeDays      int        `json:"leadTimeDays,omitempty"`
	Rating            float64    `json:"rating,omitempty"`
	UpdatedAt         *time.Time `json:"updatedAt,omitempty"`
}

type suppliersResult struct {
	View string `json:"view"`
	mcpserver.List[supplier]
	Omitted []mcpserver.Omission `json:"omitted,omitempty"`
	Note    string               `json:"note"`
}

type supplierTotalsResult struct {
	View string `json:"view"`
	mcpserver.List[map[string]string]
	Period mcpserver.Period `json:"period"`
	Totals []string         `json:"totals,omitempty"`
	Note   string           `json:"note"`
}

type InvoiceCalculatorsInput struct {
	Supplier string `json:"supplier,omitempty" jsonschema:"Part of the supplier's name. Default all."`
}

type invoiceCalculator struct {
	Supplier    string `json:"supplier"`
	ShouldRound bool   `json:"shouldRound"`
	Components  []struct {
		Name       string  `json:"name"`
		Multiplier float64 `json:"multiplier"`
	} `json:"components"`
}

type RejectedDrugsInput struct {
	ID int `json:"id,omitempty" jsonschema:"Open one record, with who recorded and resolved it. The other filters are then ignored."`
	mcpserver.PeriodInput
	Query         string   `json:"query,omitempty" jsonschema:"Part of the drug name or notes."`
	Resolutions   []string `json:"resolutions,omitempty" jsonschema:"Any of UNRESOLVED, ORDERED, STOCKED, SUBSTITUTED, WILL_NOT_STOCK."`
	CreatedBy     string   `json:"createdBy,omitempty" jsonschema:"Email of who recorded it."`
	ResolvedBy    string   `json:"resolvedBy,omitempty" jsonschema:"Email of who resolved it."`
	ResolvedFrom  string   `json:"resolvedFrom,omitempty" jsonschema:"Resolved on or after this date, YYYY-MM-DD."`
	ResolvedUntil string   `json:"resolvedUntil,omitempty" jsonschema:"Resolved on or before this date, YYYY-MM-DD."`
	mcpserver.PageInput
}

type rejectedDrugsResult struct {
	mcpserver.List[map[string]string]
	Period *mcpserver.Period `json:"period,omitempty"`
	Note   string            `json:"note,omitempty"`
}
