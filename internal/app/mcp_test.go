package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b != "" {
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

// mcpFixture serves the data listener with MCP enabled and returns a signer.
func mcpFixture(t *testing.T, writes bool) (*httptest.Server, func(audience, subject string) string) {
	t.Helper()
	ctx := context.Background()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(public)
	if err != nil {
		t.Fatal(err)
	}
	if err = key.Set(jwk.KeyIDKey, "test"); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err = set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.Auth.Issuer, c.Auth.Audience, c.Auth.AdminRole = "https://issuer.example", "rest", "admin"
	c.Auth.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	c.MCP = config.MCPConfig{Enabled: true, Audience: "mcp", Writes: writes}
	if err = os.WriteFile(c.Auth.JWKSFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sign := func(audience, subject string) string {
		claims, err := json.Marshal(map[string]any{"iss": c.Auth.Issuer, "aud": audience, "sub": subject, "roles": []string{"admin"}, "exp": time.Now().Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		headers := jws.NewHeaders()
		if err = headers.Set(jwk.KeyIDKey, "test"); err != nil {
			t.Fatal(err)
		}
		token, err := jws.Sign(claims, jws.WithKey(jwa.EdDSA(), private, jws.WithProtectedHeaders(headers)))
		if err != nil {
			t.Fatal(err)
		}
		return string(token)
	}
	rest, err := auth.New(ctx, c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := mcpVerifier(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	cat, err := catalog.New(ctx, db, false)
	if err != nil {
		t.Fatal(err)
	}
	management := httptest.NewServer(admin.HandlerWithOptions(db, 1<<20, rest, nil, nil, cat))
	t.Cleanup(management.Close)
	rules := `{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub","delete":"owner = $auth.sub"}`
	for _, definition := range []string{
		`{"name":"notes","search":["title"],"schema":{"type":"object","properties":{"title":{"type":"string"},"big":{"type":"integer"},"owner":{"type":"string","readOnly":true}}},"defaults":{"owner":"$auth.sub"},"rules":` + rules + `}`,
		`{"name":"hidden","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`,
	} {
		request, err := http.NewRequest(http.MethodPost, management.URL+"/_admin/v1/entities", strings.NewReader(definition))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := bearer(sign("rest", "root")).RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusCreated {
			t.Fatalf("publish: %d %s", response.StatusCode, body)
		}
	}
	data := api.HandlerWithOptions(c.MaxBodySize, rest, nil, nil, cat)
	server := httptest.NewServer(withMCP(data, c, tokens, nil, nil, cat, "test"))
	t.Cleanup(server.Close)
	return server, sign
}

func connect(t *testing.T, server *httptest.Server, token string) (*sdk.ClientSession, error) {
	t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true,
	}, nil)
	if err == nil {
		t.Cleanup(func() { _ = session.Close() })
	}
	return session, err
}

func call(t *testing.T, session *sdk.ClientSession, name string, arguments map[string]any, failed bool) string {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := result.Content[0].(*sdk.TextContent).Text
	if result.IsError != failed {
		t.Fatalf("%s %v: error=%v %s", name, arguments, result.IsError, text)
	}
	return text
}

func toolNames(t *testing.T, session *sdk.ClientSession) []string {
	t.Helper()
	list, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestMCPAuthentication(t *testing.T) {
	server, sign := mcpFixture(t, false)
	for name, token := range map[string]string{"anonymous": "", "rest audience": sign("rest", "alice")} {
		if _, err := connect(t, server, token); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	session, err := connect(t, server, sign("mcp", "alice"))
	if err != nil {
		t.Fatal(err)
	}
	// Writing tools are not registered unless enabled.
	if names := toolNames(t, session); !slices.Equal(names, []string{"describe_entity", "get", "list_entities", "query"}) {
		t.Errorf("tools: %v", names)
	}
	if _, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "create"}); err == nil {
		t.Error("create is callable")
	}
	for body, want := range map[string]int{`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`: 400} {
		request, err := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response, err := bearer(sign("mcp", "alice")).RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("batch: %d", response.StatusCode)
		}
	}
}

func TestMCPToolsFollowRules(t *testing.T) {
	server, sign := mcpFixture(t, true)
	alice, err := connect(t, server, sign("mcp", "alice"))
	if err != nil {
		t.Fatal(err)
	}
	bob, err := connect(t, server, sign("mcp", "bob"))
	if err != nil {
		t.Fatal(err)
	}
	if got := call(t, alice, "list_entities", nil, false); got != `{"entities":["notes"]}` {
		t.Errorf("entities: %s", got)
	}
	call(t, alice, "describe_entity", map[string]any{"entity": "hidden"}, true)
	if got := call(t, alice, "describe_entity", map[string]any{"entity": "notes"}, false); !strings.Contains(got, `"search":["title"]`) {
		t.Errorf("describe: %s", got)
	}
	created := call(t, alice, "create", map[string]any{"entity": "notes", "data": json.RawMessage(`{"title":"montagna","big":9007199254740993}`)}, false)
	if !strings.Contains(created, "9007199254740993") {
		t.Errorf("integer precision lost: %s", created)
	}
	var record struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	if err := json.Unmarshal([]byte(created), &record); err != nil {
		t.Fatal(err)
	}
	key := map[string]any{"entity": "notes", "id": record.ID}
	for _, query := range []map[string]any{
		{"entity": "notes"},
		{"entity": "notes", "search": "montagna"},
		{"entity": "notes", "filter": map[string]any{"field": "id", "op": "eq", "value": record.ID}},
	} {
		if got := call(t, alice, "query", query, false); !strings.Contains(got, record.ID) {
			t.Errorf("%v: %s", query, got)
		}
		if got := call(t, bob, "query", query, false); strings.Contains(got, record.ID) {
			t.Errorf("bob %v: %s", query, got)
		}
	}
	call(t, alice, "get", key, false)
	call(t, bob, "get", key, true)
	call(t, bob, "delete", key, true)
	call(t, alice, "query", map[string]any{"entity": "notes", "limit": 51}, true)
	call(t, alice, "query", map[string]any{"entity": "notes/../hidden"}, true)
	call(t, alice, "get", map[string]any{"entity": "notes", "id": ".."}, true)
	call(t, alice, "get", map[string]any{"entity": "notes", "id": record.ID, "force": true}, true)
	update := map[string]any{"entity": "notes", "id": record.ID, "data": map[string]any{"title": "mare"}, "revision": record.Revision + 1}
	call(t, alice, "update", update, true)
	update["revision"] = record.Revision
	call(t, alice, "update", update, false)
	call(t, alice, "delete", key, false)
	call(t, alice, "get", key, true)
}

func TestLocalMCPWithoutAuthentication(t *testing.T) {
	c := testConfig(t)
	c.MCP.Enabled, c.MCP.Writes = true, true
	c.RateLimit.RequestsPerSecond, c.RateLimit.Burst = 0.01, 1
	publishNotes(t, c)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local, remote := sdk.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- serveLocalMCP(ctx, c, "test", local) }()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, remote, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := call(t, session, "list_entities", nil, false); !strings.Contains(out, "notes") {
		t.Errorf("list_entities = %s", out)
	}
	call(t, session, "create", map[string]any{"entity": "notes", "data": map[string]any{"title": "Hello"}}, false)
	if out := call(t, session, "query", map[string]any{"entity": "notes"}, false); !strings.Contains(out, "Hello") {
		t.Errorf("query = %s", out)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("local server did not stop")
	}
}

func TestLocalMCPRequiresATokenWithAuthentication(t *testing.T) {
	c := testConfig(t)
	c.MCP.Enabled, c.MCP.Audience = true, "mcp"
	c.Auth.Disabled = false
	c.Auth.Issuer, c.Auth.Audience, c.Auth.AdminRole = "https://issuer.example", "entitybase", "admin"
	c.Auth.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(c.Auth.JWKSFile, []byte(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"a","alg":"EdDSA","use":"sig","x":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mcpTokenEnv, "")
	local, _ := sdk.NewInMemoryTransports()
	if err := serveLocalMCP(context.Background(), c, "test", local); err == nil || !strings.Contains(err.Error(), mcpTokenEnv) {
		t.Fatalf("error = %v, want a refused token", err)
	}
}

// publishNotes stores the notes example in the data directory of c.
func publishNotes(t *testing.T, c config.Config) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), databasePath(c.DataDir), sqlite.Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cat, err := catalog.New(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(readDefinitions(t, "examples/notes/entities/*.json"))
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.New(context.Background(), c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/_admin/v1/apply", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	admin.HandlerWithReload(db, c.MaxBodySize, verifier, nil, nil, nil, cat).ServeHTTP(w, r)
	if w.Code >= 300 {
		t.Fatalf("apply = %d: %s", w.Code, w.Body)
	}
}
