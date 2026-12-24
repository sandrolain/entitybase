package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

type changePage struct {
	Changes []struct {
		Op     string
		Key    string
		Record json.RawMessage
	}
	Cursor string
	More   bool
}

func (f fixture) changes(t *testing.T, user, path string) changePage {
	t.Helper()
	w := f.req(t, f.data, user, "GET", path, "", "", 200)
	var page changePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Changes == nil || page.Cursor == "" {
		t.Fatalf("invalid changes page: %s (%v)", w.Body.String(), err)
	}
	return page
}

func TestChangesShapeKeysAndTenants(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := base + "/changes"
	empty := f.changes(t, "owner", path)
	if len(empty.Changes) != 0 || empty.More {
		t.Fatalf("empty page: %+v", empty)
	}
	order := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(order, base+"/")
	hidden := f.create(t, "other", "draft", 201).Header().Get("Location")
	foreign := f.create(t, "otherTenant", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "otherTenant", "DELETE", foreign, "", "", 204)

	page := f.changes(t, "owner", path)
	get := f.req(t, f.data, "owner", "GET", order, "", "", 200)
	if len(page.Changes) != 1 || page.More || page.Changes[0].Op != "upsert" ||
		!bytes.Equal(page.Changes[0].Record, bytes.TrimSpace(get.Body.Bytes())) {
		t.Fatalf("full sync: %+v", page)
	}
	state, err := f.db.GetSyncState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, state.HMACSecret[:])
	_, _ = mac.Write([]byte("orders" + id))
	wantKey := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if page.Changes[0].Key != wantKey {
		t.Fatal("incorrect HMAC key")
	}

	incremental := f.changes(t, "owner", path+"?since="+empty.Cursor)
	if len(incremental.Changes) != 2 || incremental.Changes[0].Op != "upsert" || incremental.Changes[1].Op != "remove" {
		t.Fatalf("incremental from sequence zero: %+v", incremental)
	}
	f.req(t, f.data, "other", "DELETE", hidden, "", "", 204)
	f.req(t, f.data, "owner", "PATCH", order, `{"state":"hidden"}`, "", 200)
	w := f.req(t, f.data, "owner", "GET", path+"?since="+page.Cursor, "", "", 200)
	var raw struct{ Changes []map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || len(raw.Changes) != 2 {
		t.Fatalf("expected two removals: %s", w.Body.String())
	}
	for i, change := range raw.Changes {
		if len(change) != 2 || change["op"] != "remove" || change["key"] == "" ||
			(i == 1 && change["key"] != wantKey) {
			t.Fatalf("unexpected remove: %+v", change)
		}
	}
	f.req(t, f.data, "", "GET", path, "", "", 401)
	noRead := strings.ReplaceAll(strings.Replace(definition, `"read":"owner = $auth.sub && state != \"hidden\"",`, "", 1), "orders", "private_orders")
	f.publish(t, noRead, 201)
	f.req(t, f.data, "owner", "GET", "/api/v1/entities/private_orders/changes", "", "", 403)
}

func TestChangesWithoutTenantIncludesExistingTenantData(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	kept := f.create(t, "owner", "draft", 201).Header().Get("Location")
	deleted := f.create(t, "otherTenant", "draft", 201).Header().Get("Location")

	ctx := context.Background()
	cfg := f.authConfig
	cfg.Claims.Tenant = ""
	verifier, err := auth.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.catalog, err = catalog.New(ctx, f.db, false)
	if err != nil {
		t.Fatal(err)
	}
	f.data = api.Handler(1<<20, verifier, f.catalog)
	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), 2)
	path := base + "/changes"
	full := f.changes(t, "owner", path)
	if full.More || len(full.Changes) != 2 || full.Changes[0].Op != "upsert" || full.Changes[1].Op != "upsert" ||
		!bytes.Contains(full.Changes[0].Record, []byte(strings.TrimPrefix(kept, base+"/"))) {
		t.Fatalf("full sync omitted existing tenant data: %+v", full)
	}
	f.req(t, f.data, "owner", "DELETE", deleted, "", "", 204)
	next := f.changes(t, "owner", path+"?since="+full.Cursor)
	if next.More || len(next.Changes) != 1 || next.Changes[0].Op != "remove" || next.Changes[0].Key != full.Changes[1].Key {
		t.Fatalf("incremental sync omitted existing tenant tombstone: %+v", next)
	}
	if err := f.db.PurgeTombstones(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "GET", path+"?since="+full.Cursor, "", "", 410)
}

