package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestEntityMetadataAndRecordPermissions(t *testing.T) {
	f := setup(t, false)
	f.publish(t, definition, 201)
	created := f.create(t, "owner", "draft", 201)
	var record map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	id, _ := record["id"].(string)
	if id == "" {
		t.Fatal("create response has no record id")
	}
	permissions := f.req(t, f.data, "owner", "GET", base+"/"+id+"/permissions", "", "", 200)
	var got map[string]map[string]bool
	if err := json.Unmarshal(permissions.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"read": true, "update": true, "delete": true, "reveal": false}
	for operation, value := range want {
		if got["operations"][operation] != value {
			t.Errorf("%s permission=%v, want %v", operation, got["operations"][operation], value)
		}
	}
	updated := f.req(t, f.data, "owner", "PATCH", base+"/"+id, `{"state":"submitted"}`, created.Header().Get("ETag"), 200)
	if updated.Header().Get("ETag") == "" {
		t.Fatal("PATCH response has no ETag")
	}
	permissions = f.req(t, f.data, "owner", "GET", base+"/"+id+"/permissions", "", "", 200)
	if err := json.Unmarshal(permissions.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["operations"]["update"] || got["operations"]["delete"] {
		t.Fatalf("permissions did not evaluate rules on the current record: %s", permissions.Body.String())
	}
	f.req(t, f.data, "owner", "DELETE", base+"/"+id, "", updated.Header().Get("ETag"), 403)
	f.req(t, f.data, "other", "GET", base+"/"+id+"/permissions", "", "", 404)
	metadata := f.req(t, f.data, "owner", "GET", base+"/metadata", "", "", 200)
	if metadata.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("metadata Cache-Control=%q", metadata.Header().Get("Cache-Control"))
	}
	if strings.Contains(metadata.Body.String(), `"rules"`) || strings.Contains(metadata.Body.String(), `"defaults"`) {
		t.Fatal("metadata exposed definition-only fields")
	}
	entities := f.req(t, f.data, "", "GET", "/api/v1/entities", "", "", 200)
	if entities.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("entities Cache-Control=%q", entities.Header().Get("Cache-Control"))
	}
	var list struct {
		Items []any `json:"items"`
	}
	if err := json.Unmarshal(entities.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("anonymous caller saw inaccessible entities: %s", entities.Body.String())
	}
}

func TestMetadataArraysFilesAndPublicRead(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"assets","schema":{"type":"object","properties":{"title":{"type":"string"}}},"files":{"attachment":{"multiple":true,"maxSize":"2MB","types":["image/png","image/jpeg"]}},"rules":{"read":"public"}}`, 201)
	w := f.req(t, f.data, "", "GET", "/api/v1/entities/assets/metadata", "", "", 200)
	var got struct {
		Files []struct {
			Field        string   `json:"field"`
			MaxSize      int64    `json:"max_size"`
			MaxCount     int      `json:"max_count"`
			ContentTypes []string `json:"content_types"`
		} `json:"files"`
		Secrets   []any    `json:"secrets"`
		Relations []any    `json:"relations"`
		Indexes   []any    `json:"indexes"`
		Search    []string `json:"search"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Files == nil || got.Secrets == nil || got.Relations == nil || got.Indexes == nil || got.Search == nil {
		t.Fatalf("metadata arrays must be non-null: %s", w.Body.String())
	}
	if len(got.Files) != 1 || got.Files[0].MaxSize != 2<<20 || got.Files[0].MaxCount != 0 || strings.Join(got.Files[0].ContentTypes, ",") != "image/png,image/jpeg" {
		t.Fatalf("file limits missing or malformed: %s", w.Body.String())
	}
	list := f.req(t, f.data, "", "GET", "/api/v1/entities", "", "", 200)
	if !strings.Contains(list.Body.String(), `"name":"assets"`) || !strings.Contains(list.Body.String(), `"label":"assets"`) {
		t.Fatalf("public entity without display label should use its name: %s", list.Body.String())
	}
}

