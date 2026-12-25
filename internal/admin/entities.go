package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/ruletest"
	"github.com/sandrolain/entitybase/internal/store"
)

type service struct {
	c               *catalog.Catalog
	globalAdminRole string
	sink            audit.Sink
}

func sameWebhooks(a, b []registry.Webhook) bool {
	if len(a) != len(b) {
		return false
	}
	byName := make(map[string]registry.Webhook, len(a))
	for _, hook := range a {
		byName[hook.Name] = hook
	}
	for _, hook := range b {
		prior, ok := byName[hook.Name]
		if !ok || prior.URL != hook.URL || prior.SecretEnv != hook.SecretEnv || (prior.Schedule == nil) != (hook.Schedule == nil) {
			return false
		}
		if prior.Schedule != nil && (prior.Schedule.Field != hook.Schedule.Field || prior.Schedule.Filter != hook.Schedule.Filter) {
			return false
		}
		if len(prior.Events) != len(hook.Events) {
			return false
		}
		events := make(map[string]int, len(prior.Events))
		for _, event := range prior.Events {
			events[event]++
		}
		for _, event := range hook.Events {
			events[event]--
			if events[event] < 0 {
				return false
			}
		}
	}
	return true
}

func (s service) authorizeWebhookChange(r *http.Request, old *store.EntityVersion, proposed *registry.Entity) error {
	if !auth.TenantRequired(r.Context()) || auth.Disabled(r.Context()) {
		return nil
	}
	var activeWebhooks []registry.Webhook
	var active *registry.Entity
	if old != nil {
		var err error
		active, err = registry.Parse(old.Definition)
		if err != nil {
			return err
		}
		activeWebhooks = active.Webhooks
	}
	if sameWebhooks(activeWebhooks, proposed.Webhooks) && sameWebhookFilterSchema(active, proposed) {
		return nil
	}
	id, _ := auth.FromContext(r.Context())
	if s.globalAdminRole != "" && slices.Contains(id.Roles, s.globalAdminRole) {
		return nil
	}
	if s.sink != nil {
		s.sink.Record(audit.Entry("access_denied", actor(r), r.Method, r.URL.Path, http.StatusForbidden))
	}
	return httpx.Fail(http.StatusForbidden, "Global admin role required to change entity webhooks")
}

func sameWebhookFilterSchema(a, b *registry.Entity) bool {
	if a == nil || b == nil {
		return true
	}
	for _, hook := range a.Webhooks {
		if hook.Schedule == nil || hook.FilterAST == nil {
			continue
		}
		var equal = true
		hook.FilterAST.Walk(func(ref query.Operand) {
			if !equal || ref.Kind != query.RuleField {
				return
			}
			af, aok := a.Field(ref.Name)
			bf, bok := b.Field(ref.Name)
			if !aok || !bok || af != bf || !sameSchemaField(a.Schema, b.Schema, ref.Name) {
				equal = false
			}
		})
		if !equal {
			return false
		}
	}
	return true
}

func sameSchemaField(a, b []byte, name string) bool {
	fieldSchema := func(raw []byte) json.RawMessage {
		var root map[string]any
		if json.Unmarshal(raw, &root) != nil {
			return nil
		}
		current := root
		var property map[string]any
		for _, part := range strings.Split(name, ".") {
			properties, _ := current["properties"].(map[string]any)
			property, _ = properties[part].(map[string]any)
			if property == nil {
				return nil
			}
			current = property
		}
		encoded, _ := json.Marshal(property)
		return encoded
	}
	return string(fieldSchema(a)) == string(fieldSchema(b))
}

type result struct {
	Count      int                    `json:"count"`
	Examples   []invalidRecord        `json:"examples"`
	Duplicates []store.DuplicateGroup `json:"duplicates,omitempty"`
}
type invalidRecord struct {
	ID     string               `json:"id"`
	Errors []registry.Violation `json:"errors"`
}

func scan(ctx context.Context, reader interface {
	ScanRecords(context.Context, string, func(store.Record) error) error
}, e *registry.Entity, version int, mark func(string, int) error) (result, error) {
	out := result{Examples: []invalidRecord{}}
	err := reader.ScanRecords(ctx, e.Name, func(r store.Record) error {
		doc, err := api.Document(r)
		if err != nil {
			return err
		}
		v := e.Validate(doc)
		invalid := 0
		if len(v) > 0 {
			invalid = version
			out.Count++
			if len(out.Examples) < 20 {
				out.Examples = append(out.Examples, invalidRecord{r.ID, v})
			}
		}
		if mark != nil && r.InvalidSince != invalid {
			return mark(r.ID, invalid)
		}
		return nil
	})
	return out, err
}

