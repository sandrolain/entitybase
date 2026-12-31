// Package secretsclient reads and writes secret fields of a running server.
package secretsclient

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
	"strings"
	"sync"
	"time"
)

const maxResponseSize = 24 << 20 // 50 values of 64 KiB, with every byte escaped in JSON

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
var oauthError = regexp.MustCompile(`^[a-z_]{1,64}$`)

// TokenSource returns the bearer token of a request. An empty token sends none.
type TokenSource func(context.Context) (string, error)

type Credentials struct{ TokenURL, ClientID, ClientSecret, Audience, Scope string }

type Client struct {
	base  *url.URL
	token TokenSource
	http  *http.Client
}

func StaticToken(token string) TokenSource {
	return func(context.Context) (string, error) { return token, nil }
}

// ClientCredentials asks the identity provider for a token once and keeps it,
// because the commands that use it are short.
func ClientCredentials(c Credentials, transport http.RoundTripper) (TokenSource, error) {
	u, err := safeURL(c.TokenURL)
	if err != nil {
		return nil, fmt.Errorf("token URL: %w", err)
	}
	client := newHTTPClient(transport)
	var mu sync.Mutex
	var cached string
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if cached != "" {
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
		req.Header.Set("Authorization", "Basic "+basicCredentials(c.ClientID, c.ClientSecret))
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("token request: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := readBody(resp.Body)
		if err != nil {
			return "", fmt.Errorf("token response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			// Only the standard error code: the rest may repeat the request.
			var data struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(body, &data) != nil || !oauthError.MatchString(data.Error) {
				data.Error = http.StatusText(resp.StatusCode)
			}
			return "", fmt.Errorf("token request failed (%d): %s", resp.StatusCode, data.Error)
		}
		var data struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
		}
		if err := json.Unmarshal(body, &data); err != nil {
			return "", errors.New("token response: invalid JSON")
		}
		if data.AccessToken == "" || !strings.EqualFold(data.TokenType, "Bearer") {
			return "", errors.New("token response: expected a Bearer access token")
		}
		cached = data.AccessToken
		return cached, nil
	}, nil
}

func basicCredentials(id, secret string) string {
	return base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(id) + ":" + url.QueryEscape(secret)))
}

func New(server string, token TokenSource, transport http.RoundTripper) (*Client, error) {
	u, err := safeURL(server)
	if err != nil {
		return nil, err
	}
	return &Client{base: u, token: token, http: newHTTPClient(transport)}, nil
}

func newHTTPClient(transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func safeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || u.Opaque != "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname()))) {
		return nil, errors.New("URL must use HTTPS except on loopback and contain no user info, query, or fragment")
	}
	return u, nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// Reveal returns the secret of the record with each name, or none on any error.
func (c *Client) Reveal(ctx context.Context, entity, field, nameField string, names []string) (map[string]string, error) {
	if err := validateNames(entity, field, nameField); err != nil {
		return nil, err
	}
	if len(names) < 1 || len(names) > 50 {
		return nil, errors.New("reveal requires 1 to 50 distinct names")
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			return nil, fmt.Errorf("duplicate name %q", name)
		}
		seen[name] = true
	}
	ids, err := c.find(ctx, entity, nameField, names)
	if err != nil {
		return nil, err
	}
	items := make([]secretItem, len(names))
	for i, name := range names {
		id := ids[name].id
		if id == "" {
			return nil, fmt.Errorf("name %q was not found", name)
		}
		items[i] = secretItem{ID: id, Field: field}
	}
	var result struct {
		Items []secretValue `json:"items"`
	}
	if err := c.request(ctx, http.MethodPost, c.path(entity, "secrets", "reveal"), map[string]any{"items": items}, &result, "reveal", ""); err != nil {
		return nil, err
	}
	if len(result.Items) != len(items) {
		return nil, errors.New("reveal response: item count does not match request")
	}
	out := make(map[string]string, len(items))
	for _, got := range result.Items {
		key := got.ID + "\x00" + got.Field
		if !containsSecretItem(items, got.ID, got.Field) {
			return nil, errors.New("reveal response: unexpected item")
		}
		if _, ok := out[key]; ok {
			return nil, errors.New("reveal response: duplicate item")
		}
		if len(got.Sealed) != 0 {
			return nil, errors.New("sealed secret requires --identity and --writers")
		}
		if got.Value == nil || *got.Value == "" {
			return nil, errors.New("reveal response: item without a value")
		}
		out[key] = *got.Value
	}
	values := make(map[string]string, len(names))
	for i, name := range names {
		key := items[i].ID + "\x00" + field
		value, ok := out[key]
		if !ok {
			return nil, fmt.Errorf("reveal response: missing item for name %q", name)
		}
		values[name] = value
	}
	return values, nil
}

