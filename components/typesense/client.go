// Package typesense is a small client for the Typesense search server
// (https://typesense.org) plus a typed index that keeps a collection in step
// with a GORM model.
//
// MySQL stays the source of truth. Typesense only answers "which ids match, in
// what order"; Index.SearchPage then loads those rows through GORM, so the JSON
// a host returns does not change:
//
//	client, err := typesense.NewFromEnv() // TYPESENSE_HOST, TYPESENSE_API_KEY
//	index := typesense.NewIndex(client, typesense.IndexConfig[model.UserCatalog]{
//		Schema:   typesense.CatalogSchema("user_catalog", ""),
//		ID:       func(m *model.UserCatalog) string { return strconv.Itoa(int(m.Id)) },
//		Document: catalogDocument, // see catalog.go
//	})
//
// Files: client.go (HTTP), collection.go (schemas, aliases), document.go
// (writes), filter.go (safe filter_by), search.go (queries), index.go (typed
// index, reindex), catalog.go (property catalog schema and query mapping).
package typesense

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// ErrNotConfigured is returned by NewFromEnv when the env vars are missing, so
// a host can run without Typesense and keep using MySQL.
var ErrNotConfigured = errors.New("typesense: TYPESENSE_HOST and TYPESENSE_API_KEY are required")

// Config describes the server. Nodes and APIKey are required.
type Config struct {
	Nodes         []string      // base URLs, e.g. "http://typesense:8108"; more than one for a cluster
	APIKey        string        // server-side key; never send it to a browser
	Timeout       time.Duration // per attempt; 3s when 0
	ImportTimeout time.Duration // per attempt for bulk writes; 2m when 0
	Retries       int           // extra attempts after a network error or 5xx; 2 when 0, negative for none
	HTTPClient    *http.Client  // optional
}

// Client is safe for concurrent use. Create one and share it.
type Client struct {
	cfg  Config
	http *http.Client
	next atomic.Uint32 // node to try first; moved on failure
}

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("typesense: %d %s", e.Status, e.Message)
}

// IsNotFound reports whether err is a 404 from the server.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// New validates cfg and returns a Client. It does not contact the server; use
// Health for that.
func New(cfg Config) (*Client, error) {
	nodes := make([]string, 0, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
		node = strings.TrimRight(strings.TrimSpace(node), "/")
		if node == "" {
			continue
		}
		if u, err := url.Parse(node); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("typesense: invalid node %q, want http(s)://host:port", node)
		}
		nodes = append(nodes, node)
	}
	if len(nodes) == 0 || cfg.APIKey == "" {
		return nil, ErrNotConfigured
	}
	cfg.Nodes = nodes
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if cfg.ImportTimeout <= 0 {
		cfg.ImportTimeout = 2 * time.Minute
	}
	if cfg.Retries == 0 {
		cfg.Retries = 2
	}
	c := &Client{cfg: cfg, http: cfg.HTTPClient}
	if c.http == nil {
		c.http = &http.Client{}
	}
	return c, nil
}

// NewFromEnv reads TYPESENSE_HOST (comma-separated base URLs) and
// TYPESENSE_API_KEY.
func NewFromEnv() (*Client, error) {
	return New(Config{
		Nodes:  strings.Split(os.Getenv("TYPESENSE_HOST"), ","),
		APIKey: os.Getenv("TYPESENSE_API_KEY"),
	})
}

// Health returns nil when the server is ready to serve.
func (c *Client) Health(ctx context.Context) error {
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.json(ctx, http.MethodGet, "/health", nil, nil, &out); err != nil {
		return err
	}
	if !out.OK {
		return errors.New("typesense: server is not healthy")
	}
	return nil
}

// json sends in (when not nil) as JSON and decodes the answer into out.
func (c *Client) json(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("typesense: encode request: %w", err)
		}
	}
	data, err := c.do(ctx, method, path, query, body, "application/json", c.cfg.Timeout)
	if err != nil || out == nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("typesense: decode response: %w", err)
	}
	return nil
}

// do sends the request, moving to the next node after a network error or 5xx.
// Every call this package makes can safely be repeated.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body []byte, contentType string, timeout time.Duration) ([]byte, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var last error
	for attempt := 0; ; attempt++ {
		n := c.next.Load()
		data, err := c.once(ctx, method, c.cfg.Nodes[int(n)%len(c.cfg.Nodes)]+path, body, contentType, timeout)
		if err == nil {
			return data, nil
		}
		last = err
		var api *APIError
		if ctx.Err() != nil || (errors.As(err, &api) && api.Status < 500) || attempt >= c.cfg.Retries {
			return nil, last
		}
		c.next.CompareAndSwap(n, n+1)
		select {
		case <-ctx.Done():
			return nil, last
		case <-time.After(time.Duration(attempt+1) * 100 * time.Millisecond):
		}
	}
}

func (c *Client) once(ctx context.Context, method, target string, body []byte, contentType string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("typesense: %w", err)
	}
	req.Header.Set("X-TYPESENSE-API-KEY", c.cfg.APIKey)
	if len(body) > 0 {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("typesense: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("typesense: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &APIError{Status: resp.StatusCode, Message: errorMessage(data)}
	}
	return data, nil
}

func errorMessage(data []byte) string {
	var out struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &out) == nil && out.Message != "" {
		return out.Message
	}
	return strings.TrimSpace(string(data[:min(len(data), 300)]))
}
