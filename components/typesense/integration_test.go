package typesense

import (
	"context"
	"errors"
	"iter"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// These tests need a real server and are skipped without one:
//
//	docker run --rm -p 8108:8108 typesense/typesense:30.2 --data-dir /tmp --api-key=testkey
//	docker run --rm -p 3306:3306 -e MARIADB_ROOT_PASSWORD=test -e MARIADB_DATABASE=ts mariadb:11.8
//	TYPESENSE_TEST_HOST=http://127.0.0.1:8108 TYPESENSE_TEST_API_KEY=testkey \
//	TYPESENSE_TEST_DSN='root:test@tcp(127.0.0.1:3306)/ts' go test ./components/typesense

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("TYPESENSE_TEST_HOST") == "" {
		t.Skip("TYPESENSE_TEST_HOST is not set")
	}
	c, err := New(Config{Nodes: []string{os.Getenv("TYPESENSE_TEST_HOST")}, APIKey: os.Getenv("TYPESENSE_TEST_API_KEY")})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// dropAll removes an alias's collection after the test.
func dropAll(t *testing.T, c *Client, alias string) {
	t.Cleanup(func() {
		if name, err := c.Alias(context.Background(), alias); err == nil {
			_ = c.DropCollection(context.Background(), name)
		}
	})
}

func ptr[T any](v T) *T { return &v }

func TestLive_CatalogSearch(t *testing.T) {
	c, ctx := liveClient(t), context.Background()
	doc := func(id, title string, fn func(*CatalogDocument)) *CatalogDocument {
		n, _ := strconv.ParseInt(id, 10, 64)
		d := &CatalogDocument{ID: id, Agreements: []string{}}
		d.Title, d.RecreatedAt = &title, n
		fn(d)
		return d
	}
	docs := []*CatalogDocument{
		doc("1", "Luxury villa with garden", func(d *CatalogDocument) {
			d.City, d.CountryCode, d.Address = "Riyadh", "SA", "12 King Fahd Road (North), Olaya"
			d.PriceMinor, d.Geo = Minor(20000001), [][2]float64{{24.7136, 46.6753}}
			d.Prices = []CatalogPrice{{"monthly", Minor(5000)}, {"yearly", Minor(50000)}}
			d.PropertyPurpose, d.NumberOfRooms, d.CategoryId = ptr("rent"), ptr(int64(4)), ptr(int64(10))
			d.Agreements = []string{"not-managed"}
		}),
		doc("2", "City apartment", func(d *CatalogDocument) {
			d.City, d.CountryCode, d.PriceMinor = "Jeddah", "SA", Minor(20000000)
			d.Geo, d.IsFeatured = [][2]float64{{21.4858, 39.1925}}, true
			d.AmenityIds, d.HasVideo, d.Tags = []int64{3, 4}, true, []string{"sea", "a,b"}
			d.PropertyPurpose, d.NumberOfRooms, d.CategoryId = ptr("sale"), ptr(int64(2)), ptr(int64(11))
			d.Agreements = []string{"managed"}
		}),
		doc("3", "فيلا فاخرة في الرياض", func(d *CatalogDocument) { d.CountryCode = "AE" }),
	}
	name := "test_catalog_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	ix := NewIndex(c, IndexConfig[CatalogDocument]{
		Schema:   CatalogSchema(name, ""),
		ID:       func(d *CatalogDocument) string { return d.ID },
		Document: func(d *CatalogDocument) (any, error) { return d, nil },
	})
	dropAll(t, c, name)
	if err := ix.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ix.Ensure(ctx); err != nil {
		t.Fatal("second Ensure:", err)
	}
	if err := ix.Save(ctx, docs...); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ query, want string }{
		{"", "3,2,1"},
		{"is_featured=1", "2,3,1"},
		{"sort=price", "3,2,1"},
		{"sort=-price", "1,2,3"},
		{"size=1&page=1", "2"},
		{"q=vila", "1"},         // typo
		{"q=luxury gard", "1"},  // the last word is a prefix
		{"q=luxury jeddah", ""}, // no document has both
		{"q=apartment jeddah", "2"},
		{"q=الرياض", "3"},
		{"min_price=20000001", "1"}, // needs more precision than a 32-bit float
		{"max_price=20000000&min_price=1", "2"},
		{"period=monthly", "1"},
		{"period=monthly&min_price=4000&max_price=6000", "1"},
		{"period=monthly&min_price=40000", ""}, // that is the yearly price
		{"q_latitude=24.71&q_longitude=46.67", "1"},
		{"q_location=king fahd", "1"},
		{"q_location=Road (North), Olaya", "1"},
		{"q_location_city=riyadh", "1"},
		{"q_location_country_code=SA,AE", "3,2,1"},
		{"q_location_country_code=sa", "2,1"},
		{"amenities=4,9", "2"},
		{"photo_video=1", "2"},
		{"tags=sea hills", "2"},
		{"tags=a,b", "2"},
		{"number_of_rooms=2,4", "2,1"},
		{"category_id=10&property_purpose=rent", "1"},
		{"agreement_status=managed", "2"},
		{"agreement_status=not-managed", "1"},
		// Hostile values stay values.
		{"property_type=x` || id:!=`0", ""},
		{"q_location_city=x) || (id:!=0", ""},
		{`property_type=x\`, ""},
		{"q_location_country_code=SA,`,", "2,1"},
		{"q=`) || -", "3,2,1"}, // no words: everything
	} {
		values := url.Values{}
		for _, pair := range strings.Split(tt.query, "&") {
			if k, v, ok := strings.Cut(pair, "="); ok {
				values.Set(k, v)
			}
		}
		p, err := CatalogQuery(values, CatalogOptions{RadiusMiles: 10})
		if err != nil {
			t.Errorf("%s: %v", tt.query, err)
			continue
		}
		res, err := Search[CatalogDocument](ctx, c, name, p)
		if err != nil {
			t.Errorf("%s: filter %s: %v", tt.query, p.FilterBy, err)
			continue
		}
		var ids []string
		for _, h := range res.Hits {
			ids = append(ids, h.Document.ID)
		}
		if got := strings.Join(ids, ","); got != tt.want {
			t.Errorf("%s: got %q, want %q (filter %s)", tt.query, got, tt.want, p.FilterBy)
		}
	}
}

