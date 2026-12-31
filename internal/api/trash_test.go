package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

const trashPath = base + "/trash"

func trashPage(t *testing.T, f fixture, user, query string, records ...string) (id, next string) {
	t.Helper()
	w := f.req(t, f.data, user, "GET", trashPath+query, "", "", 200)
	var page struct {
		Items []struct {
			ID       string `json:"id"`
			RecordID string `json:"record_id"`
			Deleted  string `json:"deleted_at"`
			Expires  string `json:"expires_at"`
		}
		Next string `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != len(records) {
		t.Fatalf("unexpected trash page: %s (%v)", w.Body, err)
	}
	for i, item := range page.Items {
		if base+"/"+item.RecordID != records[i] || item.ID == "" || item.Deleted == "" || item.Expires == "" {
			t.Fatalf("unexpected trash item: %+v", item)
		}
	}
	if len(page.Items) > 0 {
		id = page.Items[0].ID
	}
	return id, page.Next
}

func TestTrashAPIAuthorizationPaginationRestoreAndPurge(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	for _, action := range []struct{ method, suffix string }{{"GET", ""}, {"POST", "/1/restore"}, {"DELETE", "/1"}} {
		f.req(t, f.data, "owner", action.method, trashPath+action.suffix, "", "", 404)
	}
	def := strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", def, "", 200)
	deleted := func(user string) string {
		location := f.req(t, f.data, user, "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
		f.req(t, f.data, user, "DELETE", location, "", "", 204)
		return location
	}

	first := deleted("owner")
	bob := deleted("other")
	tenantB := deleted("otherTenant")
	last := deleted("owner")
	trashPage(t, f, "other", "", bob)
	trashPage(t, f, "otherTenant", "", tenantB)
	group, cursor := trashPage(t, f, "owner", "?limit=1", first)
	if cursor == "" {
		t.Fatal("expected next cursor")
	}
	second, next := trashPage(t, f, "owner", "?limit=1&cursor="+cursor, last)
	if next != "" {
		t.Fatalf("extra page: %q", next)
	}
	for _, query := range []string{"?limit=0", "?limit=201", "?cursor=bad", "?cursor=-1"} {
		f.req(t, f.data, "owner", "GET", trashPath+query, "", "", 400)
	}
	uri := trashPath + "/" + group
	for _, user := range []string{"other", "otherTenant"} {
		f.req(t, f.data, user, "POST", uri+"/restore", "", "", 404)
		f.req(t, f.data, user, "DELETE", uri, "", "", 404)
	}

	w := f.req(t, f.data, "owner", "POST", uri+"/restore", "", "", 200)
	if w.Header().Get("ETag") != `"2"` || !strings.Contains(w.Body.String(), `"data":`) {
		t.Fatalf("unexpected restore: %s %s", w.Header(), w.Body)
	}
	f.req(t, f.data, "owner", "GET", first, "", "", 200)
	f.req(t, f.data, "owner", "POST", uri+"/restore", "", "", 404)

	// A new restore rule overrides delete even when the caller cannot read the record.
	explicit := strings.Replace(def, `"rules":{`, `"rules":{"restore":"$auth.sub = \"bob\"",`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", explicit, "", 200)
	trashPage(t, f, "owner", "")
	secondURI := trashPath + "/" + second
	f.req(t, f.data, "owner", "POST", secondURI+"/restore", "", "", 404)
	w = f.req(t, f.data, "other", "POST", secondURI+"/restore", "", "", 204)
	if w.Body.Len() != 0 || w.Header().Get("ETag") != "" {
		t.Fatalf("unreadable restore disclosed data: %s %s", w.Header(), w.Body)
	}
	f.req(t, f.data, "owner", "GET", last, "", "", 200)
	bobGroup, _ := trashPage(t, f, "other", "", bob)
	bobURI := trashPath + "/" + bobGroup
	f.req(t, f.data, "other", "DELETE", bobURI, "", "", 204)
	f.req(t, f.data, "other", "POST", bobURI+"/restore", "", "", 404)

	events, err := f.db.ListAudit(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ action, actor, path string }{
		{"restore", "alice", first}, {"restore", "bob", last}, {"purge", "bob", bob},
	} {
		found := false
		for _, event := range events {
			found = found || (event.Action == want.action && event.Actor == want.actor && event.Entity == "orders" && base+"/"+event.EntityID == want.path)
		}
		if !found {
			t.Fatalf("missing audit entry %+v", want)
		}
	}

	// Update storage without refreshing the catalog to check the transaction's status.
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error { return tx.SetEntityStatus(t.Context(), "orders", "disabled") }); err != nil {
		t.Fatal(err)
	}
	for _, action := range []struct{ method, suffix string }{{"GET", ""}, {"POST", "/1/restore"}, {"DELETE", "/1"}} {
		f.req(t, f.data, "owner", action.method, trashPath+action.suffix, "", "", 409)
	}
}

func TestTrashTitlesFollowReadAccess(t *testing.T) {
	f := setup(t, true)
	definitionWithTitle := `{"name":"orders","trash":{},"display":{"title":"owner"},"schema":{"type":"object","required":["owner"],"properties":{"owner":{"type":"string"}}},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","delete":"owner = $auth.sub","restore":"$auth.roles contains \"writer\""}}`
	f.publish(t, definitionWithTitle, 201)
	location := f.req(t, f.data, "owner", "POST", base, `{"owner":"alice"}`, "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	var page struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}
	read := func(user string) string {
		t.Helper()
		page = struct {
			Items []struct {
				Title string `json:"title"`
			} `json:"items"`
		}{}
		w := f.req(t, f.data, user, "GET", trashPath, "", "", 200)
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
			t.Fatalf("trash response: %s (%v)", w.Body, err)
		}
		return page.Items[0].Title
	}
	if got := read("other"); got != "" {
		t.Fatalf("restore-only caller received title %q", got)
	}
	if got := read("owner"); got != "alice" {
		t.Fatalf("readable caller got title %q", got)
	}
	if got := f.req(t, f.data, "otherTenant", "GET", trashPath, "", "", 200).Body.String(); !strings.Contains(got, `"items":[]`) {
		t.Fatalf("other tenant received a trash item: %s", got)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	verifier, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	disabled := api.Handler(1<<20, verifier, f.catalog)
	w := f.req(t, disabled, "", "GET", trashPath, "", "", 200)
	if !strings.Contains(w.Body.String(), `"title":"alice"`) {
		t.Fatalf("disabled authentication title: %s", w.Body)
	}

	// A removed display declaration must stop exposing historical title data.
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", strings.Replace(definitionWithTitle, `,"display":{"title":"owner"}`, "", 1), "", 200)
	if got := read("owner"); got != "" {
		t.Fatalf("title remained after display.title was removed: %q", got)
	}
}

func TestTrashCascadeAndRelatedRestoreRule(t *testing.T) {
	f := setup(t, true)
	orders := strings.Replace(relatedOrders, `"rules":{`, `"trash":{},"display":{"title":"note"},"rules":{"restore":"customer.owner = $auth.sub",`, 1)
	f.req(t, f.admin, "admin", "POST", "/_admin/v1/apply", "["+orders+","+customerDefinition+"]", "", 200)
	const child = "/api/v1/entities/invoices"
	f.publish(t, `{"name":"invoices","trash":{},"schema":{"type":"object","properties":{"order":{"type":"string"}}},"relations":{"order":{"entity":"orders","kind":"one","onDelete":"cascade"}},"rules":{"read":"order != null","create":"order != null","restore":"$auth.sub = \"bob\""}}`, 201)
	customer := f.req(t, f.data, "owner", "POST", customers, "{}", "", 201).Header().Get("Location")
	order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q,"note":"related title"}`, strings.TrimPrefix(customer, customers+"/")), "", 201).Header().Get("Location")
	invoice := f.req(t, f.data, "owner", "POST", child, fmt.Sprintf(`{"order":%q}`, strings.TrimPrefix(order, base+"/")), "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", order, "", "", 204)
	f.req(t, f.data, "owner", "GET", invoice, "", "", 404)

	group, _ := trashPage(t, f, "owner", "", order)
	if got := f.req(t, f.data, "owner", "GET", trashPath, "", "", 200).Body.String(); !strings.Contains(got, `"title":"related title"`) {
		t.Fatalf("related live record did not allow title: %s", got)
	}
	trashPage(t, f, "other", "")
	trashPage(t, f, "otherTenant", "")
	root := trashPath + "/" + group
	childEntry := child + "/trash/" + group
	w := f.req(t, f.data, "other", "GET", child+"/trash", "", "", 200)
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("child listed as a root: %s", w.Body)
	}
	f.req(t, f.data, "other", "POST", childEntry+"/restore", "", "", 404)
	f.req(t, f.data, "other", "DELETE", childEntry, "", "", 404)
	f.req(t, f.data, "otherTenant", "POST", root+"/restore", "", "", 404)

	// Change the related operand after deletion. Authorization follows the current target.
	replaceExpandData(t, f, "customers", strings.TrimPrefix(customer, customers+"/"), `{"owner":"bob"}`, 0)
	f.req(t, f.data, "owner", "POST", root+"/restore", "", "", 404)
	if got, _ := trashPage(t, f, "other", "", order); got != group {
		t.Fatalf("related live record did not expose the title to its new reader")
	}
	f.req(t, f.data, "other", "POST", root+"/restore", "", "", 200)
	f.req(t, f.data, "other", "GET", invoice, "", "", 200)
}

func TestTrashConflictDoesNotExposeOtherRecord(t *testing.T) {
	f := setup(t, true)
	def := strings.Replace(definition, `"defaults":`, `"trash":{},"unique":[["state"]],"defaults":`, 1)
	f.publish(t, def, 201)
	location := f.req(t, f.data, "owner", "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	group, _ := trashPage(t, f, "owner", "", location)
	other := f.req(t, f.data, "other", "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
	uri := trashPath + "/" + group + "/restore"
	f.req(t, f.data, "other", "POST", uri, "", "", 404)
	f.req(t, f.data, "otherTenant", "POST", uri, "", "", 404)
	w := f.req(t, f.data, "owner", "POST", uri, "", "", 409)
	if got := strings.TrimSpace(w.Body.String()); got != `{"status":409,"title":"Conflict","type":"about:blank"}` {
		t.Fatalf("restore conflict disclosed details: %s", got)
	}
	trashPage(t, f, "owner", "", location)
	f.req(t, f.data, "owner", "GET", location, "", "", 404)
	f.req(t, f.data, "other", "GET", other, "", "", 200)
}

func TestTrashOpenAPICORSAndRateLimit(t *testing.T) {
	f := setup(t, true)
	f.publish(t, strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1), 201)
	f.publish(t, customerDefinition, 201)
	doc := f.req(t, f.admin, "admin", "GET", "/openapi.json", "", "", 200)
	var spec struct {
		Paths map[string]map[string]struct {
			Responses map[string]any
		}
	}
	if err := json.Unmarshal(doc.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Paths[customers+"/trash"] != nil {
		t.Fatal("OpenAPI includes trash for an entity without trash")
	}
	for _, route := range []struct{ method, suffix, success string }{
		{"GET", "", "200"}, {"POST", "/{id}/restore", "200"}, {"DELETE", "/{id}", "204"},
	} {
		t.Run(route.method, func(t *testing.T) {
			responses := spec.Paths[trashPath+route.suffix][strings.ToLower(route.method)].Responses
			for _, status := range []string{route.success, "404", "409", "429"} {
				if responses[status] == nil {
					t.Fatalf("response %s missing from OpenAPI", status)
				}
			}
			const origin = "https://app.example"
			h := httpx.CORS(api.HandlerWithOptions(1<<20, f.verifier, auth.NewLimiter(0.001, 1), nil, f.catalog), []string{origin})
			path := trashPath + strings.ReplaceAll(route.suffix, "{id}", "1")
			r := httptest.NewRequest(http.MethodOptions, path, nil)
			r.Header.Set("Origin", origin)
			r.Header.Set("Access-Control-Request-Method", route.method)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != origin {
				t.Fatalf("preflight failed: %d %v", w.Code, w.Header())
			}
			first := 404
			if route.method == "GET" {
				first = 200
			}
			f.req(t, h, "owner", route.method, path, "", "", first)
			f.req(t, h, "owner", route.method, path, "", "", 429)
		})
	}
}

func TestTrashMissingReferenceAndCurrentDefinition(t *testing.T) {
	f := setup(t, true)
	f.publish(t, strings.Replace(customerDefinition, `"rules":{`, `"rules":{"delete":"owner = $auth.sub",`, 1), 201)
	orders := strings.Replace(relatedOrders, `"rules":{`, `"trash":{},"rules":{"restore":"$auth.sub = \"alice\"",`, 1)
	f.publish(t, orders, 201)
	customer := f.req(t, f.data, "owner", "POST", customers, "{}", "", 201).Header().Get("Location")
	order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q}`, strings.TrimPrefix(customer, customers+"/")), "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", order, "", "", 204)
	f.req(t, f.data, "owner", "DELETE", customer, "", "", 204)
	group, _ := trashPage(t, f, "owner", "", order)
	uri := trashPath + "/" + group + "/restore"

	// Leave a stale catalog entry while replacing the rule in storage.
	updated := strings.Replace(orders, `"restore":"$auth.sub = \"alice\""`, `"restore":"$auth.sub = \"bob\""`, 1)
	e, _ := f.catalog.Get("orders")
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		_, err := tx.PublishEntity(t.Context(), e.Schema, []byte(updated), "updated", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "POST", uri, "", "", 404)
	f.req(t, f.data, "otherTenant", "POST", uri, "", "", 404)
	f.req(t, f.data, "other", "POST", uri, "", "", 409)
	trashPage(t, f, "other", "", order)
}

func TestTrashExplicitNullRestoreDeniesAccess(t *testing.T) {
	f := setup(t, true)
	def := strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1)
	f.publish(t, def, 201)
	location := f.req(t, f.data, "owner", "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	group, _ := trashPage(t, f, "owner", "", location)
	uri := trashPath + "/" + group

	disabled := strings.Replace(def, `"rules":{`, `"rules":{"restore":null,`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", disabled, "", 200)
	trashPage(t, f, "owner", "")
	f.req(t, f.data, "owner", "POST", uri+"/restore", "", "", 404)
	f.req(t, f.data, "owner", "DELETE", uri, "", "", 404)

	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", def, "", 200)
	f.req(t, f.data, "owner", "POST", uri+"/restore", "", "", 200)
}

func TestTrashRestoreRejectsCurrentSchemaMismatch(t *testing.T) {
	f := setup(t, true)
	def := strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1)
	f.publish(t, def, 201)
	f.publish(t, `{"name":"invoices","trash":{},"schema":{"type":"object","properties":{"order":{"type":"string"},"note":{"type":"string"}}},"relations":{"order":{"entity":"orders","kind":"one","onDelete":"cascade"}},"rules":{"read":"order != null","create":"order != null"}}`, 201)
	const invoices = "/api/v1/entities/invoices"
	order := f.req(t, f.data, "owner", "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
	invoice := f.req(t, f.data, "owner", "POST", invoices, fmt.Sprintf(`{"order":%q}`, strings.TrimPrefix(order, base+"/")), "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", order, "", "", 204)
	group, _ := trashPage(t, f, "owner", "", order)

	e, err := f.db.GetEntity(t.Context(), "invoices")
	if err != nil {
		t.Fatal(err)
	}
	current := strings.Replace(string(e.Definition), `"properties":`, `"required":["note"],"properties":`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/invoices", current, "", 200)
	uri := trashPath + "/" + group + "/restore"
	f.req(t, f.data, "owner", "POST", uri, "", "", 409)
	f.req(t, f.data, "owner", "GET", order, "", "", 404)
	f.req(t, f.data, "owner", "GET", invoice, "", "", 404)
	if got, _ := trashPage(t, f, "owner", "", order); got != group {
		t.Fatalf("group changed after conflict: %s", got)
	}
	f.req(t, f.admin, "admin", "PUT", adminBase+"/invoices", string(e.Definition), "", 200)
	w := f.req(t, f.data, "owner", "POST", uri, "", "", 200)
	if w.Header().Get("ETag") != `"2"` {
		t.Fatalf("unexpected root revision: %s", w.Header().Get("ETag"))
	}
	f.req(t, f.data, "owner", "GET", invoice, "", "", 200)
}

func TestTrashRuleFollowsRelationWithinCyclicGroup(t *testing.T) {
	f := setup(t, true)
	f.publish(t, `{"name":"orders","trash":{},"schema":{"type":"object","properties":{"owner":{"type":"string"},"peer":{"type":"string"}}},"relations":{"peer":{"entity":"orders","kind":"one","onDelete":"cascade"}},"rules":{"read":"owner = $auth.sub","delete":"owner = $auth.sub","restore":"peer.owner = $auth.sub"}}`, 201)
	root, peer := uuid.NewString(), uuid.NewString()
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		for _, pair := range [][2]string{{root, peer}, {peer, root}} {
			rec := store.Record{ID: pair[0], TenantID: "a", SchemaVersion: 1, Data: fmt.Appendf(nil, `{"owner":"alice","peer":%q}`, pair[1])}
			if err := tx.InsertRecord(t.Context(), "orders", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	location := base + "/" + root
	f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	f.req(t, f.data, "owner", "GET", base+"/"+peer, "", "", 404)
	group, _ := trashPage(t, f, "owner", "", location)
	trashPage(t, f, "other", "")
	trashPage(t, f, "otherTenant", "")
	uri := trashPath + "/" + group
	f.req(t, f.data, "other", "POST", uri+"/restore", "", "", 404)
	f.req(t, f.data, "other", "DELETE", uri, "", "", 404)
	f.req(t, f.data, "owner", "POST", uri+"/restore", "", "", 200)
	f.req(t, f.data, "owner", "GET", base+"/"+peer, "", "", 200)
}

func TestTrashWithoutTenantClaimIncludesStoredTenants(t *testing.T) {
	f := setup(t, false)
	f.publish(t, strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1), 201)
	locations := make([]string, 0, 2)
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		for _, tenant := range []string{"a", "b"} {
			id := uuid.NewString()
			locations = append(locations, base+"/"+id)
			rec := store.Record{ID: id, TenantID: tenant, SchemaVersion: 1, Data: []byte(`{"owner":"alice","state":"draft"}`)}
			if err := tx.InsertRecord(t.Context(), "orders", rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, location := range locations {
		f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	}
	first, cursor := trashPage(t, f, "owner", "?limit=1", locations[0])
	second, _ := trashPage(t, f, "owner", "?limit=1&cursor="+cursor, locations[1])
	trashPage(t, f, "other", "")
	f.req(t, f.data, "owner", "POST", trashPath+"/"+first+"/restore", "", "", 200)
	f.req(t, f.data, "owner", "DELETE", trashPath+"/"+second, "", "", 204)
	trashPage(t, f, "owner", "")
}

func TestTrashRestorePreservesOpenIncrementalWindow(t *testing.T) {
	f := setup(t, true)
	f.publish(t, strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1), 201)
	const feed = base + "/changes"
	const body = `{"state":"draft"}`
	first := f.create(t, "owner", "draft", 201).Header().Get("Location")
	second := putPath(t)
	f.req(t, f.data, "owner", "PUT", second, body, "", 201)
	baseline := f.changes(t, "owner", feed)
	if len(baseline.Changes) != 2 {
		t.Fatalf("baseline: %+v", baseline)
	}
	secondKey := baseline.Changes[1].Key
	incremental := feed + "?since=" + baseline.Cursor
	f.req(t, f.data, "owner", "DELETE", first, "", "", 204)
	f.req(t, f.data, "owner", "DELETE", second, "", "", 204)
	start := f.changes(t, "owner", incremental+"&limit=1")
	if !start.More || len(start.Changes) != 1 || start.Changes[0].Op != "remove" || start.Changes[0].Key != baseline.Changes[0].Key {
		t.Fatalf("open incremental window: %+v", start)
	}
	_, cursor := trashPage(t, f, "owner", "?limit=1", first)
	group, _ := trashPage(t, f, "owner", "?cursor="+cursor, second)
	f.req(t, f.data, "owner", "POST", trashPath+"/"+group+"/restore", "", "", 200)
	f.req(t, f.data, "owner", "PUT", second, body, "", 200)

	end := f.changes(t, "owner", feed+"?since="+start.Cursor)
	if end.More || len(end.Changes) != 1 || end.Changes[0].Op != "remove" || end.Changes[0].Key != secondKey {
		t.Fatalf("restored ID lost its remove in the open window: %+v", end)
	}
	next := f.changes(t, "owner", feed+"?since="+end.Cursor)
	if next.More || len(next.Changes) != 1 || next.Changes[0].Op != "upsert" || next.Changes[0].Key != secondKey {
		t.Fatalf("next window: %+v", next)
	}
	together := f.changes(t, "owner", incremental)
	if len(together.Changes) != 3 || together.Changes[1].Op != "remove" || together.Changes[2].Op != "upsert" ||
		together.Changes[1].Key != secondKey || together.Changes[2].Key != secondKey {
		t.Fatalf("both changes in one window: %+v", together)
	}

	// Cleanup of the old remove may retire the ID while its restored record is live.
	if err := f.db.PurgeTombstones(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "GET", incremental, "", "", 410)
	f.req(t, f.data, "owner", "PUT", second, body, "", 200)

	f.req(t, f.data, "owner", "DELETE", second, "", "", 204)
	f.req(t, f.data, "owner", "PUT", second, body, "", 410)
	secondGroup, _ := trashPage(t, f, "owner", "?cursor="+cursor, second)
	f.req(t, f.data, "owner", "DELETE", trashPath+"/"+secondGroup, "", "", 204)
	if err := f.db.PurgeTombstones(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "GET", feed+"?since="+next.Cursor, "", "", 410)
	f.req(t, f.data, "owner", "PUT", second, body, "", 410)
}

type trashSnapshotStore struct {
	store.Store
	beforeList func(store.TrashQuery)
}

func (s trashSnapshotStore) ReadSnapshot(ctx context.Context, fn func(store.ReadSnapshot) error) error {
	return s.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		return fn(trashSnapshot{ReadSnapshot: view, beforeList: s.beforeList})
	})
}

type trashSnapshot struct {
	store.ReadSnapshot
	beforeList func(store.TrashQuery)
}

func (v trashSnapshot) ListTrash(ctx context.Context, q store.TrashQuery) (store.TrashPage, error) {
	v.beforeList(q)
	return v.ReadSnapshot.ListTrash(ctx, q)
}

func TestTrashGETReadsDefinitionAndRootsInSnapshot(t *testing.T) {
	f := setup(t, true)
	f.publish(t, strings.Replace(definition, `"rules":`, `"trash":{},"rules":`, 1), 201)
	location := f.create(t, "owner", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", location, "", "", 204)
	group, _ := trashPage(t, f, "owner", "", location)
	f.catalog.Store = trashSnapshotStore{Store: f.db, beforeList: func(q store.TrashQuery) {
		if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
			return tx.PurgeTrash(t.Context(), q, group)
		}); err != nil {
			t.Fatal(err)
		}
	}}
	trashPage(t, f, "owner", "", location)
	f.catalog.Store = f.db
	trashPage(t, f, "owner", "")
}
