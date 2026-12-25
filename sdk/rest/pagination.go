// Package rest provides the chi + huma HTTP adapter, OpenAPI 3.1 contract
// wiring, unified pagination models, dot-separated Error Code i18n catalog,
// and extended RFC 9457 Problem Details error formatting for Forge services.
package rest

const (
	defaultPageNumber = 1
	defaultPageSize   = 20
	maxPageSize       = 200
)

// PageQuery defines standard snake_case pagination query parameters for list
// endpoints registered with huma.
type PageQuery struct {
	Page     int `query:"page" default:"1" minimum:"1" doc:"1-based page number"`
	PageSize int `query:"page_size" default:"20" minimum:"1" maximum:"200" doc:"Number of items per page"`
}

// Normalized returns safe (page, pageSize) values within allowed bounds.
func (q PageQuery) Normalized() (int, int) {
	page := q.Page
	if page < 1 {
		page = defaultPageNumber
	}
	size := q.PageSize
	if size < 1 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	return page, size
}

// Limit returns the SQL LIMIT value.
func (q PageQuery) Limit() int {
	_, size := q.Normalized()
	return size
}

// Offset returns the zero-based SQL OFFSET value.
func (q PageQuery) Offset() int {
	page, size := q.Normalized()
	return (page - 1) * size
}

// PageMeta carries pagination metadata matching ADR-0005.
type PageMeta struct {
	Number  int   `json:"number" doc:"Current 1-based page number"`
	Size    int   `json:"size" doc:"Requested page size"`
	Total   int64 `json:"total" doc:"Total matching items"`
	HasMore bool  `json:"has_more" doc:"Whether additional pages exist"`
}

// Page is the standard response body for paginated collection endpoints.
type Page[T any] struct {
	Items []T      `json:"items" doc:"Items on the current page"`
	Page  PageMeta `json:"page" doc:"Pagination metadata"`
}

// NewPage builds a Page[T] ensuring Items is serialized as [] rather than null.
func NewPage[T any](items []T, number, size int, total int64) Page[T] {
	if items == nil {
		items = []T{}
	}
	if number < 1 {
		number = defaultPageNumber
	}
	if size < 1 {
		size = defaultPageSize
	}
	if total < 0 {
		total = 0
	}
	return Page[T]{
		Items: items,
		Page: PageMeta{
			Number:  number,
			Size:    size,
			Total:   total,
			HasMore: int64(number)*int64(size) < total,
		},
	}
}
