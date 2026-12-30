package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

const customers = "/api/v1/entities/customers"
const customerDefinition = `{"name":"customers","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"create":"owner = $auth.sub","read":"owner = $auth.sub"}}`
const relationDefinition = `{"name":"orders","schema":{"type":"object","properties":{"code":{"type":"string"},"customer":{"type":["string","null"]},"customers":{"type":["array","null"],"items":{"type":"string"}}}},"relations":{"customer":{"entity":"customers","kind":"one"},"customers":{"entity":"customers","kind":"many"}},"unique":[["code"]],"indexes":["code"],"rules":{"read":"code != \"blocked\"","create":"code != \"blocked\"","update":"code != \"blocked\""}}`

func relationFixture(t *testing.T) (fixture, map[string]string) {
	t.Helper()
	f := setup(t, true)
	f.publish(t, customerDefinition, 201)
	f.publish(t, relationDefinition, 201)
	ids := map[string]string{"missing": "missing"}
	for _, user := range []string{"owner", "other", "otherTenant"} {
		location := f.req(t, f.data, user, "POST", customers, `{}`, "", 201).Header().Get("Location")
		ids[user] = strings.TrimPrefix(location, customers+"/")
	}
	return f, ids
}

func TestWriteReferenceVisibilityAndOrdering(t *testing.T) {
	f, ids := relationFixture(t)
	path := f.req(t, f.data, "owner", "POST", base, `{"code":"existing"}`, "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "POST", base, `{"code":"duplicate"}`, "", 201)
	for _, method := range []string{"POST", "PUT", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			target := base
			switch method {
			case "PUT":
				target = putPath(t)
			case "PATCH":
				target = path
			}
			f.req(t, f.data, "owner", method, target, `{"code":"blocked","customer":"missing"}`, "", 422)
			var missing string
			for _, user := range []string{"missing", "other", "otherTenant"} {
				body := fmt.Sprintf(`{"code":"duplicate","customer":%q}`, ids[user])
				got := f.req(t, f.data, "owner", method, target, body, "", 422).Body.String()
				if missing == "" {
					missing = got
				}
				if got != missing || !strings.Contains(got, `"/customer"`) {
					t.Fatalf("unexpected validation response for %s: %s", user, got)
				}
			}
			body := fmt.Sprintf(`{"code":"duplicate","customer":%q}`, ids["owner"])
			f.req(t, f.data, "owner", method, target, body, "", 409)
			body = fmt.Sprintf(`{"code":%q,"customer":%q}`, method, ids["owner"])
			want := 201
			if method == "PATCH" {
				want = 200
			}
			f.req(t, f.data, "owner", method, target, body, "", want)
		})
	}
}

