package catalog

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

type Entry struct {
	Entity  *registry.Entity
	Version store.EntityVersion
	Schema  store.EntitySchema
}
type snapshot map[string]Entry
type Catalog struct {
	Store        store.Store
	tenantScoped bool
	mu           sync.RWMutex
	current      atomic.Pointer[snapshot]
}

var errCheckRollback = errors.New("catalog check rollback")

func New(ctx context.Context, s store.Store, tenantScoped ...bool) (*Catalog, error) {
	c := &Catalog{Store: s, tenantScoped: len(tenantScoped) > 0 && tenantScoped[0]}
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
	s := store.EntitySchema{Name: e.Name, Unique: cloneConstraints(e.Unique), Relations: map[string]store.Relation{}}
	if e.Trash != nil {
		s.TrashRetention = e.Trash.Duration
	}
	for field, relation := range e.Relations {
		s.Relations[field] = store.Relation{Entity: relation.Entity, Kind: relation.Kind, OnDelete: relation.OnDelete}
	}
	for _, index := range e.Indexes {
		if index.Fold {
			s.FoldIndexes = append(s.FoldIndexes, index.Fields[0])
		} else {
			s.Indexes = append(s.Indexes, append([]string(nil), index.Fields...))
		}
	}
	s.SearchFields = append(s.SearchFields, e.Search...)
	// The store creates the indexes in this order, which must not change between runs.
	for _, field := range slices.Sorted(maps.Keys(e.Relations)) {
		s.Indexes = append(s.Indexes, []string{field})
	}
	for name := range e.Fields() {
		kind, _, declared := e.ResolveField(name)
		_, arrayScalar := e.ResolveArrayItem(name)
		if declared && (kind != "array" || arrayScalar) {
			s.Fields = append(s.Fields, store.Field{Name: name, Kind: string(kind)})
		}
	}
	sort.Slice(s.Fields, func(i, j int) bool { return s.Fields[i].Name < s.Fields[j].Name })
	return s
}
func cloneConstraints(in [][]string) [][]string {
	out := make([][]string, len(in))
	for i := range in {
		out[i] = append([]string(nil), in[i]...)
	}
	return out
}
func (c *Catalog) Schema(e *registry.Entity) store.EntitySchema {
	s := Schema(e)
	s.TenantScoped = c.tenantScoped
	return s
}

func (c *Catalog) load(ctx context.Context, tx store.Tx, cached snapshot, prepared ...*registry.Entity) (snapshot, error) {
	versions, err := tx.ListEntities(ctx)
	if err != nil {
		return nil, err
	}
	next := make(snapshot, len(versions))
	for _, v := range versions {
		entry, ok := cached[v.Name]
		if !ok || entry.Version.Hash != v.Hash {
			entry = Entry{}
			for _, e := range prepared {
				if e.Name == v.Name && e.Hash() == v.Hash {
					entry = Entry{Entity: e, Schema: Schema(e)}
					break
				}
			}
			if entry.Entity == nil {
				entry, err = Compile(v)
				if err != nil {
					return nil, err
				}
			}
		}
		entry.Schema.TenantScoped = c.tenantScoped
		entry.Version = v
		next[v.Name] = entry
	}
	return next, nil
}

