package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestRetry429AtMostFiveAttempts(t *testing.T) {
	calls := 0
	c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		r := response(429, `{"title":"busy"}`)
		r.Header.Set("Retry-After", "0")
		return r, nil
	}))
	err := c.JSON(context.Background(), http.MethodGet, []string{"thing"}, nil, nil, RequestOptions{Accepted: []int{200}, Retry429: true})
	if calls != 5 || err == nil {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestRetryStopsWhenContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		r := response(429, `{"title":"busy"}`)
		r.Header.Set("Retry-After", "30")
		return r, nil
	}))
	err := c.JSON(ctx, http.MethodGet, nil, nil, nil, RequestOptions{Accepted: []int{200}, Retry429: true})
	if calls != 1 || err != context.Canceled {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestResponseLimitCanBeSetPerRequest(t *testing.T) {
	c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) { return response(200, `12345`), nil }))
	var got int
	err := c.JSON(context.Background(), http.MethodGet, nil, nil, &got, RequestOptions{Accepted: []int{200}, ResponseLimit: 4})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("error %v", err)
	}
}

func TestErrorRedactsProblemMembersAndToken(t *testing.T) {
	c, _ := New("https://example.test", StaticToken("bearer-secret"), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(400, `{"title":"bearer-secret bad","index":"secret-value","errors":["bearer-secret","secret-value"]}`), nil
	}))
	err := c.JSON(context.Background(), http.MethodGet, nil, nil, nil, RequestOptions{Accepted: []int{200}, Redact: []string{"secret-value"}})
	var got *HTTPError
	if !errorsAs(err, &got) {
		t.Fatalf("error type %T %v", err, err)
	}
	if strings.Contains(err.Error(), "bearer-secret") || strings.Contains(err.Error(), "secret-value") || got.Index != "[redacted]" {
		t.Fatalf("unsafe error: %#v %v", got, err)
	}
	items := got.Errors.([]any)
	if items[0] != "[redacted]" || items[1] != "[redacted]" {
		t.Fatalf("members %#v", items)
	}
}

func errorsAs(err error, target any) bool { return errors.As(err, target) }

func TestRedirectAndOversize(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{{302, "", "302"}, {200, strings.Repeat("x", int(DefaultResponseLimit+1)), "too large"}} {
		c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) { return response(tc.status, tc.body), nil }))
		err := c.JSON(context.Background(), http.MethodGet, nil, nil, nil, RequestOptions{Accepted: []int{200}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("error %v", err)
		}
	}
}

func TestUseNumberKeepsExactDigits(t *testing.T) {
	c, _ := New("https://example.test", nil, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(200, `{"n":123456789012345678901234567890}`), nil
	}))
	var got map[string]any
	if err := c.JSON(context.Background(), http.MethodGet, nil, nil, &got, RequestOptions{Accepted: []int{200}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["n"].(json.Number); !ok || got["n"].(json.Number).String() != "123456789012345678901234567890" {
		t.Fatalf("number %#v", got["n"])
	}
}

func TestQueryAndTrailingContent(t *testing.T) {
	var got string
	body := `{"ok":true}`
	c, err := New("https://example.test", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.URL.String()
		return response(200, body), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	opt := RequestOptions{Accepted: []int{200}, Query: url.Values{"since": {"a+b/c="}}}
	if err := c.JSON(context.Background(), "GET", []string{"a b"}, nil, &out, opt); err != nil || got != "https://example.test/a%20b?since=a%2Bb%2Fc%3D" {
		t.Fatalf("url=%q err=%v", got, err)
	}
	body = `{"ok":true} {}`
	if err := c.JSON(context.Background(), "GET", nil, nil, &out, opt); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("trailing content: %v", err)
	}
}

func TestClientCredentialsRenewsAnExpiredToken(t *testing.T) {
	for _, tc := range []struct{ expires, want int }{{0, 1}, {3600, 1}, {1, 2}} {
		calls := 0
		source, err := ClientCredentials(Credentials{TokenURL: "https://id.example.test/token"}, roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return response(200, fmt.Sprintf(`{"access_token":"t","token_type":"Bearer","expires_in":%d}`, tc.expires)), nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			if i == 1 && tc.expires == 1 {
				time.Sleep(time.Second)
			}
			if _, err := source(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if calls != tc.want {
			t.Errorf("expires_in %d: %d requests, want %d", tc.expires, calls, tc.want)
		}
	}
}