func TestReferenceChangesAndPutRetryUseCurrentRule(t *testing.T) {
	f, ids := relationFixture(t)
	path := putPath(t)
	body := fmt.Sprintf(`{"code":"first","customer":%q,"customers":[%q,%q]}`, ids["owner"], ids["owner"], ids["owner"])
	f.req(t, f.data, "owner", "PUT", path, body, "", 201)
	noRead := strings.Replace(customerDefinition, `,"read":"owner = $auth.sub"`, "", 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/customers", noRead, "", 200)
	f.req(t, f.data, "owner", "PUT", path, body, "", 200)
	f.req(t, f.data, "owner", "PUT", putPath(t), strings.Replace(body, "first", "second", 1), "", 422)
	f.req(t, f.data, "owner", "PATCH", path, fmt.Sprintf(`{"customers":[%q]}`, ids["owner"]), "", 200)
	got := f.req(t, f.data, "owner", "PATCH", path, fmt.Sprintf(`{"customers":[%q,%q]}`, ids["owner"], ids["other"]), "", 422)
	if !strings.Contains(got.Body.String(), `"/customers"`) {
		t.Fatal(got.Body.String())
	}
	f.req(t, f.data, "owner", "PATCH", path, `{"customers":null,"customer":null}`, "", 200)
	f.req(t, f.data, "owner", "POST", base, `{"code":"null","customers":null,"customer":null}`, "", 201)
}

func TestReferenceLimitAndDisabledAuth(t *testing.T) {
	f, ids := relationFixture(t)
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	verifier, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.data = api.Handler(1<<20, verifier, f.catalog)
	body := func(code string, count int) string {
		item := fmt.Sprintf("%q,", ids["otherTenant"])
		return fmt.Sprintf(`{"code":%q,"customers":[%s]}`, code, strings.TrimSuffix(strings.Repeat(item, count), ","))
	}
	path := f.req(t, f.data, "", "POST", base, body("at-limit", 1000), "", 201).Header().Get("Location")
	f.req(t, f.data, "", "PATCH", path, `{"code":"unchanged-references"}`, "", 200)
	f.req(t, f.data, "", "PATCH", path, body("new-references", 1001), "", 200)
	aggregate := strings.Replace(body("aggregate", 1000), `"customers":`, fmt.Sprintf(`"customer":%q,"customers":`, ids["owner"]), 1)
	f.req(t, f.data, "", "PUT", putPath(t), aggregate, "", 422)
	f.req(t, f.data, "", "POST", base, body("over-limit", 1001), "", 422)
	f.req(t, f.data, "", "POST", base, `{"code":"missing","customer":"missing"}`, "", 422)
}

func TestCorrectionRequiresExistingReferencesInRecordTenant(t *testing.T) {
	f, ids := relationFixture(t)
	path := f.req(t, f.data, "owner", "POST", base, `{"code":"correct"}`, "", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	if err := f.db.WithTx(context.Background(), func(tx store.Tx) error {
		return tx.SetRecordInvalid(context.Background(), "orders", id, 1)
	}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"missing", "otherTenant", "other"} {
		want := 422
		if user == "other" {
			want = 200
		}
		f.req(t, f.admin, "admin", "PATCH", adminBase+"/orders/records/"+id,
			fmt.Sprintf(`{"customer":%q}`, ids[user]), "", want)
	}
}

func TestReferenceLookupRunsInWriteTransaction(t *testing.T) {
	f, ids := relationFixture(t)
	f.catalog.Store = correctionStore{Store: f.db, beforeTx: func(ctx context.Context) error {
		return f.db.WithTx(ctx, func(tx store.Tx) error {
			return tx.DeleteRecord(ctx, store.EntitySchema{Name: "customers"}, ids["owner"], 1)
		})
	}}
	f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"deleted","customer":%q}`, ids["owner"]), "", 422)
}

func TestDeleteRelationConflictAndRootAuthorization(t *testing.T) {
	f := setup(t, false)
	rootDefinition := strings.Replace(customerDefinition, `"read":"owner = $auth.sub"`, `"read":"public","delete":"owner = $auth.sub"`, 1)
	f.publish(t, rootDefinition, 201)
	f.publish(t, `{"name":"orders","schema":{"type":"object","properties":{"customer":{"type":"string"}}},"relations":{"customer":{"entity":"customers","kind":"one","onDelete":"cascade"}},"rules":{"create":"public","read":"public","delete":"customer = \"never\""}}`, 201)
	f.publish(t, `{"name":"holds","schema":{"type":"object","properties":{"orders":{"type":"array","items":{"type":"string"}}}},"relations":{"orders":{"entity":"orders","kind":"many"}},"rules":{"create":"public","read":"public","delete":"public"}}`, 201)
	root := f.req(t, f.data, "owner", "POST", customers, `{}`, "", 201).Header().Get("Location")
	child := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q}`, strings.TrimPrefix(root, customers+"/")), "", 201).Header().Get("Location")
	ctx := context.Background()
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		rec, err := tx.GetRecord(ctx, "orders", strings.TrimPrefix(child, base+"/"))
		if err != nil {
			return err
		}
		return tx.UpdateRecord(ctx, "orders", rec, 1)
	}); err != nil {
		t.Fatal(err)
	}
	holds := "/api/v1/entities/holds"
	hold := f.req(t, f.data, "owner", "POST", holds, fmt.Sprintf(`{"orders":[%q]}`, strings.TrimPrefix(child, base+"/")), "", 201).Header().Get("Location")
	f.req(t, f.data, "other", "DELETE", root, "", "", 403)
	f.req(t, f.data, "owner", "DELETE", root, "", `"2"`, 412)
	f.req(t, f.data, "owner", "DELETE", child, "", "", 403)
	conflict := f.req(t, f.data, "owner", "DELETE", root, "", `"1"`, 409)
	if got := strings.TrimSpace(conflict.Body.String()); got != `{"type":"about:blank","title":"Conflict","status":409}` {
		t.Fatalf("expected a generic conflict, got %s", got)
	}
	f.req(t, f.data, "owner", "GET", root, "", "", 200)
	f.req(t, f.data, "owner", "GET", child, "", "", 200)
	f.req(t, f.data, "owner", "DELETE", hold, "", "", 204)
	f.req(t, f.data, "owner", "DELETE", root, "", `"1"`, 204)
	f.req(t, f.data, "owner", "GET", root, "", "", 404)
	f.req(t, f.data, "owner", "GET", child, "", "", 404)
}

