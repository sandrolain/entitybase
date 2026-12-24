package catalog

import (
	"context"

	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/store"
)

// ListTrash returns deleted roots visible to the caller under the restore rule.
func (c *Catalog) ListTrash(ctx context.Context, entity string, identity policy.Identity, after string, limit int) (page store.TrashPage, err error) {
	err = c.withTrash(ctx, entity, identity, func(tx store.Tx, q store.TrashQuery) error {
		q.After, q.Limit = after, limit
		var err error
		page, err = tx.ListTrash(ctx, q)
		return err
	})
	return page, err
}

func (c *Catalog) RestoreTrash(ctx context.Context, entity string, identity policy.Identity, group string) error {
	return c.withTrash(ctx, entity, identity, func(tx store.Tx, q store.TrashQuery) error {
		return tx.RestoreTrash(ctx, q, group)
	})
}

func (c *Catalog) PurgeTrash(ctx context.Context, entity string, identity policy.Identity, group string) error {
	return c.withTrash(ctx, entity, identity, func(tx store.Tx, q store.TrashQuery) error {
		return tx.PurgeTrash(ctx, q, group)
	})
}

func (c *Catalog) withTrash(ctx context.Context, entity string, identity policy.Identity, fn func(store.Tx, store.TrashQuery) error) error {
	return c.Store.WithTx(ctx, func(tx store.Tx) error {
		version, err := tx.GetEntity(ctx, entity)
		if err != nil {
			return err
		}
		entry, ok := c.Get(entity)
		if !ok || entry.Version.Hash != version.Hash {
			entry, err = Compile(version)
			if err != nil {
				return err
			}
		}
		op := policy.RestoreOperation(entry.Entity)
		access, _ := policy.Decide(entry.Entity, op, identity, c.tenantScoped, false)
		entry.Schema.TenantScoped = c.tenantScoped
		return fn(tx, store.TrashQuery{Schema: entry.Schema, Tenant: identity.Tenant, Access: access})
	})
}
