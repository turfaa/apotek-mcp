package vmedis

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Drug is a drug as vmedis-proxy-api's v1 API gives it, with only the
// fields tools return. Stocks are "<quantity> <unit>", e.g. "10 TABLET"
// (its OpenAPI Stock schema); the unit can be empty.
type Drug struct {
	VmedisCode         string     `json:"vmedisCode"`
	KFACode            string     `json:"kfaCode,omitempty"`
	Name               string     `json:"name"`
	Manufacturer       string     `json:"manufacturer,omitempty"`
	Supplier           string     `json:"supplier,omitempty"`
	MinimumStock       string     `json:"minimumStock,omitempty"`
	Stocks             []string   `json:"stocks"`
	Units              []DrugUnit `json:"units"`
	StockUnconvertible bool       `json:"stockUnconvertible,omitempty"`
}

type DrugUnit struct {
	Unit                   string  `json:"unit"`
	ParentUnit             string  `json:"parentUnit,omitempty"`
	ConversionToParentUnit float64 `json:"conversionToParentUnit,omitempty"`
	// UnitOrder: the smallest unit has the lowest order.
	UnitOrder  int     `json:"unitOrder"`
	PriceOne   float64 `json:"priceOne"`
	PriceTwo   float64 `json:"priceTwo"`
	PriceThree float64 `json:"priceThree"`
}

// DrugBrief is a drug in lists about something else (sales, opnames,
// recommendations): who it is and how much is left, without units and prices.
type DrugBrief struct {
	VmedisCode   string   `json:"vmedisCode"`
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer,omitempty"`
	MinimumStock string   `json:"minimumStock,omitempty"`
	Stocks       []string `json:"stocks"`
}

func (d Drug) Brief() DrugBrief {
	stocks := d.Stocks
	if stocks == nil {
		stocks = []string{}
	}
	return DrugBrief{VmedisCode: d.VmedisCode, Name: d.Name, Manufacturer: d.Manufacturer, MinimumStock: d.MinimumStock, Stocks: stocks}
}

// The v2 API's display shapes (vmedis-proxy-api's cui package): text made
// for the dashboard. Tools turn them into named fields by header or label,
// and fail closed when a header or label isn't the one checked: a renamed or
// new column could hold a patient's name.

type Table struct {
	Header []string   `json:"header"`
	Rows   []TableRow `json:"rows"`
	Footer []string   `json:"footer"`
}

type TableRow struct {
	ID      string   `json:"id"`
	Columns []string `json:"columns"`
	// Badges mark the row, e.g. "Retur Rp 12.000" on a returned invoice.
	Badges []Badge `json:"badges"`
}

type Badge struct {
	Label string `json:"label"`
}

// BadgeLabels are the row's badges as one text, empty when none.
func (r TableRow) BadgeLabels() string {
	labels := make([]string, len(r.Badges))
	for i, b := range r.Badges {
		labels[i] = b.Label
	}
	return strings.Join(labels, ", ")
}