// Set replaces the secret of the only record with the given name.
func (c *Client) Set(ctx context.Context, entity, field, nameField, name, value string) error {
	if err := validateNames(entity, field, nameField); err != nil {
		return err
	}
	ids, err := c.find(ctx, entity, nameField, []string{name})
	if err != nil {
		return err
	}
	record := ids[name]
	if record.id == "" {
		return fmt.Errorf("name %q was not found", name)
	}
	return c.request(ctx, http.MethodPut, c.path(entity, record.id, "secrets", field), map[string]string{"value": value}, nil, "set", record.etag, value)
}

func (c *Client) SetRecord(ctx context.Context, entity, field string, record FieldRecord, value string) error {
	return c.request(ctx, http.MethodPut, c.path(entity, record.ID, "secrets", field), map[string]string{"value": value}, nil, "set", record.ETag, value)
}

func validateNames(names ...string) error {
	for _, name := range names {
		if !validName.MatchString(name) {
			return fmt.Errorf("invalid name %q", name)
		}
	}
	return nil
}

type secretItem struct {
	ID    string `json:"id"`
	Field string `json:"field"`
}
type secretValue struct {
	ID     string          `json:"id"`
	Field  string          `json:"field"`
	Value  *string         `json:"value"`
	Sealed json.RawMessage `json:"sealed"`
}

type FieldInfo struct {
	Field      string   `json:"field"`
	Set        bool     `json:"set"`
	Mode       string   `json:"mode"`
	StoredMode string   `json:"stored_mode"`
	Recovery   string   `json:"recovery"`
	Recipients []string `json:"recipients"`
}

type SealedValue struct {
	ID     string          `json:"id"`
	Field  string          `json:"field"`
	Sealed json.RawMessage `json:"sealed"`
	Tenant string          `json:"tenant"`
	Value  *string         `json:"value"`
}

type FieldRecord struct {
	ID     string
	ETag   string
	Tenant string
	Info   FieldInfo
}

func (c *Client) fields(ctx context.Context, entity, id string) ([]FieldInfo, string, error) {
	var result struct {
		Items  []FieldInfo `json:"items"`
		Tenant string      `json:"tenant"`
	}
	if err := c.request(ctx, http.MethodGet, c.path(entity, id, "secrets"), nil, &result, "secrets", ""); err != nil {
		return nil, "", err
	}
	return result.Items, result.Tenant, nil
}

func (c *Client) FieldForName(ctx context.Context, entity, nameField, name, field string) (FieldRecord, error) {
	ids, err := c.find(ctx, entity, nameField, []string{name})
	if err != nil {
		return FieldRecord{}, err
	}
	rec := ids[name]
	if rec.id == "" {
		return FieldRecord{}, fmt.Errorf("name %q was not found", name)
	}
	fields, tenant, err := c.fields(ctx, entity, rec.id)
	if err != nil {
		return FieldRecord{}, err
	}
	for _, info := range fields {
		if info.Field == field {
			return FieldRecord{ID: rec.id, ETag: rec.etag, Tenant: tenant, Info: info}, nil
		}
	}
	return FieldRecord{}, errors.New("secret field was not found")
}

func (c *Client) RevealSealed(ctx context.Context, entity, field, nameField string, names []string) (map[string]SealedValue, error) {
	if err := validateNames(entity, field, nameField); err != nil {
		return nil, err
	}
	ids, err := c.find(ctx, entity, nameField, names)
	if err != nil {
		return nil, err
	}
	items := make([]secretItem, len(names))
	byID := make(map[string]string, len(names))
	for i, name := range names {
		rec := ids[name]
		if rec.id == "" {
			return nil, fmt.Errorf("name %q was not found", name)
		}
		items[i] = secretItem{rec.id, field}
		byID[rec.id] = name
	}
	var result struct {
		Items []SealedValue `json:"items"`
	}
	if err := c.request(ctx, http.MethodPost, c.path(entity, "secrets", "reveal"), map[string]any{"items": items}, &result, "reveal", ""); err != nil {
		return nil, err
	}
	if len(result.Items) != len(items) {
		return nil, errors.New("reveal response: item count does not match request")
	}
	out := make(map[string]SealedValue, len(items))
	seen := map[string]bool{}
	for _, item := range result.Items {
		name, ok := byID[item.ID]
		if ok && item.Field == field && len(item.Sealed) == 0 && item.Value != nil {
			return nil, errors.New("plain secret cannot be opened with --identity")
		}
		if !ok || item.Field != field || item.Value != nil || seen[item.ID] {
			return nil, errors.New("reveal response: invalid item")
		}
		if len(item.Sealed) == 0 {
			return nil, errors.New("plain secret cannot be opened with --identity")
		}
		seen[item.ID] = true
		out[name] = item
	}
	return out, nil
}

