package procurement

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

type employeeRefIn struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// GetPurchaseOrderOptions is get_purchase_order_options: what
// create_purchase_order needs.
func GetPurchaseOrderOptions(v *vmedis.Client) mcpserver.Tool {
	return mcpserver.ReadTool[struct{}]{
		Name:        "get_purchase_order_options",
		Title:       "Pilihan surat pesanan",
		Description: "The templates a purchase order letter (surat pesanan) can use, for create_purchase_order: id, name, which item fields they have (basic, or controlled drugs), and whether the pharmacist's signature is optional or must be wet.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, _ struct{}) (any, error) {
			var resp struct {
				Templates []struct {
					ID            string `json:"id"`
					Name          string `json:"name"`
					Description   string `json:"description"`
					ItemFields    string `json:"itemFields"`
					SignatureMode string `json:"signatureMode"`
				} `json:"templates"`
				Signer struct {
					Name string `json:"name"`
				} `json:"signer"`
			}
			if _, err := v.Get(ctx, caller, "/v1/procurements/purchase-orders/options", nil, &resp); err != nil {
				return nil, err
			}
			return map[string]any{"templates": resp.Templates, "pharmacistSigner": resp.Signer.Name}, nil
		},
	}.Tool()
}

type POItemInput struct {
	DrugCode        string `json:"drugCode,omitempty" jsonschema:"The drug's Vmedis code, from search_drugs. Leave empty for a drug not in Vmedis."`
	DrugName        string `json:"drugName" jsonschema:"The drug's name as it should appear on the letter."`
	Quantity        string `json:"quantity" jsonschema:"How many, with the unit, e.g. 10 box."`
	SmallestPackage string `json:"smallestPackage,omitempty" jsonschema:"The smallest package, for controlled-drug templates."`
	Note            string `json:"note,omitempty"`
}

type CreatePurchaseOrderInput struct {
	TemplateID       string        `json:"templateId" jsonschema:"From get_purchase_order_options."`
	SupplierVmedisID int           `json:"supplierVmedisId" jsonschema:"From get_suppliers."`
	CreatedByID      int64         `json:"createdByEmployeeId" jsonschema:"The employee making the letter, from get_employees."`
	PharmacistSigns  *bool         `json:"includePharmacistSignature,omitempty" jsonschema:"Print the pharmacist's signature. Default true."`
	Items            []POItemInput `json:"items" jsonschema:"1 to 100 items."`
	mcpserver.WriteInput
}

