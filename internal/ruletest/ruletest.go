// Package ruletest executes definition policy tests against the production SQLite matcher.
package ruletest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/document"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

// Failure describes a single expected operation result that did not match.
type Failure struct {
	Entity    string `json:"entity"`
	Test      string `json:"test"`
	Operation string `json:"operation"`
	Expected  bool   `json:"expected"`
	Got       bool   `json:"got"`
}

// Run validates every declared policy test against the same compiled entity schema
// and SQLite matcher used by API requests. Temporary database files are always removed.
func Run(ctx context.Context, entity *registry.Entity, tenantRequired bool, batch ...*registry.Entity) (failures []Failure, runErr error) {
	if len(entity.Tests) == 0 {
		return nil, nil
	}
	dir, err := os.MkdirTemp("", "entitybase-ruletest-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}()
	db, err := sqlite.Open(ctx, filepath.Join(dir, "rules.sqlite"), sqlite.Options{ReadPoolSize: 1})
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	entrySchema := catalog.Schema(entity)
	definitions := map[string]*registry.Entity{entity.Name: entity}
	for _, candidate := range batch {
		definitions[candidate.Name] = candidate
	}
	targetSchemas := map[string]store.EntitySchema{entity.Name: entrySchema}
	for name, candidate := range definitions {
		targetSchemas[name] = catalog.Schema(candidate)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, entrySchema, []byte("{}"), "", ""); err != nil {
			return err
		}
		created := map[string]bool{entity.Name: true}
		for name, schema := range targetSchemas {
			if created[name] {
				continue
			}
			if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "", ""); err != nil {
				return err
			}
			created[name] = true
		}
		for target := range entity.RuleTargets() {
			if created[target.Entity] {
				continue
			}
			if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: target.Entity}, []byte("{}"), "", ""); err != nil {
				return err
			}
			created[target.Entity] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}

	for i, test := range entity.Tests {
		name := test.Name
		if name == "" {
			name = fmt.Sprintf("%d", i+1)
		}
		identity := policy.Identity{}
		if test.As != nil {
			identity = policy.Identity{Subject: test.As.Subject, Roles: test.As.Roles, Tenant: test.As.Tenant, Present: true}
		}
		recordTenant := ""
		if test.RecordTenant != nil {
			recordTenant = *test.RecordTenant
		} else if test.As != nil {
			recordTenant = test.As.Tenant
		}
		before, err := json.Marshal(test.Record)
		if err != nil {
			return nil, err
		}
		for _, op := range registry.Operations() {
			want := expected(test.Expect, op)
			if want == nil {
				continue
			}
			id := uuid.NewString()
			now := time.Now().UTC()
			rec := store.Record{ID: id, TenantID: recordTenant, Revision: 1, SchemaVersion: 1, Data: before, CreatedAt: now, UpdatedAt: now}
			got, err := check(ctx, db, entity, entrySchema, op, rec, identity, tenantRequired, test.Record, test.Changes, test.Related, targetSchemas, definitions)
			if err != nil {
				return nil, err
			}
			if got != *want {
				failures = append(failures, Failure{Entity: entity.Name, Test: name, Operation: op, Expected: *want, Got: got})
			}
		}
	}
	return failures, nil
}

func expected(e registry.TestExpectation, op string) *bool {
	switch op {
	case "read":
		return e.Read
	case "create":
		return e.Create
	case "update":
		return e.Update
	case "delete":
		return e.Delete
	case "restore":
		return e.Restore
	case "reveal":
		return e.Reveal
	default:
		return nil
	}
}

func cloneMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for k, v := range input {
		out[k] = v
	}
	return out
}

func validateRelated(target, source *registry.Entity, relation string, data map[string]any) error {
	used := map[string]bool{}
	for ref := range source.RuleTargets() {
		if ref.Entity == target.Name {
			used[ref.Field] = true
		}
	}
	for field := range used {
		value, ok := data[field]
		if !ok {
			return fmt.Errorf("related %s record is missing rule field %s", relation, field)
		}
		info, _ := target.Field(field)
		valid := false
		switch info.Kind {
		case "string":
			_, valid = value.(string)
		case "boolean":
			_, valid = value.(bool)
		case "number", "integer":
			_, valid = value.(json.Number)
			if !valid {
				switch value.(type) {
				case float64, int, int64:
					valid = true
				}
			}
		case "array":
			if values, ok := value.([]any); ok {
				valid = true
				for _, item := range values {
					switch info.ItemsKind {
					case "string":
						_, ok = item.(string)
					case "boolean":
						_, ok = item.(bool)
					case "number", "integer":
						_, ok = item.(json.Number)
						if !ok {
							switch item.(type) {
							case float64, int, int64:
								ok = true
							}
						}
					default:
						ok = false
					}
					if !ok {
						valid = false
						break
					}
				}
			}
		}
		if value == nil {
			valid = true
		}
		if !valid {
			return fmt.Errorf("related %s field %s does not match its schema", relation, field)
		}
	}
	return nil
}

