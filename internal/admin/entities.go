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
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/ruletest"
	"github.com/sandrolain/entitybase/internal/store"
)

type service struct {
	c               *catalog.Catalog
	globalAdminRole string
	sink            audit.Sink
	// secretsReady is false when the server has no key for secret fields.
	secretsReady bool
}

func (s service) authorizeGlobalAdmin(r *http.Request, message string) error {
	if s.canPublish(r) {
		return nil
	}
	if s.sink != nil {
		s.sink.Record(audit.Entry("access_denied", actor(r), r.Method, r.URL.Path, http.StatusForbidden))
	}
	return httpx.Fail(http.StatusForbidden, message)
}

func (s service) canPublish(r *http.Request) bool {
	if !auth.TenantRequired(r.Context()) || auth.Disabled(r.Context()) {
		return true
	}
	id, ok := auth.FromContext(r.Context())
	return s.globalAdminRole != "" && ok && slices.Contains(id.Roles, s.globalAdminRole)
}

func (s service) me(w http.ResponseWriter, r *http.Request) error {
	id, ok := auth.FromContext(r.Context())
	subject := "anonymous"
	if ok {
		subject = id.Subject
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"subject": subject, "can_publish": s.canPublish(r)})
	return nil
}

type result struct {
	Count            int                    `json:"count"`
	Examples         []invalidRecord        `json:"examples"`
	Duplicates       []store.DuplicateGroup `json:"duplicates,omitempty"`
	HiddenDuplicates bool                   `json:"hidden_duplicates,omitempty"`
	RemovedSecrets   []secretCount          `json:"removed_secrets,omitempty"`
	SecretRecovery   []secretCount          `json:"secret_recovery,omitempty"`
	SecretModes      []secretModeCount      `json:"secret_modes,omitempty"`
	SecretData       *secretDataResult      `json:"secret_data,omitempty"`
}

type secretCount struct {
	Field string `json:"field"`
	Count int    `json:"count"`
}
type secretModeCount struct {
	Field      string `json:"field"`
	StoredMode string `json:"stored_mode"`
	Count      int    `json:"count"`
}

func needsServerKey(e *registry.Entity) bool {
	for _, field := range e.Secrets {
		if field.Mode != registry.SecretClient {
			return true
		}
	}
	return false
}

func changedSecretModes(ctx context.Context, tx store.Tx, entity string, old, next *registry.Entity) ([]secretModeCount, error) {
	var out []secretModeCount
	for field, definition := range next.Secrets {
		if _, ok := old.Secrets[field]; !ok {
			continue
		}
		newMode := definition.Mode
		if newMode == "" {
			newMode = registry.SecretServer
		}
		for _, storedMode := range []string{registry.SecretServer, registry.SecretClient} {
			if storedMode == newMode {
				continue
			}
			count, err := tx.CountSecretsByMode(ctx, entity, field, storedMode)
			if err != nil {
				return nil, err
			}
			if count > 0 {
				out = append(out, secretModeCount{Field: field, StoredMode: storedMode, Count: count})
			}
		}
	}
	slices.SortFunc(out, func(a, b secretModeCount) int {
		if n := strings.Compare(a.Field, b.Field); n != 0 {
			return n
		}
		return strings.Compare(a.StoredMode, b.StoredMode)
	})
	return out, nil
}

type secretDataResult struct {
	Count    int             `json:"count"`
	Examples []invalidRecord `json:"examples"`
}

