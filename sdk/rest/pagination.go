// Package rest 为 Forge 服务提供 chi + huma HTTP 适配层、OpenAPI 3.1 契约接入、
// 统一分页请求与响应模型、点分错误码（Error Code）国际化词典，以及扩展 RFC 9457 Problem Details 错误输出。
package rest

const (
	defaultPageNumber = 1
	defaultPageSize   = 20
	maxPageSize       = 200 // 单页上限，防止单次列表查询拉取过多数据压垮数据库
)

// PageQuery 定义 huma 列表接口共用的标准 snake_case 分页查询参数。
// 业务接口输入结构体只需匿名嵌入（embed）rest.PageQuery 即可自动获得 page / page_size 参数与校验规则。
type PageQuery struct {
	Page     int `query:"page" default:"1" minimum:"1" doc:"1-based page number"`
	PageSize int `query:"page_size" default:"20" minimum:"1" maximum:"200" doc:"Number of items per page"`
}

// Normalized 将页码与每页条数钳制在安全范围内，返回规范化后的 (page, pageSize)。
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

// Limit 返回用于 SQL 查询的 LIMIT 值。
func (q PageQuery) Limit() int {
	_, size := q.Normalized()
	return size
}

// Offset 返回从 0 开始计算的 SQL OFFSET 值。
func (q PageQuery) Offset() int {
	page, size := q.Normalized()
	return (page - 1) * size
}

// PageMeta 承载符合 ADR-0005 契约的分页元信息。
type PageMeta struct {
	Number  int   `json:"number" doc:"Current 1-based page number"`
	Size    int   `json:"size" doc:"Requested page size"`
	Total   int64 `json:"total" doc:"Total matching items"`
	HasMore bool  `json:"has_more" doc:"Whether additional pages exist"`
}

// Page 是所有分页列表接口的统一泛型响应体（直接返回 {items, page}，不再外包一层 data 信封）。
type Page[T any] struct {
	Items []T      `json:"items" doc:"Items on the current page"`
	Page  PageMeta `json:"page" doc:"Pagination metadata"`
}

// NewPage 构造分页响应体 Page[T]。
// 关键细节：在 Go 中 nil 切片会被 JSON 序列化为 null，这里特意将 nil 替换为空切片 []T{}，
// 确保前端始终收到 [] 数组而不会遇到空指针异常。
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
