package typesense

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/TechAlkurn/core/lib"
)

// ErrUnsupported is returned by CatalogQuery for a request the index cannot
// answer. It is not a failure: run the MySQL search instead.
var ErrUnsupported = errors.New("typesense: not answered by the catalog index")

// CatalogColumns are the user_catalog columns indexed as they are. The JSON
// names equal the column names; NewCatalogDocument fills them.
type CatalogColumns struct {
	Title                  *string `json:"title,omitempty"`
	Description            *string `json:"description,omitempty"`
	Organization           *string `json:"organization,omitempty"`
	PropertyPurpose        *string `json:"property_purpose,omitempty"`
	PropertyClassification *string `json:"property_classification,omitempty"`
	PropertyType           *string `json:"property_type,omitempty"`
	PropertyCategory       *string `json:"property_category,omitempty"`
	CurrencyCode           *string `json:"currency_code,omitempty"`

	OwnerId            *int64 `json:"owner_id,omitempty"`
	CategoryId         *int64 `json:"category_id,omitempty"`
	SubCategoryId      *int64 `json:"sub_category_id,omitempty"`
	NumberOfMinimum    *int64 `json:"number_of_minimum,omitempty"`
	NumberOfMaximum    *int64 `json:"number_of_maximum,omitempty"`
	NumberOfFloors     *int64 `json:"number_of_floors,omitempty"`
	NumberOfRooms      *int64 `json:"number_of_rooms,omitempty"`
	NumberOfBathrooms  *int64 `json:"number_of_bathrooms,omitempty"`
	NumberOfApartments *int64 `json:"number_of_apartments,omitempty"`
	NumberOfElevators  *int64 `json:"number_of_elevators,omitempty"`
	NumberOfPumps      *int64 `json:"number_of_pumps,omitempty"`
	NumberOfTrees      *int64 `json:"number_of_trees,omitempty"`
	AgeOfBuilding      *int64 `json:"age_of_building,omitempty"`
	Status             *int64 `json:"status,omitempty"`
	StatusOfUse        *int64 `json:"status_of_use,omitempty"`
	InStock            *int64 `json:"in_stock,omitempty"`
	IsAvailable        *int64 `json:"is_available,omitempty"`
	IsAvailableLoan    *int64 `json:"is_available_loan,omitempty"`
	IsPublish          *int64 `json:"is_publish,omitempty"`
	IsPublic           *int64 `json:"is_public,omitempty"`
	IsAccepted         *int64 `json:"is_accepted,omitempty"`
	IsClosed           *int64 `json:"is_closed,omitempty"`
	IsVerified         *int64 `json:"is_verified,omitempty"`
	IsFurnished        *int64 `json:"is_furnished,omitempty"`
	IsFurniture        *int64 `json:"is_furniture,omitempty"`
	IsAc               *int64 `json:"is_ac,omitempty"`
	IsSwap             *int64 `json:"is_swap,omitempty"`
	Viewed             int64  `json:"viewed"`
	RecreatedAt        int64  `json:"recreated_at"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

// CatalogDocument is one property in the index.
type CatalogDocument struct {
	CatalogColumns
	ID          string   `json:"id"`
	PriceMinor  int64    `json:"price_minor"` // see Minor
	IsFeatured  bool     `json:"is_featured"`
	Tags        []string `json:"tags,omitempty"`
	Agreements  []string `json:"agreements"` // agreement_status values the row matches
	AmenityIds  []int64  `json:"amenity_ids,omitempty"`
	HasVideo    bool     `json:"has_video"`
	Address     string   `json:"address,omitempty"` // apt number, address lines and location, joined
	City        string   `json:"city,omitempty"`
	StateCode   string   `json:"state_code,omitempty"`
	CountryCode string   `json:"country_code,omitempty"`
	// Geo lists {latitude, longitude} pairs.
	Geo    [][2]float64   `json:"geo,omitempty"`
	Prices []CatalogPrice `json:"prices,omitempty"`
}

// CatalogPrice is one user_catalog_price row; Type is the period ("monthly").
type CatalogPrice struct {
	Type        string `json:"type"`
	AmountMinor int64  `json:"amount_minor"`
}

// Minor converts a decimal(15,2) amount to hundredths. Typesense floats are
// 32-bit and lose units above 16 million, so prices are indexed as integers.
func Minor(amount float64) int64 { return int64(math.Round(amount * 100)) }

// NewCatalogDocument fills every field that comes from the user_catalog row
// itself; row is the host's model, read through its JSON names. The caller adds
// what lives in other tables: AmenityIds, HasVideo, Address, City, StateCode,
// CountryCode, Geo and Prices. A field left out never matches its filter.
func NewCatalogDocument(row any) (*CatalogDocument, error) {
	data, err := json.Marshal(row)
	if err != nil {
		return nil, err
	}
	var r struct {
		CatalogColumns
		ID              int64   `json:"id"`
		Price           float64 `json:"price"`
		Tags            string  `json:"tags"`
		IsFeatured      int64   `json:"is_featured"`
		UserId          *int64  `json:"user_id"`
		ManagerId       *int64  `json:"manager_id"`
		AgreementId     *int64  `json:"agreement_id"`
		AgreementStatus *int64  `json:"agreement_status"`
		ContractId      *int64  `json:"contract_id"`
		ContractStatus  *int64  `json:"contract_status"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("typesense: catalog row: %w", err)
	}
	if r.ID == 0 {
		return nil, errors.New("typesense: catalog row has no id")
	}
	doc := &CatalogDocument{
		CatalogColumns: r.CatalogColumns,
		ID:             strconv.FormatInt(r.ID, 10),
		PriceMinor:     Minor(r.Price),
		IsFeatured:     r.IsFeatured == 1,
		Tags:           parseTags(r.Tags),
		Agreements:     []string{},
	}

	// The host's agreement_status rules (_filterByAgreementStatus). Statuses are
	// USER_CATALOG_ORDERS_REFERENCE_STATUS_*: 1 pending, 2 confirmed, 4 accept.
	is := func(v *int64, any ...int64) bool { return v != nil && slices.Contains(any, *v) }
	managed := r.ContractId != nil && is(r.ContractStatus, 2)
	notManaged := r.ContractId == nil ||
		(is(r.ContractStatus, 1, 4) && r.ManagerId != nil) ||
		(r.ManagerId == nil && r.UserId != nil && is(r.OwnerId, *r.UserId))
	rented := r.AgreementId != nil && is(r.AgreementStatus, 2)
	for _, s := range []struct {
		name string
		on   bool
	}{
		{"managed", managed},
		{"not-managed", notManaged},
		{"rented", rented},
		{"not-rented", r.AgreementId == nil || *r.AgreementId == 0},
		{"rented-not-managed", rented && notManaged},
	} {
		if s.on {
			doc.Agreements = append(doc.Agreements, s.name)
		}
	}
	return doc, nil
}