func TestChangesRetentionIsScopedToEntityAndTenant(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.publish(t, strings.ReplaceAll(definition, "orders", "other_orders"), 201)
	orders := base + "/changes"
	otherOrders := "/api/v1/entities/other_orders/changes"
	owner := f.changes(t, "owner", orders)
	otherTenant := f.changes(t, "otherTenant", orders)
	otherEntity := f.changes(t, "otherTenant", otherOrders)

	order := f.create(t, "otherTenant", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "otherTenant", "DELETE", order, "", "", 204)
	if err := f.db.PurgeTombstones(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "otherTenant", "GET", orders+"?since="+otherTenant.Cursor, "", "", 410)
	for _, page := range []changePage{
		f.changes(t, "owner", orders+"?since="+owner.Cursor),
		f.changes(t, "otherTenant", otherOrders+"?since="+otherEntity.Cursor),
	} {
		if page.More || len(page.Changes) != 0 {
			t.Fatalf("unexpected changes outside the purged scope: %+v", page)
		}
	}
}

func TestChangesDefaultLimit(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	for range 21 {
		f.create(t, "owner", "draft", 201)
	}
	path := base + "/changes"
	page := f.changes(t, "owner", path)
	if len(page.Changes) != 20 || !page.More {
		t.Fatalf("default limit returned %d changes, more=%t", len(page.Changes), page.More)
	}
	page = f.changes(t, "owner", path+"?limit=200&since="+page.Cursor)
	if len(page.Changes) != 1 || page.More {
		t.Fatalf("final page returned %d changes, more=%t", len(page.Changes), page.More)
	}
}

