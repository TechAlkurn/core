// Package paginate pages a GORM query from an HTTP request, with the same call
// chain and JSON shape as github.com/morkid/paginate:
//
//	items := []*model.User{}
//	page := paginate.New().With(stmt).Request(c.Request).Response(&items)
//
// Recognised request parameters (GET query string or POST JSON body):
//
//	page     zero-based page number (Config.PageStart shifts it)
//	size     rows per page (Config.DefaultSize when empty, capped by Config.MaxSize);
//	         SizeAll (-1) returns every row on one page
//	sort     comma-separated columns, "-col" for descending
//	order    "desc" makes every sort column without a "-" descending
//	filters  JSON filter array, see filter.go
//
// Unlike morkid/paginate, columns must be plain identifiers and operators come
// from a fixed list, so a crafted sort or filter cannot inject SQL. A request
// with an invalid filter returns an empty page with RawError set instead of
// running the query unfiltered.
package paginate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// SizeAll as the size parameter returns every matching row on a single page
// (no LIMIT), or at most Config.MaxSize rows when that is set.
const SizeAll int64 = -1

// Config customises a Pagination. The zero value is ready to use.
type Config struct {
	DefaultSize int64 // rows per page when the request has none; 10 when 0
	MaxSize     int64 // upper bound on size; 0 means no bound
	PageStart   int64 // number of the first page; 0 by default
	// Operator joins two filters that have no operator between them; "OR" when empty.
	Operator string
	// SmartSearchEnabled turns spaces in a LIKE value into "%" wildcards.
	SmartSearchEnabled bool
	// LikeAsIlikeDisabled makes LIKE case-sensitive (no LOWER() wrapping).
	LikeAsIlikeDisabled bool
	// ErrorEnabled copies query errors into Page.Error / Page.ErrorMessage.
	ErrorEnabled bool
}

