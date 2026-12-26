package sqlite

import (
	"context"
	"database/sql"
	"strings"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

// Bound accumulated document data while allowing one oversized record to advance the page.
const pageDataLimit = 8 << 20

func (d *DB) Find(ctx context.Context, q store.FindQuery) (page store.Page, err error) {
	tx, err := d.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, mapError(err)
	}
	page, err = findIn(ctx, tx, q)
	if err != nil {
		_ = tx.Rollback()
		return page, err
	}
	return page, mapError(tx.Commit())
}

func findIn(ctx context.Context, tx querier, q store.FindQuery) (page store.Page, err error) {
	if err = validateSchema(q.Schema); err != nil {
		return page, err
	}
	tbl, _ := table(q.Schema.Name)
	c := compiler{ctx: ctx, db: tx}
	if q.Access != nil {
		c.tenant = q.Access.Tenant
	}
	where, args, err := c.compileFilter(q.Schema, q.Filter)
	if err != nil {
		return page, err
	}
	access, accessArgs, err := c.compileAccess(q.Schema, q.Access, nil)
	if err != nil {
		return page, err
	}
	where = "(" + where + ") AND (" + access + ")"
	args = append(args, accessArgs...)
	if q.Search != nil {
		if _, err = getEntity(ctx, tx, q.Schema.Name); err != nil {
			return page, err
		}
		return searchIn(ctx, tx, q, where, args)
	}
	sort, keys, err := orderKeys(q.Schema, q.Sort)
	if err != nil {
		return page, err
	}
	if _, err = getEntity(ctx, tx, q.Schema.Name); err != nil {
		return page, err
	}
	if q.Count {
		var total int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE "+where, args...).Scan(&total); err != nil {
			return page, mapError(err)
		}
		page.Total = &total
	}
	if q.Cursor != "" {
		values, e := decodeCursor(ctx, tx, tbl, q.Cursor, q.Schema, sort, keys, access, accessArgs)
		if e != nil {
			return page, e
		}
		clause, params := afterCursor(keys, values)
		where = "(" + where + ") AND " + clause
		args = append(args, params...)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, pageSQL(tbl, where, keys), args...)
	if err != nil {
		return page, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	page.Records = []store.Record{}
	var last []any
	var bytes int
	for rows.Next() {
		if len(page.Records) == limit {
			page.NextCursor, err = encodeCursor(q.Schema.Name, sort, last, page.Records[len(page.Records)-1].ID)
			if err != nil {
				return page, err
			}
			break
		}
		values := make([]any, len(keys))
		dest := make([]any, len(keys))
		for i := range values {
			dest[i] = &values[i]
		}
		r, e := recordScan(rows, dest...)
		if e != nil {
			return page, e
		}
		if len(page.Records) > 0 && bytes+len(r.Data) > pageDataLimit {
			page.NextCursor, err = encodeCursor(q.Schema.Name, sort, last, page.Records[len(page.Records)-1].ID)
			if err != nil {
				return page, err
			}
			break
		}
		bytes += len(r.Data)
		page.Records = append(page.Records, r)
		last = values
	}
	if err = rows.Err(); err != nil {
		return page, mapError(err)
	}
	if err = rows.Close(); err != nil {
		return page, mapError(err)
	}
	return page, nil
}

// FindInvalid reads a bounded page in ID order using the read pool.
func (d *DB) FindInvalid(ctx context.Context, name string, limit int, cursor string, tenant *string) (store.Page, error) {
	var access *store.Access
	if tenant != nil {
		access = &store.Access{Tenant: *tenant, Deny: *tenant == ""}
	}
	return d.Find(ctx, store.FindQuery{Schema: store.EntitySchema{Name: name, TenantScoped: true}, Filter: &query.Filter{Field: "invalid_since", Op: "gt", Value: 0}, Access: access, Sort: []query.SortKey{{Field: "id"}}, Limit: limit, Cursor: cursor})
}

func pageSQL(tbl, where string, keys []orderKey) string {
	columns := []string{recordColumns}
	order := []string{}
	for _, k := range keys {
		columns = append(columns, k.expr)
		direction := " ASC"
		if k.desc {
			direction = " DESC"
		}
		order = append(order, k.expr+direction)
	}
	return "SELECT " + strings.Join(columns, ",") + " FROM " + tbl + " WHERE " + where + " ORDER BY " + strings.Join(order, ",") + " LIMIT ?"
}