// CreatePurchaseOrder is create_purchase_order.
func CreatePurchaseOrder(w *vmedis.Writer, h *hris.Client, dashboardURL string) mcpserver.Tool {
	return mcpserver.WriteTool[CreatePurchaseOrderInput]{
		Name:  "create_purchase_order",
		Title: "Buat surat pesanan",
		Description: "Make a purchase order letter (surat pesanan) for a supplier, as on the dashboard's Buat Pesanan page. " +
			"Returns its number and pdfUrl, a dashboard link to the letter.",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in CreatePurchaseOrderInput) (any, error) {
			if in.TemplateID == "" || in.SupplierVmedisID <= 0 || len(in.Items) == 0 || len(in.Items) > 100 {
				return nil, mcpserver.UserError{Message: "Give templateId, supplierVmedisId and 1 to 100 items."}
			}
			for i, it := range in.Items {
				if strings.TrimSpace(it.DrugName) == "" || strings.TrimSpace(it.Quantity) == "" {
					return nil, mcpserver.UserError{Message: fmt.Sprintf("Item %d needs drugName and quantity.", i+1)}
				}
			}
			emp, err := hris.EmployeeByID(ctx, h, caller, in.CreatedByID)
			if err != nil {
				return nil, err
			}
			signs := in.PharmacistSigns == nil || *in.PharmacistSigns
			items := make([]map[string]any, len(in.Items))
			for i, it := range in.Items {
				items[i] = map[string]any{"drugName": it.DrugName, "quantity": it.Quantity}
				for k, v := range map[string]string{"drugVmedisCode": it.DrugCode, "smallestPackage": it.SmallestPackage, "note": it.Note} {
					if v != "" {
						items[i][k] = v
					}
				}
			}
			var resp struct {
				ID        int       `json:"id"`
				Number    string    `json:"number"`
				CreatedAt time.Time `json:"createdAt"`
				Replayed  bool      `json:"replayed"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/procurements/purchase-orders", nil, map[string]any{
				"idempotencyKey":             rand.Text(),
				"templateId":                 in.TemplateID,
				"supplierVmedisId":           in.SupplierVmedisID,
				"includePharmacistSignature": signs,
				"createdByEmployee":          employeeRefIn{ID: emp.ID, Name: emp.Name},
				"items":                      items,
			}, nil, &resp); err != nil {
				return nil, err
			}
			return map[string]any{"id": resp.ID, "number": resp.Number, "createdAt": resp.CreatedAt, "pdfUrl": purchaseOrderPDF(dashboardURL, resp.ID)}, nil
		},
	}.Tool()
}

type RefreshPOItemsInput struct {
	TemplateID string   `json:"templateId"`
	Codes      []string `json:"codes" jsonschema:"Vmedis drug codes, 1 to 100."`
	mcpserver.WriteInput
}

// RefreshPurchaseOrderItems is refresh_purchase_order_items.
func RefreshPurchaseOrderItems(w *vmedis.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[RefreshPOItemsInput]{
		Name:  "refresh_purchase_order_items",
		Title: "Perbarui detail obat surat pesanan",
		Description: "Fetch drugs' active ingredient, form and strength, units and class from Vmedis again, for purchase order letters, " +
			"and say whether each matches the template (controlled drugs need the controlled template). Use it before create_purchase_order when details are missing.",
		Live:       true,
		Idempotent: true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RefreshPOItemsInput) (any, error) {
			if in.TemplateID == "" || len(in.Codes) == 0 || len(in.Codes) > 100 {
				return nil, mcpserver.UserError{Message: "Give templateId and 1 to 100 codes."}
			}
			var resp struct {
				Items []struct {
					DrugVmedisCode     string   `json:"drugVmedisCode"`
					Found              bool     `json:"found"`
					ActiveIngredient   string   `json:"activeIngredient"`
					DosageFormStrength string   `json:"dosageFormStrength"`
					VmedisGolongan     string   `json:"vmedisGolongan"`
					ClassMatches       bool     `json:"classMatches"`
					MissingInVmedis    []string `json:"missingInVmedis"`
					Units              []struct {
						Unit                   string  `json:"unit"`
						ParentUnit             string  `json:"parentUnit"`
						ConversionToParentUnit float64 `json:"conversionToParentUnit"`
					} `json:"units"`
				} `json:"items"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/procurements/purchase-orders/item-details/refresh", nil,
				map[string]any{"templateId": in.TemplateID, "codes": in.Codes}, nil, &resp); err != nil {
				return nil, err
			}
			return resp, nil
		},
	}.Tool()
}

type rejectedDrug struct {
	ID              int        `json:"id"`
	DrugName        string     `json:"drugName"`
	Resolution      string     `json:"resolution"`
	ResolutionNotes string     `json:"resolutionNotes,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	ResolvedAt      *time.Time `json:"resolvedAt,omitempty"`
	CreatedBy       string     `json:"createdBy,omitempty"`
	ResolvedBy      string     `json:"resolvedBy,omitempty"`
}

type RecordRejectedDrugInput struct {
	DrugName string `json:"drugName" jsonschema:"The drug the customer asked for."`
	mcpserver.WriteInput
}

// RecordRejectedDrug is record_rejected_drug.
func RecordRejectedDrug(w *vmedis.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[RecordRejectedDrugInput]{
		Name:        "record_rejected_drug",
		Title:       "Catat obat tertolak",
		Description: "Record a drug a customer asked for that the pharmacy couldn't sell (obat tertolak).",
		Handle: func(ctx context.Context, caller mcpserver.Caller, in RecordRejectedDrugInput) (any, error) {
			if strings.TrimSpace(in.DrugName) == "" {
				return nil, mcpserver.UserError{Message: "Give drugName."}
			}
			var resp struct {
				RejectedDrug rejectedDrug `json:"rejectedDrug"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v2/rejected-drugs", nil, map[string]any{"drugName": in.DrugName}, nil, &resp); err != nil {
				return nil, err
			}
			return resp.RejectedDrug, nil
		},
	}.Tool()
}

type UpdateRejectedDrugInput struct {
	ID              int     `json:"id"`
	DrugName        *string `json:"drugName,omitempty"`
	Resolution      *string `json:"resolution,omitempty" jsonschema:"UNRESOLVED, ORDERED, STOCKED, SUBSTITUTED or WILL_NOT_STOCK."`
	ResolutionNotes *string `json:"resolutionNotes,omitempty"`
	mcpserver.WriteInput
}

