package catalog

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

type Entry struct {
	Entity  *registry.Entity
	Version store.EntityVersion
	Schema  store.EntitySchema
}
type snapshot map[string]Entry
type Catalog struct {
	Store   store.Store
	mu      sync.RWMutex
	current atomic.Pointer[snapshot]
}

func New(ctx context.Context, s store.Store) (*Catalog, error) {
	c := &Catalog{Store: s}
	if err := c.reload(ctx); err != nil {
		return nil, err
	}
	return c, nil
}
func Compile(v store.EntityVersion) (Entry, error) {
	e, err := registry.Parse(v.Definition)
	if err != nil {
		return Entry{}, err
	}
	return Entry{e, v, Schema(e)}, nil
}
func Schema(e *registry.Entity) store.EntitySchema {
	s := store.EntitySchema{Name: e.Name, Indexes: append([]string(nil), e.Indexes...)}
	var root struct{ Properties map[string]json.RawMessage }
	_ = json.Unmarshal(e.Schema, &root)
	for name := range root.Properties {
		field, declared := e.Field(name)
		kind, _, scalar := e.ResolveField(name)
		arrayScalar := field.Kind == "array" && (field.ItemsKind == "string" || field.ItemsKind == "number" || field.ItemsKind == "integer" || field.ItemsKind == "boolean")
		if declared && (scalar && field.Kind != "array" || arrayScalar) {
			if field.Kind == "array" {
				kind = "array"
			}
			s.Fields = append(s.Fields, store.Field{Name: name, Kind: string(kind)})
		}
	}
	sort.Slice(s.Fields, func(i, j int) bool { return s.Fields[i].Name < s.Fields[j].Name })
	return s
}
func (c *Catalog) reload(ctx context.Context) error {
	versions, err := c.Store.ListEntities(ctx)
	if err != nil {
		return err
	}
	next := make(snapshot, len(versions))
	for _, v := range versions {
		e, err := Compile(v)
		if err != nil {
			return err
		}
		next[v.Name] = e
	}
	c.current.Store(&next)
	return nil
}
func (c *Catalog) Get(name string) (Entry, bool) { e, ok := (*c.current.Load())[name]; return e, ok }
func (c *Catalog) Entries() []Entry {
	out := make([]Entry, 0)
	for _, e := range *c.current.Load() {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version.Name < out[j].Version.Name })
	return out
}
func (c *Catalog) Read() func() { c.mu.RLock(); return c.mu.RUnlock }

// Publish swaps the snapshot only after the transaction commits.
func (c *Catalog) Publish(ctx context.Context, names []string, fn func(store.Tx) error, prepared ...*registry.Entity) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(snapshot, len(*c.current.Load())+len(names))
	for name, entry := range *c.current.Load() {
		next[name] = entry
	}
	if err := c.Store.WithTx(ctx, func(tx store.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		for _, name := range names {
			v, err := tx.GetEntity(ctx, name)
			if err != nil {
				return err
			}
			entry, ok := next[name]
			if !ok || entry.Version.Hash != v.Hash {
				ok = false
				for _, e := range prepared {
					if e.Name == name && e.Hash() == v.Hash {
						entry = Entry{Entity: e, Schema: Schema(e)}
						ok = true
						break
					}
				}
				if !ok {
					entry, err = Compile(v)
					if err != nil {
						return err
					}
				}
			}
			entry.Version = v
			next[name] = entry
		}
		return nil
	}); err != nil {
		return err
	}
	c.current.Store(&next)
	return nil
}