func (c *Client) SetSealed(ctx context.Context, entity, field string, record FieldRecord, sealed json.RawMessage) error {
	return c.request(ctx, http.MethodPut, c.path(entity, record.ID, "secrets", field), map[string]any{"sealed": json.RawMessage(sealed)}, nil, "set", record.ETag)
}

type foundRecord struct{ id, etag string }

func (c *Client) find(ctx context.Context, entity, nameField string, names []string) (map[string]foundRecord, error) {
	out := make(map[string]foundRecord, len(names))
	for _, name := range names {
		body := map[string]any{"filter": map[string]any{"field": nameField, "op": "eq", "value": name}, "fields": "id," + nameField, "limit": 2}
		var result struct {
			Items []struct {
				ID       string                     `json:"id"`
				Revision int                        `json:"revision"`
				Data     map[string]json.RawMessage `json:"data"`
			} `json:"items"`
		}
		if err := c.request(ctx, http.MethodPost, c.path(entity, "query"), body, &result, "query", ""); err != nil {
			return nil, err
		}
		if len(result.Items) > 1 {
			return nil, fmt.Errorf("name %q matches more than one record", name)
		}
		if len(result.Items) == 1 {
			var gotName string
			if result.Items[0].ID == "" || result.Items[0].Revision < 1 || json.Unmarshal(result.Items[0].Data[nameField], &gotName) != nil || gotName != name {
				return nil, errors.New("query response: missing or mismatched id, revision or name field")
			}
			out[name] = foundRecord{result.Items[0].ID, fmt.Sprintf(`"%d"`, result.Items[0].Revision)}
		}
	}
	return out, nil
}

func (c *Client) path(parts ...string) string {
	u := *c.base
	rawPath := strings.TrimRight(u.EscapedPath(), "/") + "/api/v1/entities"
	for _, part := range parts {
		rawPath += "/" + url.PathEscape(part)
	}
	decoded, err := url.PathUnescape(rawPath)
	if err != nil {
		return ""
	}
	u.Path, u.RawPath = decoded, rawPath
	return u.String()
}

func (c *Client) request(ctx context.Context, method, target string, body any, out any, operation, ifMatch string, redact ...string) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: %w", operation, err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		// The record may have been renamed after the search.
		req.Header.Set("If-Match", ifMatch)
	}
	if c.token != nil {
		token, err := c.token(ctx)
		if err != nil {
			return fmt.Errorf("%s: %w", operation, err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			redact = append(redact, token)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s request: %w", operation, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBody(resp.Body)
	if err != nil {
		return fmt.Errorf("%s response: %w", operation, err)
	}
	wantStatus := http.StatusOK
	if method == http.MethodPut {
		wantStatus = http.StatusNoContent
	}
	if resp.StatusCode != wantStatus {
		return httpError(operation, resp, data, redact...)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("%s response: invalid JSON", operation)
		}
	}
	return nil
}

func readBody(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxResponseSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseSize {
		return nil, errors.New("response is too large")
	}
	return data, nil
}

func httpError(operation string, resp *http.Response, data []byte, secrets ...string) error {
	var p struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(data, &p)
	if operation == "reveal" {
		p.Title = ""
	}
	for _, secret := range secrets {
		if secret != "" {
			p.Title = strings.ReplaceAll(p.Title, secret, "[redacted]")
		}
	}
	if p.Title == "" {
		return fmt.Errorf("%s failed (%d %s)", operation, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return fmt.Errorf("%s failed (%d %s): %s", operation, resp.StatusCode, http.StatusText(resp.StatusCode), p.Title)
}

func containsSecretItem(items []secretItem, id, field string) bool {
	for _, item := range items {
		if item.ID == id && item.Field == field {
			return true
		}
	}
	return false
}
