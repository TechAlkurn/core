package typesense

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/TechAlkurn/core/components/paginate"
)

// MaxPerPage is the most hits Typesense returns for one page.
const MaxPerPage = 250

// Params is a search request; see
// https://typesense.org/docs/latest/api/search.html.
type Params struct {
	Q              string `json:"q"` // "*" (everything) when empty
	QueryBy        string `json:"query_by,omitempty"`
	QueryByWeights string `json:"query_by_weights,omitempty"`
	FilterBy       string `json:"filter_by,omitempty"` // build it with Eq, In, And, ...
	SortBy         string `json:"sort_by,omitempty"`   // at most 3 fields
	FacetBy        string `json:"facet_by,omitempty"`
	IncludeFields  string `json:"include_fields,omitempty"`
	Page           int    `json:"page,omitempty"` // starts at 1
	PerPage        int    `json:"per_page,omitempty"`
	// DropTokensThreshold: 0 requires every word of Q to match; nil keeps the
	// server default, which drops words when there are few results.
	DropTokensThreshold *int `json:"drop_tokens_threshold,omitempty"`
}

// Result is a page of documents of type D.
type Result[D any] struct {
	Found  int64    `json:"found"`
	TookMs int      `json:"search_time_ms"`
	Hits   []Hit[D] `json:"hits"`
	Facets []Facet  `json:"facet_counts"`
}

type Hit[D any] struct {
	Document D `json:"document"`
}

// Facet holds the counts for one field of Params.FacetBy.
type Facet struct {
	Field  string `json:"field_name"`
	Counts []struct {
		Value string `json:"value"`
		Count int64  `json:"count"`
	} `json:"counts"`
}

// Search queries a collection or alias.
func Search[D any](ctx context.Context, c *Client, collection string, p Params) (*Result[D], error) {
	if p.Q == "" {
		p.Q = "*"
	}
	// multi_search is a POST, so long filters do not hit the URL length limit.
	request := map[string]any{"searches": []any{struct {
		Collection string `json:"collection"`
		Params
	}{collection, p}}}
	var out struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := c.json(ctx, http.MethodPost, "/multi_search", nil, request, &out); err != nil {
		return nil, err
	}
	if len(out.Results) != 1 {
		return nil, errors.New("typesense: unexpected multi_search response")
	}
	// A failed search is reported in its result, under a 200 status.
	var fail struct {
		Code  int    `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(out.Results[0], &fail); err != nil {
		return nil, err
	}
	if fail.Error != "" {
		return nil, &APIError{Status: fail.Code, Message: fail.Error}
	}
	result := &Result[D]{}
	if err := json.Unmarshal(out.Results[0], result); err != nil {
		return nil, err
	}
	return result, nil
}

// newPage builds the same envelope as components/paginate, whose pages start
// at 0.
func newPage(items []any, found int64, p Params) paginate.Page {
	number, size := int64(max(p.Page, 1)-1), int64(p.PerPage)
	page := paginate.Page{Items: &items, Page: number, Size: size, Total: found, Visible: int64(len(items))}
	page.TotalPages = (found + size - 1) / size
	page.MaxPage = max(page.TotalPages-1, 0)
	page.First = number == 0
	page.Last = number >= page.MaxPage
	return page
}