func TestChangesCursorInvalidation(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.publish(t, customerDefinition, 201)
	path := base + "/changes"
	f.create(t, "owner", "draft", 201)
	start := f.changes(t, "owner", path)
	for _, query := range []string{"limit=0", "limit=201", "limit=1.5", "since=", "since=%FF", "since=bad", "since=" + start.Cursor + "&since=bad", "since=" + start.Cursor + "!"} {
		f.req(t, f.data, "owner", "GET", path+"?"+query, "", "", 400)
	}
	f.req(t, f.data, "owner", "GET", customers+"/changes?since="+start.Cursor, "", "", 410)
	for _, user := range []string{"changedRole", "other", "otherTenant"} {
		f.req(t, f.data, user, "GET", path+"?since="+start.Cursor, "", "", 410)
	}
	roles := f.changes(t, "twoRoles", path)
	f.changes(t, "reorderedRoles", path+"?since="+roles.Cursor)
	next := strings.Replace(definition, `state != \"hidden\"`, `state = \"draft\"`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", next, "", 200)
	f.req(t, f.data, "owner", "GET", path+"?since="+start.Cursor, "", "", 410)

	beforeDelete := f.changes(t, "owner", path)
	order := f.create(t, "owner", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "DELETE", order, "", "", 204)
	atDelete := f.changes(t, "owner", path+"?since="+beforeDelete.Cursor)
	if err := f.db.PurgeTombstones(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "GET", path+"?since="+beforeDelete.Cursor, "", "", 410)
	f.changes(t, "owner", path+"?since="+atDelete.Cursor)
	f.changes(t, "owner", path)
	f.req(t, f.admin, "admin", "DELETE", adminBase+"/orders", "", "", 204)
	f.req(t, f.data, "owner", "GET", path, "", "", 409)
}

func TestChangesTenantConfigurationInvalidatesCursor(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.create(t, "owner", "draft", 201)
	path := base + "/changes"
	baseline := f.changes(t, "owner", path)

	// Both mappings yield the same tenant ID from the same token.
	cfg := f.authConfig
	cfg.Claims.Tenant = "org"
	verifier, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.data = api.Handler(1<<20, verifier, f.catalog)
	f.req(t, f.data, "owner", "GET", path+"?since="+baseline.Cursor, "", "", 410)
	if fresh := f.changes(t, "owner", path); len(fresh.Changes) != 1 {
		t.Fatalf("changed tenant mapping changed record visibility: %+v", fresh)
	}
}

func TestChangesClientConverges(t *testing.T) {
	f := setup(t, true)
	parent := strings.Replace(customerDefinition, `"read":"owner = $auth.sub"`, `"read":"owner = $auth.sub","delete":"owner = $auth.sub"`, 1)
	f.publish(t, parent, 201)
	f.publish(t, strings.Replace(relatedOrders, `"kind":"one"`, `"kind":"one","onDelete":"cascade"`, 1), 201)
	project := f.req(t, f.data, "owner", "POST", customers, "{}", "", 201).Header().Get("Location")
	projectID := strings.TrimPrefix(project, customers+"/")
	path := base + "/changes"
	local := map[string]json.RawMessage{}
	apply := func(page changePage) {
		for _, change := range page.Changes {
			switch change.Op {
			case "upsert":
				local[change.Key] = change.Record
			case "remove":
				delete(local, change.Key)
			default:
				t.Fatalf("unexpected operation: %q", change.Op)
			}
		}
	}
	drain := func(page changePage) changePage {
		for {
			apply(page)
			apply(page)
			if !page.More {
				return page
			}
			page = f.changes(t, "owner", path+"?limit=1&since="+page.Cursor)
		}
	}
	order := func(note string) string {
		return f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q,"note":%q}`, projectID, note), "", 201).Header().Get("Location")
	}

	order("first")
	second := order("second")
	first := f.changes(t, "owner", path+"?limit=1")
	if !first.More || len(first.Changes) != 1 {
		t.Fatalf("expected paginated full sync: %+v", first)
	}
	f.req(t, f.data, "owner", "PATCH", second, `{"note":"after watermark"}`, "", 200)
	after := drain(first)
	if len(local) != 1 {
		t.Fatalf("change beyond W leaked into full sync: %v", local)
	}
	after = drain(f.changes(t, "owner", path+"?since="+after.Cursor))
	if len(local) != 2 {
		t.Fatalf("expected both records: %v", local)
	}

	replaceExpandData(t, f, "customers", projectID, `{"owner":"bob"}`, 0)
	after = drain(f.changes(t, "owner", path+"?limit=1&since="+after.Cursor))
	if len(local) != 0 {
		t.Fatalf("lost membership did not remove all referents: %v", local)
	}
	replaceExpandData(t, f, "customers", projectID, `{"owner":"alice"}`, 0)
	after = drain(f.changes(t, "owner", path+"?limit=1&since="+after.Cursor))
	if len(local) != 2 {
		t.Fatalf("regained membership did not restore referents: %v", local)
	}
	f.req(t, f.data, "owner", "DELETE", project, "", "", 204)
	after = drain(f.changes(t, "owner", path+"?limit=1&since="+after.Cursor))
	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), len(local))
	if len(local) != 0 {
		t.Fatal("cascade did not clear local records")
	}
	full := map[string]json.RawMessage{}
	page := f.changes(t, "owner", path+"?limit=1")
	for {
		for _, change := range page.Changes {
			if change.Op != "upsert" {
				t.Fatalf("complete sync returned %q", change.Op)
			}
			full[change.Key] = change.Record
		}
		if !page.More {
			break
		}
		page = f.changes(t, "owner", path+"?limit=1&since="+page.Cursor)
	}
	if len(local) != len(full) {
		t.Fatalf("incremental state has %d records, full read has %d", len(local), len(full))
	}
	for key, want := range full {
		if got, ok := local[key]; !ok || !bytes.Equal(got, want) {
			t.Fatalf("incremental state differs from full read for key %q", key)
		}
	}
	next := strings.Replace(parent, `"owner":{"type":"string"}`, `"owner":{"type":"string"},"label":{"type":"string"}`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/customers", next, "", 200)
	f.req(t, f.data, "owner", "GET", path+"?since="+after.Cursor, "", "", 410)
}

func TestChangesClientConvergesAcrossMembershipMovesAndCascades(t *testing.T) {
	f := setup(t, true)
	projects := `{"name":"projects","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}}}},"rules":{"create":"members contains $auth.sub","read":"members contains $auth.sub","update":"members contains $auth.sub","delete":"members contains $auth.sub"}}`
	tasks := `{"name":"tasks","schema":{"type":"object","properties":{"project":{"type":"string"},"note":{"type":"string"}}},"relations":{"project":{"entity":"projects","kind":"one","onDelete":"cascade"}},"rules":{"create":"project.members contains $auth.sub","read":"project.members contains $auth.sub","update":"project.members contains $auth.sub","delete":"project.members contains $auth.sub"}}`
	f.publish(t, projects, 201)
	f.publish(t, tasks, 201)
	projectPath := "/api/v1/entities/projects"
	taskPath := "/api/v1/entities/tasks"
	project := func(members string) string {
		return f.req(t, f.data, "owner", "POST", projectPath, `{"members":`+members+`}`, "", 201).Header().Get("Location")
	}
	firstProject := project(`["alice"]`)
	secondProject := project(`["alice","bob"]`)
	firstID := strings.TrimPrefix(firstProject, projectPath+"/")
	secondID := strings.TrimPrefix(secondProject, projectPath+"/")
	task := func(projectID, note string) string {
		return f.req(t, f.data, "owner", "POST", taskPath,
			fmt.Sprintf(`{"project":%q,"note":%q}`, projectID, note), "", 201).Header().Get("Location")
	}
	moved := task(firstID, "move")
	task(firstID, "stay")

	type localRecord struct{ Record json.RawMessage }
	local := map[string]localRecord{}
	apply := func(page changePage) {
		for _, change := range page.Changes {
			switch change.Op {
			case "upsert":
				local[change.Key] = localRecord{Record: bytes.Clone(change.Record)}
			case "remove":
				delete(local, change.Key)
			default:
				t.Fatalf("unexpected operation: %q", change.Op)
			}
		}
	}
	page := f.changes(t, "owner", taskPath+"/changes?limit=1")
	for page.More {
		apply(page)
		if page.More {
			page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
		}
	}
	apply(page)
	cursor := page.Cursor

	// Bob gains visibility into an existing task through the single relation hop.
	replaceExpandData(t, f, "projects", firstID, `{"members":["alice","bob"]}`, 0)
	f.req(t, f.data, "other", "GET", taskPath+"/changes?limit=1&since="+cursor, "", "", 410)
	// Alice loses visibility in a small page and regains it in a later one.
	replaceExpandData(t, f, "projects", firstID, `{"members":["bob"]}`, 0)
	page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+cursor)
	for {
		apply(page)
		if !page.More {
			break
		}
		page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
	}
	apply(page)
	cursor = page.Cursor
	if len(local) != 0 {
		t.Fatalf("member removal did not remove the unreadable task: %v", local)
	}
	replaceExpandData(t, f, "projects", firstID, `{"members":["alice"]}`, 0)
	page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+cursor)
	for {
		apply(page)
		if !page.More {
			break
		}
		page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
	}
	apply(page)
	cursor = page.Cursor
	if len(local) != 2 {
		t.Fatalf("member addition did not restore the task: %v", local)
	}

	// Moving a record between projects is one atomic change. Removing Alice from
	// the destination then removes it from her view while Bob can still read it.
	f.req(t, f.data, "owner", "PATCH", moved, fmt.Sprintf(`{"project":%q}`, secondID), "", 200)
	replaceExpandData(t, f, "projects", secondID, `{"members":["bob"]}`, 0)
	page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+cursor)
	for {
		apply(page)
		if !page.More {
			break
		}
		page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
	}
	apply(page)
	cursor = page.Cursor
	if len(local) != 1 {
		t.Fatalf("moving the task did not remove exactly that task from Alice's view: %v", local)
	}

	// Restore Alice's project access so she can delete it; cascade leaves task tombstones.
	replaceExpandData(t, f, "projects", secondID, `{"members":["alice","bob"]}`, 0)
	f.req(t, f.data, "owner", "DELETE", secondProject, "", "", 204)
	page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+cursor)
	for {
		apply(page)
		if !page.More {
			break
		}
		page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
	}
	apply(page)

	// A new complete read is the reference state for the simulated client.
	full := map[string]json.RawMessage{}
	page = f.changes(t, "owner", taskPath+"/changes?limit=1")
	for {
		for _, change := range page.Changes {
			if change.Op != "upsert" {
				t.Fatalf("complete sync returned %q", change.Op)
			}
			full[change.Key] = change.Record
		}
		if !page.More {
			break
		}
		page = f.changes(t, "owner", taskPath+"/changes?limit=1&since="+page.Cursor)
	}
	if len(local) != len(full) {
		t.Fatalf("incremental state has %d records, full read has %d", len(local), len(full))
	}
	for key, want := range full {
		got, ok := local[key]
		if !ok || !bytes.Equal(got.Record, want) {
			t.Fatalf("incremental state differs from full read for key %q", key)
		}
	}
}

