package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/secrets"
)

func TestClientSecretRoundTripAndModeTransition(t *testing.T) {
	hpkeKey, err := secrets.GenerateClientHPKESecret()
	if err != nil {
		t.Fatal(err)
	}
	signKey, err := secrets.GenerateClientSigningSecret()
	if err != nil {
		t.Fatal(err)
	}
	recovery := hpkeKey.Public().Fingerprint()
	definition := strings.Replace(secretDefinition, `"token":{}`, `"token":{"mode":"client","recovery":"`+recovery+`"}`, 1)
	definition = strings.Replace(definition, `,"secrets":`, `,"trash":{},"secrets":`, 1)
	definition = strings.Replace(definition, `,"reveal":`, `,"delete":"owner = $auth.sub","reveal":`, 1)
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	h := api.HandlerWithSecrets(10<<20, f.verifier, nil, nil, nil, 0, 0, nil, f.catalog)
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "a", Entity: "orders", Record: id}, Label: "label"}
	sealed, err := secrets.SealClient(binding, []byte("client secret"), []secrets.ClientHPKEPublic{hpkeKey.Public()}, signKey)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"sealed": sealed})
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", string(body), "", 204)
	w := secretReq(t, f, h, "owner", "POST", path+"/secrets/token/reveal", "", "", 200)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
	var response struct {
		Sealed secrets.ClientSealed `json:"sealed"`
		Tenant string               `json:"tenant"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	opened, err := secrets.OpenClient(secrets.ClientBinding{Binding: secrets.Binding{Tenant: response.Tenant, Entity: "orders", Record: id}, Label: "label"}, response.Sealed, hpkeKey, []secrets.ClientSigningPublic{signKey.Public()})
	if err != nil || string(opened) != "client secret" {
		t.Fatalf("open client value: %q, %v response=%s tenant=%q", opened, err, w.Body, response.Tenant)
	}
	list := secretReq(t, f, h, "owner", "GET", path+"/secrets", "", "", 200)
	if strings.Contains(list.Body.String(), `"mode":"client"`) == false || strings.Contains(list.Body.String(), `"stored_mode":"client"`) == false {
		t.Fatalf("metadata: %s", list.Body)
	}
	for _, raw := range []string{`{"value":"x"}`, `{"sealed":{},"value":"x"}`} {
		secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", raw, "", 422)
	}
	bad := sealed
	bad.Label = strings.Repeat("x", 1025)
	badBody, _ := json.Marshal(map[string]any{"sealed": bad})
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", string(badBody), "", 422)
	otherKey, _ := secrets.GenerateClientHPKESecret()
	badRecovery := strings.Replace(definition, recovery, otherKey.Public().Fingerprint(), 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", badRecovery, "", 200)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", string(body), "", 422)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", definition, "", 200)
	// The row mode controls reads after the definition changes.
	serverDefinition := strings.Replace(definition, `"token":{"mode":"client","recovery":"`+recovery+`"}`, `"token":{}`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", serverDefinition, "", 200)
	w = secretReq(t, f, h, "owner", "POST", path+"/secrets/token/reveal", "", "", 200)
	if !strings.Contains(w.Body.String(), `"sealed"`) {
		t.Fatalf("stored client value changed mode: %s", w.Body)
	}
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	var trash struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	w = f.req(t, f.data, "owner", "GET", base+"/trash", "", "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &trash); err != nil || len(trash.Items) != 1 {
		t.Fatalf("trash list: %s (%v)", w.Body, err)
	}
	f.req(t, f.data, "owner", "POST", base+"/trash/"+trash.Items[0].ID+"/restore", "", "", 200)
	w = secretReq(t, f, h, "owner", "POST", path+"/secrets/token/reveal", "", "", 200)
	if !strings.Contains(w.Body.String(), `"sealed"`) {
		t.Fatalf("restored client value: %s", w.Body)
	}
}

func TestClientSecretDefaultBodyLimitAndBulkShape(t *testing.T) {
	hpkeKey, _ := secrets.GenerateClientHPKESecret()
	signKey, _ := secrets.GenerateClientSigningSecret()
	recovery := hpkeKey.Public().Fingerprint()
	definition := strings.Replace(secretDefinition, `"token":{}`, `"token":{"mode":"client","recovery":"`+recovery+`","maxSize":"64KB"}`, 1)
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	h := api.HandlerWithSecrets(10<<20, f.verifier, nil, nil, nil, 0, 0, mustKeyring(t), f.catalog)
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "a", Entity: "orders", Record: id}, Label: ""}
	sealed, err := secrets.SealClient(binding, []byte(strings.Repeat("v", 64<<10)), []secrets.ClientHPKEPublic{hpkeKey.Public()}, signKey)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"sealed": sealed})
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", string(body), "", 204)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"server"}`, "", 204)
	w := secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{"items":[{"id":"`+id+`","field":"token"},{"id":"`+id+`","field":"note"}]}`, "", 200)
	if !strings.Contains(w.Body.String(), `"sealed"`) || !strings.Contains(w.Body.String(), `"value":"server"`) {
		t.Fatalf("bulk shape: %s", w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
}
