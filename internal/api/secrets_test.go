package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
)

type transactionCounter struct {
	store.Store
	calls atomic.Int32
}

func (s *transactionCounter) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	s.calls.Add(1)
	return s.Store.WithTx(ctx, fn)
}

type gatedBody struct {
	started chan struct{}
	release chan struct{}
	raw     []byte
	sent    bool
}

func (b *gatedBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, io.EOF
	}
	close(b.started)
	<-b.release
	b.sent = true
	return copy(p, b.raw), nil
}

func (*gatedBody) Close() error { return nil }

const secretDefinition = `{"name":"orders","schema":{"type":"object","required":["owner","state"],"properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"secrets":{"note":{"maxSize":"8B"},"token":{}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub && state = \"draft\"","update":"owner = $auth.sub && state = \"draft\"","reveal":"owner = $auth.sub"}}`

func secretFixture(t *testing.T) (fixture, http.Handler) {
	t.Helper()
	f := setup(t, true)
	f.publish(t, secretDefinition, 201)
	keyring, err := secrets.Parse([]byte(secrets.GenerateKey()))
	if err != nil {
		t.Fatal(err)
	}
	return f, api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
}

func TestSecretPermissionsAndRevealRuleFollowRecord(t *testing.T) {
	f := setup(t, true)
	f.publish(t, secretDefinition, 201)
	keyring, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"before"}`, "", 204)
	secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 200)

	noReveal := strings.Replace(secretDefinition, `,"reveal":"owner = $auth.sub"`, "", 1)
	f2 := setup(t, true)
	f2.publish(t, noReveal, 201)
	h2 := api.HandlerWithSecrets(1<<20, f2.verifier, nil, nil, nil, 0, 0, keyring, f2.catalog)
	p2 := f2.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f2, h2, "owner", "PUT", p2+"/secrets/note", `{"value":"replace"}`, "", 204)
	secretReq(t, f2, h2, "owner", "POST", p2+"/secrets/note/reveal", "", "", 403)
	public := strings.Replace(noReveal, `"read":"owner = $auth.sub"`, `"read":"public"`, 1)
	f3 := setup(t, false)
	f3.publish(t, public, 201)
	h3 := api.HandlerWithSecrets(1<<20, f3.verifier, nil, nil, nil, 0, 0, keyring, f3.catalog)
	p3 := f3.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f3, h3, "anonymous", "GET", p3+"/secrets", "", "", 200)
	secretReq(t, f3, h3, "anonymous", "PUT", p3+"/secrets/note", `{"value":"x"}`, "", 401)
	secretReq(t, f3, h3, "anonymous", "POST", p3+"/secrets/note/reveal", "", "", 401)

	listRule := strings.Replace(secretDefinition, `"schema":{"type":"object","required":["owner","state"],"properties":{"owner":{"type":"string"},"state":{"type":"string"}}}`, `"schema":{"type":"object","required":["owner","state","readers"],"properties":{"owner":{"type":"string"},"state":{"type":"string"},"readers":{"type":"array","items":{"type":"string"}}}}`, 1)
	listRule = strings.Replace(listRule, `"reveal":"owner = $auth.sub"`, `"reveal":"readers contains $auth.sub"`, 1)
	f4 := setup(t, true)
	f4.publish(t, listRule, 201)
	h4 := api.HandlerWithSecrets(1<<20, f4.verifier, nil, nil, nil, 0, 0, keyring, f4.catalog)
	p4 := f4.req(t, f4.data, "owner", "POST", base, `{"state":"draft","readers":[]}`, "", 201).Header().Get("Location")
	secretReq(t, f4, h4, "owner", "PUT", p4+"/secrets/note", `{"value":"list"}`, "", 204)
	secretReq(t, f4, h4, "owner", "POST", p4+"/secrets/note/reveal", "", "", 403)
	updateReaders := func(readers string) {
		if err := f4.db.WithTx(t.Context(), func(tx store.Tx) error {
			rec, err := tx.GetRecord(t.Context(), "orders", strings.TrimPrefix(p4, base+"/"))
			if err != nil {
				return err
			}
			rec.Data = []byte(`{"owner":"alice","state":"draft","readers":` + readers + `}`)
			return tx.UpdateRecord(t.Context(), "orders", rec, rec.Revision)
		}); err != nil {
			t.Fatal(err)
		}
	}
	updateReaders(`["alice"]`)
	secretReq(t, f4, h4, "owner", "POST", p4+"/secrets/note/reveal", "", "", 200)
	updateReaders(`[]`)
	secretReq(t, f4, h4, "owner", "POST", p4+"/secrets/note/reveal", "", "", 403)
}

func TestSecretTenantRoutesAndBulkAtomicity(t *testing.T) {
	f, h := secretFixture(t)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"private"}`, "", 204)
	hiddenPath := f.create(t, "otherTenant", "draft", 201).Header().Get("Location")
	for _, route := range []struct{ method, suffix, body string }{
		{"GET", "/secrets", ""}, {"PUT", "/secrets/note", `{"value":"x"}`}, {"DELETE", "/secrets/note", ""}, {"POST", "/secrets/note/reveal", ""},
	} {
		secretReq(t, f, h, "otherTenant", route.method, path+route.suffix, route.body, "", 404)
	}
	for _, body := range []string{
		`{"items":[{"id":"` + id + `","field":"note"},{"id":"missing","field":"note"}]}`,
		`{"items":[{"id":"` + id + `","field":"note"},{"id":"` + strings.TrimPrefix(hiddenPath, base+"/") + `","field":"note"}]}`,
		`{"items":[{"id":"` + id + `","field":"token"},{"id":"` + id + `","field":"note"}]}`,
		`{"items":[{"id":"` + id + `","field":"undeclared"},{"id":"` + id + `","field":"note"}]}`,
		`{"items":[{"id":"` + id + `","field":"note"},{"id":"` + id + `","field":"token"}]}`,
	} {
		before, _ := f.db.ListAudit(t.Context(), 100)
		w := secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", body, "", 404)
		if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), `"value"`) {
			t.Fatal(w.Body.String())
		}
		after, _ := f.db.ListAudit(t.Context(), 100)
		if len(after) != len(before) {
			t.Fatalf("failed bulk reveal wrote audit: %d -> %d", len(before), len(after))
		}
	}
	secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{"items":[]}`, "", 422)
	secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{"items":[{"id":"`+id+`","field":"token"}]}`, "", 404)
	secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{}`, "", 422)
	tooMany := `{"items":[` + strings.TrimSuffix(strings.Repeat(`{"id":"`+id+`","field":"token"},`, 51), ",") + `]}`
	secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", tooMany, "", 422)
	noReveal := strings.Replace(secretDefinition, `,"reveal":"owner = $auth.sub"`, "", 1)
	f2 := setup(t, true)
	f2.publish(t, noReveal, 201)
	h2 := api.HandlerWithSecrets(1<<20, f2.verifier, nil, nil, nil, 0, 0, mustKeyring(t), f2.catalog)
	p2 := f2.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f2, h2, "owner", "PUT", p2+"/secrets/note", `{"value":"private"}`, "", 204)
	before, _ := f2.db.ListAudit(t.Context(), 100)
	secretReq(t, f2, h2, "owner", "POST", base+"/secrets/reveal", `{"items":[{"id":"`+strings.TrimPrefix(p2, base+"/")+`","field":"note"},{"id":"`+strings.TrimPrefix(p2, base+"/")+`","field":"note2"}]}`, "", 403)
	after, _ := f2.db.ListAudit(t.Context(), 100)
	if len(after) != len(before) {
		t.Fatalf("denied bulk reveal wrote audit: %d -> %d", len(before), len(after))
	}
}

func mustKeyring(t *testing.T) *secrets.Keyring {
	t.Helper()
	keyring, err := secrets.Parse([]byte(secrets.GenerateKey()))
	if err != nil {
		t.Fatal(err)
	}
	return keyring
}

func TestSecretKeyAvailabilityRotationAndCiphertext(t *testing.T) {
	f := setup(t, true)
	f.publish(t, secretDefinition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	keyring, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	withKeys := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	secretReq(t, f, withKeys, "owner", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 204)
	noKeys := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, nil, f.catalog)
	secretReq(t, f, noKeys, "owner", "GET", path+"/secrets", "", "", 200)
	secretReq(t, f, noKeys, "owner", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 503)
	secretReq(t, f, noKeys, "owner", "POST", path+"/secrets/note/reveal", "", "", 503)
	secretReq(t, f, noKeys, "other", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 404)
	oldKeyText := secrets.GenerateKey()
	oldKey, _ := secrets.Parse([]byte(oldKeyText))
	old := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, oldKey, f.catalog)
	secretReq(t, f, old, "owner", "PUT", path+"/secrets/note", `{"value":"old"}`, "", 204)
	newKey, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	newOnly := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, newKey, f.catalog)
	secretReq(t, f, newOnly, "owner", "POST", path+"/secrets/note/reveal", "", "", 503)
	secretReq(t, f, newOnly, "owner", "PUT", path+"/secrets/note", `{"value":"new"}`, "", 204)
	secretReq(t, f, newOnly, "owner", "POST", path+"/secrets/note/reveal", "", "", 200)
	ring, _ := secrets.Parse([]byte(oldKeyText + "\n" + secrets.GenerateKey()))
	rotated := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, ring, f.catalog)
	oldPath := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, old, "owner", "PUT", oldPath+"/secrets/note", `{"value":"old"}`, "", 204)
	secretReq(t, f, rotated, "owner", "POST", oldPath+"/secrets/note/reveal", "", "", 200)
	secretReq(t, f, rotated, "owner", "PUT", path+"/secrets/note", `{"value":"ring old"}`, "", 204)
	secretReq(t, f, rotated, "owner", "POST", path+"/secrets/note/reveal", "", "", 200)
	var first store.Secret
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		var err error
		first, err = tx.GetSecret(t.Context(), "orders", strings.TrimPrefix(path, base+"/"), "note")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	secretReq(t, f, rotated, "owner", "PUT", path+"/secrets/note", `{"value":"ring old"}`, "", 204)
	var second store.Secret
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		var err error
		second, err = tx.GetSecret(t.Context(), "orders", strings.TrimPrefix(path, base+"/"), "note")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if string(first.Ciphertext) == string(second.Ciphertext) || string(first.Recipients[0].WrappedKey) == string(second.Recipients[0].WrappedKey) {
		t.Fatal("setting same field did not change ciphertext and wrapped key")
	}
}

func TestSecretBodiesAndRecordLifecycle(t *testing.T) {
	f := setup(t, true)
	f.publish(t, secretDefinition, 201)
	keyring, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	h := api.HandlerWithSecrets(32, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"éééé"}`, "", 204)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"ééééx"}`, "", 413)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", `{"value":"123456789012345678901234567890123"}`, "", 413)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", `{"value":"\ud800"}`, "", 422)
	for _, body := range []string{`{"value":"�"}`, `{"value":"\ufffd"}`} {
		secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", body, "", 204)
		w := secretReq(t, f, h, "owner", "POST", path+"/secrets/token/reveal", "", "", 200)
		if !strings.Contains(w.Body.String(), `�`) {
			t.Fatal(w.Body.String())
		}
	}
	for _, tc := range []struct {
		body string
		want int
	}{{`{"value":""}`, 422}, {`{"value":1}`, 422}, {`{"value":[]}`, 422}, {"", 400}} {
		secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", tc.body, "", tc.want)
	}
	r := httptest.NewRequest("POST", path+"/secrets/token/reveal", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("reveal without a token: status=%d", w.Code)
	}

	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error { return tx.SetEntityStatus(t.Context(), "orders", "disabled") }); err != nil {
		t.Fatal(err)
	}
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", `{"value":"x"}`, "", 409)
}

func TestSecretBodyLimitAndDuplicateMembers(t *testing.T) {
	f, _ := secretFixture(t)
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, mustKeyring(t), f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	// Each escape decodes to one byte while making the JSON body six times larger.
	within := `{"value":"` + strings.Repeat(`\u0061`, 64<<10) + `"}`
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", within, "", 204)
	tooLarge := `{"value":"` + strings.Repeat("a", (512<<10)) + `"}`
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", tooLarge, "", 413)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", `{"value":"one","value":"two"}`, "", 422)
}

func TestSecretBodyIsReadBeforeWriteTransaction(t *testing.T) {
	f, _ := secretFixture(t)
	counter := &transactionCounter{Store: f.db}
	c, err := catalog.New(t.Context(), counter)
	if err != nil {
		t.Fatal(err)
	}
	counter.calls.Store(0)
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, mustKeyring(t), c)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	body := &gatedBody{started: make(chan struct{}), release: make(chan struct{}), raw: []byte(`{"value":`)}
	r := httptest.NewRequest("PUT", path+"/secrets/token", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	r.Body = body
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(w, r)
		close(done)
	}()
	<-body.started
	if got := counter.calls.Load(); got != 0 {
		t.Fatalf("write transaction started while body was blocked: %d", got)
	}
	close(body.release)
	<-done
	if w.Code != http.StatusBadRequest || counter.calls.Load() != 0 {
		t.Fatalf("bad body status=%d transactions=%d", w.Code, counter.calls.Load())
	}
}

func TestSecretAuditChangesAndTrashLifecycle(t *testing.T) {
	f := setup(t, true)
	t.Setenv("ENTITYBASE_WEBHOOK_SECRET_TEST", "test webhook secret")
	definition := strings.Replace(secretDefinition, `,"secrets":`, `,"webhooks":[{"name":"updates","events":["update"],"url":"https://example.test/hook","secretEnv":"ENTITYBASE_WEBHOOK_SECRET_TEST"}],"trash":{},"secrets":`, 1)
	definition = strings.Replace(definition, `,"reveal":`, `,"delete":"owner = $auth.sub","reveal":`, 1)
	f.publish(t, definition, 201)
	keyring, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"private"}`, "", 204)
	deliveries, err := f.db.ListDeliveries(t.Context(), "pending", 100)
	if err != nil || len(deliveries) != 1 || deliveries[0].RecordID != id || strings.Contains(string(deliveries[0].Data), "private") {
		t.Fatalf("secret webhook delivery: %+v (%v)", deliveries, err)
	}
	secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 200)
	page := f.changes(t, "owner", base+"/changes")
	foundRecord := false
	for _, change := range page.Changes {
		foundRecord = foundRecord || strings.Contains(string(change.Record), `"revision":2`)
		if strings.Contains(string(change.Record), "private") {
			t.Fatal(string(change.Record))
		}
	}
	if !foundRecord {
		t.Fatalf("missing secret revision in changes: %+v", page.Changes)
	}
	events, err := f.db.ListAudit(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	secretAudits := 0
	for _, event := range events {
		if event.Action != "set_secret" && event.Action != "reveal_secret" {
			continue
		}
		secretAudits++
		if event.Actor != "alice" || event.Entity != "orders" || event.EntityID != id || !strings.Contains(event.Details, `"field":"note"`) || strings.Contains(event.Details, "private") {
			t.Fatalf("unexpected secret audit: %+v", event)
		}
	}
	if secretAudits != 2 {
		t.Fatalf("secret audit count=%d want 2", secretAudits)
	}
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	var trash struct {
		Items []struct {
			ID string `json:"id"`
		}
	}
	w := f.req(t, f.data, "owner", "GET", trashPath, "", "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &trash); err != nil || len(trash.Items) != 1 {
		t.Fatalf("trash response: %s (%v)", w.Body, err)
	}
	trashURI := trashPath + "/" + trash.Items[0].ID
	f.req(t, f.data, "owner", "POST", trashURI+"/restore", "", "", 200)
	w = secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 200)
	if !strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Body.String())
	}
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	w = f.req(t, f.data, "owner", "GET", trashPath, "", "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &trash); err != nil || len(trash.Items) != 1 {
		t.Fatalf("trash response: %s (%v)", w.Body, err)
	}
	f.req(t, f.data, "owner", "DELETE", trashPath+"/"+trash.Items[0].ID, "", "", 204)
	secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 404)
}

