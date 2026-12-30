package typesense

import (
	"context"
	"net/http"
	"net/url"
)

// Schema defines a collection.
type Schema struct {
	Name                string  `json:"name"`
	Fields              []Field `json:"fields"`
	DefaultSortingField string  `json:"default_sorting_field,omitempty"`
	EnableNestedFields  bool    `json:"enable_nested_fields,omitempty"`
}

// Field is one schema field. Type is a Typesense type such as "string",
// "string[]", "int32", "int64", "float", "bool", "geopoint[]" or "object[]".
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Facet    bool   `json:"facet,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Sort     *bool  `json:"sort,omitempty"`   // default: on for numbers, off for strings
	Locale   string `json:"locale,omitempty"` // tokenizer language, e.g. "ar"
}

// CreateCollection creates a collection; it fails with a 409 if it exists.
func (c *Client) CreateCollection(ctx context.Context, schema Schema) error {
	return c.json(ctx, http.MethodPost, "/collections", nil, schema, nil)
}

// DropCollection deletes a collection and its documents.
func (c *Client) DropCollection(ctx context.Context, name string) error {
	return c.json(ctx, http.MethodDelete, "/collections/"+url.PathEscape(name), nil, nil, nil)
}

// Alias returns the collection an alias points to; see IsNotFound.
func (c *Client) Alias(ctx context.Context, name string) (string, error) {
	var out struct {
		CollectionName string `json:"collection_name"`
	}
	err := c.json(ctx, http.MethodGet, "/aliases/"+url.PathEscape(name), nil, nil, &out)
	return out.CollectionName, err
}

// SetAlias points an alias at a collection, atomically replacing any old target.
func (c *Client) SetAlias(ctx context.Context, name, collection string) error {
	return c.json(ctx, http.MethodPut, "/aliases/"+url.PathEscape(name), nil,
		map[string]string{"collection_name": collection}, nil)
}