// secretData finds records, also in the trash, that already hold the name of a
// secret field in their data, where the value would stay readable.
func secretData(ctx context.Context, tx store.Tx, e *registry.Entity, tenant *string) (*secretDataResult, error) {
	out := &secretDataResult{Examples: []invalidRecord{}}
	if len(e.Secrets) == 0 {
		return out, nil
	}
	check := func(id, owner string, raw []byte) error {
		if len(raw) == 0 {
			return nil
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			return err
		}
		violations := []registry.Violation{}
		for name := range e.Secrets {
			if _, present := data[name]; present {
				violations = append(violations, registry.Violation{Path: "/" + name, Message: "secret field is not allowed in data"})
			}
		}
		if len(violations) == 0 {
			return nil
		}
		slices.SortFunc(violations, func(a, b registry.Violation) int { return strings.Compare(a.Path, b.Path) })
		// Every tenant counts; examples show only records of the caller.
		out.Count++
		if (tenant == nil || owner == *tenant) && len(out.Examples) < 20 {
			out.Examples = append(out.Examples, invalidRecord{ID: id, Errors: violations})
		}
		return nil
	}
	if err := tx.ScanRecords(ctx, e.Name, func(r store.Record) error { return check(r.ID, r.TenantID, r.Data) }); err != nil {
		return nil, err
	}
	tombs, err := tx.ListTombstones(ctx, e.Name, 0)
	if err != nil {
		return nil, err
	}
	for _, tomb := range tombs {
		// Other deletions cannot be restored and disappear on their own.
		if !tomb.InTrash {
			continue
		}
		if err := check(tomb.RecordID, tomb.TenantID, tomb.Data); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// removedSecrets counts the values that the next definition would delete.
func removedSecrets(ctx context.Context, tx store.Tx, entity string, old, next *registry.Entity) ([]secretCount, error) {
	var out []secretCount
	for field := range old.Secrets {
		if _, ok := next.Secrets[field]; ok {
			continue
		}
		n, err := tx.CountSecrets(ctx, entity, field, nil)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, secretCount{field, n})
		}
	}
	slices.SortFunc(out, func(a, b secretCount) int { return strings.Compare(a.Field, b.Field) })
	return out, nil
}

func secretRecovery(ctx context.Context, tx store.Tx, entity string, old, next *registry.Entity) ([]secretCount, error) {
	var out []secretCount
	for field, definition := range next.Secrets {
		if definition.Mode != registry.SecretClient {
			continue
		}
		previous, existed := old.Secrets[field]
		if existed && previous.Mode == registry.SecretClient && previous.Recovery == definition.Recovery {
			continue
		}
		count, err := tx.CountClientSecretsWithoutRecipient(ctx, entity, field, definition.Recovery)
		if err != nil {
			return nil, err
		}
		if count > 0 {
			out = append(out, secretCount{Field: field, Count: count})
		}
	}
	slices.SortFunc(out, func(a, b secretCount) int { return strings.Compare(a.Field, b.Field) })
	return out, nil
}

type invalidRecord struct {
	ID     string               `json:"id"`
	Errors []registry.Violation `json:"errors"`
}