// UpdateRejectedDrug is update_rejected_drug.
func UpdateRejectedDrug(w *vmedis.Writer) mcpserver.Tool {
	return mcpserver.WriteTool[UpdateRejectedDrugInput]{
		Name:        "update_rejected_drug",
		Title:       "Ubah obat tertolak",
		Description: "Change a rejected drug's name, or resolve it: what was done (ordered, stocked, substituted, won't stock) and a note.",
		Idempotent:  true,
		Handle: func(ctx context.Context, caller mcpserver.Caller, in UpdateRejectedDrugInput) (any, error) {
			body := map[string]any{}
			if in.DrugName != nil {
				body["drugName"] = *in.DrugName
			}
			if in.Resolution != nil {
				if !slices.Contains(resolutions, *in.Resolution) {
					return nil, mcpserver.UserError{Message: "resolution must be one of " + strings.Join(resolutions, ", ") + "."}
				}
				body["resolution"] = *in.Resolution
			}
			if in.ResolutionNotes != nil {
				body["resolutionNotes"] = *in.ResolutionNotes
			}
			if in.ID <= 0 || len(body) == 0 {
				return nil, mcpserver.UserError{Message: "Give id and at least one of drugName, resolution, resolutionNotes."}
			}
			var resp struct {
				RejectedDrug rejectedDrug `json:"rejectedDrug"`
			}
			if _, err := w.Send(ctx, caller, http.MethodPatch, "/v2/rejected-drugs/"+strconv.Itoa(in.ID), nil, body, nil, &resp); err != nil {
				return nil, err
			}
			return resp.RejectedDrug, nil
		},
	}.Tool()
}

type CancelPurchaseOrderInput struct {
	ID            int    `json:"id" jsonschema:"The letter's id, from find_purchase_orders."`
	Reason        string `json:"reason" jsonschema:"Why it is cancelled; printed on the record."`
	CancelledByID int64  `json:"cancelledByEmployeeId" jsonschema:"The employee cancelling it, from get_employees."`
}

// CancelPurchaseOrder is cancel_purchase_order: needs approval.
func CancelPurchaseOrder(t *approval.Tools, w *vmedis.Writer, h *hris.Client) mcpserver.Tool {
	return approval.Add(t, approval.Action[CancelPurchaseOrderInput]{
		Name:        "cancel_purchase_order",
		Title:       "Batalkan surat pesanan",
		Description: "Cancel a purchase order letter (surat pesanan).",
		Check: func(ctx context.Context, caller mcpserver.Caller, in CancelPurchaseOrderInput) (approval.Check, error) {
			if in.ID <= 0 || strings.TrimSpace(in.Reason) == "" {
				return approval.Check{}, mcpserver.UserError{Message: "Give id and reason."}
			}
			var po purchaseOrderSummary
			if _, err := w.Get(ctx, caller, "/v1/procurements/purchase-orders/"+strconv.Itoa(in.ID), nil, &po); err != nil {
				return approval.Check{}, err
			}
			if po.Status != "active" {
				return approval.Check{}, mcpserver.UserError{Message: "Surat pesanan " + po.Number + " is already cancelled."}
			}
			emp, err := hris.EmployeeByID(ctx, h, caller, in.CancelledByID)
			if err != nil {
				return approval.Check{}, err
			}
			return approval.Check{
				Details: approval.Details{
					Title:        "Batalkan surat pesanan " + po.Number,
					ApproveLabel: "Setujui pembatalan",
					Fields: []approval.Field{
						{Label: "Nomor", Value: po.Number},
						{Label: "Supplier", Value: po.Supplier.Name},
						{Label: "Template", Value: po.TemplateName},
						{Label: "Jumlah item", Value: strconv.Itoa(po.ItemCount)},
						{Label: "Dibuat", Value: po.CreatedAt.In(mcpserver.Jakarta).Format("2 Jan 2006 15:04") + " oleh " + po.CreatedByEmployee.Name},
						{Label: "Dibatalkan oleh", Value: emp.Name},
						{Label: "Alasan", Value: in.Reason, FromAssistant: true},
					},
				},
				Summary: map[string]any{"number": po.Number, "supplier": po.Supplier.Name},
			}, nil
		},
		Execute: func(ctx context.Context, caller mcpserver.Caller, in CancelPurchaseOrderInput, _ string) (approval.Outcome, error) {
			emp, err := hris.EmployeeByID(ctx, h, caller, in.CancelledByID)
			if err != nil {
				return approval.Outcome{}, err
			}
			var po purchaseOrderSummary
			if _, err := w.Send(ctx, caller, http.MethodPost, "/v1/procurements/purchase-orders/"+strconv.Itoa(in.ID)+"/cancel", nil,
				map[string]any{"reason": in.Reason, "cancelledByEmployee": employeeRefIn{ID: emp.ID, Name: emp.Name}}, nil, &po); err != nil {
				return approval.Outcome{}, err
			}
			return approval.Outcome{Message: "Surat pesanan " + po.Number + " dibatalkan.", Result: map[string]any{"number": po.Number, "status": po.Status}}, nil
		},
	})
}
