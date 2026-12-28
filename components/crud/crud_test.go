package crud

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/TechAlkurn/core/action"
	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db"
	"github.com/TechAlkurn/core/db/activerecord"
	"github.com/TechAlkurn/core/register"
	"github.com/TechAlkurn/core/reqctx"

	"google.golang.org/protobuf/types/known/structpb"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

const testDB = "core_crud_test"

type note struct {
	Id     uint32 `gorm:"primaryKey;autoIncrement;column:id" json:"id"`
	UserId uint32 `gorm:"column:user_id" json:"user_id"`
	Title  string `gorm:"column:title" json:"title"`
}

func (note) TableName() string { return "note" }

type request struct {
	activerecord.Request
	method  string
	backend bool
}

// fakeAction returns the response data itself, so tests can inspect it.
type fakeAction struct{ in *request }

func (f fakeAction) IsPost(in *request) bool    { return in.method == "POST" }
func (f fakeAction) IsDelete(in *request) bool  { return in.method == "DELETE" }
func (f fakeAction) IsBackend(in *request) bool { return in.backend }
func (f fakeAction) IsPrimary(...string) bool   { return f.Query("primary_id") != "" }
func (f fakeAction) Query(key string) string    { return action.Request(f.in.GetQuery()).Query(key) }
func (f fakeAction) Response(data any, _ ...error) (any, error) {
	return data, nil
}

// protoRequest checks at compile time that register.GrpcAction is an Action.
type protoRequest struct{ *structpb.Struct }

func (protoRequest) GetQuery() string           { return "" }
func (protoRequest) GetForm() []byte            { return nil }
func (protoRequest) GetMeta() map[string]string { return nil }

type protoResponse interface {
	register.ResponseMessage
}

var _ Action[protoRequest, protoResponse] = (*register.GrpcAction[protoRequest, protoResponse])(nil)

// serve runs one request as userID.
func serve(userID uint32, in *request, r Resource[note], adapter ...Adapter[note]) (any, error) {
	defer reqctx.Bind(reqctx.Identity{UserID: userID}, in)()
	var a Adapter[note]
	if len(adapter) > 0 {
		a = adapter[0]
	}
	return Serve(fakeAction{in}, in, r, a)
}

func req(method, query, form string) *request {
	return &request{Request: activerecord.Request{Query: query, Form: []byte(form)}, method: method}
}

func backend(in *request) *request { in.backend = true; return in }

func owned() Resource[note] {
	own := func(n *note, userID uint32) bool { return n.UserId == userID }
	return Resource[note]{Deleted: "gone", CanWrite: own, CanRead: own, Scope: OwnRows}
}

// openDB needs a server:
// CRUD_TEST_DSN="root@unix(/path/mysql.sock)/" go test ./components/crud
func openDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("CRUD_TEST_DSN")
	if dsn == "" {
		t.Skip("CRUD_TEST_DSN is not set")
	}
	open := func(dsn string) *gorm.DB {
		conn, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if pool, err := conn.DB(); err == nil {
				pool.Close()
			}
		})
		return conn
	}
	server := open(dsn)
	// No IF NOT EXISTS: never touch a database this test did not create.
	if err := server.Exec("CREATE DATABASE " + testDB).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Exec("DROP DATABASE " + testDB) })
	conn := open(strings.TrimSuffix(dsn, "/") + "/" + testDB)
	for _, sql := range []string{
		"CREATE TABLE note (id int unsigned AUTO_INCREMENT PRIMARY KEY, user_id int unsigned NOT NULL DEFAULT 0, title varchar(64) NOT NULL)",
		"INSERT INTO note (id, user_id, title) VALUES (1, 1, 'one'), (2, 2, 'two')",
	} {
		if err := conn.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	db.SetConnection(conn)
	return conn
}

func find(t *testing.T, conn *gorm.DB, id uint32) *note {
	t.Helper()
	var n []note
	if err := conn.Where("id = ?", id).Find(&n).Error; err != nil {
		t.Fatal(err)
	}
	if len(n) == 0 {
		return nil
	}
	return &n[0]
}

func wantDenied(t *testing.T, err error) {
	t.Helper()
	if err == nil || err.Error() != cons.NoPermission {
		t.Errorf("got error %v, want %q", err, cons.NoPermission)
	}
}

func ids(t *testing.T, page any) []uint32 {
	t.Helper()
	b, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var p struct{ Items []note }
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	out := []uint32{}
	for _, n := range p.Items {
		out = append(out, n.Id)
	}
	return out
}

func TestHooksReplaceSaveAndList(t *testing.T) {
	boom := errors.New("boom")
	r := Resource[note]{
		Save: func() (any, error) { return "saved", nil },
		List: func() (any, error) { return nil, boom },
	}
	if got, err := serve(1, req("POST", "", "{}"), r); err != nil || got != "saved" {
		t.Errorf("save: got %v, %v", got, err)
	}
	if _, err := serve(1, req("GET", "", ""), r); !errors.Is(err, boom) {
		t.Errorf("list: got %v, want boom", err)
	}
	r.ReadOnly = true
	if _, err := serve(1, req("POST", "", "{}"), r); !errors.Is(err, boom) {
		t.Errorf("read-only POST must list: got %v", err)
	}
}

