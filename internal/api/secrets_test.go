package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
)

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
	body := `{"items":[{"id":"` + strings.TrimPrefix(one, base+"/") + `","field":"note"},{"id":"` + strings.TrimPrefix(two, base+"/") + `","field":"note"}]}`
	w := secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", body, "", 200)
	var response struct {
		Items []struct{ ID, Field, Value string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Items) != 2 || response.Items[0].Value != "one" || response.Items[1].Value != "two" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String())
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
