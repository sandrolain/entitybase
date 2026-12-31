package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/document"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

type batchOperation struct {
	op, entity, id string
	data           map[string]any
	patch          *recordPatch
	ifMatch        int // 0 without if_match
}
type batchResult struct {
	Op       string `json:"op"`
	Entity   string `json:"entity"`
	ID       string `json:"id"`
	Revision int    `json:"revision,omitempty"`
	Status   int    `json:"status"`
}

const maxBatchOperations = 100

// maxBatchData limits the stored data that the updates of a batch read and
// write, since a short patch can address a large record.
const maxBatchData = 32 << 20

// batchFailure adds the position of the refused operation to its error.
type batchFailure struct {
	error
	index int
	op    batchOperation
}

func (f *batchFailure) Unwrap() error { return f.error }

func (s service) batch(w http.ResponseWriter, r *http.Request) {
	ops, err := decodeBatch(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	// Refuse what the permissions of the entities exclude without taking the
	// only writer. The transaction checks them again.
	for i, op := range ops {
		if err := s.batchAllowed(w, r, s.c.Store, op); err != nil {
			s.batchError(w, r, &batchFailure{err, i, op})
			return
		}
	}
	results := make([]batchResult, 0, len(ops))
	r = withReferenceBudget(r.WithContext(store.WithDeleteBudget(r.Context())))
	err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		// Definitions read here cannot change before the commit.
		entries := make(map[string]catalog.Entry)
		data := 0
		for i, op := range ops {
			result, err := s.batchOperation(w, r, tx, entries, op, &data)
			if err != nil {
				return &batchFailure{err, i, op}
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		s.batchError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s service) batchError(w http.ResponseWriter, r *http.Request, err error) {
	var failure *batchFailure
	if !errors.As(err, &failure) {
		httpx.Error(w, r, err)
		return
	}
	op := failure.op
	s.auditDenial(r, err, op.entity, op.op, op.id != "")
	httpx.ErrorWith(w, r, err, map[string]any{"index": failure.index, "entity": op.entity})
}

type visibleRecords interface {
	GetVisibleRecord(context.Context, store.EntitySchema, string, *store.Access) (store.Record, error)
}

func (s service) batchAllowed(w http.ResponseWriter, r *http.Request, source visibleRecords, op batchOperation) error {
	e, ok := s.c.Get(op.entity)
	if !ok || e.Version.Status != "active" {
		return nil // the transaction reports it
	}
	return s.batchAccess(w, r, source, e, op)
}

func (s service) batchAccess(w http.ResponseWriter, r *http.Request, source visibleRecords, e catalog.Entry, op batchOperation) error {
	if _, allowed := access(r, e, op.op); allowed {
		return nil
	}
	if op.op != "create" {
		// A hidden record stays hidden, as in a single request.
		read, _ := access(r, e, "read")
		if _, err := source.GetVisibleRecord(r.Context(), e.Schema, op.id, read); err != nil {
			return err
		}
	}
	return deniedOn(w, r, s.sink, deniedPath(r, op.entity, op.op), op.entity, op.op)
}

func (s service) batchOperation(w http.ResponseWriter, r *http.Request, tx store.Tx, entries map[string]catalog.Entry, op batchOperation, data *int) (batchResult, error) {
	result := batchResult{Op: op.op, Entity: op.entity, ID: op.id}
	e, ok := entries[op.entity]
	if !ok {
		cached, ok := s.c.Get(op.entity)
		if !ok {
			return result, store.ErrNotFound
		}
		var err error
		if e, err = currentEntry(r, tx, cached); err != nil {
			return result, err
		}
		entries[op.entity] = e
	}
	if err := s.batchAccess(w, r, tx, e, op); err != nil {
		return result, err
	}
	precondition := func(current store.Record) error {
		if op.ifMatch != 0 && current.Revision != op.ifMatch {
			return httpx.Fail(http.StatusPreconditionFailed, "Precondition Failed")
		}
		if op.op == "update" {
			*data += len(current.Data)
		}
		if *data > maxBatchData {
			return httpx.Fail(http.StatusRequestEntityTooLarge, "The records of the batch are too large")
		}
		return nil
	}
	var rec store.Record
	var err error
	switch op.op {
	case "create":
		id := op.id
		if id == "" {
			generated, err := uuid.NewV7()
			if err != nil {
				return result, err
			}
			id = generated.String()
		}
		var created bool
		rec, _, created, err = createMutation(r, tx, e, op.data, id, op.id != "", time.Now().UTC())
		result.Status = http.StatusOK
		if created {
			result.Status = http.StatusCreated
		}
	case "update":
		rec, _, err = updateMutation(r, tx, e, op.id, precondition, op.patch, false)
		*data += len(rec.Data)
		result.Status = http.StatusOK
	case "delete":
		result.Status = http.StatusNoContent
		return result, deleteMutation(r, tx, e, op.id, precondition)
	}
	result.ID, result.Revision = rec.ID, rec.Revision
	return result, err
}

func decodeBatch(r *http.Request) ([]batchOperation, error) {
	root, err := rawObject(r.Body)
	if err != nil {
		return nil, err
	}
	if len(root) != 1 || root["operations"] == nil {
		return nil, httpx.Fail(400, "Invalid batch request")
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(root["operations"], &raw); err != nil || len(raw) < 1 || len(raw) > maxBatchOperations {
		return nil, httpx.Fail(400, "Expected 1 to 100 operations")
	}
	ops := make([]batchOperation, 0, len(raw))
	for i, item := range raw {
		op, err := decodeBatchOperation(item)
		if err != nil {
			return nil, &httpx.Failure{Code: 400, Message: "Invalid operation: " + err.Error(), Details: map[string]any{"index": i}}
		}
		ops = append(ops, op)
	}
	return ops, nil
}

func decodeBatchOperation(raw json.RawMessage) (batchOperation, error) {
	var op batchOperation
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	members, err := rawObjectDecoder(dec)
	if err != nil {
		return op, errors.New("expected object")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return op, errors.New("trailing value")
	}
	for key := range members {
		if key != "op" && key != "entity" && key != "id" && key != "data" && key != "merge" && key != "json_patch" && key != "if_match" {
			return op, errors.New("unknown member")
		}
	}
	if err := stringMember(members, "op", &op.op, true); err != nil {
		return op, err
	}
	if err := stringMember(members, "entity", &op.entity, true); err != nil || op.entity == "" {
		return op, errors.New("invalid entity")
	}
	switch op.op {
	case "create":
		if hasAny(members, "merge", "json_patch", "if_match") || members["data"] == nil {
			return op, errors.New("missing or unexpected members")
		}
		if err := objectMember(members["data"], &op.data); err != nil {
			return op, err
		}
		if rawID := members["id"]; rawID != nil {
			if err := stringMember(members, "id", &op.id, true); err != nil {
				return op, err
			}
			id, err := uuid.Parse(op.id)
			if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != op.id {
				return op, errors.New("expected canonical UUIDv7")
			}
		}
	case "update":
		if hasAny(members, "data") || members["id"] == nil || (members["merge"] == nil) == (members["json_patch"] == nil) {
			return op, errors.New("missing or unexpected members")
		}
		if err := stringMember(members, "id", &op.id, true); err != nil {
			return op, err
		}
		if members["merge"] != nil {
			op.patch = &recordPatch{}
			if err := objectMember(members["merge"], &op.patch.merge); err != nil {
				return op, err
			}
		} else {
			patch, err := document.ParsePatch(members["json_patch"])
			if err != nil {
				return op, err
			}
			op.patch = &recordPatch{operations: patch, jsonPatch: true}
		}
		if err := parseIfMatch(members, &op); err != nil {
			return op, err
		}
	case "delete":
		if hasAny(members, "data", "merge", "json_patch") || members["id"] == nil {
			return op, errors.New("missing or unexpected members")
		}
		if err := stringMember(members, "id", &op.id, true); err != nil {
			return op, err
		}
		if err := parseIfMatch(members, &op); err != nil {
			return op, err
		}
	default:
		return op, errors.New("unknown op")
	}
	return op, nil
}

func rawObject(reader io.Reader) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(reader)
	d.UseNumber()
	m, err := rawObjectDecoder(d)
	if err == nil {
		if _, err = d.Token(); err == io.EOF {
			return m, nil
		}
	}
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return nil, err
	}
	return nil, httpx.Fail(400, "Invalid JSON")
}

func rawObjectDecoder(d *json.Decoder) (map[string]json.RawMessage, error) {
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("expected object")
	}
	m := make(map[string]json.RawMessage)
	for d.More() {
		keyToken, err := d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, errors.New("member")
		}
		if _, exists := m[key]; exists {
			return nil, errors.New("duplicate member")
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		m[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	return m, nil
}

func hasAny(m map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}
func stringMember(m map[string]json.RawMessage, key string, out *string, required bool) error {
	raw, ok := m[key]
	if !ok {
		if required {
			return errors.New("missing " + key)
		}
		return nil
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("invalid " + key)
	}
	return nil
}
func objectMember(raw json.RawMessage, out *map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil || *out == nil {
		return errors.New("expected object")
	}
	return nil
}
func parseIfMatch(m map[string]json.RawMessage, op *batchOperation) error {
	raw, ok := m["if_match"]
	if !ok {
		return nil
	}
	var decoded any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&decoded); err != nil {
		return errors.New("invalid if_match")
	}
	n, ok := decoded.(json.Number)
	if !ok {
		return errors.New("invalid if_match")
	}
	i, err := n.Int64()
	if err != nil || i < 1 || int64(int(i)) != i {
		return errors.New("invalid if_match")
	}
	op.ifMatch = int(i)
	return nil
}
