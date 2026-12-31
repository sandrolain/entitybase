package secretsclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestRevealEscapesNamesAndMapsRecords(t *testing.T) {
	names := []string{`a"b`, `c\d`, "日本語"}
	steps := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		steps++
		if steps <= len(names) {
			if r.URL.Path != "/api/v1/entities/things/query" {
				t.Fatalf("query path %q", r.URL.Path)
			}
			var request struct {
				Filter struct {
					Op    string `json:"op"`
					Value string `json:"value"`
				} `json:"filter"`
				Fields string `json:"fields"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			if request.Filter.Op != "eq" || request.Filter.Value != names[steps-1] || request.Fields != "id,label" {
				t.Fatalf("query %#v", request)
			}
			id := steps
			encoded, _ := json.Marshal(names[steps-1])
			return response(200, `{"items":[{"id":"`+string(rune('0'+id))+`","revision":3,"data":{"label":`+string(encoded)+`}}]}`), nil
		}
		if steps != len(names)+1 || r.URL.Path != "/api/v1/entities/things/secrets/reveal" {
			t.Fatalf("reveal request %s", r.URL)
		}
		return response(200, `{"items":[{"id":"3","field":"api_key","value":"v3"},{"id":"1","field":"api_key","value":"v1"},{"id":"2","field":"api_key","value":"v2"}]}`), nil
	})
	c, err := New("https://example.test", nil, transport)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Reveal(context.Background(), "things", "api_key", "label", names)
	if err != nil {
		t.Fatal(err)
	}
	if got[names[0]] != "v1" || got[names[1]] != "v2" || got[names[2]] != "v3" {
		t.Fatalf("values %#v", got)
	}
}

func TestRevealRejectsDuplicatesMissingAmbiguousAndMismatchedAnswer(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return response(200, `{"items":[{"id":"1","revision":3,"data":{"name":"one"}},{"id":"2","revision":3,"data":{"name":"one"}}]}`), nil
		case 2:
			return response(200, `{"items":[]}`), nil
		case 3:
			return response(200, `{"items":[{"id":"1","revision":3,"data":{"name":"one"}}]}`), nil
		case 4:
			return response(200, `{"items":[{"id":"1","field":"other","value":"secret"}]}`), nil
		case 5:
			return response(200, `{"items":[{"id":"1","revision":3,"data":{"name":"one"}}]}`), nil
		default:
			return response(200, `{"items":[{"id":"1","field":"key","value":"secret"},{"id":"9","field":"key","value":"extra"}]}`), nil
		}
	})
	c, _ := New("https://example.test", nil, transport)
	if _, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one", "one"}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate error %v", err)
	}
	if _, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one"}); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("ambiguous error %v", err)
	}
	if _, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing error %v", err)
	}
	if _, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one"}); err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("wrong item error %v", err)
	}
	if _, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one"}); err == nil || !strings.Contains(err.Error(), "item count") {
		t.Fatalf("extra item error %v", err)
	}
}

func TestSetAndRedactsEchoedSecrets(t *testing.T) {
	step := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		step++
		if step == 1 {
			return response(200, `{"items":[{"id":"item/1","revision":3,"data":{"name":"alpha"}}]}`), nil
		}
		if r.URL.EscapedPath() != "/api/v1/entities/things/item%2F1/secrets/key" {
			t.Fatalf("path %q", r.URL.EscapedPath())
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if got := r.Header.Get("If-Match"); got != `"3"` {
			t.Fatalf("If-Match %q", got)
		}
		if body["value"] != "sensitive-value" {
			t.Fatalf("body %v", body)
		}
		return response(400, `{"title":"token-123 sensitive-value rejected"}`), nil
	})
	c, _ := New("https://example.test", StaticToken("token-123"), transport)
	err := c.Set(context.Background(), "things", "key", "name", "alpha", "sensitive-value")
	if err == nil || strings.Contains(err.Error(), "token-123") || strings.Contains(err.Error(), "sensitive-value") || !strings.Contains(err.Error(), "400") {
		t.Fatalf("unsafe error %v", err)
	}
}

func TestRedirectAndOversize(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{{"redirect", 302, "", "302"}, {"oversize", 200, strings.Repeat("x", int(maxResponseSize+1)), "too large"}} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) { return response(tc.status, tc.body), nil }))
			if err := c.Set(context.Background(), "things", "key", "name", "alpha", "v"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestURLRestrictions(t *testing.T) {
	for _, raw := range []string{"http://public.example", "https://u:p@example.test", "https://example.test/?x=1", "https://example.test/#f"} {
		if _, err := New(raw, nil, nil); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := New("http://127.0.0.1:8081", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ClientCredentials(Credentials{TokenURL: "http://public.example/token"}, nil); err == nil {
		t.Fatal("accepted public HTTP token URL")
	}
}

func TestClientCredentialsFormAndBasic(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Fatal("missing form content type")
		}
		want := base64.StdEncoding.EncodeToString([]byte("client+id:secret%3Apart"))
		if r.Header.Get("Authorization") != "Basic "+want {
			t.Fatalf("basic auth %q", r.Header.Get("Authorization"))
		}
		form, _ := io.ReadAll(r.Body)
		if string(form) != "audience=aud+one&grant_type=client_credentials&scope=read+write" {
			t.Fatalf("form %q", form)
		}
		return response(200, `{"access_token":"tok","token_type":"bEaReR"}`), nil
	})
	source, err := ClientCredentials(Credentials{TokenURL: "https://auth.example/token", ClientID: "client id", ClientSecret: "secret:part", Audience: "aud one", Scope: "read write"}, transport)
	if err != nil {
		t.Fatal(err)
	}
	token, err := source(context.Background())
	if err != nil || token != "tok" {
		t.Fatalf("token %q, err %v", token, err)
	}
	if again, err := source(context.Background()); err != nil || again != "tok" || calls != 1 {
		t.Fatalf("second token %q after %d requests, err %v", again, calls, err)
	}
}

func TestRevealRefusesItemsWithoutValue(t *testing.T) {
	for _, item := range []string{`{"id":"1","field":"key"}`, `{"id":"1","field":"key","value":null}`, `{"id":"1","field":"key","value":""}`} {
		c, _ := New("https://example.test", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/query") {
				return response(200, `{"items":[{"id":"1","revision":3,"data":{"name":"one"}}]}`), nil
			}
			return response(200, `{"items":[`+item+`]}`), nil
		}))
		if values, err := c.Reveal(context.Background(), "things", "key", "name", []string{"one"}); err == nil || values != nil {
			t.Errorf("%s accepted: %v", item, err)
		}
	}
}

func TestTokenErrorShowsOnlyTheErrorCode(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"invalid_client","error_description":"client:private"}`: "invalid_client",
		`{"error":"Basic Y2xpZW50OnByaXZhdGU="}`:                          "Unauthorized",
	} {
		source, err := ClientCredentials(Credentials{TokenURL: "https://idp.test/token", ClientID: "client", ClientSecret: "private"}, roundTripFunc(func(*http.Request) (*http.Response, error) { return response(401, body), nil }))
		if err != nil {
			t.Fatal(err)
		}
		_, err = source(context.Background())
		if err == nil || !strings.HasSuffix(err.Error(), ": "+want) {
			t.Errorf("error %v, want %s", err, want)
		}
	}
}

func TestServerAddressWithPrefix(t *testing.T) {
	var paths []string
	c, err := New("https://example.test/eb/", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.EscapedPath())
		return response(404, `{"title":"Not Found"}`), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Set(context.Background(), "things", "key", "name", "alpha", "v")
	if len(paths) != 1 || !strings.HasPrefix(paths[0], "/eb/api/v1/entities/things") {
		t.Fatalf("paths=%q", paths)
	}
}