func TestSecretSetRejectsRecordInvalidForCurrentDefinition(t *testing.T) {
	f := setup(t, true)
	definition := strings.Replace(secretDefinition, `"state":{"type":"string"}`, `"state":{"type":"string"},"rank":{"type":"number"}`, 1)
	definition = strings.Replace(definition, `"update":"owner = $auth.sub && state = \"draft\""`, `"update":"owner = $auth.sub"`, 1)
	f.publish(t, definition, 201)
	keyring, _ := secrets.Parse([]byte(secrets.GenerateKey()))
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		rec, err := tx.GetRecord(t.Context(), "orders", strings.TrimPrefix(path, base+"/"))
		if err != nil {
			return err
		}
		rec.Data = []byte(`{"owner":"alice","state":"draft","rank":"bad"}`)
		return tx.UpdateRecord(t.Context(), "orders", rec, rec.Revision)
	}); err != nil {
		t.Fatal(err)
	}
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 422)
}

func secretReq(t *testing.T, f fixture, h http.Handler, user, method, path, body, match string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	if f.tokens[user] != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s as %s got %d want %d: %s", method, path, user, w.Code, want, w.Body.String())
	}
	return w
}

func TestSecretLifecycleAndChecks(t *testing.T) {
	f, h := secretFixture(t)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretPath := path + "/secrets/note"
	secretReq(t, f, h, "owner", "GET", path+"/secrets", "", "", 200)
	secretReq(t, f, h, "anonymous", "GET", path+"/secrets", "", "", 401)
	secretReq(t, f, h, "otherTenant", "GET", path+"/secrets", "", "", 404)
	secretReq(t, f, h, "owner", "PUT", secretPath, `{"value":"hello"}`, `"1"`, 204)
	secretReq(t, f, h, "owner", "PUT", secretPath, `{"value":"too long!"}`, `"2"`, 413)
	secretReq(t, f, h, "owner", "PUT", secretPath, `{"value":null}`, `"2"`, 422)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/unknown", `{"value":"x"}`, "", 404)
	secretReq(t, f, h, "owner", "PUT", secretPath, `{"value":"x","extra":1}`, "", 422)
	secretReq(t, f, h, "owner", "PUT", secretPath, `{"value":"x"}`, `"1"`, 412)
	if w := secretReq(t, f, h, "owner", "GET", path+"/secrets", "", "", 200); !strings.Contains(w.Body.String(), `"field":"note","set":true`) {
		t.Fatal(w.Body.String())
	}
	if w := secretReq(t, f, h, "owner", "POST", secretPath+"/reveal", "", "", 200); !strings.Contains(w.Body.String(), `"value":"hello"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Header(), w.Body.String())
	}
	secretReq(t, f, h, "owner", "DELETE", secretPath, "", `"2"`, 204)
	secretReq(t, f, h, "owner", "DELETE", secretPath, "", `"3"`, 404)
	secretReq(t, f, h, "owner", "POST", secretPath+"/reveal", "", "", 404)
}

func TestSecretBulkRevealAndInvalidUTF8(t *testing.T) {
	f, h := secretFixture(t)
	one := f.create(t, "owner", "draft", 201).Header().Get("Location")
	two := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", one+"/secrets/note", `{"value":"one"}`, "", 204)
	secretReq(t, f, h, "owner", "PUT", two+"/secrets/note", `{"value":"two"}`, "", 204)
	before, _ := f.db.ListAudit(t.Context(), 100)
	body := `{"items":[{"id":"` + strings.TrimPrefix(one, base+"/") + `","field":"note"},{"id":"` + strings.TrimPrefix(two, base+"/") + `","field":"note"}]}`
	w := secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", body, "", 200)
	var response struct {
		Items []struct{ ID, Field, Value string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Items) != 2 || response.Items[0].Value != "one" || response.Items[1].Value != "two" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String())
	}
	after, _ := f.db.ListAudit(t.Context(), 100)
	reveals := 0
	for _, entry := range after {
		if entry.Action == "reveal_secret" {
			reveals++
		}
	}
	if len(after) != len(before)+2 || reveals != 2 {
		t.Fatalf("bulk audit count=%d reveals=%d", len(after)-len(before), reveals)
	}
	secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{"items":[{"id":"`+strings.TrimPrefix(one, base+"/")+`","field":"note"},{"id":"`+strings.TrimPrefix(one, base+"/")+`","field":"note"}]}`, "", 422)
	r := httptest.NewRequest(http.MethodPut, one+"/secrets/note", strings.NewReader("{\"value\":\"\xff\"}"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("invalid utf8 got %d: %s", w.Code, w.Body.String())
	}
}

func TestSecretRevealAuditFailureReturnsNoValue(t *testing.T) {
	f, h := secretFixture(t)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"private"}`, "", 204)
	f.catalog.Store = auditFailStore{f.db}
	w := secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 500)
	if strings.Contains(w.Body.String(), "private") {
		t.Fatal("response included secret value", w.Body.String())
	}
}

func TestConcurrentSecretPutsAdvanceRevision(t *testing.T) {
	f, h := secretFixture(t)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location") + "/secrets/note"
	results := make(chan int, 2)
	for _, value := range []string{"first", "second"} {
		go func(value string) {
			r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"value":"`+value+`"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			results <- w.Code
		}(value)
	}
	for range 2 {
		if code := <-results; code != 204 {
			t.Fatalf("concurrent PUT status=%d", code)
		}
	}
	if got := f.req(t, f.data, "owner", "GET", strings.TrimSuffix(path, "/secrets/note"), "", "", 200).Header().Get("ETag"); got != `"3"` {
		t.Fatalf("revision etag=%q want %q", got, `"3"`)
	}
}

func TestSecretCopiedToAnotherRecordIsRejected(t *testing.T) {
	f, h := secretFixture(t)
	first := f.create(t, "owner", "draft", 201).Header().Get("Location")
	second := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", first+"/secrets/note", `{"value":"bound"}`, "", 204)
	firstID := strings.TrimPrefix(first, base+"/")
	secondID := strings.TrimPrefix(second, base+"/")
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		secret, err := tx.GetSecret(t.Context(), "orders", firstID, "note")
		if err != nil {
			return err
		}
		secret.RecordID = secondID
		return tx.SetSecret(t.Context(), secret)
	}); err != nil {
		t.Fatal(err)
	}
	w := secretReq(t, f, h, "owner", "POST", second+"/secrets/note/reveal", "", "", 500)
	if strings.Contains(w.Body.String(), "bound") {
		t.Fatal("response included copied secret value")
	}
}

func TestSecretReadOnlyAndEntityWithoutSecrets(t *testing.T) {
	f := setup(t, true)
	readOnly := strings.Replace(secretDefinition, `,"update":"owner = $auth.sub && state = \"draft\""`, "", 1)
	f.publish(t, readOnly, 201)
	keyring, err := secrets.Parse([]byte(secrets.GenerateKey()))
	if err != nil {
		t.Fatal(err)
	}
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 403)
	secretReq(t, f, h, "owner", "DELETE", path+"/secrets/note", "", "", 403)
	secretReq(t, f, h, "owner", "GET", path+"/secrets", "", "", 200)
	f2 := setup(t, true)
	f2.publish(t, definition, 201)
	noSecrets := api.HandlerWithSecrets(1<<20, f2.verifier, nil, nil, nil, 0, 0, keyring, f2.catalog)
	ordinary := f2.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f2, noSecrets, "owner", "GET", ordinary+"/secrets", "", "", 404)
	secretReq(t, f2, noSecrets, "owner", "PUT", ordinary+"/secrets/anything", `{"value":"x"}`, "", 404)
	secretReq(t, f2, noSecrets, "owner", "DELETE", ordinary+"/secrets/anything", "", "", 404)
	secretReq(t, f2, noSecrets, "owner", "POST", ordinary+"/secrets/anything/reveal", "", "", 404)
}

func TestSecretRoutesHideTrashedRecord(t *testing.T) {
	f := setup(t, true)
	definitionWithTrash := strings.Replace(secretDefinition, `,"secrets":`, `,"trash":{},"secrets":`, 1)
	definitionWithTrash = strings.Replace(definitionWithTrash, `,"reveal":`, `,"delete":"owner = $auth.sub","reveal":`, 1)
	f.publish(t, definitionWithTrash, 201)
	keyring, err := secrets.Parse([]byte(secrets.GenerateKey()))
	if err != nil {
		t.Fatal(err)
	}
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, keyring, f.catalog)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"x"}`, "", 204)
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	secretReq(t, f, h, "owner", "GET", path+"/secrets", "", "", 404)
	secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 404)
}

func TestSecretUsesTheStoredRuleNotTheCachedOne(t *testing.T) {
	f, h := secretFixture(t)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"private"}`, "", 204)
	// A second catalog publishes, so the data API still has the old definition in memory.
	other, err := catalog.New(t.Context(), f.db, true)
	if err != nil {
		t.Fatal(err)
	}
	publisher := admin.HandlerWithSecrets(f.db, 1<<20, f.verifier, nil, nil, nil, true, other)
	revoked := strings.Replace(secretDefinition, `"reveal":"owner = $auth.sub"`, `"reveal":"owner = \"nobody\""`, 1)
	f.req(t, publisher, "admin", "PUT", adminBase+"/orders", revoked, "", 200)
	w := secretReq(t, f, h, "owner", "POST", path+"/secrets/note/reveal", "", "", 403)
	if strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Body.String())
	}
}