func scan(ctx context.Context, reader interface {
	ScanRecords(context.Context, string, func(store.Record) error) error
}, e *registry.Entity, version int, tenant *string, mark func(string, int) error) (result, error) {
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
			if (tenant == nil || r.TenantID == *tenant) && len(out.Examples) < 20 {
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

func scanRelations(ctx context.Context, tx store.Tx, e *registry.Entity, version int, force bool, tenant *string) (result, error) {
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
		if (tenant == nil || r.TenantID == *tenant) && len(out.Examples) < 20 {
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
	if err := s.authorizeGlobalAdmin(r, "Global admin role required to validate or publish definitions"); err != nil {
		return err
	}
	var raws []json.RawMessage
	mode := r.Method
	apply := r.URL.Path == "/_admin/v1/apply"
	tenant := adminTenant(r)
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
			if hasPublicRule(e) {
				return httpx.Fail(422, "Public rules are incompatible with tenant authentication")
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
			if mode == "PUT" {
				if !exists {
					return store.ErrNotFound
				}
				if err := matchEntity(r, old.Version); err != nil {
					return err
				}
			}
			if !apply && mode == "POST" && exists {
				return store.ErrConflict
			}
			if exists && apply && old.Hash == e.Hash() {
				versions = append(versions, map[string]any{"name": e.Name, "version": old.Version})
				continue
			}
			if needsServerKey(e) && !s.secretsReady {
				return httpx.Fail(422, "Secret fields need secrets.key_file")
			}
			removed := []secretCount{}
			recovery := []secretCount{}
			if exists {
				oldEntity, parseErr := registry.Parse(old.Definition)
				if parseErr != nil {
					return parseErr
				}
				removed, err = removedSecrets(ctx, tx, e.Name, oldEntity, e)
				if err != nil {
					return err
				}
				recovery, err = secretRecovery(ctx, tx, e.Name, oldEntity, e)
				if err != nil {
					return err
				}
			}
			if len(removed) > 0 && !force {
				return &httpx.Failure{Code: 409, Message: "Stored secrets would be deleted", Details: map[string]any{"secrets": removed}}
			}
			if len(recovery) > 0 && !force {
				return &httpx.Failure{Code: 409, Message: "Stored client secrets lack the new recovery recipient", Details: map[string]any{"secret_recovery": recovery}}
			}
			if exists {
				found, err := secretData(ctx, tx, e, tenant)
				if err != nil {
					return err
				}
				if found.Count > 0 {
					return &httpx.Failure{Code: 409, Message: "Secret fields found in record data", Details: map[string]any{"count": found.Count, "examples": found.Examples}}
				}
			}
			if exists {
				mark := func(id string, version int) error { return tx.SetRecordInvalid(ctx, e.Name, id, version) }
				// A rejected publication rolls back any marker changes as well.
				out, err := scan(ctx, tx, e, old.Version+1, tenant, mark)
				if err != nil {
					return err
				}
				if out.Count > 0 && !force {
					return &httpx.Failure{Code: 409, Message: "Incompatible records", Details: map[string]any{"count": out.Count, "examples": out.Examples}}
				}
			}
			if exists {
				duplicates, err := tx.FindUniqueDuplicates(ctx, s.c.Schema(e), 20, nil)
				if err != nil {
					return err
				}
				if len(duplicates) > 0 {
					visible := duplicates
					hidden := false
					if tenant != nil {
						visible, err = tx.FindUniqueDuplicates(ctx, s.c.Schema(e), 20, tenant)
						if err != nil {
							return err
						}
						hidden, err = tx.HasUniqueDuplicatesOutsideTenant(ctx, s.c.Schema(e), *tenant)
						if err != nil {
							return err
						}
					}
					details := map[string]any{"duplicates": visible}
					if hidden {
						details["hidden_duplicates"] = true
					}
					return &httpx.Failure{Code: 422, Message: "Unique constraints would be violated", Details: details}
				}
			}
			v, err := tx.PublishEntity(ctx, s.c.Schema(e), raws[i], e.Hash(), "")
			if err != nil {
				return err
			}
			for _, secret := range removed {
				if _, err := tx.RemoveSecretField(ctx, e.Name, secret.Field); err != nil {
					return err
				}
			}
			action := "create"
			if exists {
				action = "publish"
			}
			details := map[string]any{"force": force}
			if len(removed) > 0 {
				details["secrets"] = removed
			}
			if len(recovery) > 0 {
				details["secret_recovery"] = recovery
			}
			detailJSON, err := json.Marshal(details)
			if err != nil {
				return err
			}
			if err := tx.AppendAudit(ctx, store.AuditEntry{ID: uuid.NewString(), Entity: e.Name, Action: action, Actor: who, OccurredAt: time.Now().UTC(), Details: string(detailJSON)}); err != nil {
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
			out, err := scanRelations(ctx, tx, e, current.Version, force, tenant)
			if err != nil {
				return err
			}
			if out.Count > 0 && !force {
				return &httpx.Failure{Code: 409, Message: "Incompatible records", Details: map[string]any{"count": out.Count, "examples": out.Examples}}
			}
		}
		return nil
	}, entries...)
	if mapped := catalogFailure(err); mapped != nil {
		return mapped
	}
	if err != nil {
		return err
	}
	if apply {
		httpx.JSON(w, 200, versions)
	} else {
		w.Header().Set("ETag", entityETag(versions[0]["version"].(int)))
		code := 200
		if mode == "POST" {
			code = 201
		}
		httpx.JSON(w, code, versions[0])
	}
	return nil
}

func catalogFailure(err error) error {
	if errors.Is(err, catalog.ErrRuleTarget) || errors.Is(err, catalog.ErrWebhookSecret) {
		return httpx.Fail(422, err.Error())
	}
	if errors.Is(err, catalog.ErrTrashDependency) {
		return httpx.Fail(409, err.Error())
	}
	return nil
}

func hasPublicRule(e *registry.Entity) bool {
	for _, op := range registry.Operations() {
		if _, public, _ := e.Rule(op); public {
			return true
		}
	}
	return false
}

func entityETag(version int) string { return fmt.Sprintf("%q", strconv.Itoa(version)) }

func matchEntity(r *http.Request, version int) error {
	if h := r.Header.Get("If-Match"); h != "" && h != "*" && h != entityETag(version) {
		return httpx.Fail(http.StatusPreconditionFailed, "Precondition Failed")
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
	w.Header().Set("ETag", entityETag(e.Version.Version))
	httpx.JSON(w, 200, out)
	return nil
}
func (s service) disable(w http.ResponseWriter, r *http.Request) error {
	if err := s.authorizeGlobalAdmin(r, "Global admin role required to change entity status"); err != nil {
		return err
	}
	ctx := r.Context()
	name := r.PathValue("name")
	err := s.c.Publish(ctx, []string{name}, func(tx store.Tx) error {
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
	if err := s.authorizeGlobalAdmin(r, "Global admin role required to change entity status"); err != nil {
		return err
	}
	ctx := r.Context()
	name := r.PathValue("name")
	err := s.c.Publish(ctx, []string{name}, func(tx store.Tx) error {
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

func actor(r *http.Request) string {
	if id, ok := auth.FromContext(r.Context()); ok {
		return id.Subject
	}
	return "anonymous"
}
func (s service) validate(w http.ResponseWriter, r *http.Request) error {
	if err := s.authorizeGlobalAdmin(r, "Global admin role required to validate or publish definitions"); err != nil {
		return err
	}
	var raw json.RawMessage
	if err := httpx.Decode(r.Body, &raw); err != nil {
		return err
	}
	e, err := definition(raw)
	if err != nil {
		return err
	}
	if auth.TenantRequired(r.Context()) && hasPublicRule(e) {
		return httpx.Fail(422, "Public rules are incompatible with tenant authentication")
	}
	if e.Name != r.PathValue("name") {
		return httpx.Fail(400, "Entity name mismatch")
	}
	if needsServerKey(e) && !s.secretsReady {
		return httpx.Fail(422, "Secret fields need secrets.key_file")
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
	tenant := adminTenant(r)
	out := result{Examples: []invalidRecord{}}
	if replaced {
		out, err = scan(r.Context(), s.c.Store, e, 0, tenant, nil)
	}
	if err == nil {
		err = s.c.Check(r.Context(), []string{e.Name}, func(tx store.Tx) error {
			current, err := tx.GetEntity(r.Context(), e.Name)
			if errors.Is(err, store.ErrNotFound) {
				// A new entity has no table yet, hence no records to check.
				_, err = tx.PublishEntity(r.Context(), s.c.Schema(e), raw, e.Hash(), "")
				return err
			}
			if err != nil {
				return err
			}
			if err := matchEntity(r, current.Version); err != nil {
				return err
			}
			oldEntity, err := registry.Parse(current.Definition)
			if err != nil {
				return err
			}
			out.RemovedSecrets, err = removedSecrets(r.Context(), tx, e.Name, oldEntity, e)
			if err != nil {
				return err
			}
			out.SecretRecovery, err = secretRecovery(r.Context(), tx, e.Name, oldEntity, e)
			if err != nil {
				return err
			}
			out.SecretModes, err = changedSecretModes(r.Context(), tx, e.Name, oldEntity, e)
			if err != nil {
				return err
			}
			out.SecretData, err = secretData(r.Context(), tx, e, tenant)
			if err != nil {
				return err
			}
			if out.SecretData.Count == 0 {
				out.SecretData = nil
			}
			out.Duplicates, err = tx.FindUniqueDuplicates(r.Context(), s.c.Schema(e), 20, tenant)
			if err != nil {
				return err
			}
			if tenant != nil {
				out.HiddenDuplicates, err = tx.HasUniqueDuplicatesOutsideTenant(r.Context(), s.c.Schema(e), *tenant)
				if err != nil {
					return err
				}
			}
			relations, err := scanRelations(r.Context(), tx, e, 0, false, tenant)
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
			if len(out.Duplicates) == 0 && !out.HiddenDuplicates {
				_, err = tx.PublishEntity(r.Context(), s.c.Schema(e), raw, e.Hash(), "")
				return err
			}
			return nil
		}, e)
	}
	if mapped := catalogFailure(err); mapped != nil {
		return mapped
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
	page, err := s.c.Store.FindInvalid(r.Context(), e.Version.Name, limit, cursor, adminTenant(r))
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