type expandedRecord struct {
	ID       string
	Revision int
	Data     map[string]any
	Warnings []registry.Violation
	Expand   struct {
		Customer  *expandedRecord
		Customers []*expandedRecord
		Profiles  []*expandedRecord
	}
}

func TestInverseExpandReadAndTenantRules(t *testing.T) {
	f, ids := relationFixture(t)
	parent := f.req(t, f.data, "owner", "GET", customers+"/"+ids["owner"]+"?expand=orders.customer,orders.customers", "", "", 200)
	if parent.Code != 200 {
		t.Fatal(parent.Body.String())
	}
	// Existing order records can only be created in the caller's tenant; a
	// second tenant's matching reference must never appear in this result.
	ownerOrder := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"inverse-owner","customer":%q,"customers":[%q]}`, ids["owner"], ids["owner"]), "", 201).Header().Get("Location")
	otherOrder := f.req(t, f.data, "otherTenant", "POST", base, `{"code":"inverse-other"}`, "", 201).Header().Get("Location")
	replaceExpandData(t, f, "orders", strings.TrimPrefix(otherOrder, base+"/"), fmt.Sprintf(`{"code":"inverse-other","customer":%q}`, ids["owner"]), 0)
	got := f.req(t, f.data, "owner", "GET", customers+"/"+ids["owner"]+"?expand=orders.customer", "", "", 200)
	var result struct {
		Expand map[string]struct {
			Items     []struct{ ID string }
			Truncated bool
		} `json:"expand"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	items := result.Expand["orders.customer"].Items
	if len(items) != 1 || items[0].ID != strings.TrimPrefix(ownerOrder, base+"/") || result.Expand["orders.customer"].Truncated {
		t.Fatalf("unexpected inverse result: %+v", result.Expand)
	}
	got = f.req(t, f.data, "owner", "GET", customers+"/"+ids["owner"]+"?expand=orders.customers", "", "", 200)
	if err := json.Unmarshal(got.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	items = result.Expand["orders.customers"].Items
	if len(items) != 1 || items[0].ID != strings.TrimPrefix(ownerOrder, base+"/") {
		t.Fatalf("unexpected inverse many result: %+v", result.Expand)
	}
	if bad := f.req(t, f.data, "owner", "GET", customers+"/"+ids["owner"]+"?expand=orders.missing", "", "", 400); bad.Code != 400 {
		t.Fatal(bad.Body.String())
	}
}

func TestInverseExpandTruncatesOnlyReadableChildren(t *testing.T) {
	f, ids := relationFixture(t)
	parent := customers + "/" + ids["owner"]
	var last string
	for i := range 101 {
		code := fmt.Sprintf("inverse-cap-%03d", i)
		last = f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":%q,"customer":%q}`, code, ids["owner"]), "", 201).Header().Get("Location")
	}
	replaceExpandData(t, f, "orders", strings.TrimPrefix(last, base+"/"), fmt.Sprintf(`{"code":"blocked","customer":%q}`, ids["owner"]), 0)
	read := func() struct {
		Items     []struct{ ID string }
		Truncated bool
	} {
		got := f.req(t, f.data, "owner", "GET", parent+"?expand=orders.customer", "", "", 200)
		var response struct {
			Expand map[string]struct {
				Items     []struct{ ID string }
				Truncated bool
			} `json:"expand"`
		}
		if err := json.Unmarshal(got.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Expand["orders.customer"]
	}
	if got := read(); len(got.Items) != 100 || got.Truncated {
		t.Fatalf("unreadable child affected cap: items=%d truncated=%v", len(got.Items), got.Truncated)
	}
	replaceExpandData(t, f, "orders", strings.TrimPrefix(last, base+"/"), fmt.Sprintf(`{"code":"inverse-cap-100","customer":%q}`, ids["owner"]), 0)
	if got := read(); len(got.Items) != 100 || !got.Truncated {
		t.Fatalf("visible child did not set truncation: items=%d truncated=%v", len(got.Items), got.Truncated)
	}
}

type expandedPage struct {
	Items      []expandedRecord
	NextCursor string `json:"next_cursor"`
	Total      int
}

func decodeExpansion[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// Write directly so existing references can represent records that are no longer visible.
func replaceExpandData(t *testing.T, f fixture, entity, id, data string, invalidSince int) {
	t.Helper()
	ctx := context.Background()
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		rec, err := tx.GetRecord(ctx, entity, id)
		if err != nil {
			return err
		}
		rec.Data, rec.InvalidSince = []byte(data), invalidSince
		return tx.UpdateRecord(ctx, entity, rec, rec.Revision)
	}); err != nil {
		t.Fatal(err)
	}
}