type changeSnapshotStore struct {
	store.Store
	beforeChanges func()
}

func (s changeSnapshotStore) ReadSnapshot(ctx context.Context, fn func(store.ReadSnapshot) error) error {
	return s.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		return fn(changeSnapshot{ReadSnapshot: view, beforeChanges: s.beforeChanges})
	})
}

type changeSnapshot struct {
	store.ReadSnapshot
	beforeChanges func()
}

func (s changeSnapshot) ListChanges(ctx context.Context, q store.ChangesQuery) (store.ChangesPage, error) {
	s.beforeChanges()
	return s.ReadSnapshot.ListChanges(ctx, q)
}

func TestChangesDefinitionsAndDataShareSnapshot(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.create(t, "owner", "draft", 201)
	path := base + "/changes"
	next := strings.Replace(definition, `state != \"hidden\"`, `state = \"new\"`, 1)
	f.catalog.Store = changeSnapshotStore{Store: f.db, beforeChanges: func() {
		f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", next, "", 200)
		f.create(t, "owner", "new", 201)
	}}
	first := f.changes(t, "owner", path)
	if len(first.Changes) != 1 || !bytes.Contains(first.Changes[0].Record, []byte(`"state":"draft"`)) {
		t.Fatalf("snapshot did not preserve the old definition and data: %+v", first)
	}

	f.catalog.Store = f.db
	// Update the definition through a second catalog so the data listener has a stale cache.
	otherCatalog, err := catalog.New(context.Background(), f.db, true)
	if err != nil {
		t.Fatal(err)
	}
	other := admin.HandlerWithOptions(f.db, 1<<20, f.verifier, nil, nil, otherCatalog)
	f.req(t, other, "admin", "PUT", adminBase+"/orders", definition, "", 200)
	f.req(t, f.data, "owner", "GET", path+"?since="+first.Cursor, "", "", 410)
	if fresh := f.changes(t, "owner", path); len(fresh.Changes) != 2 {
		t.Fatalf("feed used cached definition: %+v", fresh)
	}
}