func TestSaveOwner(t *testing.T) {
	conn := openDB(t)
	got, err := serve(1, req("POST", "", `{"title":"new","user_id":2}`), owned())
	if err != nil {
		t.Fatal(err)
	}
	if n := got.(*note); n.UserId != 1 {
		t.Errorf("create: user_id = %d, want the caller", n.UserId)
	}
	if _, err := serve(1, req("POST", "primary_id=1", `{"title":"edited","user_id":2}`), owned()); err != nil {
		t.Fatal(err)
	}
	if n := find(t, conn, 1); n.Title != "edited" || n.UserId != 1 {
		t.Errorf("update: got %+v", n)
	}
	_, err = serve(1, req("POST", "primary_id=2", `{"title":"stolen"}`), owned())
	wantDenied(t, err)
	if n := find(t, conn, 2); n.Title != "two" {
		t.Errorf("foreign row changed: %+v", n)
	}
	if _, err := serve(9, backend(req("POST", "primary_id=2", `{"title":"admin","user_id":1}`)), owned()); err != nil {
		t.Fatal(err)
	}
	if n := find(t, conn, 2); n.Title != "admin" || n.UserId != 1 {
		t.Errorf("backend update: got %+v", n)
	}
}

func TestCreateOnlyIsCheckedBeforeSaveHook(t *testing.T) {
	openDB(t)
	saved := false
	r := Resource[note]{
		Shared:   true,
		CanWrite: func(*note, uint32) bool { return false },
		Save:     func() (any, error) { saved = true; return nil, nil },
	}
	_, err := serve(0, req("POST", "primary_id=1", "{}"), r)
	wantDenied(t, err)
	if saved {
		t.Error("Save ran on a refused update")
	}
	if _, err := serve(0, req("POST", "", "{}"), r); err != nil || !saved {
		t.Errorf("create: saved=%v err=%v", saved, err)
	}
}

func TestViewAndList(t *testing.T) {
	openDB(t)
	_, err := serve(1, req("GET", "primary_id=2", ""), owned())
	wantDenied(t, err)
	entity := Adapter[note]{
		Entity: func(n *note) any { return "entity " + n.Title },
		UserID: func(name string) (uint32, error) {
			if name == "two" {
				return 2, nil
			}
			return 0, errors.New("unknown")
		},
	}
	if got, err := serve(1, req("GET", "primary_id=1", ""), owned(), entity); err != nil || got != "entity one" {
		t.Errorf("view: got %v, %v", got, err)
	}
	byTitle := Resource[note]{Args: []any{map[string]string{"title": "primary_id"}}}
	if got, err := serve(1, req("GET", "primary_id=two", ""), byTitle, entity); err != nil || got != "entity two" {
		t.Errorf("view by Args: got %v, %v", got, err)
	}

	for _, tc := range []struct {
		name string
		in   *request
		r    Resource[note]
		want int
	}{
		{"own rows, query cannot widen", req("GET", "user_id=2", ""), owned(), 1},
		{"backend sees all", backend(req("GET", "", "")), owned(), 2},
		{"public", req("GET", "", ""), Resource[note]{}, 2},
		{"public by username", req("GET", "username=two", ""), Resource[note]{}, 1},
		{"shared ignores username", req("GET", "username=nobody", ""), Resource[note]{Shared: true}, 2},
	} {
		got, err := serve(1, tc.in, tc.r, entity)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if n := ids(t, got); len(n) != tc.want {
			t.Errorf("%s: got ids %v, want %d rows", tc.name, n, tc.want)
		}
	}
	if _, err := serve(1, req("GET", "username=nobody", ""), Resource[note]{}, entity); err == nil {
		t.Error("unknown username must fail")
	}
}

func TestDelete(t *testing.T) {
	conn := openDB(t)
	_, err := serve(1, req("DELETE", "primary_id=2", ""), owned())
	wantDenied(t, err)
	refused := errors.New("refused")
	r := owned()
	r.CanDelete = func(*note) error { return refused }
	if _, err := serve(9, backend(req("DELETE", "primary_id=2", "")), r); !errors.Is(err, refused) {
		t.Errorf("CanDelete must apply to the backend: got %v", err)
	}
	if find(t, conn, 2) == nil {
		t.Fatal("refused delete removed the row")
	}
	got, err := serve(1, req("DELETE", "primary_id=1", ""), owned())
	if err != nil || got.(map[string]any)["message"] != "gone" {
		t.Errorf("got %v, %v", got, err)
	}
	if find(t, conn, 1) != nil {
		t.Error("row not deleted")
	}
	if _, err := serve(9, backend(req("DELETE", "", "")), owned()); err == nil {
		t.Error("delete without a filter must fail")
	}
}
