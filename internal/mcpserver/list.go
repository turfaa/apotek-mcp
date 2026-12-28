package mcpserver

import (
	"encoding/json"
	"fmt"
)

// ListBudget is what a list's rows may take of a result (FR-14), leaving
// room for the rest of it: totals, period, notes. A variable for tests only.
var ListBudget = MaxResultChars - 4_000

// PageInput is the paging of a list tool's input (FR-14).
type PageInput struct {
	Page     int `json:"page,omitempty" jsonschema:"Page to return, from 1. Default 1."`
	PageSize int `json:"pageSize,omitempty" jsonschema:"Rows per page, 1 to 200. Default 50."`
}

// Resolve applies the defaults and checks the bounds.
func (p PageInput) Resolve() (page, pageSize int, err error) {
	page, pageSize = p.Page, p.PageSize
	if page == 0 {
		page = 1
	}
	if pageSize == 0 {
		pageSize = 50
	}
	if page < 1 || pageSize < 1 || pageSize > 200 {
		return 0, 0, UserError{Message: "page must be 1 or more, and pageSize 1 to 200."}
	}
	return page, pageSize, nil
}

// ResolveUpTo is Resolve for a backend that gives at most maxSize rows a
// page: a larger pageSize becomes maxSize. Such a backend shortens the page
// without an error, and paging by the size asked for would skip the rest.
func (p PageInput) ResolveUpTo(maxSize int) (page, pageSize int, err error) {
	page, pageSize, err = p.Resolve()
	return page, min(pageSize, maxSize), err
}

// List is a page of a list tool's result.
type List[T any] struct {
	Items    []T `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
	// NextPage is set when there are more rows after this page.
	NextPage int `json:"nextPage,omitempty"`
}

// PageOf takes one page of a whole list, for backends that return a whole
// period or a short fixed list at once.
func PageOf[T any](all []T, page, pageSize int) List[T] {
	start := min((page-1)*pageSize, len(all))
	end := min(start+pageSize, len(all))
	items := all[start:end]
	if items == nil {
		items = []T{}
	}
	return List[T]{Items: items, Total: len(all), Page: page, PageSize: pageSize}
}

// BackendPage is a page the backend cut itself.
func BackendPage[T any](items []T, total, page, pageSize int) List[T] {
	if items == nil {
		items = []T{}
	}
	return List[T]{Items: items, Total: total, Page: page, PageSize: pageSize}
}

// Fit shortens the page to budget characters of rows (FR-14), then sets
// NextPage. It returns a note to add to the result when it shortened.
func (l *List[T]) Fit(budget int) string {
	var note string
	var shortened bool
	l.Items, l.Page, l.PageSize, shortened = FitPage(l.Items, l.Page, l.PageSize, budget)
	if shortened {
		note = fmt.Sprintf("The page was shortened to %d rows to fit; continue with page %d and pageSize %d.", l.PageSize, l.Page+1, l.PageSize)
	}
	if l.Page*l.PageSize < l.Total {
		l.NextPage = l.Page + 1
	}
	return note
}

// FitPage shrinks a page whose rows don't fit in budget characters. It keeps
// the first n rows and reports the page and pageSize that start at the same
// row, so the next page still starts at the row after the last one shown.
// n divides the page's offset, which keeps that exact.
func FitPage[T any](items []T, page, pageSize, budget int) (_ []T, newPage, newPageSize int, shortened bool) {
	size, fit := 0, 0
	for _, it := range items {
		b, _ := json.Marshal(it)
		if size+len(b)+1 > budget {
			break
		}
		size += len(b) + 1
		fit++
	}
	if fit >= len(items) {
		return items, page, pageSize, false
	}
	offset := (page - 1) * pageSize
	n := max(fit, 1)
	for n > 1 && offset%n != 0 {
		n--
	}
	return items[:n], offset/n + 1, n, true
}