func TestChangesCORSRateLimitAndOpenAPI(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := base + "/changes"
	const origin = "https://client.example"
	handler := httpx.CORS(api.HandlerWithOptions(1<<20, f.verifier, auth.NewLimiter(0.001, 1), nil, f.catalog), []string{origin})
	request := func(method string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		if method == "GET" {
			r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		method string
		code   int
	}{{"OPTIONS", 204}, {"GET", 200}, {"GET", 429}} {
		w := request(tc.method)
		if w.Code != tc.code || w.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("%s: status=%d headers=%v body=%s", tc.method, w.Code, w.Header(), w.Body)
		}
	}
	doc := f.req(t, f.admin, "admin", "GET", "/openapi.json", "", "", 200)
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(doc.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	op := spec.Paths[path]["get"]
	for _, field := range []string{`"since"`, `"limit"`, `"cursor"`, `"more"`, `"upsert"`, `"remove"`, `"409"`, `"410"`} {
		if !bytes.Contains(op, []byte(field)) {
			t.Errorf("missing %s from changes operation: %s", field, op)
		}
	}
}

func TestRestoredChangesRequireFullSync(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.create(t, "owner", "draft", 201)
	path := base + "/changes"
	before := f.changes(t, "owner", path)

	ctx := t.Context()
	dir := t.TempDir()
	backup := filepath.Join(dir, "snapshot.db")
	if err := sqlite.Backup(ctx, f.dbPath, backup, 0); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "restored.db")
	if err := sqlite.Restore(ctx, backup, destination, 0); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, destination, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	c, err := catalog.New(ctx, db, true)
	if err != nil {
		t.Fatal(err)
	}
	f.data = api.HandlerWithOptions(1<<20, f.verifier, nil, nil, c)
	f.req(t, f.data, "owner", "GET", path+"?since="+before.Cursor, "", "", 410)
	f.req(t, f.data, "owner", "GET", path+"?since=bad", "", "", 400)
	after := f.changes(t, "owner", path)
	if len(after.Changes) != 1 || after.Changes[0].Key == before.Changes[0].Key {
		t.Fatalf("unexpected full sync after restore: %+v", after)
	}
	f.changes(t, "owner", path+"?since="+after.Cursor)
}