type LabeledValue struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Stat struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Sub   string `json:"sub,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Filter struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Options []Option `json:"options"`
}

type Pagination struct {
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
	Total    int `json:"total"`
}

// FilteredList is a v2 list page: summary, table, filters and paging.
type FilteredList struct {
	Summary       []Stat     `json:"summary"`
	Table         Table      `json:"table"`
	Filters       []Filter   `json:"filters"`
	Pagination    Pagination `json:"pagination"`
	LastUpdatedAt *time.Time `json:"lastUpdatedAt"`
	Stale         bool       `json:"stale"`
	// CoveredSince is the first date some of the list's data exists for.
	CoveredSince string `json:"coveredSince"`
}

// Record is one v2 item (an invoice): labelled values, a table of lines and
// totals.
type Record struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Date   string         `json:"date"`
	Meta   []LabeledValue `json:"meta"`
	Items  *Table         `json:"items"`
	Totals []LabeledValue `json:"totals"`
	// Links point to related records, e.g. a return's sale.
	Links []Link `json:"links"`
	// Returns are a sale invoice's returns, oldest first.
	Returns []RecordSection `json:"returns"`
}

// RecordSection is a record shown inside another: a return in its invoice.
type RecordSection struct {
	ID     string         `json:"id"`
	Meta   []LabeledValue `json:"meta"`
	Items  *Table         `json:"items"`
	Totals []LabeledValue `json:"totals"`
}

// Link points to another record: Kind is "sale-invoice" or "sale-return".
type Link struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Column names one header or label and the key it becomes.
type Column struct {
	Header string
	Key    string
	// Patient marks a patient's name: left out unless asked for (FR-17).
	Patient bool
	// Secret marks a column never returned, such as a Vmedis session token.
	Secret bool
	// Optional marks a column a table may leave out, such as one the proxy
	// is about to add: the table is read with or without it.
	Optional bool
}

func (c Column) hidden(patients bool) bool { return c.Secret || c.Patient && !patients }

// Columns is every header a table may have, as checked.
type Columns []Column

func (cs Columns) find(header string) (Column, bool) {
	for _, c := range cs {
		if c.Header == header {
			return c, true
		}
	}
	return Column{}, false
}

func formatChanged(what string) error {
	return fmt.Errorf("vmedis-proxy-api display format changed: %s: %w", what, mcpserver.UserError{
		Message: "The inventory service (vmedis-proxy-api) changed how it shows this data, so nothing is shown rather than a guess. Tell the developer.",
	})
}

// Records turns the table's rows into fields named by cs. The header must
// be exactly cs, in any order, less any Optional columns. idKey, if set, gets each row's ID. Patient
// columns are left out unless patients is true.
func (t Table) Records(cs Columns, idKey string, patients bool) ([]map[string]string, error) {
	if len(t.Rows) == 0 && len(t.Header) == 0 {
		return []map[string]string{}, nil
	}
	cols := make([]Column, len(t.Header))
	for i, h := range t.Header {
		c, ok := cs.find(h)
		if !ok || slices.Index(t.Header, h) != i {
			return nil, formatChanged(fmt.Sprintf("header %q", t.Header))
		}
		cols[i] = c
	}
	for _, c := range cs {
		if !c.Optional && !slices.Contains(t.Header, c.Header) {
			return nil, formatChanged(fmt.Sprintf("header %q", t.Header))
		}
	}
	out := make([]map[string]string, 0, len(t.Rows))
	for _, r := range t.Rows {
		if len(r.Columns) != len(cols) {
			return nil, formatChanged("a row's columns don't match the header")
		}
		m := make(map[string]string, len(cols)+1)
		if idKey != "" {
			m[idKey] = r.ID
		}
		for i, c := range cols {
			if c.hidden(patients) {
				continue
			}
			m[c.Key] = strings.TrimSpace(r.Columns[i])
		}
		out = append(out, m)
	}
	return out, nil
}

// Fields reads a two-column table of label and value (a v2 detail), whose
// labels must all be in cs.
func (t Table) Fields(cs Columns, patients bool) (map[string]string, error) {
	m := make(map[string]string, len(t.Rows))
	for _, r := range t.Rows {
		if len(r.Columns) != 2 {
			return nil, formatChanged("a detail row doesn't have a label and a value")
		}
		c, ok := cs.find(r.Columns[0])
		if !ok {
			return nil, formatChanged(fmt.Sprintf("label %q", r.Columns[0]))
		}
		if c.hidden(patients) {
			continue
		}
		m[c.Key] = strings.TrimSpace(r.Columns[1])
	}
	return m, nil
}

// Values reads labelled values (a Record's meta), whose labels must all be
// in cs.
func Values(vs []LabeledValue, cs Columns, patients bool) (map[string]string, error) {
	m := make(map[string]string, len(vs))
	for _, v := range vs {
		c, ok := cs.find(v.Label)
		if !ok {
			return nil, formatChanged(fmt.Sprintf("label %q", v.Label))
		}
		if c.hidden(patients) {
			continue
		}
		m[c.Key] = strings.TrimSpace(v.Value)
	}
	return m, nil
}

// PatientOmission is the note for patient names left out (FR-17).
func PatientOmission(patients bool, fields ...string) []mcpserver.Omission {
	if patients {
		return nil
	}
	return []mcpserver.Omission{{Fields: fields, Reason: "Patient names are left out unless the call sets includePatientNames."}}
}

// FilterOption is a value a list can be filtered by. Label says what it
// means, when the value itself doesn't.
type FilterOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// FilterOptions are a v2 list's filters as id → the values it takes.
func FilterOptions(fs []Filter) map[string][]FilterOption {
	if len(fs) == 0 {
		return nil
	}
	out := make(map[string][]FilterOption, len(fs))
	for _, f := range fs {
		vals := make([]FilterOption, len(f.Options))
		for i, o := range f.Options {
			vals[i].Value = o.Value
			if o.Label != o.Value {
				vals[i].Label = o.Label
			}
		}
		out[f.ID] = vals
	}
	return out
}

// FilterOptionsSize is about how many characters the options take.
func FilterOptionsSize(m map[string][]FilterOption) int {
	n := 0
	for k, vs := range m {
		n += len(k) + 4
		for _, v := range vs {
			n += len(v.Value) + len(`{"value":""},`)
			if v.Label != "" {
				n += len(v.Label) + len(`,"label":""`)
			}
		}
	}
	return n
}
