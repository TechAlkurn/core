package typesense

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/TechAlkurn/core/components/paginate"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// batchSize is how many rows Sync and Reindex read and write at a time.
const batchSize = 500

// IndexConfig ties model M to a collection.
type IndexConfig[M any] struct {
	// Schema.Name becomes an alias; the data lives in "<name>_<timestamp>", so
	// Reindex can swap in a new collection without downtime.
	Schema Schema
	// ID returns the primary key as a string.
	ID func(*M) string
	// Document maps a row to its document, which must have the same "id". Return
	// nil for rows that must not be searchable (e.g. soft-deleted): they are
	// removed from the index.
	Document func(*M) (any, error)
}

// Index keeps the documents of model M. Create it with NewIndex.
type Index[M any] struct {
	client *Client
	cfg    IndexConfig[M]
}

func NewIndex[M any](client *Client, cfg IndexConfig[M]) *Index[M] {
	return &Index[M]{client: client, cfg: cfg}
}

// Ensure creates an empty collection if there is none yet. It does not alter an
// existing one: after a schema change, run Reindex.
func (ix *Index[M]) Ensure(ctx context.Context) error {
	_, err := ix.client.Alias(ctx, ix.cfg.Schema.Name)
	if !IsNotFound(err) {
		return err
	}
	name, err := ix.create(ctx)
	if err != nil {
		return err
	}
	return ix.client.SetAlias(ctx, ix.cfg.Schema.Name, name)
}

func (ix *Index[M]) create(ctx context.Context) (string, error) {
	schema := ix.cfg.Schema
	schema.Name = fmt.Sprintf("%s_%d", schema.Name, time.Now().UnixNano())
	return schema.Name, ix.client.CreateCollection(ctx, schema)
}

// Save writes rows to the index, and removes those Document maps to nil.
//
// Call it after the transaction has committed and pass freshly loaded rows: a
// save made inside a transaction that rolls back would leave a wrong document.
func (ix *Index[M]) Save(ctx context.Context, items ...*M) error {
	return ix.write(ctx, ix.cfg.Schema.Name, items)
}

// Delete removes documents by id.
func (ix *Index[M]) Delete(ctx context.Context, ids ...string) error {
	return ix.client.Delete(ctx, ix.cfg.Schema.Name, ids...)
}

func (ix *Index[M]) write(ctx context.Context, collection string, items []*M) error {
	docs := make([]any, 0, len(items))
	var gone []string
	for _, item := range items {
		doc, err := ix.cfg.Document(item)
		if err != nil {
			return fmt.Errorf("typesense: document %s: %w", ix.cfg.ID(item), err)
		}
		if doc == nil {
			gone = append(gone, ix.cfg.ID(item))
			continue
		}
		docs = append(docs, doc)
	}
	return errors.Join(
		ix.client.Import(ctx, collection, docs),
		ix.client.Delete(ctx, collection, gone...),
	)
}

// Sync saves every row stmt selects, in batches, and returns how many it read.
// Run it from cron to pick up writes that bypassed Save (raw SQL, a failed
// call):
//
//	index.Sync(ctx, db.Where("updated_at >= ?", since).Preload("Location"))
//
// Hard-deleted rows are not seen by Sync; Delete them, or Reindex.
func (ix *Index[M]) Sync(ctx context.Context, stmt *gorm.DB) (int, error) {
	return ix.fill(ctx, ix.cfg.Schema.Name, rows[M](ctx, stmt))
}

// Reindex builds a new collection from the rows stmt selects, then points the
// alias at it and drops the old one. Searches keep using the old data until the
// swap, and nothing changes if it fails. Run one at a time.
//
// Rows saved while it runs go to the old collection, so follow it with a Sync
// of the rows updated since it started.
func (ix *Index[M]) Reindex(ctx context.Context, stmt *gorm.DB) (int, error) {
	return ix.rebuild(ctx, rows[M](ctx, stmt))
}

