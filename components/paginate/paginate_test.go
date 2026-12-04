package paginate

import (
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type user struct {
	ID     int64
	Name   string
	Status int
}

// dryDB returns a MySQL-dialect DB that renders SQL without connecting, and
// records every query statement it renders (with its vars) in *sqls.
func dryDB(t *testing.T) (*gorm.DB, *[]string, *[][]any) {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	sqls, vars := &[]string{}, &[][]any{}
	_ = db.Callback().Query().After("gorm:query").Register("test:record", func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		if !strings.Contains(sql, ") AS s") { // skip the inner subquery render
			return
		}
		*sqls = append(*sqls, sql)
		*vars = append(*vars, append([]any(nil), tx.Statement.Vars...))
	})
	return db, sqls, vars
}

func get(query string) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "", nil)
	r.URL.RawQuery = query
	return r
}

func TestResponseBuildsCountAndPageQueries(t *testing.T) {
	db, sqls, vars := dryDB(t)
	items := []*user{}
	stmt := db.Model(&user{}).Where("status = ?", 1)

	q := url.Values{}
	q.Set("page", "2")
	q.Set("size", "5")
	q.Set("sort", "-id,name")
	q.Set("filters", `[["name","like","Jo%"],["and"],["id","in",[1,2]]]`)
	page := New().With(stmt).Request(get(q.Encode())).Response(&items)

	if page.RawError != nil {
		t.Fatalf("unexpected error: %v", page.RawError)
	}
	if len(*sqls) != 2 {
		t.Fatalf("want count + find, got %d: %q", len(*sqls), *sqls)
	}
	count, find := (*sqls)[0], (*sqls)[1]
	wantWhere := "(LOWER(`name`) LIKE ? ESCAPE '\\\\' AND `id` IN (?,?))"
	for _, s := range []string{count, find} {
		if !strings.Contains(s, "FROM (SELECT * FROM `users` WHERE status = ?) AS s") {
			t.Errorf("subquery missing: %s", s)
		}
		if !strings.Contains(s, wantWhere) {
			t.Errorf("where missing:\n got %s\nwant %s", s, wantWhere)
		}
	}
	if !strings.HasPrefix(count, "SELECT count(*)") {
		t.Errorf("count query: %s", count)
	}
	if !strings.HasSuffix(find, "ORDER BY `id` DESC,`name` ASC LIMIT ? OFFSET ?") {
		t.Errorf("find query: %s", find)
	}
	wantVars := []any{1, "%jo\\%%", int64(1), int64(2), 5, 10}
	if !reflect.DeepEqual((*vars)[1], wantVars) {
		t.Errorf("vars = %#v, want %#v", (*vars)[1], wantVars)
	}
	if page.Page != 2 || page.Size != 5 || page.Items != &items {
		t.Errorf("page = %+v", page)
	}
}

func TestDefaults(t *testing.T) {
	db, sqls, vars := dryDB(t)
	items := []*user{}
	page := New().With(db.Model(&user{})).Request(get("")).Response(&items)
	if page.Size != 10 || page.Page != 0 || !page.First || !page.Last || page.TotalPages != 0 {
		t.Errorf("page = %+v", page)
	}
	if !strings.HasSuffix((*sqls)[1], "LIMIT ?") || !reflect.DeepEqual((*vars)[1], []any{10}) {
		t.Errorf("find query: %s %v", (*sqls)[1], (*vars)[1])
	}
}

func TestMaxSize(t *testing.T) {
	db, _, vars := dryDB(t)
	items := []*user{}
	page := New(&Config{MaxSize: 50}).With(db.Model(&user{})).Request("size=1000").Response(&items)
	if page.Size != 50 || !reflect.DeepEqual((*vars)[1], []any{50}) {
		t.Errorf("size = %d, vars = %v", page.Size, (*vars)[1])
	}
}