// Page is the paginated result. Its JSON matches morkid/paginate.Page.
type Page struct {
	Items        any    `json:"items"`
	Page         int64  `json:"page"`
	Size         int64  `json:"size"`
	MaxPage      int64  `json:"max_page"`
	TotalPages   int64  `json:"total_pages"`
	Total        int64  `json:"total"`
	Last         bool   `json:"last"`
	First        bool   `json:"first"`
	Visible      int64  `json:"visible"`
	Error        bool   `json:"error,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	RawError     error  `json:"-"`
}

// Request holds the paging parameters. Pass one to Request() directly when
// the parameters do not come from an HTTP request.
type Request struct {
	Page    int64  `json:"page"`
	Size    int64  `json:"size"`
	Sort    string `json:"sort"`
	Order   string `json:"order"`
	Filters any    `json:"filters"` // JSON string or decoded []any
}

// Pagination is the entry point of the call chain.
type Pagination struct {
	config Config
}

// New returns a Pagination. An optional *Config or Config overrides the defaults.
func New(params ...any) *Pagination {
	p := &Pagination{}
	for _, param := range params {
		switch c := param.(type) {
		case *Config:
			if c != nil {
				p.config = *c
			}
		case Config:
			p.config = c
		}
	}
	if p.config.DefaultSize <= 0 {
		p.config.DefaultSize = 10
	}
	if p.config.PageStart < 0 {
		p.config.PageStart = 0
	}
	if p.config.Operator == "" {
		p.config.Operator = "OR"
	}
	return p
}

// With sets the query to paginate. Its WHERE, JOIN, ORDER and Preload clauses
// are kept; Response wraps it as a subquery.
func (p *Pagination) With(stmt *gorm.DB) *RequestContext {
	return &RequestContext{config: p.config, stmt: stmt}
}

// RequestContext is returned by With.
type RequestContext struct {
	config Config
	stmt   *gorm.DB
}

// Request reads the paging parameters from req, which may be an *http.Request,
// http.Request, *Request, Request, url.Values or a raw query string.
func (r *RequestContext) Request(req any) *ResponseContext {
	return &ResponseContext{config: r.config, stmt: r.stmt, req: parseRequest(req)}
}

// ResponseContext is returned by Request.
type ResponseContext struct {
	config Config
	stmt   *gorm.DB
	req    Request
}

// Response runs the count and the page query, scanning rows into res (a
// pointer to a slice), and returns the Page with Items set to res.
func (r *ResponseContext) Response(res any) Page {
	page := Page{Items: res}
	q, err := r.build()
	page.Page, page.Size = q.page, q.size
	if err != nil {
		return r.fail(page, err)
	}

	base := r.stmt.Session(&gorm.Session{NewDB: true}).Unscoped().Table("(?) AS s", r.stmt)
	if q.where != "" {
		base = base.Where(q.where, q.args...)
	}

	if err := base.Session(&gorm.Session{}).Count(&page.Total).Error; err != nil {
		return r.fail(page, err)
	}

	find := base.Session(&gorm.Session{})
	if !q.all {
		find = find.Limit(int(q.size)).Offset(int(q.offset))
	}
	for name, args := range r.stmt.Statement.Preloads {
		find = find.Preload(name, args...)
	}
	for _, s := range q.sorts {
		find = find.Order(s)
	}
	rs := find.Find(res)
	if rs.Error != nil {
		return r.fail(page, rs.Error)
	}

	page.Visible = rs.RowsAffected
	switch {
	case q.all && page.Total > 0:
		page.TotalPages = 1
	case !q.all:
		page.TotalPages = (page.Total + q.size - 1) / q.size
	}
	page.MaxPage = r.config.PageStart
	if page.TotalPages > 0 {
		page.MaxPage = page.TotalPages - 1 + r.config.PageStart
	}
	page.First = q.offset < 1
	page.Last = page.Page >= page.MaxPage
	return page
}

func (r *ResponseContext) fail(page Page, err error) Page {
	page.RawError = err
	page.MaxPage = r.config.PageStart
	page.First = page.Page <= r.config.PageStart
	page.Last = true
	if r.config.ErrorEnabled {
		page.Error = true
		page.ErrorMessage = err.Error()
	}
	return page
}

type builtQuery struct {
	page, size, offset int64
	all                bool // SizeAll: no LIMIT / OFFSET
	sorts              []string
	where              string
	args               []any
}

// build turns the request into page/offset, quoted ORDER BY terms and a WHERE clause.
func (r *ResponseContext) build() (builtQuery, error) {
	q := builtQuery{size: r.req.Size, page: r.req.Page}
	switch {
	case q.size == SizeAll && r.config.MaxSize > 0:
		q.size = r.config.MaxSize // "all" never exceeds the configured cap
		q.page = r.config.PageStart
	case q.size == SizeAll:
		q.all = true
		q.page = r.config.PageStart
	case q.size <= 0:
		q.size = r.config.DefaultSize
	}
	if r.config.MaxSize > 0 && q.size > r.config.MaxSize {
		q.size = r.config.MaxSize
	}
	if q.page < r.config.PageStart {
		q.page = r.config.PageStart
	}
	if !q.all {
		q.offset = (q.page - r.config.PageStart) * q.size
	}

	desc := strings.EqualFold(r.req.Order, "desc")
	for _, col := range strings.Split(r.req.Sort, ",") {
		col = strings.TrimSpace(col)
		dir := "ASC"
		if desc {
			dir = "DESC"
		}
		if strings.HasPrefix(col, "-") {
			col, dir = col[1:], "DESC"
		}
		if col == "" {
			continue
		}
		name, err := r.column(col)
		if err != nil {
			return q, err
		}
		q.sorts = append(q.sorts, name+" "+dir)
	}

	where, args, err := buildFilters(r.req.Filters, r)
	if err != nil {
		return q, err
	}
	q.where, q.args = where, args
	return q, nil
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)

// column validates a sort/filter column and returns it quoted. "rel.col"
// becomes "Rel__col", the alias GORM gives joined columns.
func (r *ResponseContext) column(col string) (string, error) {
	if !identifier.MatchString(col) {
		return "", fmt.Errorf("paginate: invalid column %q", col)
	}
	if parts := strings.SplitN(col, ".", 2); len(parts) == 2 {
		col = toCamel(parts[0]) + "__" + strings.ReplaceAll(parts[1], ".", "__")
	}
	if r.stmt != nil && r.stmt.Statement != nil {
		return r.stmt.Statement.Quote(col), nil
	}
	return col, nil
}

func (r *ResponseContext) dialect() string {
	if r.stmt != nil && r.stmt.Dialector != nil {
		return r.stmt.Dialector.Name()
	}
	return ""
}

func toCamel(s string) string {
	var b strings.Builder
	up := true
	for _, c := range s {
		if c == '_' {
			up = true
			continue
		}
		if up {
			b.WriteString(strings.ToUpper(string(c)))
			up = false
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

func parseRequest(req any) Request {
	switch v := req.(type) {
	case *Request:
		if v != nil {
			return *v
		}
	case Request:
		return v
	case *http.Request:
		if v != nil {
			return parseHTTP(v)
		}
	case http.Request:
		return parseHTTP(&v)
	case url.Values:
		return parseValues(v)
	case string:
		values, _ := url.ParseQuery(strings.TrimPrefix(v, "?"))
		return parseValues(values)
	}
	return Request{}
}

func parseHTTP(r *http.Request) Request {
	if strings.EqualFold(r.Method, http.MethodPost) && r.Body != nil {
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		var out Request
		if err == nil && json.Unmarshal(body, &out) == nil {
			return out
		}
		return Request{}
	}
	if r.URL == nil {
		return Request{}
	}
	return parseValues(r.URL.Query())
}

func parseValues(v url.Values) Request {
	out := Request{Sort: v.Get("sort"), Order: v.Get("order")}
	out.Page, _ = strconv.ParseInt(v.Get("page"), 10, 64)
	out.Size, _ = strconv.ParseInt(v.Get("size"), 10, 64)
	if f := v.Get("filters"); f != "" {
		out.Filters = f
	}
	return out
}

var errFilter = errors.New("paginate: invalid filters")
