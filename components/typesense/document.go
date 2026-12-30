package typesense

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// ImportError reports the documents a bulk import rejected; the others were
// written.
type ImportError struct {
	Failed int
	Total  int
	First  string // message of the first failure
}

func (e *ImportError) Error() string {
	return fmt.Sprintf("typesense: %d of %d documents rejected, first: %s", e.Failed, e.Total, e.First)
}

func documentsPath(collection string) string {
	return "/collections/" + url.PathEscape(collection) + "/documents"
}

// Import creates or replaces documents in one request. Each document needs a
// string "id".
func (c *Client) Import(ctx context.Context, collection string, docs []any) error {
	if len(docs) == 0 {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body) // writes one document per line, as the API wants
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return fmt.Errorf("typesense: encode document: %w", err)
		}
	}
	data, err := c.do(ctx, http.MethodPost, documentsPath(collection)+"/import",
		url.Values{"action": {"upsert"}}, body.Bytes(), "text/plain", c.cfg.ImportTimeout)
	if err != nil {
		return err
	}
	// The status is 200 even when documents are rejected: read every line.
	fail := &ImportError{Total: len(docs)}
	ok := 0
	for line := range bytes.Lines(data) {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var out struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(line, &out); err != nil {
			return fmt.Errorf("typesense: decode import result: %w", err)
		}
		if out.Success {
			ok++
		} else if fail.First == "" {
			fail.First = out.Error
		}
	}
	if fail.Failed = len(docs) - ok; fail.Failed > 0 {
		return fail
	}
	return nil
}

// Upsert creates or fully replaces one document.
func (c *Client) Upsert(ctx context.Context, collection string, doc any) error {
	return c.json(ctx, http.MethodPost, documentsPath(collection), url.Values{"action": {"upsert"}}, doc, nil)
}

// Delete removes documents by id. Ids that do not exist are ignored.
func (c *Client) Delete(ctx context.Context, collection string, ids ...string) error {
	// The filter travels in the URL, so keep each request short.
	const chunk = 50
	for len(ids) > 0 {
		n := min(chunk, len(ids))
		query := url.Values{"filter_by": {In("id", ids[:n]...)}}
		if err := c.json(ctx, http.MethodDelete, documentsPath(collection), query, nil, nil); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}