func createExpandOrder(t *testing.T, f fixture, user, code string) string {
	t.Helper()
	return f.req(t, f.data, user, "POST", base, fmt.Sprintf(`{"code":%q}`, code), "", 201).Header().Get("Location")
}

func TestGetFieldsWithExpansionAndVisibility(t *testing.T) {
	f, ids := relationFixture(t)
	order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"selected","customer":%q}`, ids["owner"]), "", 201).Header().Get("Location")
	get := func(query string, want int) *httptest.ResponseRecorder {
		return f.req(t, f.data, "owner", "GET", order+query, "", "", want)
	}
	var got expandedRecord
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"?fields=code", []string{"code"}},
		{"?fields=code,customer", []string{"code", "customer"}},
		{"?fields=unknown", []string{}},
		{"?fields=", []string{"code", "customer"}},
	} {
		got = decodeExpansion[expandedRecord](t, get(tc.query, 200))
		if len(got.Data) != len(tc.want) {
			t.Fatalf("%s fields: got %v want %v", tc.query, got.Data, tc.want)
		}
		for _, field := range tc.want {
			if _, ok := got.Data[field]; !ok {
				t.Fatalf("%s fields: got %v want %v", tc.query, got.Data, tc.want)
			}
		}
	}
	response := get("?fields=code&expand=customer", 200)
	got = decodeExpansion[expandedRecord](t, response)
	if got.Data["customer"] != nil || got.Expand.Customer == nil || got.Expand.Customer.ID != ids["owner"] {
		t.Fatalf("field projection changed expansion: %+v", got)
	}
	if response.Header().Get("ETag") != `"1"` {
		t.Fatalf("ETag = %q", response.Header().Get("ETag"))
	}
	hidden := f.req(t, f.data, "owner", "POST", base, `{"code":"hidden"}`, "", 201).Header().Get("Location")
	replaceExpandData(t, f, "orders", strings.TrimPrefix(hidden, base+"/"), `{"code":"blocked"}`, 0)
	f.req(t, f.data, "owner", "GET", hidden+"?fields=code", "", "", 404)
}

func expandResponses(t *testing.T, f fixture, user, path, paths string, check func(*testing.T, expandedRecord)) {
	t.Helper()
	t.Run("get", func(t *testing.T) {
		check(t, decodeExpansion[expandedRecord](t, f.req(t, f.data, user, "GET", path+"?expand="+paths, "", "", 200)))
	})
	t.Run("list", func(t *testing.T) {
		page := decodeExpansion[expandedPage](t, f.req(t, f.data, user, "GET", base+"?fields=code&expand="+paths, "", "", 200))
		if len(page.Items) != 1 || len(page.Items[0].Data) != 1 {
			t.Fatalf("unexpected projected page: %+v", page)
		}
		check(t, page.Items[0])
	})
	t.Run("query", func(t *testing.T) {
		body, err := json.Marshal(map[string]any{"fields": "code", "expand": strings.Split(paths, ",")})
		if err != nil {
			t.Fatal(err)
		}
		page := decodeExpansion[expandedPage](t, f.req(t, f.data, user, "POST", base+"/query", string(body), "", 200))
		if len(page.Items) != 1 || len(page.Items[0].Data) != 1 {
			t.Fatalf("unexpected projected page: %+v", page)
		}
		check(t, page.Items[0])
	})
}

func TestExpandGetListAndQueryRespectVisibility(t *testing.T) {
	f, ids := relationFixture(t)
	const profiles = "/api/v1/entities/profiles"
	f.publish(t, strings.ReplaceAll(customerDefinition, "customers", "profiles"), 201)
	withProfiles := strings.Replace(customerDefinition, `"owner":{"type":"string"}`,
		`"owner":{"type":"string"},"profiles":{"type":"array","items":{"type":"string"}}`, 1)
	withProfiles = strings.Replace(withProfiles, `"defaults":`, `"relations":{"profiles":{"entity":"profiles","kind":"many"}},"defaults":`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/customers", withProfiles, "", 200)

	profileIDs := map[string]string{}
	for _, user := range []string{"owner", "other", "otherTenant"} {
		location := f.req(t, f.data, user, "POST", profiles, `{}`, "", 201).Header().Get("Location")
		profileIDs[user] = strings.TrimPrefix(location, profiles+"/")
	}
	// The profile remains readable but fails the type check for the extra declared field.
	profileV2 := strings.Replace(strings.ReplaceAll(customerDefinition, "customers", "profiles"),
		`"owner":{"type":"string"}`, `"owner":{"type":"string"},"label":{"type":"string"}`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/profiles", profileV2, "", 200)
	replaceExpandData(t, f, "profiles", profileIDs["owner"], `{"owner":"alice","label":42}`, 2)
	replaceExpandData(t, f, "customers", ids["owner"], fmt.Sprintf(
		`{"owner":"alice","profiles":[%q,%q,%q,"missing"]}`, profileIDs["other"], profileIDs["owner"], profileIDs["otherTenant"]), 0)

	path := createExpandOrder(t, f, "owner", "expand")
	orderID := strings.TrimPrefix(path, base+"/")
	otherPath := createExpandOrder(t, f, "otherTenant", "expand")
	replaceExpandData(t, f, "orders", strings.TrimPrefix(otherPath, base+"/"), fmt.Sprintf(
		`{"code":"expand","customers":[%q,%q]}`, ids["owner"], ids["otherTenant"]), 0)
	f.req(t, f.data, "owner", "GET", otherPath+"?expand=customers", "", "", 404)

	for _, one := range []string{"owner", "other", "otherTenant", "missing"} {
		t.Run(one, func(t *testing.T) {
			replaceExpandData(t, f, "orders", orderID, fmt.Sprintf(
				`{"code":"expand","customer":%q,"customers":[%q,%q,%q,"missing",%q]}`,
				ids[one], ids["other"], ids["owner"], ids["otherTenant"], ids["owner"]), 0)
			expandResponses(t, f, "owner", path, "customer,customer.profiles,customers.profiles,customers", func(t *testing.T, item expandedRecord) {
				if (item.Expand.Customer != nil) != (one == "owner") {
					t.Fatalf("unexpected single expansion: %+v", item.Expand.Customer)
				}
				if got := item.Expand.Customers; len(got) != 2 || got[0].ID != ids["owner"] || got[1].ID != ids["owner"] {
					t.Fatalf("unexpected many expansion: %+v", got)
				}
				linked := item.Expand.Customers
				if item.Expand.Customer != nil {
					linked = append(linked, item.Expand.Customer)
				}
				for _, customer := range linked {
					got := customer.Expand.Profiles
					if customer.ID != ids["owner"] || len(got) != 1 || got[0].ID != profileIDs["owner"] ||
						len(got[0].Warnings) != 1 || got[0].Warnings[0].Path != "/label" || got[0].Data["label"] != float64(42) {
						t.Fatalf("unexpected second level: %+v", customer)
					}
				}
			})
		})
	}

	disableExpandTarget(t, f, "profiles")
	expandResponses(t, f, "owner", path, "customers.profiles", func(t *testing.T, item expandedRecord) {
		got := item.Expand.Customers
		if len(got) != 2 || got[0].ID != ids["owner"] || got[0].Expand.Profiles == nil || len(got[0].Expand.Profiles) != 0 {
			t.Fatalf("unexpected disabled second level: %+v", item)
		}
	})
	disableExpandTarget(t, f, "customers")
	expandResponses(t, f, "owner", path, "customer.profiles,customers.profiles", func(t *testing.T, item expandedRecord) {
		if item.Expand.Customer != nil || item.Expand.Customers == nil || len(item.Expand.Customers) != 0 {
			t.Fatalf("unexpected disabled first level: %+v", item)
		}
	})
}

// Simulate a disabled target in an existing database. The admin endpoint
// prevents disabling an entity that still has incoming relations.
func disableExpandTarget(t *testing.T, f fixture, name string) {
	t.Helper()
	ctx := context.Background()
	original := f.catalog.Store
	f.catalog.Store = disabledTargetStore{original}
	defer func() { f.catalog.Store = original }()
	if err := f.catalog.Publish(ctx, nil, func(tx store.Tx) error {
		return tx.SetEntityStatus(ctx, name, "disabled")
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExpandAnonymousOnlyPublic(t *testing.T) {
	f := setup(t, false)
	f.publish(t, strings.ReplaceAll(customerDefinition, "customers", "profiles"), 201)
	privateCustomer := strings.Replace(customerDefinition, `"owner":{"type":"string"}`,
		`"owner":{"type":"string"},"profiles":{"type":"array","items":{"type":"string"}}`, 1)
	privateCustomer = strings.Replace(privateCustomer, `"defaults":`, `"relations":{"profiles":{"entity":"profiles","kind":"many"}},"defaults":`, 1)
	publicCustomer := strings.Replace(privateCustomer, `"read":"owner = $auth.sub"`, `"read":"public"`, 1)
	f.publish(t, publicCustomer, 201)
	f.publish(t, strings.Replace(relationDefinition, `"read":"code != \"blocked\""`, `"read":"public"`, 1), 201)

	profile := f.req(t, f.data, "owner", "POST", "/api/v1/entities/profiles", `{}`, "", 201).Header().Get("Location")
	customer := f.req(t, f.data, "owner", "POST", customers,
		fmt.Sprintf(`{"profiles":[%q]}`, strings.TrimPrefix(profile, "/api/v1/entities/profiles/")), "", 201).Header().Get("Location")
	path := f.req(t, f.data, "owner", "POST", base,
		fmt.Sprintf(`{"code":"public","customer":%q}`, strings.TrimPrefix(customer, customers+"/")), "", 201).Header().Get("Location")

	for _, user := range []string{"owner", "other", ""} {
		t.Run(user, func(t *testing.T) {
			expandResponses(t, f, user, path, "customer.profiles", func(t *testing.T, item expandedRecord) {
				got := item.Expand.Customer
				if got == nil || got.ID != strings.TrimPrefix(customer, customers+"/") || got.Expand.Profiles == nil {
					t.Fatalf("unexpected public customer: %+v", got)
				}
				want := 0
				if user == "owner" {
					want = 1
				}
				if len(got.Expand.Profiles) != want {
					t.Fatalf("unexpected private profiles: %+v", got.Expand.Profiles)
				}
			})
		})
	}
	f.req(t, f.admin, "admin", "PUT", adminBase+"/customers", privateCustomer, "", 200)
	expandResponses(t, f, "", path, "customer.profiles", func(t *testing.T, item expandedRecord) {
		if item.Expand.Customer != nil {
			t.Fatalf("anonymous expansion returned a private customer: %+v", item.Expand.Customer)
		}
	})
}

func TestExpandLimits(t *testing.T) {
	f, ids := relationFixture(t)
	path := createExpandOrder(t, f, "owner", "limits")
	orderID := strings.TrimPrefix(path, base+"/")
	replaceExpandData(t, f, "orders", orderID, fmt.Sprintf(`{"code":"limits","customers":[%q]}`, ids["owner"]), 0)

	reject := func(paths, message string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"expand": strings.Split(paths, ",")})
		if err != nil {
			t.Fatal(err)
		}
		for _, request := range []struct{ method, path, body string }{
			{"GET", path + "?expand=" + paths, ""},
			{"GET", base + "?expand=" + paths, ""},
			{"POST", base + "/query", string(body)},
		} {
			r := f.req(t, f.data, "owner", request.method, request.path, request.body, "", 400)
			if !strings.Contains(r.Body.String(), message) {
				t.Fatalf("unexpected limit response: %s", r.Body.String())
			}
		}
	}
	reject("unknown", "Unknown expand path")
	reject("customer.customer.customer", "Invalid expand path")
	reject(strings.Repeat("customers,", 10)+"customers", "Too many expand paths")
	expandResponses(t, f, "owner", path, strings.Repeat("customers,", 9)+"customers", func(t *testing.T, item expandedRecord) {
		if got := item.Expand.Customers; len(got) != 1 || got[0].ID != ids["owner"] {
			t.Fatalf("unexpected expansion at path limit: %+v", got)
		}
	})

	ctx := context.Background()
	var related []string
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		for i := range 1001 {
			id := fmt.Sprintf("customer-%04d", i)
			if err := tx.InsertRecord(ctx, "customers", store.Record{
				ID: id, TenantID: "a", SchemaVersion: 1, Data: []byte(`{"owner":"alice"}`),
			}); err != nil {
				return err
			}
			related = append(related, id)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setRelated := func(list []string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"code": "limits", "customers": list})
		if err != nil {
			t.Fatal(err)
		}
		replaceExpandData(t, f, "orders", orderID, string(body), 0)
	}
	atLimit := append(slices.Clone(related[:1000]), ids["other"], ids["otherTenant"], "missing")
	setRelated(atLimit)
	expandResponses(t, f, "owner", path, "customers", func(t *testing.T, item expandedRecord) {
		got := item.Expand.Customers
		if len(got) != 1000 || got[0].ID != related[0] || got[999].ID != related[999] {
			t.Fatalf("unexpected expansion at record limit: %d records", len(got))
		}
	})
	setRelated(related)
	reject("customers", "Expanded record limit exceeded")
	setRelated(append(slices.Clone(related[:1000]), related[0]))
	reject("customers", "Expanded record limit exceeded")
}

type disabledTargetStore struct{ store.Store }
type disabledTargetTx struct{ store.Tx }

func (s disabledTargetStore) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.Store.WithTx(ctx, func(tx store.Tx) error { return fn(disabledTargetTx{tx}) })
}

func (disabledTargetTx) ValidateEntityChanges(context.Context, []store.EntitySchema) error {
	return nil
}

type observedExpandStore struct {
	store.Store
	afterFind func()
	batches   [][]string
	snapshots int
}

func (s *observedExpandStore) ReadSnapshot(ctx context.Context, fn func(store.ReadSnapshot) error) error {
	s.snapshots++
	return s.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		return fn(observedExpandView{ReadSnapshot: view, observer: s})
	})
}

type observedExpandView struct {
	store.ReadSnapshot
	observer *observedExpandStore
}

func (v observedExpandView) Find(ctx context.Context, q store.FindQuery) (store.Page, error) {
	page, err := v.ReadSnapshot.Find(ctx, q)
	if err == nil && v.observer.afterFind != nil {
		v.observer.afterFind()
	}
	return page, err
}

func (v observedExpandView) GetVisibleRecords(ctx context.Context, schema store.EntitySchema, ids []string, restriction *store.Access) (map[string]store.Record, error) {
	v.observer.batches = append(v.observer.batches, slices.Clone(ids))
	return v.ReadSnapshot.GetVisibleRecords(ctx, schema, ids, restriction)
}

func TestExpandPaginationUsesOneSnapshotAndBatches(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		t.Run(method, func(t *testing.T) {
			f, ids := relationFixture(t)
			secondCustomer := f.req(t, f.data, "owner", "POST", customers, `{}`, "", 201).Header().Get("Location")
			secondID := strings.TrimPrefix(secondCustomer, customers+"/")
			first := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"a","customers":[%q,%q]}`, ids["owner"], secondID), "", 201).Header().Get("Location")
			second := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"b","customers":[%q]}`, secondID), "", 201).Header().Get("Location")
			third := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"c","customers":[%q]}`, secondID), "", 201).Header().Get("Location")
			createExpandOrder(t, f, "otherTenant", "aa")

			s := &observedExpandStore{Store: f.db}
			f.catalog.Store = s
			s.afterFind = func() {
				// Commit between the root SELECT and the batch SELECT. A new
				// snapshot would no longer see the first customer as Alice.
				replaceExpandData(t, f, "customers", ids["owner"], `{"owner":"bob"}`, 0)
				s.afterFind = nil
			}
			read := func(cursor string) expandedPage {
				t.Helper()
				if method == "GET" {
					path := base + "?limit=2&sort=code&count=true&expand=customers&cursor=" + url.QueryEscape(cursor)
					return decodeExpansion[expandedPage](t, f.req(t, f.data, "owner", method, path, "", "", 200))
				}
				body := fmt.Sprintf(`{"limit":2,"sort":"code","count":true,"expand":["customers"],"cursor":%q}`, cursor)
				return decodeExpansion[expandedPage](t, f.req(t, f.data, "owner", method, base+"/query", body, "", 200))
			}
			page := read("")
			if page.Total != 3 || page.NextCursor == "" || len(page.Items) != 2 ||
				page.Items[0].ID != strings.TrimPrefix(first, base+"/") || page.Items[1].ID != strings.TrimPrefix(second, base+"/") {
				t.Fatalf("unexpected first page: %+v", page)
			}
			got := page.Items[0].Expand.Customers
			if len(got) != 2 || got[0].ID != ids["owner"] || got[0].Revision != 1 || got[1].ID != secondID ||
				len(page.Items[1].Expand.Customers) != 1 || page.Items[1].Expand.Customers[0].ID != secondID {
				t.Fatalf("first page did not expand from its snapshot: %+v", page)
			}
			if s.snapshots != 1 || len(s.batches) != 2 || !slices.Equal(s.batches[0], []string{ids["owner"]}) || !slices.Equal(s.batches[1], []string{secondID}) {
				t.Fatalf("expected one snapshot and bounded record reads, got %d snapshots and batches %v", s.snapshots, s.batches)
			}

			page = read(page.NextCursor)
			if page.Total != 3 || page.NextCursor != "" || len(page.Items) != 1 ||
				page.Items[0].ID != strings.TrimPrefix(third, base+"/") || len(page.Items[0].Expand.Customers) != 1 ||
				page.Items[0].Expand.Customers[0].ID != secondID || s.snapshots != 2 || len(s.batches) != 3 ||
				!slices.Equal(s.batches[2], []string{secondID}) {
				t.Fatalf("unexpected continuation page: %+v, snapshots %d, batches %v", page, s.snapshots, s.batches)
			}

			f.req(t, f.data, "owner", "GET", customers+"/"+ids["owner"], "", "", 404)
			f.req(t, f.data, "other", "GET", customers+"/"+ids["owner"], "", "", 200)
		})
	}
}