func TestEntityDiscoveryUsesKnownRolesAndRedactsInaccessibleRelation(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"role_only","schema":{"type":"object","properties":{}},"rules":{"read":"$auth.roles contains \"writer\""}}`, 201)
	f.publish(t, `{"name":"blocked_target","schema":{"type":"object","properties":{}},"rules":{"read":"$auth.roles contains \"missing\""}}`, 201)
	f.publish(t, `{"name":"parent","schema":{"type":"object","properties":{"target":{"type":"string"}}},"relations":{"target":{"entity":"blocked_target","kind":"one"}},"rules":{"read":"public"}}`, 201)
	for _, tc := range []struct {
		user           string
		wantRoleEntity bool
	}{
		{"owner", true}, {"changedRole", false},
	} {
		list := f.req(t, f.data, tc.user, "GET", "/api/v1/entities", "", "", 200)
		if strings.Contains(list.Body.String(), `"name":"role_only"`) != tc.wantRoleEntity {
			t.Errorf("user=%s entity list=%s", tc.user, list.Body.String())
		}
		status := 200
		if !tc.wantRoleEntity {
			status = 403
		}
		f.req(t, f.data, tc.user, "GET", "/api/v1/entities/role_only/metadata", "", "", status)
	}
	meta := f.req(t, f.data, "owner", "GET", "/api/v1/entities/parent/metadata", "", "", 200)
	var got struct {
		Relations []struct {
			Entity     string
			Accessible bool
		}
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Relations) != 1 || got.Relations[0].Accessible || got.Relations[0].Entity != "" {
		t.Fatalf("inaccessible relation metadata=%+v", got.Relations)
	}
}

func TestMetadataDiscoveryWithAuthenticationDisabled(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"disabled_auth","schema":{"type":"object","properties":{}},"rules":{}}`, 201)
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	verifier, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := api.Handler(1<<20, verifier, f.catalog)
	list := f.req(t, h, "", "GET", "/api/v1/entities", "", "", 200)
	if !strings.Contains(list.Body.String(), `"name":"disabled_auth"`) {
		t.Fatalf("disabled authentication should allow the entity: %s", list.Body.String())
	}
	f.req(t, h, "", "GET", "/api/v1/entities/disabled_auth/metadata", "", "", 200)
}

func TestMetadataDeniedAndHiddenRecordPermissions(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"private","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub"}}`, 201)
	denied := f.req(t, f.data, "", "GET", "/api/v1/entities/private/metadata", "", "", 401)
	if strings.Count(denied.Body.String(), `"status":401`) != 1 {
		t.Fatalf("denial should write one problem response: %s", denied.Body.String())
	}
}

func TestMetadataAndPermissionsLifecycle(t *testing.T) {
	f := setup(t, true)
	f.publish(t, customerDefinition, 201)
	const forbidden = "restricted_inventory"
	f.publish(t, `{"name":"restricted_inventory","schema":{"type":"object","properties":{}},"rules":{}}`, 201)
	def := strings.Replace(relatedOrders, `"rules":{`, `"trash":{},"secrets":{"token":{}},"rules":{"reveal":"customer.owner = $auth.sub && $auth.roles contains \"writer\"",`, 1)
	f.publish(t, def, 201)
	customer := f.req(t, f.data, "owner", "POST", customers, `{}`, "", 201).Header().Get("Location")
	order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q,"note":"initial"}`, strings.TrimPrefix(customer, customers+"/")), "", 201).Header().Get("Location")
	check := func(w *httptest.ResponseRecorder, absent ...string) {
		t.Helper()
		for _, value := range append(absent, forbidden, "customer.owner", "$auth.sub", "$auth.roles", "$old.customer", `"rules"`) {
			if strings.Contains(w.Body.String(), value) {
				t.Errorf("response status %d exposed %q", w.Code, value)
			}
		}
	}
	for _, user := range []string{"owner", "otherTenant"} {
		list := f.req(t, f.data, user, "GET", "/api/v1/entities", "", "", 200)
		check(list)
		if !strings.Contains(list.Body.String(), `"name":"orders"`) {
			t.Fatal("orders missing from entity discovery")
		}
		meta := f.req(t, f.data, user, "GET", base+"/metadata", "", "", 200)
		check(meta)
		var got struct {
			Trash      bool
			Operations []string
			Relations  []struct {
				Field, Entity string
				Accessible    bool
			}
		}
		if err := json.Unmarshal(meta.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.Trash || !slices.Contains(got.Operations, "restore") || !slices.Contains(got.Operations, "reveal") {
			t.Fatalf("metadata lacks trash or reveal capability: %s", meta.Body)
		}
		if len(got.Relations) != 1 || got.Relations[0].Field != "customer" || got.Relations[0].Entity != "customers" || !got.Relations[0].Accessible {
			t.Fatalf("unexpected relation metadata: %+v", got.Relations)
		}
		check(f.req(t, f.data, user, "GET", "/api/v1/entities/"+forbidden+"/metadata", "", "", 403))
	}
	permissions := func(user string, status int) {
		t.Helper()
		w := f.req(t, f.data, user, "GET", order+"/permissions", "", "", status)
		check(w)
		if status == 200 {
			assertRecordPermissions(t, w, map[string]bool{"read": true, "update": true, "delete": true, "reveal": user != "changedRole"})
		}
	}
	permissions("owner", 200)
	permissions("changedRole", 200)
	permissions("other", 404)
	permissions("otherTenant", 404)
	check(f.req(t, f.data, "owner", "DELETE", order, "", "", 204))
	permissions("owner", 404)
	group, _ := trashPage(t, f, "owner", "", order)
	check(f.req(t, f.data, "owner", "GET", trashPath, "", "", 200))
	check(f.req(t, f.data, "otherTenant", "GET", trashPath, "", "", 200), group, strings.TrimPrefix(order, base+"/"))
	restore := trashPath + "/" + group + "/restore"
	check(f.req(t, f.data, "otherTenant", "POST", restore, "", "", 404))
	check(f.req(t, f.data, "owner", "POST", restore, "", "", 200))
	permissions("owner", 200)
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		return tx.SetEntityStatus(t.Context(), "orders", "disabled")
	}); err != nil {
		t.Fatal(err)
	}
	check(f.req(t, f.data, "owner", "GET", "/api/v1/entities", "", "", 200), "orders")
	check(f.req(t, f.data, "owner", "GET", base+"/metadata", "", "", 409), "orders")
	permissions("owner", 409)
}