func (c *Catalog) reload(ctx context.Context) error {
	var next snapshot
	if err := c.Store.WithTx(ctx, func(tx store.Tx) error {
		var err error
		next, err = c.load(ctx, tx, nil)
		if err != nil {
			return err
		}
		if err := validateRuleTargets(nil, next); err != nil {
			return err
		}
		return syncIndexes(ctx, tx, next)
	}); err != nil {
		return err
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
	var next snapshot
	if err := c.Store.WithTx(ctx, func(tx store.Tx) error {
		previous, err := c.load(ctx, tx, *c.current.Load())
		if err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		next, err = c.validateTransaction(ctx, tx, previous, names, false, prepared...)
		return err
	}); err != nil {
		return err
	}
	committed := time.Now()
	c.current.Store(&next)
	telemetry.RecordRegistrySwap(ctx, time.Since(committed))
	return nil
}

// Check runs the same checks as Publish, always rolls back and leaves the
// snapshot unchanged. Names that fn does not publish may be missing.
func (c *Catalog) Check(ctx context.Context, names []string, fn func(store.Tx) error, prepared ...*registry.Entity) error {
	err := c.Store.WithTx(ctx, func(tx store.Tx) error {
		previous, err := c.load(ctx, tx, *c.current.Load())
		if err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		if _, err := c.validateTransaction(ctx, tx, previous, names, true, prepared...); err != nil {
			return err
		}
		return errCheckRollback
	})
	// errors.Is would also match, and hide, a failed rollback joined to the sentinel.
	if err == errCheckRollback { //nolint:errorlint
		return nil
	}
	return err
}

func (c *Catalog) validateTransaction(ctx context.Context, tx store.Tx, previous snapshot, names []string, allowMissing bool, prepared ...*registry.Entity) (snapshot, error) {
	next, err := c.load(ctx, tx, previous, prepared...)
	if err != nil {
		return nil, err
	}
	if err := validateTrashDependencies(next); err != nil {
		return nil, err
	}
	if err := validateRuleTargets(previous, next); err != nil {
		return nil, err
	}
	changed := make([]store.EntitySchema, 0, len(names))
	for _, name := range names {
		entry, ok := next[name]
		if !ok {
			if allowMissing {
				continue
			}
			return nil, store.ErrNotFound
		}
		previousEntry, existed := previous[name]
		if !existed || previousEntry.Version.Version != entry.Version.Version {
			for _, hook := range entry.Entity.Webhooks {
				if secret, ok := os.LookupEnv(hook.SecretEnv); !ok || secret == "" {
					return nil, fmt.Errorf("%w: %s", ErrWebhookSecret, hook.SecretEnv)
				}
			}
		}
		changed = append(changed, entry.Schema)
	}
	if err := tx.ValidateEntityChanges(ctx, changed); err != nil {
		return nil, err
	}
	if err := syncIndexes(ctx, tx, next); err != nil {
		return nil, err
	}
	return next, nil
}

// ErrRuleTarget identifies a publication rejected by a cross-entity rule.
var ErrRuleTarget = errors.New("invalid related rule field")
var ErrWebhookSecret = errors.New("webhook secret environment variable is missing or empty")

// ErrTrashDependency is a conflict: adding a trash to the target resolves it.
var ErrTrashDependency = fmt.Errorf("%w: trash dependency", store.ErrConflict)

func validateRuleTargets(previous, next snapshot) error {
	resolve := func(name string) *registry.Entity {
		return next[name].Entity
	}
	for name, source := range next {
		if err := source.Entity.ValidateRuleTargets(resolve); err != nil {
			return fmt.Errorf("%w: %w", ErrRuleTarget, err)
		}
		priorSource, ok := previous[name]
		if !ok {
			continue
		}
		priorTargets := priorSource.Entity.RuleTargets()
		for target := range source.Entity.RuleTargets() {
			if _, retained := priorTargets[target]; !retained {
				continue
			}
			priorEntry := previous[target.Entity]
			if priorEntry.Version.Version == next[target.Entity].Version.Version || priorEntry.Entity == nil {
				continue
			}
			before, ok := priorEntry.Entity.Field(target.Field)
			after, _ := next[target.Entity].Entity.Field(target.Field)
			if ok && (before.Kind != after.Kind || before.ItemsKind != after.ItemsKind) {
				return fmt.Errorf("%w: %s.%s changes type while used by %s", ErrRuleTarget, target.Entity, target.Field, name)
			}
		}
	}
	return nil
}

func syncIndexes(ctx context.Context, tx store.Tx, entries snapshot) error {
	for _, e := range entries {
		if err := tx.SyncIndexes(ctx, e.Schema); err != nil {
			return err
		}
	}
	return nil
}

// Checking every cascade edge also rules out invalid transitive dependencies.
func validateTrashDependencies(entries snapshot) error {
	for _, entry := range entries {
		if entry.Schema.TrashRetention == 0 {
			continue
		}
		for field, relation := range entry.Schema.Relations {
			if relation.OnDelete == "cascade" && entries[relation.Entity].Schema.TrashRetention == 0 {
				return fmt.Errorf("%w: %s.%s depends in cascade on %s without trash", ErrTrashDependency, entry.Schema.Name, field, relation.Entity)
			}
		}
	}
	return nil
}
