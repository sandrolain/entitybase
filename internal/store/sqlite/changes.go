package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func (d *DB) ListChanges(ctx context.Context, q store.ChangesQuery) (page store.ChangesPage, err error) {
	err = d.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		page, err = view.ListChanges(ctx, q)
		return err
	})
	return page, err
}

func (v readSnapshot) ListChanges(ctx context.Context, q store.ChangesQuery) (store.ChangesPage, error) {
	return listChanges(ctx, v.tx, q)
}

func listChanges(ctx context.Context, db querier, q store.ChangesQuery) (store.ChangesPage, error) {
	if q.Since < 0 || q.W < 0 || q.After.Seq < 0 {
		return store.ChangesPage{}, store.ErrInvalidCursor
	}
	if _, err := getEntity(ctx, db, q.Schema.Name); err != nil {
		return store.ChangesPage{}, err
	}
	current, purged, err := changeWatermarks(ctx, db, q)
	if err != nil {
		return store.ChangesPage{}, err
	}
	if q.Since > current || q.W > current ||
		(q.Incremental || q.Since > 0) && q.Since < purged {
		return store.ChangesPage{}, store.ErrGone
	}
	if q.W == 0 {
		q.W = current
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, 200)
	stmt, args, err := (compiler{ctx: ctx, db: db}).changesSQL(q)
	if err != nil {
		return store.ChangesPage{}, err
	}
	page := store.ChangesPage{W: q.W, Changes: []store.Change{}}
	positions, ids, more, err := readChanges(ctx, db, stmt, args, q.Limit)
	if err != nil {
		return store.ChangesPage{}, err
	}
	page.More = more
	records, err := visibleRecords(ctx, db, q.Schema, ids, nil)
	if err != nil {
		return store.ChangesPage{}, err
	}
	for _, pos := range positions {
		change := store.Change{ChangePosition: pos.ChangePosition}
		if pos.visible {
			record, ok := records[pos.ID]
			if !ok {
				return store.ChangesPage{}, store.ErrNotFound
			}
			change.Record = &record
		}
		page.Changes = append(page.Changes, change)
	}
	return page, nil
}

type changeRow struct {
	store.ChangePosition
	visible bool
}

func readChanges(ctx context.Context, db querier, stmt string, args []any, limit int) ([]changeRow, []string, bool, error) {
	rows, err := db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, nil, false, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	var positions []changeRow
	var ids []string
	var bytes int64
	for rows.Next() {
		if len(positions) == limit {
			return positions, ids, true, mapError(rows.Close())
		}
		var pos changeRow
		var size sql.NullInt64
		if err := rows.Scan(&pos.ID, &pos.Seq, &size); err != nil {
			return nil, nil, false, mapError(err)
		}
		// Select the prefix before fetching document data, as in ordinary pages.
		if len(positions) > 0 && bytes+size.Int64 > pageDataLimit {
			return positions, ids, true, mapError(rows.Close())
		}
		bytes += size.Int64
		pos.visible = size.Valid
		positions = append(positions, pos)
		if pos.visible {
			ids = append(ids, pos.ID)
		}
	}
	return positions, ids, false, mapError(rows.Err())
}

