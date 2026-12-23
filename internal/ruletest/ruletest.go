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
func Run(ctx context.Context, entity *registry.Entity, tenantRequired bool) (failures []Failure, runErr error) {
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
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, entrySchema, []byte("{}"), "", "")
		return err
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
			got, err := check(ctx, db, entity, entrySchema, op, rec, identity, tenantRequired, test.Record, test.Changes)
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
	default:
		return nil
	}
}

func check(ctx context.Context, db *sqlite.DB, entity *registry.Entity, schema store.EntitySchema, op string, rec store.Record, identity policy.Identity, tenantRequired bool, input, changes map[string]any) (bool, error) {
	access, allowed := policy.Decide(entity, op, identity, tenantRequired, false)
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
	if op == "update" || op == "delete" {
		var readable bool
		if read, readable = policy.Decide(entity, "read", identity, tenantRequired, false); !readable {
			return false, nil
		}
	}
	var matched bool
	err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertRecord(ctx, entity.Name, rec); err != nil {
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
	})
	return matched, err
}