func TestSizeAll(t *testing.T) {
	db, sqls, vars := dryDB(t)
	items := []*user{}
	page := New().With(db.Model(&user{})).Request("size=-1&page=3").Response(&items)
	if page.RawError != nil {
		t.Fatalf("unexpected error: %v", page.RawError)
	}
	find := (*sqls)[1]
	if strings.Contains(find, "LIMIT") || strings.Contains(find, "OFFSET") || len((*vars)[1]) != 0 {
		t.Errorf("find query should be unlimited: %s %v", find, (*vars)[1])
	}
	if page.Size != SizeAll || page.Page != 0 || !page.First || !page.Last {
		t.Errorf("page = %+v", page)
	}

	// MaxSize still caps "all".
	db, _, vars = dryDB(t)
	page = New(&Config{MaxSize: 50}).With(db.Model(&user{})).Request("size=-1").Response(&items)
	if page.Size != 50 || !reflect.DeepEqual((*vars)[1], []any{50}) {
		t.Errorf("size = %d, vars = %v", page.Size, (*vars)[1])
	}

	// Other negative sizes keep the default.
	db, _, vars = dryDB(t)
	page = New().With(db.Model(&user{})).Request("size=-5").Response(&items)
	if page.Size != 10 || !reflect.DeepEqual((*vars)[1], []any{10}) {
		t.Errorf("size = %d, vars = %v", page.Size, (*vars)[1])
	}
}

func TestRejectsInjection(t *testing.T) {
	cases := map[string]string{
		"operator":     `[["id","= 1 OR 1 =","1"]]`,
		"column":       `[["id) OR (1","1"]]`,
		"joiner":       `[["id",1],["or 1=1"],["id",2]]`,
		"not json":     `[[`,
		"in non array": `[["id","in","1,2"]]`,
		"too short":    `[["id"]]`,
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			db, sqls, _ := dryDB(t)
			items := []*user{}
			page := New(&Config{ErrorEnabled: true}).With(db.Model(&user{})).
				Request(url.Values{"filters": {f}}).Response(&items)
			if !errors.Is(page.RawError, errFilter) && !strings.Contains(page.ErrorMessage, "invalid column") {
				t.Fatalf("want filter error, got %v", page.RawError)
			}
			if !page.Error || len(*sqls) != 0 {
				t.Errorf("query ran or error not flagged: %+v %q", page, *sqls)
			}
		})
	}
	db, sqls, _ := dryDB(t)
	items := []*user{}
	page := New().With(db.Model(&user{})).Request(url.Values{"sort": {"id;drop"}}).Response(&items)
	if page.RawError == nil || len(*sqls) != 0 {
		t.Errorf("bad sort column accepted: %+v %q", page, *sqls)
	}
}

func TestFilterForms(t *testing.T) {
	db, _ := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	r := &ResponseContext{config: New().config, stmt: db}
	cases := []struct {
		in, sql string
		args    []any
	}{
		{`["name","john"]`, "`name` = ?", []any{"john"}},
		{`["deleted_at",null]`, "`deleted_at` IS NULL", nil},
		{`["deleted_at","is not","null"]`, "`deleted_at` IS NOT NULL", nil},
		{`["price","between",[10,20.5]]`, "(`price` BETWEEN ? AND ?)", []any{int64(10), 20.5}},
		{`["a,b","=",1]`, "(`a` = ? OR `b` = ?)", []any{int64(1), int64(1)}},
		{`[["a",1],["b",2]]`, "(`a` = ? OR `b` = ?)", []any{int64(1), int64(2)}},
		{`[["a",1],["and"],[["b",2],["c",3]]]`, "(`a` = ? AND (`b` = ? OR `c` = ?))", []any{int64(1), int64(2), int64(3)}},
		{`["user.first_name","ilike","x"]`, "LOWER(`User__first_name`) LIKE ? ESCAPE '\\\\'", []any{"%x%"}},
		{`[["a",1],["and"]]`, "(`a` = ?)", []any{int64(1)}},
	}
	for _, c := range cases {
		sql, args, err := buildFilters(c.in, r)
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if sql != c.sql || !reflect.DeepEqual(args, c.args) {
			t.Errorf("%s:\n got %s %#v\nwant %s %#v", c.in, sql, args, c.sql, c.args)
		}
	}
}

func TestParseRequest(t *testing.T) {
	post, _ := http.NewRequest(http.MethodPost, "", strings.NewReader(`{"page":3,"size":7,"sort":"name","filters":[["a",1]]}`))
	got := parseRequest(post)
	if got.Page != 3 || got.Size != 7 || got.Sort != "name" || got.Filters == nil {
		t.Errorf("post = %+v", got)
	}
	if got := parseRequest("?page=4&order=desc"); got.Page != 4 || got.Order != "desc" {
		t.Errorf("string = %+v", got)
	}
	if got := parseRequest(&Request{Size: 9}); got.Size != 9 {
		t.Errorf("request = %+v", got)
	}
	if got := parseRequest(nil); !reflect.DeepEqual(got, Request{}) {
		t.Errorf("nil = %+v", got)
	}
}