func scanRelations(ctx context.Context, tx store.Tx, e *registry.Entity, version int, force bool) (result, error) {
	out := result{Examples: []invalidRecord{}}
	if len(e.Relations) == 0 {
		return out, nil
	}
	err := tx.ScanRecords(ctx, e.Name, func(r store.Record) error {
		var doc map[string]any
		if err := json.Unmarshal(r.Data, &doc); err != nil {
			return err
		}
		var violations []registry.Violation
		for field, relation := range e.Relations {
			values := []string{}
			if relation.Kind == "one" {
				if value, ok := doc[field].(string); ok {
					values = append(values, value)
				}
			} else if items, ok := doc[field].([]any); ok {
				for _, item := range items {
					if value, ok := item.(string); ok {
						values = append(values, value)
					}
				}
			}
			for _, id := range values {
				matched, err := tx.MatchReference(ctx, store.EntitySchema{Name: relation.Entity}, id, &r.TenantID, nil)
				if err != nil {
					return err
				}
				if !matched {
					violations = append(violations, registry.Violation{Path: "/" + field, Message: "referenced record does not exist"})
					break
				}
			}
		}
		if len(violations) == 0 {
			return nil
		}
		out.Count++
		if len(out.Examples) < 20 {
			out.Examples = append(out.Examples, invalidRecord{r.ID, violations})
		}
		if force && r.InvalidSince != version {
			return tx.SetRecordInvalid(ctx, e.Name, r.ID, version)
		}
		return nil
	})
	return out, err
}
func definition(raw json.RawMessage) (*registry.Entity, error) {
	e, err := registry.Parse(raw)
	if err != nil {
		return nil, &httpx.Failure{Code: 422, Message: "Invalid definition", Details: map[string]any{"errors": []registry.Violation{{Message: err.Error()}}}}
	}
	return e, nil
}
func (s service) publish(w http.ResponseWriter, r *http.Request) error {
	var raws []json.RawMessage
	mode := r.Method
	apply := r.URL.Path == "/_admin/v1/apply"
	if apply {
		if err := httpx.Decode(r.Body, &raws); err != nil {
			return err
		}
	} else {
		var raw json.RawMessage
		if err := httpx.Decode(r.Body, &raw); err != nil {
			return err
		}
		raws = []json.RawMessage{raw}
	}
	if raws == nil {
		return httpx.Fail(400, "Expected definitions")
	}
	force := false
	if r.URL.Query().Has("force") {
		var err error
		force, err = strconv.ParseBool(r.URL.Query().Get("force"))
		if err != nil {
			return httpx.Fail(400, "Invalid force")
		}
	}
	entries := make([]*registry.Entity, 0, len(raws))
	seen := map[string]bool{}
	for _, raw := range raws {
		e, err := definition(raw)
		if err != nil {
			return err
		}
		if auth.TenantRequired(r.Context()) {
			for _, op := range registry.Operations() {
				if _, public, _ := e.Rule(op); public {
					return httpx.Fail(422, "Public rules are incompatible with tenant authentication")
				}
			}
		}
		if name := r.PathValue("name"); name != "" && name != e.Name {
			return httpx.Fail(400, "Entity name mismatch")
		}
		if seen[e.Name] {
			return httpx.Fail(400, "Duplicate definition")
		}
		seen[e.Name] = true
		entries = append(entries, e)
	}
	for _, e := range entries {
		testDefinitions := make([]*registry.Entity, 0, len(s.c.Entries())+len(entries))
		for _, current := range s.c.Entries() {
			testDefinitions = append(testDefinitions, current.Entity)
		}
		testDefinitions = append(testDefinitions, entries...)
		failures, err := ruletest.Run(r.Context(), e, auth.TenantRequired(r.Context()), testDefinitions...)
		if err != nil {
			return err
		}
		if len(failures) > 0 {
			return &httpx.Failure{Code: 422, Message: "Rule tests failed", Details: map[string]any{"failures": failures}}
		}
	}
	ctx := r.Context()
	who := actor(r)
	versions := make([]map[string]any, 0, len(entries))
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	err := s.c.Publish(ctx, names, func(tx store.Tx) error {
		for i, e := range entries {
			old, err := tx.GetEntity(ctx, e.Name)
			exists := err == nil
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			var activeVersion *store.EntityVersion
			if exists {
				activeVersion = &old
			}
			if err := s.authorizeWebhookChange(r, activeVersion, e); err != nil {
				return err
			}
			if !apply && mode == "POST" && exists {
				return store.ErrConflict
			}
			if mode == "PUT" && !exists {
				return store.ErrNotFound
			}
			if exists && apply && old.Hash == e.Hash() {
				versions = append(versions, map[string]any{"name": e.Name, "version": old.Version})
				continue
			}
			if exists {
				mark := func(id string, version int) error { return tx.SetRecordInvalid(ctx, e.Name, id, version) }
				// A rejected publication rolls back any marker changes as well.
				out, err := scan(ctx, tx, e, old.Version+1, mark)
				if err != nil {
					return err
				}
				if out.Count > 0 && !force {
					return &httpx.Failure{Code: 409, Message: "Incompatible records", Details: map[string]any{"count": out.Count, "examples": out.Examples}}
				}
			}
			if exists {
				duplicates, err := tx.FindUniqueDuplicates(ctx, s.c.Schema(e), 20)
				if err != nil {
					return err
				}
				if len(duplicates) > 0 {
					return &httpx.Failure{Code: 422, Message: "Unique constraints would be violated", Details: map[string]any{"duplicates": duplicates}}
				}
			}
			v, err := tx.PublishEntity(ctx, s.c.Schema(e), raws[i], e.Hash(), "")
			if err != nil {
				return err
			}
			action := "create"
			if exists {
				action = "publish"
			}
			if err := tx.AppendAudit(ctx, store.AuditEntry{ID: uuid.NewString(), Entity: e.Name, Action: action, Actor: who, OccurredAt: time.Now().UTC(), Details: fmt.Sprintf(`{"force":%t}`, force)}); err != nil {
				return err
			}
			versions = append(versions, map[string]any{"name": e.Name, "version": v})
		}
		// Run relation data checks after every definition in an apply has been
		// written, so references to a later definition in the same batch resolve.
		for _, e := range entries {
			if len(e.Relations) == 0 {
				continue
			}
			current, err := tx.GetEntity(ctx, e.Name)
			if err != nil {
				return err
			}
			out, err := scanRelations(ctx, tx, e, current.Version, force)
			if err != nil {
				return err
			}
			if out.Count > 0 && !force {
				return &httpx.Failure{Code: 409, Message: "Incompatible records", Details: map[string]any{"count": out.Count, "examples": out.Examples}}
			}
		}
		return nil
	}, entries...)
	if errors.Is(err, catalog.ErrRuleTarget) {
		return httpx.Fail(422, err.Error())
	}
	if errors.Is(err, catalog.ErrWebhookSecret) {
		return httpx.Fail(422, err.Error())
	}
	if err != nil {
		return err
	}
	if apply {
		httpx.JSON(w, 200, versions)
	} else {
		code := 200
		if mode == "POST" {
			code = 201
		}
		httpx.JSON(w, code, versions[0])
	}
	return nil
}
func version(v store.EntityVersion) map[string]any {
	return map[string]any{"name": v.Name, "version": v.Version, "status": v.Status, "definition": json.RawMessage(v.Definition), "hash": v.Hash, "created_at": v.CreatedAt}
}
func (s service) list(w http.ResponseWriter, _ *http.Request) error {
	entries := s.c.Entries()
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, version(e.Version))
	}
	httpx.JSON(w, 200, out)
	return nil
}
func (s service) detail(w http.ResponseWriter, r *http.Request) error {
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	vs := make([]map[string]any, 0, e.Version.Version)
	for i := 1; i <= e.Version.Version; i++ {
		v, err := s.c.Store.GetEntityVersion(r.Context(), e.Version.Name, i)
		if err != nil {
			return err
		}
		vs = append(vs, version(v))
	}
	out := version(e.Version)
	out["versions"] = vs
	httpx.JSON(w, 200, out)
	return nil
}
func (s service) disable(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	name := r.PathValue("name")
	err := s.c.Publish(ctx, []string{name}, func(tx store.Tx) error {
		if err := s.authorizeEntityStatusChange(r, tx, name); err != nil {
			return err
		}
		if err := tx.SetEntityStatus(ctx, name, "disabled"); err != nil {
			return err
		}
		return tx.AppendAudit(ctx, store.AuditEntry{ID: uuid.NewString(), Entity: name, Action: "disable", Actor: actor(r), OccurredAt: time.Now().UTC()})
	})
	if err == nil {

		w.WriteHeader(204)
	}
	return err
}
func (s service) enable(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	name := r.PathValue("name")
	err := s.c.Publish(ctx, []string{name}, func(tx store.Tx) error {
		if err := s.authorizeEntityStatusChange(r, tx, name); err != nil {
			return err
		}
		if err := tx.SetEntityStatus(ctx, name, "active"); err != nil {
			return err
		}
		return tx.AppendAudit(ctx, store.AuditEntry{ID: uuid.NewString(), Entity: name, Action: "enable", Actor: actor(r), OccurredAt: time.Now().UTC()})
	})
	if err == nil {

		w.WriteHeader(204)
	}
	return err
}