func TestExpansionReadsPublishedDefinitionsInSnapshot(t *testing.T) {
	for _, name := range []string{"direct", "inverse"} {
		t.Run(name, func(t *testing.T) {
			f, ids := relationFixture(t)
			order := f.req(t, f.data, "owner", "POST", base,
				fmt.Sprintf(`{"code":"order","customer":%q}`, ids["owner"]), "", 201).Header().Get("Location")
			root, list, target, key := order, base, "customers", "customer"
			next := strings.Replace(customerDefinition, `"read":"owner = $auth.sub"`, `"read":"owner = \"nobody\""`, 1)
			if name == "inverse" {
				root, list, target, key = customers+"/"+ids["owner"], customers, "orders", "orders.customer"
				next = strings.Replace(relationDefinition, `"read":"code != \"blocked\""`, `"read":"code = \"blocked\""`, 1)
			}
			parsed, err := registry.Parse([]byte(next))
			if err != nil {
				t.Fatal(err)
			}
			s := &observedExpandStore{Store: f.db}
			f.catalog.Store = s
			s.afterFind = func() {
				s.afterFind = nil
				ctx := context.Background()
				if err := f.db.WithTx(ctx, func(tx store.Tx) error {
					_, err := tx.PublishEntity(ctx, f.catalog.Schema(parsed), []byte(next), parsed.Hash(), "other process")
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			type expansion struct{ Expand map[string]json.RawMessage }
			visible := func(item expansion) bool {
				raw := item.Expand[key]
				if name == "direct" {
					return len(raw) != 0
				}
				var value struct{ Items []json.RawMessage }
				if err := json.Unmarshal(raw, &value); err != nil {
					t.Fatal(err)
				}
				return len(value.Items) != 0
			}
			readList := func() bool {
				t.Helper()
				page := decodeExpansion[struct{ Items []expansion }](t,
					f.req(t, f.data, "owner", "GET", list+"?expand="+key, "", "", 200))
				if len(page.Items) != 1 {
					t.Fatalf("unexpected page: %+v", page)
				}
				return visible(page.Items[0])
			}
			if !readList() {
				t.Fatal("in-flight snapshot lost the original expansion")
			}
			if cached, _ := f.catalog.Get(target); cached.Version.Version != 1 {
				t.Fatalf("expected stale catalog, got version %d", cached.Version.Version)
			}
			if readList() || visible(decodeExpansion[expansion](t, f.req(t, f.data, "owner", "GET", root+"?expand="+key, "", "", 200))) {
				t.Fatal("expansion exposed a record denied by the published read rule")
			}
		})
	}
}

func TestPatchRechecksUnchangedReferencesOnInvalidRecord(t *testing.T) {
	f, _ := relationFixture(t)
	path := createExpandOrder(t, f, "owner", "invalid")
	id := strings.TrimPrefix(path, base+"/")
	replaceExpandData(t, f, "orders", id, `{"code":"invalid","customer":"missing"}`, 1)
	f.req(t, f.data, "owner", "PATCH", path, `{"code":"unrelated edit"}`, "", 422)
	rec, err := f.db.GetRecord(context.Background(), "orders", id)
	if err != nil || rec.InvalidSince != 1 {
		t.Fatalf("pending reference lost its invalid marker: %+v, %v", rec, err)
	}
	f.req(t, f.data, "owner", "PATCH", path, `{"customer":null}`, "", 200)
	rec, err = f.db.GetRecord(context.Background(), "orders", id)
	if err != nil || rec.InvalidSince != 0 {
		t.Fatalf("corrected record still marked invalid: %+v, %v", rec, err)
	}
}