func (ix *Index[M]) rebuild(ctx context.Context, source iter.Seq2[[]*M, error]) (int, error) {
	alias := ix.cfg.Schema.Name
	old, err := ix.client.Alias(ctx, alias)
	if err != nil && !IsNotFound(err) {
		return 0, err
	}
	name, err := ix.create(ctx)
	if err != nil {
		return 0, err
	}
	n, err := ix.fill(ctx, name, source)
	if err == nil {
		err = ix.client.SetAlias(ctx, alias, name)
	}
	if err != nil {
		// Clean up even when ctx is what failed.
		return n, errors.Join(err, ix.client.DropCollection(context.WithoutCancel(ctx), name))
	}
	if old != "" {
		if err := ix.client.DropCollection(ctx, old); err != nil && !IsNotFound(err) {
			return n, fmt.Errorf("reindexed, but the old collection %s remains: %w", old, err)
		}
	}
	return n, nil
}

func (ix *Index[M]) fill(ctx context.Context, collection string, source iter.Seq2[[]*M, error]) (int, error) {
	n := 0
	for items, err := range source {
		if err != nil {
			return n, err
		}
		if err := ix.write(ctx, collection, items); err != nil {
			return n, err
		}
		n += len(items)
	}
	return n, nil
}

var errStop = errors.New("stop")

// rows reads stmt in primary key order, one batch in memory at a time.
func rows[M any](ctx context.Context, stmt *gorm.DB) iter.Seq2[[]*M, error] {
	return func(yield func([]*M, error) bool) {
		var items []*M
		err := stmt.WithContext(ctx).Model(new(M)).FindInBatches(&items, batchSize, func(*gorm.DB, int) error {
			if !yield(items, nil) {
				return errStop
			}
			return nil
		}).Error
		if err != nil && !errors.Is(err, errStop) {
			yield(nil, err)
		}
	}
}

// SearchPage runs p, loads the matching rows with stmt and returns them in rank
// order as a paginate.Page, the envelope the MySQL searches return. Put on stmt
// the Preloads transform needs, and any condition that must hold even if the
// index is stale, e.g. db.Where("is_deleted IS NULL"). A nil transform returns
// the rows as they are.
//
// On an error the host should fall back to its MySQL search.
func (ix *Index[M]) SearchPage(ctx context.Context, p Params, stmt *gorm.DB, transform func(*M) any) (paginate.Page, error) {
	if p.PerPage <= 0 {
		p.PerPage = 10
	}
	p.IncludeFields = "id"
	result, err := Search[struct {
		ID string `json:"id"`
	}](ctx, ix.client, ix.cfg.Schema.Name, p)
	if err != nil {
		return paginate.Page{}, err
	}
	ids := make([]string, len(result.Hits))
	for i, hit := range result.Hits {
		ids[i] = hit.Document.ID
	}
	found, err := ix.load(ctx, stmt, ids)
	if err != nil {
		return paginate.Page{}, err
	}
	items := make([]any, len(found))
	for i, item := range found {
		if transform != nil {
			items[i] = transform(item)
		} else {
			items[i] = item
		}
	}
	return newPage(items, result.Found, p), nil
}

// load fetches rows by primary key and restores the order of ids. Rows that are
// gone from the database are skipped.
func (ix *Index[M]) load(ctx context.Context, stmt *gorm.DB, ids []string) ([]*M, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	values := make([]any, len(ids))
	for i, id := range ids {
		values[i] = id
	}
	var items []*M
	key := clause.Column{Table: clause.CurrentTable, Name: clause.PrimaryKey}
	if err := stmt.WithContext(ctx).Model(new(M)).Where(clause.IN{Column: key, Values: values}).Find(&items).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]*M, len(items))
	for _, item := range items {
		byID[ix.cfg.ID(item)] = item
	}
	ordered := make([]*M, 0, len(items))
	for _, id := range ids {
		if item := byID[id]; item != nil {
			ordered = append(ordered, item)
		}
	}
	return ordered, nil
}
