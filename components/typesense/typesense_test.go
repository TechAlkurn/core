package typesense

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{Nodes: []string{srv.URL}, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewFromEnv_NotConfigured(t *testing.T) {
	t.Setenv("TYPESENSE_HOST", "")
	t.Setenv("TYPESENSE_API_KEY", "")
	if _, err := NewFromEnv(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
}

func TestClient_RetriesServerErrorsOnly(t *testing.T) {
	for status, want := range map[int]int{503: 3, 400: 1} {
		calls := 0
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"message":"nope"}`)
		})
		var api *APIError
		if err := c.Health(context.Background()); !errors.As(err, &api) || api.Status != status || api.Message != "nope" {
			t.Errorf("%d: err = %v", status, err)
		}
		if calls != want {
			t.Errorf("%d: %d calls, want %d", status, calls, want)
		}
	}
}

func TestClient_FailsOverToNextNode(t *testing.T) {
	up := testClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) })
	c, err := New(Config{Nodes: []string{"http://127.0.0.1:1", up.cfg.Nodes[0]}, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestImport_ReportsRejectedDocuments(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "{\"success\":true}\n{\"success\":false,\"error\":\"bad field\"}")
	})
	var e *ImportError
	if err := c.Import(context.Background(), "x", []any{1, 2}); !errors.As(err, &e) || e.Failed != 1 || e.First != "bad field" {
		t.Fatalf("err = %v", err)
	}
}

func TestSearch_ErrorInsideOKResponse(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"code":404,"error":"Not found."}]}`)
	})
	if _, err := Search[any](context.Background(), c, "x", Params{}); !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestFilter_QuotesInput(t *testing.T) {
	if got, want := Eq("city", "a` || id:!=`0"), "city:=`a  || id:!= 0`"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := And("", Or(Eq("a", "x"), InNum("b", 1, 2)), ""), "(a:=`x` || b:=[1,2])"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestCatalogQuery(t *testing.T) {
	tests := []struct{ query, filter, sort string }{
		{"", "", "recreated_at:desc"},
		{"key=search&lg=en&user_id=9&is_map=1", "", "recreated_at:desc"},
		{"q=sea+view&is_featured=1", "", "is_featured:desc,_text_match(buckets: 10):desc,recreated_at:desc"},
		{"sort=-price,created_at", "", "price_minor:desc,created_at:asc"},
		{"category_id=1,2&property_purpose=rent", "category_id:=[1,2] && property_purpose:=`rent`", "recreated_at:desc"},
		{"min_price=100.5&max_price=0", "price_minor:>=10050", "recreated_at:desc"},
		{"min_price=1&max_price=2&period=monthly", "prices.{amount_minor:>=100 && amount_minor:<=200 && type:=`monthly`}", "recreated_at:desc"},
		{"q_latitude=24.7&q_longitude=46.6", "geo:(24.7, 46.6, 5 mi)", "recreated_at:desc"},
	}
	for _, tt := range tests {
		values, _ := url.ParseQuery(tt.query)
		p, err := CatalogQuery(values, CatalogOptions{RadiusMiles: 5})
		if err != nil {
			t.Errorf("%s: %v", tt.query, err)
			continue
		}
		if p.SortBy != tt.sort {
			t.Errorf("%s: sort %q, want %q", tt.query, p.SortBy, tt.sort)
		}
		if p.FilterBy != tt.filter {
			t.Errorf("%s: filter %q, want %q", tt.query, p.FilterBy, tt.filter)
		}
	}
}

func TestCatalogQuery_Unsupported(t *testing.T) {
	for _, query := range []string{"key=favorite", "rating=5", "manager_id=3", "start_date=2026-01-01", "size=-1",
		"size=1000", "sort=title", "filters=[]", "category_id=x", "agreement_status=rented-managed", "min_price=NaN",
		"q_latitude=999&q_longitude=1", "q_location_city=`", "unknown=1"} {
		values, _ := url.ParseQuery(query)
		if _, err := CatalogQuery(values, CatalogOptions{RadiusMiles: 5}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", query, err)
		}
	}
	if _, err := CatalogQuery(url.Values{"utm": {"x"}}, CatalogOptions{Ignore: []string{"utm"}}); err != nil {
		t.Errorf("ignored parameter: %v", err)
	}
}

func TestNewCatalogDocument(t *testing.T) {
	type row = map[string]any
	tests := []struct {
		row  row
		want string
	}{
		{row{}, "not-managed,not-rented"},
		{row{"contract_id": 5, "contract_status": 2, "manager_id": 3}, "managed,not-rented"},
		{row{"contract_id": 5, "contract_status": 1, "manager_id": 3}, "not-managed,not-rented"},
		{row{"contract_id": 5, "contract_status": 3, "manager_id": 3}, "not-rented"},
		{row{"contract_id": 5, "contract_status": 3, "user_id": 7, "owner_id": 7}, "not-managed,not-rented"},
		{row{"agreement_id": 5, "agreement_status": 2}, "not-managed,rented,rented-not-managed"},
	}
	for _, tt := range tests {
		tt.row["id"] = 1
		doc, err := NewCatalogDocument(tt.row)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(doc.Agreements, ","); got != tt.want {
			t.Errorf("%v: %s, want %s", tt.row, got, tt.want)
		}
	}
	doc, err := NewCatalogDocument(row{"id": 7, "price": 19999999.99, "tags": `["Sea view", 12]`, "is_featured": 1})
	if err != nil {
		t.Fatal(err)
	}
	if doc.ID != "7" || doc.PriceMinor != 1999999999 || !doc.IsFeatured || !reflect.DeepEqual(doc.Tags, []string{"Sea view", "12"}) {
		t.Errorf("doc = %+v", doc)
	}
	if _, err := NewCatalogDocument(row{}); err == nil {
		t.Error("a row without id must fail")
	}
}
