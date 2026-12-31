package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
)

const maxRevealItems = 50
const maxSecretBody = 512 << 10

var (
	errSecretKey = httpx.Fail(http.StatusServiceUnavailable, "The key of this secret is unavailable")
	// The record is visible, so this is not reported as a denied access.
	errSecretNotSet = httpx.Fail(http.StatusNotFound, "Not Found")
)

type secretItem struct {
	Field      string     `json:"field"`
	Set        bool       `json:"set"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
	Mode       string     `json:"mode"`
	Recovery   string     `json:"recovery,omitempty"`
	StoredMode string     `json:"stored_mode,omitempty"`
	Recipients []string   `json:"recipients,omitempty"`
}

type revealRequestItem struct {
	ID    string `json:"id"`
	Field string `json:"field"`
}

type revealResponseItem struct {
	ID     string                `json:"id"`
	Field  string                `json:"field"`
	Value  string                `json:"value,omitempty"`
	Sealed *secrets.ClientSealed `json:"sealed,omitempty"`
	Tenant *string               `json:"tenant,omitempty"`
	Mode   string                `json:"-"`
}

func (s service) listSecrets(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	var out []secretItem
	var tenant string
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		current, err := currentEntry(r, view, e)
		if err != nil {
			return err
		}
		if len(current.Entity.Secrets) == 0 {
			return store.ErrNotFound
		}
		read, allowed := access(r, current, "read")
		if !allowed {
			return store.ErrNotFound
		}
		rec, err := view.GetVisibleRecord(r.Context(), current.Schema, r.PathValue("id"), read)
		if err != nil {
			return err
		}
		infos, err := view.ListSecrets(r.Context(), current.Version.Name, r.PathValue("id"))
		if err != nil {
			return err
		}
		tenant = rec.TenantID
		set := make(map[string]store.SecretInfo, len(infos))
		for _, info := range infos {
			set[info.Field] = info
		}
		fields := make([]string, 0, len(current.Entity.Secrets))
		for field := range current.Entity.Secrets {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		out = make([]secretItem, 0, len(fields))
		for _, field := range fields {
			info, ok := set[field]
			definition := current.Entity.Secrets[field]
			item := secretItem{Field: field, Set: ok, Mode: definition.Mode, Recovery: definition.Recovery}
			if ok {
				item.UpdatedAt = &info.UpdatedAt
				item.StoredMode, item.Recipients = info.Mode, info.Recipients
			}
			out = append(out, item)
		}
		return nil
	})
	if err == nil {
		httpx.JSON(w, 200, map[string]any{"items": out, "tenant": tenant})
	}
	return err
}

func (s service) putSecret(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxSecretBody)
	raw, err := readJSONText(r)
	if err != nil {
		return err
	}
	object, err := secretObject(raw)
	if err != nil {
		return err
	}
	var sealed *secrets.ClientSealed
	if value, ok := object["sealed"]; ok {
		parsed, err := secrets.ParseClientSealed(value)
		if err != nil {
			return Validation([]registry.Violation{{Path: "/sealed", Message: "is invalid"}})
		}
		sealed = &parsed
	}
	return s.changeSecret(w, r, e, "set_secret", func(tx store.Tx, current catalog.Entry, rec store.Record, field string) error {
		mode := current.Entity.Secrets[field].Mode
		member := "value"
		if mode == registry.SecretClient {
			member = "sealed"
		}
		if len(object) != 1 || object[member] == nil {
			path := "/value"
			if mode == registry.SecretClient {
				path = "/sealed"
			}
			return Validation([]registry.Violation{{Path: path, Message: "must be the only member for this secret mode"}})
		}
		if mode == registry.SecretClient {
			if sealed == nil {
				return Validation([]registry.Violation{{Path: "/sealed", Message: "is invalid"}})
			}
			if len(sealed.Label) > 1024 {
				return Validation([]registry.Violation{{Path: "/sealed/label", Message: "must not exceed 1 KiB"}})
			}
			if len(sealed.Ciphertext)-28 < 1 {
				return Validation([]registry.Violation{{Path: "/sealed/ciphertext", Message: "must contain at least one encrypted byte"}})
			}
			if int64(len(sealed.Ciphertext)-28) > current.Entity.Secrets[field].MaxSizeBytes {
				return httpx.Fail(http.StatusRequestEntityTooLarge, "Request Entity Too Large")
			}
			found := false
			for _, recipient := range sealed.Recipients {
				if recipient.ID == current.Entity.Secrets[field].Recovery {
					found = true
				}
			}
			if !found {
				return Validation([]registry.Violation{{Path: "/sealed/recipients", Message: "must include the recovery recipient"}})
			}
			ciphertext, recipients, err := secrets.SplitClientSealed(*sealed)
			if err != nil {
				return Validation([]registry.Violation{{Path: "/sealed", Message: "is invalid"}})
			}
			rows := make([]store.SecretRecipient, 0, len(recipients))
			for _, recipient := range recipients {
				rows = append(rows, store.SecretRecipient{ID: recipient.ID, WrappedKey: recipient.Key})
			}
			return tx.SetSecret(r.Context(), store.Secret{Entity: current.Version.Name, RecordID: rec.ID, TenantID: rec.TenantID, Field: field, Version: 2, Mode: registry.SecretClient, Ciphertext: ciphertext, UpdatedAt: time.Now().UTC(), Recipients: rows})
		}
		value, err := decodeSecretValueRaw(object[member])
		if err != nil {
			return err
		}
		if int64(len(value)) > current.Entity.Secrets[field].MaxSizeBytes {
			return httpx.Fail(http.StatusRequestEntityTooLarge, "Request Entity Too Large")
		}
		if s.keys == nil {
			return errSecretKey
		}
		sealed, err := s.keys.Seal(secretBinding(rec, current, field), []byte(value))
		if err != nil {
			return err
		}
		return tx.SetSecret(r.Context(), store.Secret{
			Entity: current.Version.Name, RecordID: rec.ID, TenantID: rec.TenantID, Field: field,
			Version: sealed.Version, Mode: sealed.Mode, Ciphertext: sealed.Ciphertext, UpdatedAt: time.Now().UTC(),
			Recipients: []store.SecretRecipient{{ID: sealed.Recipient, WrappedKey: sealed.WrappedKey}},
		})
	})
}

func secretObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
	}
	object := make(map[string]json.RawMessage)
	for d.More() {
		keyToken, err := d.Token()
		if err != nil {
			return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
		}
		if _, exists := object[key]; exists {
			return nil, Validation([]registry.Violation{{Path: "/" + key, Message: "must not appear more than once"}})
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
		}
		object[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
	}
	return object, nil
}

func (s service) deleteSecret(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	return s.changeSecret(w, r, e, "remove_secret", func(tx store.Tx, current catalog.Entry, rec store.Record, field string) error {
		err := tx.RemoveSecret(r.Context(), current.Version.Name, rec.ID, field)
		if errors.Is(err, store.ErrNotFound) {
			return errSecretNotSet
		}
		return err
	})
}

// changeSecret checks the caller, runs change and raises the record revision in one transaction.
func (s service) changeSecret(w http.ResponseWriter, r *http.Request, e catalog.Entry, action string, change func(store.Tx, catalog.Entry, store.Record, string) error) error {
	field := r.PathValue("field")
	var revision int
	err := s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		current, err := currentEntry(r, tx, e)
		if err != nil {
			return err
		}
		if _, ok := current.Entity.Secrets[field]; !ok {
			return store.ErrNotFound
		}
		read, allowed := access(r, current, "read")
		if !allowed {
			return store.ErrNotFound
		}
		rec, err := tx.GetVisibleRecord(r.Context(), current.Schema, r.PathValue("id"), read)
		if err != nil {
			return err
		}
		restriction, allowed := access(r, current, "update")
		if !allowed {
			return secretAccessDenied(r)
		}
		if err := requireMatch(r, tx, current, rec.ID, restriction, nil); err != nil {
			return err
		}
		if err := match(r, rec.Revision); err != nil {
			return err
		}
		doc, err := Document(rec)
		if err != nil {
			return err
		}
		if err := Validation(current.Entity.Validate(doc)); err != nil {
			return err
		}
		if err := change(tx, current, rec, field); err != nil {
			return err
		}
		rec.UpdatedAt = time.Now().UTC()
		if err := tx.UpdateRecord(r.Context(), current.Version.Name, rec, rec.Revision); err != nil {
			return err
		}
		revision = rec.Revision + 1
		return appendSecretAudit(r, tx, action, current, rec, field)
	})
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(revision))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s service) revealSecret(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	items, err := s.reveal(r, e, []revealRequestItem{{ID: r.PathValue("id"), Field: r.PathValue("field")}})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	item := items[0]
	if item.Sealed != nil {
		tenant := ""
		if item.Tenant != nil {
			tenant = *item.Tenant
		}
		httpx.JSON(w, 200, map[string]any{"sealed": item.Sealed, "tenant": tenant})
	} else {
		httpx.JSON(w, 200, map[string]string{"value": item.Value})
	}
	return nil
}

func (s service) revealSecrets(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	items, err := decodeRevealItems(r)
	if err != nil {
		return err
	}
	out, err := s.reveal(r, e, items)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, 200, map[string]any{"items": out})
	return nil
}

// reveal returns every value or none. The audit entries are committed before the
// values leave this function.
func (s service) reveal(r *http.Request, e catalog.Entry, items []revealRequestItem) ([]revealResponseItem, error) {
	out := make([]revealResponseItem, 0, len(items))
	err := s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		current, err := currentEntry(r, tx, e)
		if err != nil {
			return err
		}
		read, readable := access(r, current, "read")
		reveal, revealable := access(r, current, "reveal")
		for _, item := range items {
			if _, ok := current.Entity.Secrets[item.Field]; !ok || !readable {
				return store.ErrNotFound
			}
			rec, err := tx.GetVisibleRecord(r.Context(), current.Schema, item.ID, read)
			if err != nil {
				return err
			}
			if !revealable {
				return secretAccessDenied(r)
			}
			if err := requireMatch(r, tx, current, rec.ID, reveal, nil); err != nil {
				return err
			}
			value, err := s.openSecret(r, tx, current, rec, item.Field)
			if err != nil {
				return err
			}
			out = append(out, value)
			if err := appendSecretAuditMode(r, tx, "reveal_secret", current, rec, item.Field, value.Mode); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s service) openSecret(r *http.Request, tx store.Tx, e catalog.Entry, rec store.Record, field string) (revealResponseItem, error) {
	secret, err := tx.GetSecret(r.Context(), e.Version.Name, rec.ID, field)
	if errors.Is(err, store.ErrNotFound) {
		return revealResponseItem{}, errSecretNotSet
	}
	if err != nil {
		return revealResponseItem{}, err
	}
	if secret.Mode == registry.SecretClient {
		recipients := make([]secrets.ClientRecipient, 0, len(secret.Recipients))
		for _, recipient := range secret.Recipients {
			recipients = append(recipients, secrets.ClientRecipient{ID: recipient.ID, Key: recipient.WrappedKey})
		}
		sealed, err := secrets.JoinClientSealed(secret.Ciphertext, recipients)
		if err != nil {
			slog.ErrorContext(r.Context(), "secret cannot be read", "entity", e.Version.Name, "record", rec.ID, "field", field)
			return revealResponseItem{}, httpx.Fail(http.StatusInternalServerError, "Internal Server Error")
		}
		tenant := rec.TenantID
		return revealResponseItem{ID: rec.ID, Field: field, Sealed: &sealed, Tenant: &tenant, Mode: secret.Mode}, nil
	}
	if s.keys == nil {
		return revealResponseItem{}, errSecretKey
	}
	// The binding comes from the record that the caller can see, so a value
	// moved to another record in the database does not open.
	err = secrets.ErrInvalid
	var value []byte
	if len(secret.Recipients) > 0 {
		value, err = s.keys.Open(secretBinding(rec, e, field), secrets.Sealed{Version: secret.Version, Mode: secret.Mode, Ciphertext: secret.Ciphertext, Recipient: secret.Recipients[0].ID, WrappedKey: secret.Recipients[0].WrappedKey})
	}
	if errors.Is(err, secrets.ErrKeyUnavailable) {
		return revealResponseItem{}, errSecretKey
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "secret cannot be decrypted", "entity", e.Version.Name, "record", rec.ID, "field", field)
		return revealResponseItem{}, httpx.Fail(http.StatusInternalServerError, "Internal Server Error")
	}
	return revealResponseItem{ID: rec.ID, Field: field, Value: string(value), Mode: secret.Mode}, nil
}

func secretAccessDenied(r *http.Request) error {
	if _, ok := auth.FromContext(r.Context()); !ok {
		return httpx.Fail(http.StatusUnauthorized, "Unauthorized")
	}
	return &recordDenial{httpx.Fail(http.StatusForbidden, "Forbidden")}
}

func secretBinding(rec store.Record, e catalog.Entry, field string) secrets.Binding {
	return secrets.Binding{Tenant: rec.TenantID, Entity: e.Version.Name, Record: rec.ID, Field: field}
}

func appendSecretAudit(r *http.Request, tx store.Tx, action string, e catalog.Entry, rec store.Record, field string) error {
	return appendSecretAuditMode(r, tx, action, e, rec, field, e.Entity.Secrets[field].Mode)
}

func appendSecretAuditMode(r *http.Request, tx store.Tx, action string, e catalog.Entry, rec store.Record, field, mode string) error {
	id, _ := auth.FromContext(r.Context())
	actor := "anonymous"
	if id.Subject != "" {
		actor = id.Subject
	}
	details, _ := json.Marshal(map[string]string{"field": field, "mode": mode})
	return tx.AppendAudit(r.Context(), store.AuditEntry{ID: uuid.NewString(), Action: action, Entity: e.Version.Name, EntityID: rec.ID, Actor: actor, OccurredAt: time.Now().UTC(), Details: string(details)})
}

func decodeSecretValueRaw(raw json.RawMessage) (string, error) {
	invalid := Validation([]registry.Violation{{Path: "/value", Message: "must be the only member and a non-empty string"}})
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil || *value == "" {
		return "", invalid
	}
	// Go replaces an incomplete surrogate pair with U+FFFD: refuse it instead of
	// storing a value that differs from the one sent.
	if !validSurrogates(raw) {
		return "", invalid
	}
	return *value, nil
}

// validSurrogates reports whether each \uD800-\uDFFF escape of a valid JSON
// string belongs to a pair.
func validSurrogates(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		first := escapedRune(raw[i+1:])
		i += 4
		if !utf16.IsSurrogate(first) {
			continue
		}
		if len(raw) < i+7 || raw[i+1] != '\\' || raw[i+2] != 'u' || utf16.DecodeRune(first, escapedRune(raw[i+3:])) == utf8.RuneError {
			return false
		}
		i += 6
	}
	return true
}

func escapedRune(digits []byte) rune {
	n, _ := strconv.ParseUint(string(digits[:4]), 16, 32)
	return rune(n)
}

func decodeRevealItems(r *http.Request) ([]revealRequestItem, error) {
	raw, err := readJSONText(r)
	if err != nil {
		return nil, err
	}
	var request struct {
		Items []revealRequestItem `json:"items"`
	}
	if err := httpx.Decode(bytes.NewReader(raw), &request); err != nil {
		return nil, err
	}
	if len(request.Items) < 1 || len(request.Items) > maxRevealItems {
		return nil, Validation([]registry.Violation{{Path: "/items", Message: "must contain between 1 and 50 items"}})
	}
	seen := map[revealRequestItem]bool{}
	for i, item := range request.Items {
		if item.ID == "" || item.Field == "" || seen[item] {
			return nil, Validation([]registry.Violation{{Path: "/items/" + strconv.Itoa(i), Message: "must have an id and a field, different from the other items"}})
		}
		seen[item] = true
	}
	return request.Items, nil
}

// readJSONText refuses invalid UTF-8, which the JSON decoder would replace.
func readJSONText(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(r.Body)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return nil, err
	}
	if err != nil || !utf8.Valid(raw) {
		return nil, httpx.Fail(http.StatusBadRequest, "Invalid JSON")
	}
	return raw, nil
}