func (c compiler) changesSQL(q store.ChangesQuery) (string, []any, error) {
	if err := validateSchema(q.Schema); err != nil {
		return "", nil, err
	}
	source, _ := table(q.Schema.Name)
	access, args, err := c.compileAccess(q.Schema, q.Access, nil)
	if err != nil {
		return "", nil, err
	}
	// For a given ID, max(seq) passes the cursor exactly when at least
	// one candidate passes it. Drop the others before grouping.
	params := []any{q.Tenant, max(q.Since, q.After.Seq-1), q.W, q.After.Seq, q.After.ID}
	tenantSQL := func(alias string) string {
		if !q.Schema.TenantScoped {
			return ""
		}
		return alias + ".tenant_id IS bounds.tenant AND "
	}
	rangeSQL := func(seq, id string) string {
		return seq + ">bounds.lower AND " + seq + "<=bounds.upper AND (" + seq + "," + id + ")>(bounds.after_seq,bounds.after_id)"
	}
	candidates := []string{"SELECT " + source + ".id," + source + ".change_seq AS seq FROM bounds CROSS JOIN " +
		source + " INDEXED BY " + quote("idx_change_"+q.Schema.Name) + " WHERE " +
		tenantSQL(source) + rangeSQL(source+".change_seq", source+".id")}
	withinWindow := []string{source + ".change_seq<=bounds.upper"}

	fields := map[string]struct{}{}
	if q.Access != nil {
		changeRelations(q.Access.Rule, fields)
	}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		rel := q.Schema.Relations[field]
		expr, err := resolve(q.Schema, field)
		if err != nil || rel.Kind != "one" || expr.kind != "string" || expr.guard == "1" {
			return "", nil, fmt.Errorf("invalid change relation %q", field)
		}
		target, err := table(rel.Entity)
		if err != nil {
			return "", nil, err
		}
		// Start at changed targets, then seek their referents using the
		// same canonical expression as the relation index. Unary + removes
		// the affinity of target.id so SQLite can seek the expression index.
		candidates = append(candidates, "SELECT ref.id,target.change_seq FROM bounds CROSS JOIN "+
			"(SELECT id,tenant_id,change_seq FROM "+target+" INDEXED BY "+quote("idx_change_"+rel.Entity)+") AS target CROSS JOIN "+
			source+" AS ref INDEXED BY "+quote(indexName(q.Schema.Name, field))+" WHERE "+
			tenantSQL("target")+tenantSQL("ref")+expr.canonical()+"=+target.id AND "+rangeSQL("target.change_seq", "ref.id"))
		// A candidate may have another dependency beyond W. Probe by ID
		// so it is deferred as a whole rather than emitted at an older seq.
		path := "'$." + field + "'"
		withinWindow = append(withinWindow, "NOT EXISTS (SELECT 1 FROM "+target+" AS newer WHERE newer.id=json_extract("+
			source+".data,"+path+") AND json_type("+source+".data,"+path+")='text' AND "+tenantSQL("newer")+"newer.change_seq>bounds.upper)")
	}
	stmt := `WITH bounds(tenant,lower,upper,after_seq,after_id) AS (VALUES(NULLIF(?,''),?,?,?,?)),
	candidates(id,seq) AS (` + strings.Join(candidates, " UNION ALL ") + `),
	live(id,seq,data_bytes) AS (
		SELECT candidates.id,candidates.seq,CASE WHEN (` + access + `) THEN length(CAST(` + source + `.data AS BLOB)) END
		FROM (SELECT id,max(seq) AS seq FROM candidates GROUP BY id) AS candidates
		CROSS JOIN bounds CROSS JOIN ` + source + ` ON ` + source + `.id=candidates.id
		WHERE ` + strings.Join(withinWindow, " AND ") + `
	)
	SELECT id,seq,data_bytes FROM live`
	args = append(params, args...)
	if q.Since == 0 && !q.Incremental {
		stmt += " WHERE data_bytes IS NOT NULL"
	} else {
		stmt += ` UNION ALL SELECT record_id,seq,NULL FROM bounds CROSS JOIN tombstones
			WHERE entity=? AND ` + tenantSQL("tombstones") + rangeSQL("seq", "record_id")
		args = append(args, q.Schema.Name)
	}
	stmt = "SELECT id,seq,data_bytes FROM (" + stmt + ") ORDER BY seq,id LIMIT ?"
	return stmt, append(args, q.Limit+1), nil
}

func changeRelations(rule *query.Rule, fields map[string]struct{}) {
	if rule == nil {
		return
	}
	for _, operand := range []query.Operand{rule.Left, rule.Right} {
		if operand.Kind == query.RuleRelated {
			fields[operand.Relation] = struct{}{}
		}
	}
	for _, child := range rule.And {
		changeRelations(child, fields)
	}
	for _, child := range rule.Or {
		changeRelations(child, fields)
	}
}