// parseTags reads the tags column: a JSON array, or a comma-separated list.
func parseTags(s string) []string {
	var list []any
	if json.Unmarshal([]byte(s), &list) != nil {
		for _, tag := range strings.Split(s, ",") {
			list = append(list, tag)
		}
	}
	var tags []string
	for _, v := range list {
		if tag := strings.TrimSpace(fmt.Sprint(v)); v != nil && tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

var (
	catalogExact = []string{"property_purpose", "property_classification", "property_type",
		"property_category", "currency_code"}
	catalogNumeric = []string{"owner_id", "category_id", "sub_category_id",
		"number_of_minimum", "number_of_maximum", "number_of_floors", "number_of_rooms",
		"number_of_bathrooms", "number_of_apartments", "number_of_elevators", "number_of_pumps",
		"number_of_trees", "age_of_building", "status", "status_of_use", "in_stock", "is_available",
		"is_available_loan", "is_publish", "is_public", "is_accepted", "is_closed", "is_verified",
		"is_furnished", "is_furniture", "is_ac", "is_swap"}
	catalogDates = []string{"recreated_at", "created_at", "updated_at"}
	// catalogSort maps a sort column to its field.
	catalogSort = map[string]string{"price": "price_minor", "viewed": "viewed", "recreated_at": "recreated_at",
		"created_at": "created_at", "updated_at": "updated_at", "number_of_rooms": "number_of_rooms",
		"number_of_bathrooms": "number_of_bathrooms"}
	catalogAgreements = []string{"managed", "not-managed", "rented", "not-rented", "rented-not-managed"}
)

// CatalogSchema is the collection for CatalogDocument. locale selects the
// tokenizer of the text fields, e.g. "ar"; "" suits English and most
// space-separated languages.
func CatalogSchema(name, locale string) Schema {
	s := Schema{Name: name, DefaultSortingField: "recreated_at", EnableNestedFields: true}
	for _, f := range []string{"title", "description", "organization", "address", "city"} {
		s.Fields = append(s.Fields, Field{Name: f, Type: "string", Optional: true, Locale: locale, Facet: f == "city"})
	}
	for _, f := range append([]string{"state_code", "country_code"}, catalogExact...) {
		s.Fields = append(s.Fields, Field{Name: f, Type: "string", Optional: true, Facet: true})
	}
	for _, f := range catalogNumeric {
		s.Fields = append(s.Fields, Field{Name: f, Type: "int64", Optional: true, Facet: true})
	}
	for _, f := range append([]string{"viewed", "price_minor"}, catalogDates...) {
		s.Fields = append(s.Fields, Field{Name: f, Type: "int64"})
	}
	s.Fields = append(s.Fields,
		Field{Name: "is_featured", Type: "bool"},
		Field{Name: "has_video", Type: "bool"},
		Field{Name: "tags", Type: "string[]", Optional: true, Facet: true},
		Field{Name: "agreements", Type: "string[]", Facet: true},
		Field{Name: "amenity_ids", Type: "int64[]", Optional: true, Facet: true},
		Field{Name: "geo", Type: "geopoint[]", Optional: true},
		Field{Name: "prices", Type: "object[]", Optional: true},
	)
	return s
}

// CatalogOptions adjusts CatalogQuery.
type CatalogOptions struct {
	RadiusMiles float64  // for q_latitude/q_longitude; 0 ignores them, as the host does
	Ignore      []string // extra parameters that do not affect the result
}

// CatalogQuery translates the query string of the public catalog search into
// Params. Any parameter it does not know, including the per-user lists
// (key=listing, favorite, ...), gives ErrUnsupported naming the parameter,
// rather than a result that silently ignored a filter.
//
// Differences from the MySQL search, all deliberate:
//   - q also searches organization, city, address, tags and description, allows
//     typos, and matches whole words (the last one by prefix) rather than any
//     substring. Results are then ranked by relevance, newest among equals.
//   - address, city, state and country match whole words, not substrings.
//   - min_price without max_price has no upper limit (MySQL returns nothing).
func CatalogQuery(query url.Values, opt CatalogOptions) (Params, error) {
	p := Params{}
	var filters []string
	unsupported := func(name string) (Params, error) {
		return Params{}, fmt.Errorf("%w: %s=%q", ErrUnsupported, name, query.Get(name))
	}

	for name := range query {
		value := strings.TrimSpace(query.Get(name))
		if value == "" || slices.Contains(opt.Ignore, name) {
			continue
		}
		if name != "q" && strings.Trim(value, "`, ") == "" {
			return unsupported(name) // nothing left once quoted
		}
		switch name {
		case "lg", "is_map", "user_id", "is_featured", "q", "page", "size", "sort", "order",
			"min_price", "max_price", "period", "q_latitude", "q_longitude":
			// Either without effect on this search or handled below.
		case "key":
			if value != "search" {
				return unsupported(name)
			}
		case "q_location":
			filters = append(filters, Contains("address", value))
		case "q_location_city":
			filters = append(filters, Contains("city", value))
		case "q_location_state_code":
			filters = append(filters, Eq("state_code", value))
		case "q_location_country_code":
			filters = append(filters, In("country_code", strings.Split(value, ",")...))
		case "tags":
			filters = append(filters, In("tags", strings.Fields(value)...))
		case "agreement_status":
			if !slices.Contains(catalogAgreements, value) {
				return unsupported(name)
			}
			filters = append(filters, Eq("agreements", value))
		case "amenities":
			ids, err := parseInts(value)
			if err != nil {
				return unsupported(name)
			}
			filters = append(filters, InNum("amenity_ids", ids...))
		case "photo_video":
			if n, err := strconv.Atoi(value); err != nil {
				return unsupported(name)
			} else if n != 0 {
				filters = append(filters, True("has_video"))
			}
		case "posted_at":
			from, err := lib.Strtotime(value)
			if err != nil {
				return unsupported(name)
			}
			filters = append(filters, Gte("created_at", from), Lte("created_at", from+86400))
		default:
			switch {
			case slices.Contains(catalogExact, name):
				filters = append(filters, Eq(name, value))
			case slices.Contains(catalogNumeric, name):
				ids, err := parseInts(value)
				if err != nil {
					return unsupported(name)
				}
				filters = append(filters, InNum(name, ids...))
			default:
				return unsupported(name)
			}
		}
	}

	// Price, on the row or on the user_catalog_price of the given period.
	field, period := "price_minor", strings.TrimSpace(query.Get("period"))
	if period != "" {
		field = "amount_minor"
	}
	var price []string
	for _, b := range []struct {
		name  string
		bound func(string, int64) string
	}{{"min_price", Gte[int64]}, {"max_price", Lte[int64]}} {
		if value := strings.TrimSpace(query.Get(b.name)); value != "" {
			// Beyond 1e15 the hundredths no longer fit the column or a float64.
			amount, err := strconv.ParseFloat(value, 64)
			if err != nil || !(amount >= 0 && amount <= 1e15) {
				return unsupported(b.name)
			}
			if amount > 0 {
				price = append(price, b.bound(field, Minor(amount)))
			}
		}
	}
	if period != "" {
		filters = append(filters, Nested("prices", append(price, Eq("type", period))...))
	} else {
		filters = append(filters, price...)
	}

	if lat, lng := query.Get("q_latitude"), query.Get("q_longitude"); lat != "" && lng != "" && opt.RadiusMiles > 0 {
		la, err1 := strconv.ParseFloat(lat, 64)
		ln, err2 := strconv.ParseFloat(lng, 64)
		if err1 != nil || err2 != nil || !(math.Abs(la) <= 90) || !(math.Abs(ln) <= 180) {
			return unsupported("q_latitude")
		}
		filters = append(filters, NearMiles("geo", la, ln, opt.RadiusMiles))
	}

	slices.Sort(filters) // map order is random; keep the query stable
	p.FilterBy = And(filters...)

	if p.Q = strings.TrimSpace(query.Get("q")); p.Q != "" {
		all := 0
		p.DropTokensThreshold = &all
		p.QueryBy = "title,organization,city,address,tags,description"
		p.QueryByWeights = "6,3,3,2,2,1"
	}

	sort, ok := catalogSortBy(query, p.Q != "")
	if !ok {
		return unsupported("sort")
	}
	p.SortBy = sort

	// Same paging parameters as components/paginate: page starts at 0.
	page, _ := strconv.Atoi(query.Get("page"))
	size, _ := strconv.Atoi(query.Get("size"))
	if size == -1 || size > MaxPerPage {
		return unsupported("size")
	}
	if size <= 0 {
		size = 10
	}
	p.Page, p.PerPage = max(page, 0)+1, size
	return p, nil
}

// catalogSortBy maps ?sort=-price,created_at. Without it, the order is featured
// first when is_featured=1, then relevance when there is a text query, then
// newest.
func catalogSortBy(query url.Values, text bool) (string, bool) {
	var parts []string
	if query.Get("sort") == "" {
		if query.Get("is_featured") == "1" {
			parts = append(parts, "is_featured:desc")
		}
		if text {
			// Buckets group similar scores, so the date decides among them.
			parts = append(parts, "_text_match(buckets: 10):desc")
		}
		return strings.Join(append(parts, "recreated_at:desc"), ","), true
	}
	for _, col := range strings.Split(query.Get("sort"), ",") {
		dir := "asc"
		if strings.EqualFold(query.Get("order"), "desc") {
			dir = "desc"
		}
		if col = strings.TrimSpace(col); strings.HasPrefix(col, "-") {
			col, dir = col[1:], "desc"
		}
		if col == "" {
			continue
		}
		field, ok := catalogSort[col]
		if !ok {
			return "", false
		}
		parts = append(parts, field+":"+dir)
	}
	return strings.Join(parts, ","), len(parts) <= 3 // the server's limit
}

func parseInts(s string) ([]int64, error) {
	var out []int64
	for _, part := range strings.Split(s, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}