func (s service) authorizeEntityStatusChange(r *http.Request, tx store.Tx, name string) error {
	if !auth.TenantRequired(r.Context()) || auth.Disabled(r.Context()) {
		return nil
	}
	version, err := tx.GetEntity(r.Context(), name)
	if err != nil {
		return err
	}
	entity, err := registry.Parse(version.Definition)
	if err != nil {
		return err
	}
	if len(entity.Webhooks) == 0 {
		return nil
	}
	// Reuse the webhook change policy while keeping the check in the status
	// transaction. Treat the configured hooks as a protected change.
	proposed := *entity
	proposed.Webhooks = nil
	return s.authorizeWebhookChange(r, &version, &proposed)
}
func actor(r *http.Request) string {
	if id, ok := auth.FromContext(r.Context()); ok {
		return id.Subject
	}
	return "anonymous"
}
func (s service) validate(w http.ResponseWriter, r *http.Request) error {
	var raw json.RawMessage
	if err := httpx.Decode(r.Body, &raw); err != nil {
		return err
	}
	e, err := definition(raw)
	if err != nil {
		return err
	}
	if e.Name != r.PathValue("name") {
		return httpx.Fail(400, "Entity name mismatch")
	}
	testDefinitions := make([]*registry.Entity, 0, len(s.c.Entries()))
	replaced := false
	for _, current := range s.c.Entries() {
		if current.Version.Name == e.Name {
			testDefinitions = append(testDefinitions, e)
			replaced = true
		} else {
			testDefinitions = append(testDefinitions, current.Entity)
		}
	}
	if !replaced {
		testDefinitions = append(testDefinitions, e)
	}
	failures, err := ruletest.Run(r.Context(), e, auth.TenantRequired(r.Context()), testDefinitions...)
	if err != nil {
		return err
	}
	if len(failures) > 0 {
		return &httpx.Failure{Code: 422, Message: "Rule tests failed", Details: map[string]any{"failures": failures}}
	}
	out, err := scan(r.Context(), s.c.Store, e, 0, nil)
	if err == nil {
		err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
			active, activeErr := tx.GetEntity(r.Context(), e.Name)
			if activeErr != nil && !errors.Is(activeErr, store.ErrNotFound) {
				return activeErr
			}
			var activeVersion *store.EntityVersion
			if activeErr == nil {
				activeVersion = &active
			}
			if err := s.authorizeWebhookChange(r, activeVersion, e); err != nil {
				return err
			}
			out.Duplicates, err = tx.FindUniqueDuplicates(r.Context(), s.c.Schema(e), 20)
			if err != nil {
				return err
			}
			relations, err := scanRelations(r.Context(), tx, e, 0, false)
			if err != nil {
				return err
			}
			out.Count += relations.Count
			for _, example := range relations.Examples {
				if len(out.Examples) == 20 {
					break
				}
				out.Examples = append(out.Examples, example)
			}
			return err
		})
	}
	if err == nil {
		httpx.JSON(w, 200, out)
	}
	return err
}
func (s service) invalid(w http.ResponseWriter, r *http.Request) error {
	release := s.c.Read()
	defer func() {
		if release != nil {
			release()
		}
	}()
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	limit := 20
	if r.URL.Query().Has("limit") {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 200 {
			return httpx.Fail(400, "Invalid limit")
		}
		limit = n
	}
	cursor := r.URL.Query().Get("cursor")
	page, err := s.c.Store.FindInvalid(r.Context(), e.Version.Name, limit, cursor)
	release()
	release = nil
	if err != nil {
		return err
	}
	items := make([]api.Record, 0, len(page.Records))
	for _, rec := range page.Records {
		out, err := api.Render(e, rec)
		if err != nil {
			return err
		}
		items = append(items, out)
	}
	httpx.JSON(w, 200, map[string]any{"items": items, "next_cursor": page.NextCursor})
	return nil
}
func (s service) patch(w http.ResponseWriter, r *http.Request) error {
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	return api.Patch(s.c, w, r, e, true)
}
