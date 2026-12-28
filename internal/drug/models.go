package drug

import (
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

// SearchDrugsInput is the input of search_drugs.
type SearchDrugsInput struct {
	Query    string   `json:"query,omitempty" jsonschema:"Part of the drug's name or Vmedis code, ignoring case."`
	Codes    []string `json:"codes,omitempty" jsonschema:"Exact Vmedis drug codes."`
	Stock    string   `json:"stock,omitempty" jsonschema:"out: no stock left. below_minimum: below its minimum stock (compared in the smallest unit). Leave out for any stock."`
	Page     int      `json:"page,omitempty" jsonschema:"Page to return, from 1. Default 1."`
	PageSize int      `json:"pageSize,omitempty" jsonschema:"Drugs per page, 1 to 200. Default 50."`
}

type searchDrugsResult struct {
	Drugs    []vmedis.Drug `json:"drugs"`
	Total    int64         `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
	// NotFoundCodes are the codes asked for that no listed drug has.
	NotFoundCodes []string `json:"notFoundCodes,omitempty"`
	// NextPage is set when there are more drugs after this page.
	NextPage int    `json:"nextPage,omitempty"`
	Note     string `json:"note"`
}

// DrugHistoryInput is the input of get_drug_history.
type DrugHistoryInput struct {
	Code  string `json:"code" jsonschema:"The drug's exact Vmedis code (from search_drugs)."`
	Kind  string `json:"kind,omitempty" jsonschema:"sales, purchases, or both (the default)."`
	Limit int    `json:"limit,omitempty" jsonschema:"How many of the most recent of each, 1 to 50. Default 10."`
}

type drugHistoryResult struct {
	Code      string              `json:"code"`
	Sales     []map[string]string `json:"sales,omitempty"`
	Purchases []map[string]string `json:"purchases,omitempty"`
	Note      string              `json:"note"`
}

// StockOpnamesInput is the input of get_stock_opnames.
type StockOpnamesInput struct {
	View string `json:"view,omitempty" jsonschema:"lines: every counted batch (the default). by_drug: one row per drug and day, batches inside. summary: one row per drug over the whole period. to_count: drugs to count next (uses date and mode, not the period)."`
	mcpserver.PeriodInput
	Mode string `json:"mode,omitempty" jsonschema:"For to_count only. sales-based (the default): drugs sold on date. conservative: also drugs that weren't sold."`
	Date string `json:"date,omitempty" jsonschema:"For to_count only: the day, YYYY-MM-DD. Default today."`
	mcpserver.PageInput
}

// Stock opname rows as vmedis-proxy-api gives them. Differences are real
// quantity minus Vmedis' quantity; hppDifference is at cost, and
// salePriceDifference at selling price.
type stockOpname struct {
	VmedisID            string  `json:"vmedisId"`
	Date                string  `json:"date"`
	DrugCode            string  `json:"drugCode"`
	DrugName            string  `json:"drugName"`
	BatchCode           string  `json:"batchCode"`
	Unit                string  `json:"unit"`
	InitialQuantity     float64 `json:"initialQuantity"`
	RealQuantity        float64 `json:"realQuantity"`
	QuantityDifference  float64 `json:"quantityDifference"`
	HppDifference       float64 `json:"hppDifference"`
	SalePriceDifference float64 `json:"salePriceDifference"`
	Notes               string  `json:"notes,omitempty"`
}

type stockChange struct {
	BatchCode       string  `json:"batchCode"`
	InitialQuantity float64 `json:"initialQuantity"`
	RealQuantity    float64 `json:"realQuantity"`
}

type compactedOpname struct {
	Date                string        `json:"date,omitempty"`
	DrugCode            string        `json:"drugCode"`
	DrugName            string        `json:"drugName"`
	Unit                string        `json:"unit"`
	Changes             []stockChange `json:"changes"`
	QuantityDifference  float64       `json:"quantityDifference"`
	HppDifference       float64       `json:"hppDifference"`
	SalePriceDifference float64       `json:"salePriceDifference"`
}

type stockOpnamesResult[T any] struct {
	View string `json:"view"`
	mcpserver.List[T]
	Period *mcpserver.Period `json:"period,omitempty"`
	Date   string            `json:"date,omitempty"`
	Note   string            `json:"note"`
}
