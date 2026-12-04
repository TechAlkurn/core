package activerecord

import (
	"errors"
	"maps"
	"regexp"
	"strings"

	"github.com/TechAlkurn/core/action"
	"github.com/TechAlkurn/core/components/paginate"
	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/lib"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrRecordNotFound is returned by View and Del when the request carries no
// usable filter. Same text as the application's enum.RecordNotFound.
var ErrRecordNotFound = errors.New("Record not found")

// errNoFilter: the request carried no usable filter (Args was empty).
var errNoFilter = errors.New("activerecord: no filter")

// Payload is the request a form or service reads: the URL query string and
// the JSON body. The generated *gen.Request satisfies it, so this package
// stays free of any application/transport import. Implementations must be
// nil-safe (protobuf getters are), and a nil Payload reads as empty.
type Payload interface {
	GetQuery() string
	GetForm() []byte
}

// Request is a plain Payload for callers without a transport request
// (cron jobs, tests).
type Request struct {
	Query string
	Form  []byte
}

func (r *Request) GetQuery() string {
	if r == nil {
		return ""
	}
	return r.Query
}

func (r *Request) GetForm() []byte {
	if r == nil {
		return nil
	}
	return r.Form
}

func queryOf(in Payload) string {
	if in == nil {
		return ""
	}
	return in.GetQuery()
}

func formOf(in Payload) []byte {
	if in == nil {
		return nil
	}
	return in.GetForm()
}

// Search paginates model T through DataQuery-based filtering, applies
// transform to each row, and returns the paginate.Page. Optional params
// overlay query values on the request before the query runs.
//
//	activerecord.Search(in, func(item *model.UserAward) any {
//		return helpers.NewUserAward(item).Transform()
//	})
func Search[T any](in Payload, transform func(*T) any, params ...map[string]any) paginate.Page {
	return SearchPreload(in, transform, nil, params...)
}

// SearchPreload is Search that also preloads the named associations of T:
// each one is loaded for the whole page in one extra query, instead of once
// per row inside transform. Names are T's relation fields, e.g. the ones the
// model generator emits:
//
//	activerecord.SearchPreload(in, helpers.Transform[model.UserComment],
//		[]string{"ReviewByUser", "ReviewToUser"})
func SearchPreload[T any](in Payload, transform func(*T) any, preloads []string, params ...map[string]any) paginate.Page {
	c := action.Request(queryOf(in))
	for _, p := range params {
		c.SetQueryParams(p)
	}
	query := Preload(NewAR[T]().DataQuery(c, splitList(c.Query("exclude"))...), preloads...)
	items := []*T{}
	result := paginate.New().With(query).Request(c.Request).Response(&items)
	pages := make([]any, 0, len(items))
	for _, item := range items {
		pages = append(pages, transform(item))
	}
	result.Items = &pages
	return result
}

// View loads the one T matching Args(in, params...) and returns it transformed.
func View[T any](in Payload, transform func(*T) any, params ...any) (any, error) {
	return ViewPreload(in, transform, nil, params...)
}

// ViewPreload is View that also preloads the named associations of T.
//
//	activerecord.ViewPreload(in, helpers.TransformEntity[model.UserComment],
//		[]string{"ReviewByUser"}, "id")
func ViewPreload[T any](in Payload, transform func(*T) any, preloads []string, params ...any) (any, error) {
	item, err := GetPreload[T](in, preloads, params...)
	if err != nil {
		if errors.Is(err, errNoFilter) {
			return nil, ErrRecordNotFound
		}
		return nil, recordNotFound(err)
	}
	if transform != nil {
		return transform(item), nil
	}
	return item, nil
}

// Get loads the one T matching Args(in, params...) and returns the raw model,
// or nil when there is no filter or no matching row.
func Get[T any](in Payload, params ...any) (*T, error) {
	item, err := GetPreload[T](in, nil, params...)
	if errors.Is(err, errNoFilter) {
		return nil, recordNotFound(ErrRecordNotFound)
	}
	return item, err
}

// GetPreload is Get that also preloads the named associations of T.
func GetPreload[T any](in Payload, preloads []string, params ...any) (*T, error) {
	args := Args(in, params...)
	if len(args) == 0 {
		return nil, errNoFilter
	}
	var item T
	if err := Preload(DB(), preloads...).Where(args).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// Del deletes every T matching Args(in, params...). It refuses to run without
// a filter, so a bare request can never wipe the table.
//
// A param of type func(*T) error is a guard (Args ignores it): every matching
// row is loaded and locked, and the delete only runs if each guard returns
// nil for each row; the first error aborts it. Checks and delete share one
// transaction, so rows cannot change in between. With guards, deleting
// nothing returns ErrRecordNotFound.
//
//	activerecord.Del[model.UserAward](in, func(item *model.UserAward) error {
//		if !reqctx.IsOwner(item.UserId) {
//			return errors.New("no permission")
//		}
//		return nil
//	})
func Del[T any](in Payload, params ...any) (bool, error) {
	args := Args(in, params...)
	if len(args) == 0 {
		return false, ErrRecordNotFound
	}
	var guards []func(*T) error
	for _, p := range params {
		if g, ok := p.(func(*T) error); ok {
			guards = append(guards, g)
		}
	}
	if len(guards) == 0 {
		if err := NewAR[T]().DeleteAll(args); err != nil {
			return false, recordNotFound(err)
		}
		return true, nil
	}
	err := Transaction(func(tx *gorm.DB) error {
		var items []*T
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(args).Find(&items).Error; err != nil {
			return err
		}
		if len(items) == 0 {
			return ErrRecordNotFound
		}
		for _, item := range items {
			for _, guard := range guards {
				if err := guard(item); err != nil {
					return err
				}
			}
		}
		return NewAR[T]().DeleteAllTx(tx, args)
	})
	if err != nil {
		return false, recordNotFound(err)
	}
	return true, nil
}

// validOTPTable: a table name can't be a bound parameter (`?` would make it a
// string literal), so it is validated and backtick-quoted instead.
var validOTPTable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// GenerateOTP returns a random 6-digit code (100000–999999) that no row of
// tbl already has in its `otp` column, or "" when tbl is not a plain table
// name, the query fails, or no free code turns up after a few tries.
func GenerateOTP(tbl string) string {
	if !validOTPTable.MatchString(tbl) {
		return ""
	}
	sql := "SELECT `mst`.`otp` FROM (SELECT CAST(FLOOR(RAND() * 900000) + 100000 AS UNSIGNED) AS `otp`) `mst` " +
		"WHERE NOT EXISTS (SELECT 1 FROM `" + tbl + "` `o` WHERE `o`.`otp` = `mst`.`otp`) LIMIT 1"
	// A random code that is already taken yields no row: draw again.
	for range 5 {
		var otp string
		if err := DB().Raw(sql).Scan(&otp).Error; err != nil {
			return ""
		}
		if otp != "" {
			return otp
		}
	}
	return ""
}

// Args builds a WHERE map from the request query. Each param may be:
//   - string:            use as both query-param name and db column
//   - []string:          multiple string params, same rule
//   - map[string]string: {db_column: query_param_name}
//   - map[string]any:    {db_column: value}, copied verbatim (pinned filters
//     like {"status": 1} that don't come from the request)
//
// Empty query values are skipped. If nothing matches, it falls back to
// id = primary_id.
func Args(in Payload, params ...any) map[string]any {
	args := map[string]any{}
	c := action.Request(queryOf(in))
	put := func(col, key string) {
		if v := c.Query(key); lib.NotEmpty(v) {
			args[col] = v
		}
	}
	for _, param := range params {
		switch v := param.(type) {
		case string:
			put(v, v)
		case []string:
			for _, s := range v {
				put(s, s)
			}
		case map[string]string:
			for col, key := range v {
				put(col, key)
			}
		case map[string]any:
			maps.Copy(args, v)
		}
	}
	if len(args) == 0 {
		if id := c.Query("primary_id"); lib.NotEmpty(id) {
			args["id"] = id
		}
	}
	return args
}

// splitList splits a comma-separated value, trimming spaces and dropping
// empty entries ("a, ,b" → ["a", "b"]).
func splitList(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func recordNotFound(err error) error {
	if errors.Is(err, ErrRecordNotFound) {
		return errors.New(cons.RecordNotFound)
	}
	return err
}