type listing struct {
	Id        uint32 `gorm:"primaryKey"`
	Title     string
	IsDeleted bool
}

func TestLive_IndexLifecycle(t *testing.T) {
	c, ctx := liveClient(t), context.Background()
	if os.Getenv("TYPESENSE_TEST_DSN") == "" {
		t.Skip("TYPESENSE_TEST_DSN is not set")
	}
	db, err := gorm.Open(mysql.Open(os.Getenv("TYPESENSE_TEST_DSN")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Migrator().DropTable(&listing{}), db.AutoMigrate(&listing{})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Migrator().DropTable(&listing{}) })
	const total = 1203 // more than two batches
	rows := make([]*listing, total)
	for i := range rows {
		rows[i] = &listing{Id: uint32(i + 1), Title: "House"}
	}
	rows[0].IsDeleted = true
	if err := db.CreateInBatches(rows, 500).Error; err != nil {
		t.Fatal(err)
	}

	name := "test_listing_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	ix := NewIndex(c, IndexConfig[listing]{
		Schema: Schema{Name: name, DefaultSortingField: "n", Fields: []Field{{Name: "title", Type: "string"}, {Name: "n", Type: "int64"}}},
		ID:     func(m *listing) string { return strconv.Itoa(int(m.Id)) },
		Document: func(m *listing) (any, error) {
			if m.IsDeleted {
				return nil, nil
			}
			return map[string]any{"id": strconv.Itoa(int(m.Id)), "title": m.Title, "n": m.Id}, nil
		},
	})
	dropAll(t, c, name)

	if n, err := ix.Reindex(ctx, db); err != nil || n != total {
		t.Fatalf("Reindex = %d, %v", n, err)
	}
	first, _ := c.Alias(ctx, name)
	if _, err := ix.Reindex(ctx, db); err != nil {
		t.Fatal(err)
	}
	second, _ := c.Alias(ctx, name)
	if first == second {
		t.Error("the alias did not move")
	}
	if err := c.DropCollection(ctx, first); !IsNotFound(err) {
		t.Errorf("the old collection was kept: %v", err)
	}

	p := Params{Q: "house", QueryBy: "title", SortBy: "n:desc", Page: 1, PerPage: 3}
	check := func(when string, total int64, want ...uint32) {
		t.Helper()
		page, err := ix.SearchPage(ctx, p, db.Where("is_deleted = ?", false), func(m *listing) any { return m.Id })
		if err != nil {
			t.Fatal(when, err)
		}
		items := *page.Items.(*[]any)
		ok := page.Total == total && len(items) == len(want) && page.First && !page.Last && page.Page == 0
		for i := range min(len(items), len(want)) {
			ok = ok && items[i] == want[i]
		}
		if !ok {
			t.Errorf("%s: items %v, page %+v; want %v of %d", when, items, page, want, total)
		}
	}
	check("after reindex", total-1, 1203, 1202, 1201)

	// A row deleted behind the index's back is not returned, and Sync drops it.
	db.Model(&listing{}).Where("id = ?", 1202).Update("is_deleted", true)
	check("stale index", total-1, 1203, 1201)
	if n, err := ix.Sync(ctx, db.Where("id >= ?", 1200)); err != nil || n != 4 {
		t.Fatalf("Sync = %d, %v", n, err)
	}
	check("after sync", total-2, 1203, 1201, 1200)
	if err := ix.Delete(ctx, "1203", "999999"); err != nil {
		t.Fatal(err)
	}
	check("after delete", total-3, 1201, 1200, 1199)

	// A failed rebuild leaves the live index alone.
	boom := errors.New("boom")
	var source iter.Seq2[[]*listing, error] = func(yield func([]*listing, error) bool) { yield(nil, boom) }
	if _, err := ix.rebuild(ctx, source); !errors.Is(err, boom) {
		t.Fatalf("rebuild = %v", err)
	}
	if now, _ := c.Alias(ctx, name); now != second {
		t.Error("a failed rebuild moved the alias")
	}
}
