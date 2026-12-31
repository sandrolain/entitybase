package api

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/document"
	"github.com/sandrolain/entitybase/internal/store"
)

// The three functions below run one write in an open transaction, for a caller
// already allowed to try the operation on the entity. The request gives them only
// the context and the identity: several of them can share one transaction.

// createMutation stores a record. With an ID chosen by the client, a repeated
// create returns the current record and created=false.
func createMutation(r *http.Request, tx store.Tx, e catalog.Entry, input map[string]any, id string, clientID bool, now time.Time) (rec store.Record, readable, created bool, err error) {
	identity, _ := auth.FromContext(r.Context())
	rec = store.Record{ID: id, TenantID: identity.Tenant, Revision: 1, CreatedAt: now, UpdatedAt: now, SchemaVersion: e.Version.Version}
	doc, violations := e.Entity.PrepareCreateInput(input, identity.Subject, identity.Tenant)
	if !clientID {
		if err := Validation(violations); err != nil {
			return store.Record{}, false, false, err
		}
		if err := Validation(e.Entity.Validate(doc)); err != nil {
			return store.Record{}, false, false, err
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return store.Record{}, false, false, err
	}
	rec.Data = data
	restriction, _ := access(r, e, "create")
	var existing store.Record
	var createErr error
	var fingerprint [32]byte
	if clientID {
		fingerprint, err = createFingerprint(input, identity.Subject, identity.Tenant)
		if err != nil {
			return store.Record{}, false, false, err
		}
		existing, createErr = tx.CheckCreate(r.Context(), e.Version.Name, id, fingerprint)
	}
	// A matching retry has no new references to persist. Check them if the
	// current create rule can inspect a related document.
	if !clientID || createErr != nil || len(ruleRelations(restriction)) > 0 {
		if err := validateReferences(r, tx, e, rec.TenantID, doc, nil, false); err != nil {
			return store.Record{}, false, false, err
		}
	}
	if err := requireProposedMatch(r, tx, e, rec, restriction, nil); err != nil {
		return store.Record{}, false, false, err
	}
	if clientID {
		if createErr == nil {
			rec = existing
			readable, err = canRead(r, tx, e, rec.ID)
			return rec, readable, false, err
		}
		if !errors.Is(createErr, store.ErrNotFound) {
			return store.Record{}, false, false, createErr
		}
		if err := Validation(violations); err != nil {
			return store.Record{}, false, false, err
		}
		if err := Validation(e.Entity.Validate(doc)); err != nil {
			return store.Record{}, false, false, err
		}
	}
	if err := tx.InsertRecord(r.Context(), e.Version.Name, rec); err != nil {
		return store.Record{}, false, false, err
	}
	if clientID {
		if err := tx.InsertCreateFingerprint(r.Context(), e.Version.Name, rec.ID, fingerprint); err != nil {
			return store.Record{}, false, false, err
		}
	}
	readable, err = canRead(r, tx, e, rec.ID)
	return rec, readable, true, err
}

// updateMutation applies a patch to the stored record. Precondition, when set,
// receives the revision of a record that the caller can read.
func updateMutation(r *http.Request, tx store.Tx, e catalog.Entry, id string, precondition func(int) error, patch *recordPatch, admin bool) (store.Record, bool, error) {
	var restriction *store.Access
	var old store.Record
	var err error
	if admin {
		old, err = tx.GetRecord(r.Context(), e.Version.Name, id)
		if err == nil {
			err = checkCorrection(r, old)
		}
	} else {
		restriction, _ = access(r, e, "update")
		read, _ := access(r, e, "read")
		old, err = tx.GetVisibleRecord(r.Context(), e.Schema, id, read)
	}
	if err != nil {
		return store.Record{}, false, err
	}
	if precondition != nil {
		if err := precondition(old.Revision); err != nil {
			return store.Record{}, false, err
		}
	}
	doc, err := Document(old)
	if err != nil {
		return store.Record{}, false, err
	}
	before := doc
	var previous map[string]any
	if !admin && len(e.Schema.Relations) > 0 {
		previous = maps.Clone(doc)
	}
	if patch.jsonPatch {
		doc, err = patch.operations.Apply(doc)
		if err != nil {
			return store.Record{}, false, patchFailure(err)
		}
		if !admin {
			if err := Validation(e.Entity.CheckPatchDocument(before, doc)); err != nil {
				return store.Record{}, false, err
			}
		}
	} else {
		if !admin {
			if err := Validation(e.Entity.CheckPatch(patch.merge)); err != nil {
				return store.Record{}, false, err
			}
		}
		document.Merge(doc, patch.merge)
	}
	if err := Validation(e.Entity.Validate(doc)); err != nil {
		return store.Record{}, false, err
	}
	rec := old
	rec.Data, err = json.Marshal(doc)
	if err != nil {
		return store.Record{}, false, err
	}
	rec.InvalidSince = 0
	rec.SchemaVersion = e.Version.Version
	rec.UpdatedAt = time.Now().UTC()
	if old.InvalidSince != 0 {
		previous = nil
	} else {
		// A retained reference still needs to be readable if the proposed rule
		// evaluates fields on its target.
		for field := range ruleRelations(restriction) {
			delete(previous, field)
		}
	}
	if err := validateReferences(r, tx, e, rec.TenantID, doc, previous, admin); err != nil {
		return store.Record{}, false, err
	}
	if !admin {
		if err := requireMatch(r, tx, e, rec.ID, restriction, nil); err != nil {
			return store.Record{}, false, err
		}
		if err := requireProposedMatch(r, tx, e, rec, restriction, old.Data); err != nil {
			return store.Record{}, false, err
		}
	}
	if err := tx.UpdateRecord(r.Context(), e.Version.Name, rec, rec.Revision); err != nil {
		return store.Record{}, false, err
	}
	rec.Revision++
	if admin {
		identity, ok := auth.FromContext(r.Context())
		actor := "anonymous"
		if ok {
			actor = identity.Subject
		}
		if err := tx.AppendAudit(r.Context(), store.AuditEntry{ID: uuid.NewString(), Action: "correct", Entity: e.Version.Name, EntityID: rec.ID, Actor: actor, OccurredAt: time.Now().UTC()}); err != nil {
			return store.Record{}, false, err
		}
		return rec, true, nil
	}
	readable, err := canRead(r, tx, e, rec.ID)
	return rec, readable, err
}

// deleteMutation removes a record; the store applies onDelete afterwards.
func deleteMutation(r *http.Request, tx store.Tx, e catalog.Entry, id string, precondition func(int) error) error {
	read, _ := access(r, e, "read")
	rec, err := tx.GetVisibleRecord(r.Context(), e.Schema, id, read)
	if err != nil {
		return err
	}
	restriction, _ := access(r, e, "delete")
	if err := requireMatch(r, tx, e, rec.ID, restriction, nil); err != nil {
		return err
	}
	if precondition != nil {
		if err := precondition(rec.Revision); err != nil {
			return err
		}
	}
	return tx.DeleteRecord(r.Context(), e.Schema, rec.ID, rec.Revision)
}
