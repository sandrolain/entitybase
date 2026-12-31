package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func secretTestSetup(t *testing.T) (http.Handler, http.Handler, *sqlite.DB, *auditSpy) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c, err := catalog.New(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	spy := &auditSpy{}
	return admin.HandlerWithSecrets(db, 1<<20, v, nil, spy, nil, true, c), api.Handler(1<<20, v, c), db, spy
}

func putTestSecret(t *testing.T, db store.Store, entity, id, tenant, field string, version int) {
	t.Helper()
	err := db.WithTx(context.Background(), func(tx store.Tx) error {
		return tx.SetSecret(context.Background(), store.Secret{Entity: entity, RecordID: id, TenantID: tenant, Field: field, Mode: "test", Version: version, Ciphertext: []byte("opaque"), UpdatedAt: time.Unix(1, 0).UTC()})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func testSecretExists(t *testing.T, db store.Store, entity, id, field string) bool {
	t.Helper()
	var exists bool
	err := db.WithTx(context.Background(), func(tx store.Tx) error {
		_, err := tx.GetSecret(context.Background(), entity, id, field)
		exists = err == nil
		if err == store.ErrNotFound {
			return nil
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return exists
}

func TestPublishRemovedSecrets(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	initial := `{"name":"secret_remove","schema":{"type":"object","properties":{}},"secrets":{"zeta":{},"alpha":{},"keep":{}}}`
	expect(t, request(h, "POST", publishBase, initial, "application/json", ""), 201)
	putTestSecret(t, db, "secret_remove", "one", "", "zeta", 1)
	putTestSecret(t, db, "secret_remove", "two", "", "alpha", 2)
	putTestSecret(t, db, "secret_remove", "three", "", "keep", 3)
	changed := `{"name":"secret_remove","schema":{"type":"object","properties":{}},"secrets":{"keep":{}}}`
	before := request(h, "GET", publishBase+"/secret_remove", "", "application/json", "")
	denied := request(h, "PUT", publishBase+"/secret_remove", changed, "application/json", "")
	if denied.Code != 409 || !strings.Contains(denied.Body.String(), `"title":"Stored secrets would be deleted"`) || !strings.Contains(denied.Body.String(), `"field":"alpha","count":1`) || !strings.Contains(denied.Body.String(), `"field":"zeta","count":1`) {
		t.Fatalf("denial=%d %s", denied.Code, denied.Body)
	}
	after := request(h, "GET", publishBase+"/secret_remove", "", "application/json", "")
	if before.Body.String() != after.Body.String() {
		t.Fatalf("rejected publish changed definition: before=%s after=%s", before.Body, after.Body)
	}
	for _, field := range []string{"alpha", "zeta", "keep"} {
		if !testSecretExists(t, db, "secret_remove", map[string]string{"alpha": "two", "zeta": "one", "keep": "three"}[field], field) {
			t.Fatalf("rejected publish removed %s", field)
		}
	}
	forced := request(h, "PUT", publishBase+"/secret_remove?force=true", changed, "application/json", "")
	expect(t, forced, 200)
	for _, tc := range []struct {
		id, field string
		exists    bool
	}{{"one", "zeta", false}, {"two", "alpha", false}, {"three", "keep", true}} {
		if got := testSecretExists(t, db, "secret_remove", tc.id, tc.field); got != tc.exists {
			t.Fatalf("secret %s/%s exists=%t, want %t", tc.id, tc.field, got, tc.exists)
		}
	}
	entries, err := db.ListAudit(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("missing publish audit entry")
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(entries[len(entries)-1].Details), &details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entries[len(entries)-1].Details, `"field":"alpha","count":1`) || !strings.Contains(entries[len(entries)-1].Details, `"field":"zeta","count":1`) {
		t.Fatalf("audit details=%s", entries[len(entries)-1].Details)
	}
}

func TestPublishDroppingAllSecretsAndEmptyField(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	initial := `{"name":"secret_all","schema":{"type":"object","properties":{}},"secrets":{"token":{},"unused":{}}}`
	expect(t, request(h, "POST", publishBase, initial, "application/json", ""), 201)
	putTestSecret(t, db, "secret_all", "one", "", "token", 1)
	noSecrets := `{"name":"secret_all","schema":{"type":"object","properties":{}}}`
	denied := request(h, "PUT", publishBase+"/secret_all", noSecrets, "application/json", "")
	if denied.Code != 409 || !strings.Contains(denied.Body.String(), `"field":"token","count":1`) {
		t.Fatalf("denial=%d %s", denied.Code, denied.Body)
	}
	expect(t, request(h, "PUT", publishBase+"/secret_all?force=true", noSecrets, "application/json", ""), 200)
	if testSecretExists(t, db, "secret_all", "one", "token") {
		t.Fatal("forced publish kept dropped value")
	}
	if testSecretExists(t, db, "secret_all", "one", "unused") {
		t.Fatal("forced publish kept unexpected value")
	}
	// An empty secret field has no stored values and needs no force.
	withEmpty := `{"name":"secret_empty","schema":{"type":"object","properties":{}},"secrets":{"unused":{}}}`
	expect(t, request(h, "POST", publishBase, withEmpty, "application/json", ""), 201)
	expect(t, request(h, "PUT", publishBase+"/secret_empty", `{"name":"secret_empty","schema":{"type":"object","properties":{}}}`, "application/json", ""), 200)
}

func TestApplyRefusalKeepsEarlierSecretRemoval(t *testing.T) {
	for _, force := range []string{"", "?force=true"} {
		t.Run(force, func(t *testing.T) {
			h, data, db, _ := secretTestSetup(t)
			first := `{"name":"apply_first","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
			second := `{"name":"apply_second","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
			expect(t, request(h, "POST", publishBase, first, "application/json", ""), 201)
			plainSecond := `{"name":"apply_second","schema":{"type":"object","properties":{"token":{"type":"string"}}}}`
			expect(t, request(h, "POST", publishBase, plainSecond, "application/json", ""), 201)
			expect(t, request(data, "POST", "/api/v1/entities/apply_second", `{"token":"never-return-this"}`, "application/json", ""), 201)
			putTestSecret(t, db, "apply_first", "one", "", "token", 1)
			changedFirst := strings.Replace(first, `"token":{}`, `"other":{}`, 1)
			changedSecond := second
			w := request(h, "POST", "/_admin/v1/apply"+force, "["+changedFirst+","+changedSecond+"]", "application/json", "")
			if w.Code != 409 {
				t.Fatalf("apply=%d %s", w.Code, w.Body)
			}
			if !testSecretExists(t, db, "apply_first", "one", "token") {
				t.Fatal("first secret lost")
			}
		})
	}
}

func TestSecretDataPublicationAndValidation(t *testing.T) {
	h, data, _, _ := secretTestSetup(t)
	plain := `{"name":"clear_secret","schema":{"type":"object","properties":{"token":{"type":"string"},"status":{"type":"string"}}}}`
	expect(t, request(h, "POST", publishBase, plain, "application/json", ""), 201)
	record := request(data, "POST", "/api/v1/entities/clear_secret", `{"token":"hide-this-value","status":"draft"}`, "application/json", "")
	expect(t, record, 201)
	id := strings.TrimPrefix(record.Header().Get("Location"), "/api/v1/entities/clear_secret/")
	secret := `{"name":"clear_secret","schema":{"type":"object","properties":{"status":{"type":"string"}}},"secrets":{"token":{}}}`
	for _, suffix := range []string{"", "?force=true"} {
		w := request(h, "PUT", publishBase+"/clear_secret"+suffix, secret, "application/json", "")
		if w.Code != 409 || !strings.Contains(w.Body.String(), `"title":"Secret fields found in record data"`) || !strings.Contains(w.Body.String(), `"id":"`+id+`"`) || !strings.Contains(w.Body.String(), `"path":"/token"`) || strings.Contains(w.Body.String(), "hide-this-value") {
			t.Fatalf("publish %s=%d %s", suffix, w.Code, w.Body)
		}
	}
	validation := request(h, "POST", publishBase+"/clear_secret/validate", secret, "application/json", "")
	expect(t, validation, 200)
	if !strings.Contains(validation.Body.String(), `"secret_data":{"count":1,"examples":[{"id":"`+id+`","errors":[{"path":"/token"`) || strings.Contains(validation.Body.String(), "hide-this-value") {
		t.Fatalf("validation=%s", validation.Body)
	}
	invalid := `{"name":"clear_secret","schema":{"type":"object","required":["new_required"],"properties":{"status":{"type":"string"},"new_required":{"type":"string"}}},"secrets":{"token":{}}}`
	validation = request(h, "POST", publishBase+"/clear_secret/validate", invalid, "application/json", "")
	expect(t, validation, 200)
	if !strings.Contains(validation.Body.String(), `"count":1`) || !strings.Contains(validation.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("unrelated invalid record missing from validation: %s", validation.Body)
	}
}

func TestValidateSecretFieldsIsReadOnly(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	initial := `{"name":"validate_secret","schema":{"type":"object","properties":{"required":{"type":"string"}}},"secrets":{"token":{},"keep":{}}}`
	expect(t, request(h, "POST", publishBase, initial, "application/json", ""), 201)
	putTestSecret(t, db, "validate_secret", "one", "", "token", 1)
	putTestSecret(t, db, "validate_secret", "two", "", "keep", 2)
	changed := `{"name":"validate_secret","schema":{"type":"object","properties":{"required":{"type":"string"}}},"secrets":{"keep":{}}}`
	w := request(h, "POST", publishBase+"/validate_secret/validate", changed, "application/json", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"removed_secrets":[{"field":"token","count":1}]`) || strings.Contains(w.Body.String(), `"secret_data"`) {
		t.Fatalf("validate=%s", w.Body)
	}
	for _, field := range []string{"token", "keep"} {
		if !testSecretExists(t, db, "validate_secret", map[string]string{"token": "one", "keep": "two"}[field], field) {
			t.Fatalf("validate changed %s", field)
		}
	}
	unchanged := request(h, "POST", publishBase+"/validate_secret/validate", initial, "application/json", "")
	expect(t, unchanged, 200)
	if strings.Contains(unchanged.Body.String(), `"removed_secrets"`) || strings.Contains(unchanged.Body.String(), `"secret_data"`) {
		t.Fatalf("unchanged validate=%s", unchanged.Body)
	}
}

func TestClientSecretRecoveryChange(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	old := `{"name":"recovery_change","schema":{"type":"object","properties":{}},"secrets":{"token":{"mode":"client","recovery":"hpke:00000000000000000000000000000001"}}}`
	expect(t, request(h, "POST", publishBase, old, "application/json", ""), 201)
	for _, id := range []string{"one", "two"} {
		if err := db.WithTx(context.Background(), func(tx store.Tx) error {
			return tx.SetSecret(context.Background(), store.Secret{Entity: "recovery_change", RecordID: id, Field: "token", Mode: "client", Version: 2, Ciphertext: []byte{1}, Recipients: []store.SecretRecipient{{ID: "hpke:00000000000000000000000000000001", WrappedKey: []byte{2}}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	changed := strings.Replace(old, "00000000000000000000000000000001", "00000000000000000000000000000002", 1)
	validation := request(h, "POST", publishBase+"/recovery_change/validate", changed, "application/json", "")
	expect(t, validation, 200)
	if !strings.Contains(validation.Body.String(), `"secret_recovery":[{"field":"token","count":2}]`) {
		t.Fatalf("validation=%s", validation.Body)
	}
	unchanged := request(h, "POST", publishBase+"/recovery_change/validate", old, "application/json", "")
	expect(t, unchanged, 200)
	if strings.Contains(unchanged.Body.String(), `"secret_recovery"`) {
		t.Fatalf("unchanged validation=%s", unchanged.Body)
	}
	denied := request(h, "PUT", publishBase+"/recovery_change", changed, "application/json", "")
	if denied.Code != 409 || !strings.Contains(denied.Body.String(), `"secret_recovery":[{"field":"token","count":2}]`) {
		t.Fatalf("denial=%d %s", denied.Code, denied.Body)
	}
	expect(t, request(h, "PUT", publishBase+"/recovery_change?force=true", changed, "application/json", ""), 200)
	for _, id := range []string{"one", "two"} {
		if !testSecretExists(t, db, "recovery_change", id, "token") {
			t.Fatalf("forced recovery change removed %s", id)
		}
	}
}

func TestClientSecretModeEntryChecksRecovery(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	server := `{"name":"recovery_entry","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
	expect(t, request(h, "POST", publishBase, server, "application/json", ""), 201)
	if err := db.WithTx(context.Background(), func(tx store.Tx) error {
		return tx.SetSecret(context.Background(), store.Secret{Entity: "recovery_entry", RecordID: "one", Field: "token", Mode: "client", Version: 2, Ciphertext: []byte{1}, Recipients: []store.SecretRecipient{{ID: "hpke:00000000000000000000000000000001", WrappedKey: []byte{2}}}})
	}); err != nil {
		t.Fatal(err)
	}
	client := `{"name":"recovery_entry","schema":{"type":"object","properties":{}},"secrets":{"token":{"mode":"client","recovery":"hpke:00000000000000000000000000000002"}}}`
	validation := request(h, "POST", publishBase+"/recovery_entry/validate", client, "application/json", "")
	expect(t, validation, 200)
	if !strings.Contains(validation.Body.String(), `"secret_recovery":[{"field":"token","count":1}]`) {
		t.Fatalf("validation=%s", validation.Body)
	}
	denied := request(h, "PUT", publishBase+"/recovery_entry", client, "application/json", "")
	if denied.Code != 409 || !strings.Contains(denied.Body.String(), `"secret_recovery":[{"field":"token","count":1}]`) {
		t.Fatalf("denial=%d %s", denied.Code, denied.Body)
	}
}

func TestSecretDefinitionRequiresKeyAndUnchangedApplySucceeds(t *testing.T) {
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	c, err := catalog.New(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ready := admin.HandlerWithSecrets(db, 1<<20, v, nil, nil, nil, true, c)
	noKey := admin.HandlerWithSecrets(db, 1<<20, v, nil, nil, nil, false, c)
	clientOnly := `{"name":"client_only","schema":{"type":"object","properties":{}},"secrets":{"token":{"mode":"client","recovery":"hpke:0123456789abcdef0123456789abcdef"}}}`
	expect(t, request(noKey, http.MethodPost, publishBase, clientOnly, "application/json", ""), http.StatusCreated)
	definition := `{"name":"secured","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
	expect(t, request(noKey, http.MethodPost, publishBase, `{"name":"new_secured","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`, "application/json", ""), http.StatusUnprocessableEntity)
	expect(t, request(ready, http.MethodPost, publishBase, definition, "application/json", ""), http.StatusCreated)
	changed := strings.Replace(definition, `"token":{}`, `"credential":{}`, 1)
	expect(t, request(noKey, http.MethodPut, publishBase+"/secured", changed, "application/json", ""), http.StatusUnprocessableEntity)
	expect(t, request(noKey, http.MethodPost, publishBase+"/secured/validate", changed, "application/json", ""), http.StatusUnprocessableEntity)
	expect(t, request(noKey, http.MethodPost, "/_admin/v1/apply", "["+definition+"]", "application/json", ""), http.StatusOK)
}

func TestSecretOpenAPIRoutesAppearOnlyForSecretEntities(t *testing.T) {
	h, _ := handlers(t)
	plain := `{"name":"plain_spec","schema":{"type":"object","properties":{}}}`
	expect(t, request(h, http.MethodPost, publishBase, plain, "application/json", ""), http.StatusCreated)
	plainSpec := request(h, http.MethodGet, "/openapi.json", "", "application/json", "")
	expect(t, plainSpec, http.StatusOK)
	if strings.Contains(plainSpec.Body.String(), "/secrets/reveal") {
		t.Fatalf("secret routes present without secret fields")
	}
}

func TestSecretOpenAPIIncludesRoutes(t *testing.T) {
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	c, err := catalog.New(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := admin.HandlerWithSecrets(db, 1<<20, v, nil, nil, nil, true, c)
	definition := `{"name":"secured_spec","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
	expect(t, request(h, http.MethodPost, publishBase, definition, "application/json", ""), http.StatusCreated)
	spec := request(h, http.MethodGet, "/openapi.json", "", "application/json", "")
	expect(t, spec, http.StatusOK)
	for _, path := range []string{"/api/v1/entities/secured_spec/{id}/secrets", "/api/v1/entities/secured_spec/{id}/secrets/{field}", "/api/v1/entities/secured_spec/{id}/secrets/{field}/reveal", "/api/v1/entities/secured_spec/secrets/reveal"} {
		if !strings.Contains(spec.Body.String(), path) {
			t.Errorf("OpenAPI missing %s", path)
		}
	}
	for _, fragment := range []string{`"updated_at"`, `"If-Match"`, `"maxItems":50`, `"value"`} {
		if !strings.Contains(spec.Body.String(), fragment) {
			t.Errorf("OpenAPI missing %s", fragment)
		}
	}
}

func TestValidateSecretModeChange(t *testing.T) {
	h, _, db, _ := secretTestSetup(t)
	initial := `{"name":"mode_secret","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`
	expect(t, request(h, "POST", publishBase, initial, "application/json", ""), 201)
	if err := db.WithTx(context.Background(), func(tx store.Tx) error {
		for _, id := range []string{"one", "two"} {
			if err := tx.SetSecret(context.Background(), store.Secret{Entity: "mode_secret", RecordID: id, TenantID: "t", Field: "token", Mode: "server", Version: 1, Ciphertext: []byte("opaque")}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client := `{"name":"mode_secret","schema":{"type":"object","properties":{}},"secrets":{"token":{"mode":"client","recovery":"hpke:0123456789abcdef0123456789abcdef"}}}`
	w := request(h, "POST", publishBase+"/mode_secret/validate", client, "application/json", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"secret_modes":[{"field":"token","stored_mode":"server","count":2}]`) {
		t.Fatalf("validate=%d %s", w.Code, w.Body)
	}
	expect(t, request(h, "PUT", publishBase+"/mode_secret", client, "application/json", ""), 200)
}
