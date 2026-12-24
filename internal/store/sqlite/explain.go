package sqlite

import (
	"context"
	"errors"

	"github.com/sandrolain/entitybase/internal/store"
)

// Explain returns the plan of a list query, read from one snapshot.
func (d *DB) Explain(ctx context.Context, q store.FindQuery) ([]string, error) {
	var steps []string
	err := d.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		var err error
		steps, err = view.Explain(ctx, q)
		return err
	})
	return steps, err
}

// explainIn returns the query plan of the first page of a list.
func explainIn(ctx context.Context, tx querier, q store.FindQuery) ([]string, error) {
	if err := validateSchema(q.Schema); err != nil {
		return nil, err
	}
	tbl, _ := table(q.Schema.Name)
	c := compiler{ctx: ctx, db: tx}
	if q.Access != nil {
		c.tenant = q.Access.Tenant
	}
	where, args, err := c.compileFilter(q.Schema, q.Filter)
	if err != nil {
		return nil, err
	}
	access, accessArgs, err := c.compileAccess(q.Schema, q.Access, nil)
	if err != nil {
		return nil, err
	}
	_, keys, err := orderKeys(q.Schema, q.Sort)
	if err != nil {
		return nil, err
	}
	args = append(append(args, accessArgs...), 1)
	rows, err := tx.QueryContext(ctx, "EXPLAIN QUERY PLAN "+pageSQL(tbl, "("+where+") AND ("+access+")", keys), args...)
	if err != nil {
		return nil, mapError(err)
	}
	steps := []string{}
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, mapError(errors.Join(err, rows.Close()))
		}
		steps = append(steps, detail)
	}
	return steps, mapError(errors.Join(rows.Err(), rows.Close()))
}
