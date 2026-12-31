// Package apiclient provides a small authenticated JSON HTTP client.
package apiclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DefaultResponseLimit fits 50 secrets of 64 KiB, with every byte escaped in JSON.
const DefaultResponseLimit int64 = 24 << 20

var oauthError = regexp.MustCompile(`^[a-z_]{1,64}$`)

// TokenSource returns the bearer token of a request. An empty token sends none.
type TokenSource func(context.Context) (string, error)

type Credentials struct{ TokenURL, ClientID, ClientSecret, Audience, Scope string }

func StaticToken(token string) TokenSource {
	return func(context.Context) (string, error) { return token, nil }
}

// ClientCredentials asks the identity provider for a token and keeps it until
// shortly before it expires.
func ClientCredentials(c Credentials, transport http.RoundTripper) (TokenSource, error) {
	u, err := SafeURL(c.TokenURL)
	if err != nil {
		return nil, fmt.Errorf("token URL: %w", err)
	}
	client := HTTPClient(transport)
	var mu sync.Mutex
	var cached string
	var expires time.Time
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if cached != "" && (expires.IsZero() || time.Now().Before(expires)) {
			return cached, nil
		}
		form := url.Values{"grant_type": {"client_credentials"}}
		if c.Audience != "" {
			form.Set("audience", c.Audience)
		}
		if c.Scope != "" {
			form.Set("scope", c.Scope)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
		if err != nil {
			return "", fmt.Errorf("token request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// OAuth asks to form-encode both parts first, unlike SetBasicAuth.
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(c.ClientID)+":"+url.QueryEscape(c.ClientSecret))))
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("token request: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := ReadBody(resp.Body, 0)
		if err != nil {
			return "", fmt.Errorf("token response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			var p struct {
				Error string `json:"error"`
			}
			// Only the standard error code: the rest may repeat the request.
			if json.Unmarshal(data, &p) != nil || !oauthError.MatchString(p.Error) {
				p.Error = http.StatusText(resp.StatusCode)
			}
			return "", fmt.Errorf("token request failed (%d): %s", resp.StatusCode, p.Error)
		}
		var p struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
			ExpiresIn   int64  `json:"expires_in"`
		}
		if json.Unmarshal(data, &p) != nil {
			return "", errors.New("token response: invalid JSON")
		}
		if p.AccessToken == "" || !strings.EqualFold(p.TokenType, "Bearer") {
			return "", errors.New("token response: expected a Bearer access token")
		}
		cached, expires = p.AccessToken, time.Time{}
		if p.ExpiresIn > 0 {
			expires = time.Now().Add(time.Duration(min(p.ExpiresIn, 1<<31)) * time.Second * 9 / 10)
		}
		return cached, nil
	}, nil
}

// SafeURL accepts HTTPS, or HTTP on loopback, so that a token never travels in clear.
func SafeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || u.Opaque != "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname()))) {
		return nil, errors.New("URL must use HTTPS except on loopback and contain no user info, query, or fragment")
	}
	return u, nil
}
func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// HTTPClient never follows redirects: they could take the token elsewhere.
func HTTPClient(transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type Client struct {
	base          *url.URL
	token         TokenSource
	http          *http.Client
	ResponseLimit int64
	Retry429      bool
}

func New(base string, token TokenSource, transport http.RoundTripper) (*Client, error) {
	u, err := SafeURL(base)
	if err != nil {
		return nil, err
	}
	return &Client{base: u, token: token, http: HTTPClient(transport)}, nil
}

// URL adds escaped path parts to the base address.
func (c *Client) URL(parts ...string) string {
	u := *c.base
	raw := strings.TrimRight(u.EscapedPath(), "/")
	for _, part := range parts {
		raw += "/" + url.PathEscape(part)
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}
	u.Path, u.RawPath = decoded, raw
	return u.String()
}

var (
	ErrInvalidJSON = errors.New("response: invalid JSON")
	ErrTooLarge    = errors.New("response is too large")
)

// HTTPError is a refused request, without the redacted values.
type HTTPError struct {
	StatusCode int
	Title      string
	Index      any
	Errors     any
}

func (e *HTTPError) Error() string {
	title := e.Title
	if title == "" {
		title = http.StatusText(e.StatusCode)
	}
	return fmt.Sprintf("request failed (%d %s): %s", e.StatusCode, http.StatusText(e.StatusCode), title)
}

type RequestOptions struct {
	Accepted []int
	Query    url.Values
	Headers  http.Header
	// Redact lists values to hide in errors, besides the token.
	Redact        []string
	ResponseLimit int64
	Retry429      bool
}

// JSON sends one request. Numbers decoded into any keep their digits.
func (c *Client) JSON(ctx context.Context, method string, parts []string, body, out any, opt RequestOptions) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	limit := opt.ResponseLimit
	if limit <= 0 {
		limit = c.ResponseLimit
	}
	if limit <= 0 {
		limit = DefaultResponseLimit
	}
	target := c.URL(parts...)
	if len(opt.Query) > 0 {
		target += "?" + opt.Query.Encode()
	}
	for attempt := 0; ; attempt++ {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, vals := range opt.Headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		redact := append([]string(nil), opt.Redact...)
		if c.token != nil {
			tok, e := c.token(ctx)
			if e != nil {
				return e
			}
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
				redact = append(redact, tok)
			}
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		respData, readErr := ReadBody(resp.Body, limit)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusTooManyRequests && (opt.Retry429 || c.Retry429) && attempt < 4 {
			seconds, e := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
			if e == nil && seconds >= 0 {
				if seconds > 30 {
					seconds = 30
				}
				t := time.NewTimer(time.Duration(seconds) * time.Second)
				select {
				case <-ctx.Done():
					t.Stop()
					return ctx.Err()
				case <-t.C:
				}
				continue
			}
		}
		accepted := false
		for _, code := range opt.Accepted {
			if code == resp.StatusCode {
				accepted = true
				break
			}
		}
		if !accepted {
			return parseHTTPError(resp.StatusCode, respData, redact)
		}
		if out != nil {
			dec := json.NewDecoder(bytes.NewReader(respData))
			dec.UseNumber()
			if dec.Decode(out) != nil || dec.Decode(&struct{}{}) != io.EOF {
				return ErrInvalidJSON
			}
		}
		return nil
	}
}

func ReadBody(body io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = DefaultResponseLimit
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}
func parseHTTPError(status int, data []byte, redact []string) error {
	var p struct {
		Title  string `json:"title"`
		Index  any    `json:"index"`
		Errors any    `json:"errors"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	_ = dec.Decode(&p)
	clean := func(s string) string {
		for _, v := range redact {
			if v != "" {
				s = strings.ReplaceAll(s, v, "[redacted]")
			}
		}
		// Errors end in a terminal.
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, s)
	}
	p.Title = clean(p.Title)
	p.Index = scrub(p.Index, clean)
	p.Errors = scrub(p.Errors, clean)
	if p.Title != "" {
		return &HTTPError{StatusCode: status, Title: p.Title, Index: p.Index, Errors: p.Errors}
	}
	return &HTTPError{StatusCode: status, Index: p.Index, Errors: p.Errors}
}

func scrub(v any, clean func(string) string) any {
	switch x := v.(type) {
	case string:
		return clean(x)
	case []any:
		for i := range x {
			x[i] = scrub(x[i], clean)
		}
		return x
	case map[string]any:
		for k, value := range x {
			x[k] = scrub(value, clean)
		}
		return x
	default:
		return v
	}
}