// errDiscardFixture rolls back the records of a check, so that unique values
// can repeat among the operations and tests of a definition.
var errDiscardFixture = errors.New("discard fixture")

func check(ctx context.Context, db *sqlite.DB, entity *registry.Entity, schema store.EntitySchema, op string, rec store.Record, identity policy.Identity, tenantRequired bool, input, changes map[string]any, related map[string]map[string]any, targetSchemas map[string]store.EntitySchema, definitions map[string]*registry.Entity) (bool, error) {
	ruleOp := op
	if op == "restore" {
		if entity.Trash == nil || (tenantRequired && rec.TenantID != identity.Tenant) {
			return false, nil
		}
		ruleOp = policy.RestoreOperation(entity)
	}
	access, allowed := policy.Decide(entity, ruleOp, identity, tenantRequired, false)
	if !allowed {
		return false, nil
	}
	old := rec.Data
	if op == "create" {
		doc, violations := entity.PrepareCreate(input, identity.Subject, identity.Tenant)
		if len(violations) > 0 {
			return false, nil
		}
		var err error
		rec.Data, err = json.Marshal(doc)
		if err != nil {
			return false, err
		}
		rec.TenantID = identity.Tenant
	}
	// Like the API, changing or deleting a record first requires seeing it.
	var read *store.Access
	if op == "update" || op == "delete" || op == "reveal" {
		var readable bool
		if read, readable = policy.Decide(entity, "read", identity, tenantRequired, false); !readable {
			return false, nil
		}
	}
	var matched bool
	evaluate := func(tx store.Tx) error {
		for field, data := range related {
			relation := entity.Relations[field]
			target := definitions[relation.Entity]
			if target == nil {
				continue
			}
			if err := validateRelated(target, entity, field, data); err != nil {
				return err
			}
			id := uuid.NewString()
			doc := cloneMap(data)
			encoded, err := json.Marshal(doc)
			if err != nil {
				return err
			}
			targetRecord := store.Record{ID: id, TenantID: rec.TenantID, SchemaVersion: 1, Data: encoded, Seq: -1}
			if err := tx.InsertRecord(ctx, relation.Entity, targetRecord); err != nil {
				return err
			}
			var outer map[string]any
			if err := json.Unmarshal(rec.Data, &outer); err != nil {
				return err
			}
			outer[field] = id
			rec.Data, err = json.Marshal(outer)
			if err != nil {
				return err
			}
		}
		// The linked fixture record is part of the persisted before document,
		// so update tests exercise the same relation state as the matcher.
		old = append(old[:0], rec.Data...)
		rec.Seq = -1
		if err := tx.InsertRecord(ctx, entity.Name, rec); err != nil {
			return err
		}
		if op == "restore" {
			schema.TenantScoped = tenantRequired
			if err := tx.DeleteRecord(ctx, schema, rec.ID, rec.Revision); err != nil {
				return err
			}
			page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: schema, Tenant: identity.Tenant, Access: access})
			for _, root := range page.Roots {
				matched = matched || root.ID == rec.ID
			}
			return err
		}
		id := rec.ID
		if read != nil {
			visible, err := tx.Match(ctx, schema, id, read, nil)
			if err != nil || !visible {
				return err
			}
		}
		if op != "update" {
			var err error
			matched, err = tx.Match(ctx, schema, id, access, nil)
			return err
		}
		previous, err := tx.Match(ctx, schema, id, access, nil)
		if err != nil || !previous {
			matched = false
			return err
		}
		if len(entity.CheckPatch(changes)) > 0 {
			return nil
		}
		var doc map[string]any
		decoder := json.NewDecoder(bytes.NewReader(old))
		decoder.UseNumber()
		if err := decoder.Decode(&doc); err != nil {
			return err
		}
		document.Merge(doc, changes)
		if len(entity.Validate(doc)) > 0 {
			return nil
		}
		updated, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		rec.Data = updated
		if err := tx.UpdateRecord(ctx, entity.Name, rec, rec.Revision); err != nil {
			return err
		}
		matched, err = tx.Match(ctx, schema, id, access, old)
		return err
	}
	err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := evaluate(tx); err != nil {
			return err
		}
		return errDiscardFixture
	})
	if err == errDiscardFixture {
		err = nil
	}
	return matched, err
}