func assertRecordPermissions(t *testing.T, w *httptest.ResponseRecorder, want map[string]bool) {
	t.Helper()
	var got struct {
		Operations map[string]bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got.Operations, want) {
		t.Errorf("permissions = %v, want %v", got.Operations, want)
	}
}

func TestRecordPermissionsMatchRequests(t *testing.T) {
	f := setup(t, true)
	const def = `{"name":"orders","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"},"note":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"secrets":{"token":{}},"rules":{"create":"owner = $auth.sub","read":"state != \"hidden\"","update":"$auth.roles contains \"writer\" && $old.state = \"draft\" && state = \"draft\"","delete":"owner = $auth.sub && state = \"draft\"","reveal":"owner = $auth.sub && $auth.roles contains \"reader\""}}`
	f.publish(t, def, 201)
	h := api.HandlerWithSecrets(1<<20, f.verifier, nil, nil, nil, 0, 0, mustKeyring(t), f.catalog)
	for _, tc := range []struct {
		user, state                  string
		read, update, delete, reveal int
	}{
		{"owner", "draft", 200, 200, 204, 403},
		{"changedRole", "draft", 200, 403, 204, 200},
		{"twoRoles", "submitted", 200, 403, 403, 200},
		{"other", "draft", 200, 200, 403, 403},
		{"otherTenant", "draft", 404, 404, 404, 404},
		{"owner", "hidden", 404, 404, 404, 404},
	} {
		t.Run(tc.user+"/"+tc.state, func(t *testing.T) {
			path := f.create(t, "owner", "draft", 201).Header().Get("Location")
			secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", `{"value":"sample"}`, "", 204)
			if tc.state != "draft" {
				replaceExpandData(t, f, "orders", strings.TrimPrefix(path, base+"/"), fmt.Sprintf(`{"owner":"alice","state":%q}`, tc.state), 0)
			}
			permissionStatus := 200
			if tc.read == 404 {
				permissionStatus = 404
			}
			w := f.req(t, h, tc.user, "GET", path+"/permissions", "", "", permissionStatus)
			checkRuleRedaction := func(w *httptest.ResponseRecorder) {
				t.Helper()
				for _, ruleFragment := range []string{"$auth.roles", "$auth.sub", "$old.state", "state !=", `"rules"`} {
					if strings.Contains(w.Body.String(), ruleFragment) {
						t.Errorf("response status %d exposed rule fragment %q", w.Code, ruleFragment)
					}
				}
			}
			checkRuleRedaction(w)
			want := make(map[string]bool)
			for _, op := range []struct {
				name, method, suffix, body string
				status                     int
			}{
				{"read", "GET", "", "", tc.read},
				{"update", "PATCH", "", `{"note":"edited"}`, tc.update},
				{"reveal", "POST", "/secrets/token/reveal", "", tc.reveal},
				{"delete", "DELETE", "", "", tc.delete},
			} {
				result := f.req(t, h, tc.user, op.method, path+op.suffix, op.body, "", op.status)
				checkRuleRedaction(result)
				want[op.name] = result.Code >= 200 && result.Code < 300
			}
			if permissionStatus == 200 {
				assertRecordPermissions(t, w, want)
			}
		})
	}
}
