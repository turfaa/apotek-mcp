package drug

// SearchDrugsInput is the input of search_drugs.
type SearchDrugsInput struct {
	Query    string   `json:"query,omitempty" jsonschema:"Part of the drug's name or Vmedis code, ignoring case."`
	Codes    []string `json:"codes,omitempty" jsonschema:"Exact Vmedis drug codes."`
	Stock    string   `json:"stock,omitempty" jsonschema:"out: no stock left. below_minimum: below its minimum stock (compared in the smallest unit). Leave out for any stock."`
	Page     int      `json:"page,omitempty" jsonschema:"Page to return, from 1. Default 1."`
	PageSize int      `json:"pageSize,omitempty" jsonschema:"Drugs per page, 1 to 200. Default 50."`
}

// Stocks are passed on as vmedis-proxy-api gives them: "<quantity> <unit>",
// e.g. "10 TABLET" (its OpenAPI Stock schema). The unit can be empty.
type drugUnit struct {
	Unit                   string  `json:"unit"`
	ParentUnit             string  `json:"parentUnit,omitempty"`
	ConversionToParentUnit float64 `json:"conversionToParentUnit,omitempty"`
	// UnitOrder: the smallest unit has the lowest order.
	UnitOrder  int     `json:"unitOrder"`
	PriceOne   float64 `json:"priceOne"`
	PriceTwo   float64 `json:"priceTwo"`
	PriceThree float64 `json:"priceThree"`
}

type drug struct {
	VmedisCode         string     `json:"vmedisCode"`
	KFACode            string     `json:"kfaCode,omitempty"`
	Name               string     `json:"name"`
	Manufacturer       string     `json:"manufacturer,omitempty"`
	Supplier           string     `json:"supplier,omitempty"`
	MinimumStock       string     `json:"minimumStock,omitempty"`
	Stocks             []string   `json:"stocks"`
	Units              []drugUnit `json:"units"`
	StockUnconvertible bool       `json:"stockUnconvertible,omitempty"`
}

type searchDrugsResult struct {
	Drugs    []drug `json:"drugs"`
	Total    int64  `json:"total"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
	// NextPage is set when there are more drugs after this page.
	NextPage int    `json:"nextPage,omitempty"`
	Note     string `json:"note"`
}
