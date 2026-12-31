// Package secretsclient reads and writes secret fields of a running server.
package secretsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/sandrolain/entitybase/internal/apiclient"
)

const maxResponseSize = apiclient.DefaultResponseLimit

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type (
	TokenSource = apiclient.TokenSource
	Credentials = apiclient.Credentials
)

type Client struct{ api *apiclient.Client }

func StaticToken(token string) TokenSource { return apiclient.StaticToken(token) }

func ClientCredentials(c Credentials, transport http.RoundTripper) (TokenSource, error) {
	return apiclient.ClientCredentials(c, transport)
}

func New(server string, token TokenSource, transport http.RoundTripper) (*Client, error) {
	api, err := apiclient.New(server, token, transport)
	if err != nil {
		return nil, err
	}
	return &Client{api: api}, nil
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

func (c *Client) path(parts ...string) []string {
	return append([]string{"api", "v1", "entities"}, parts...)
}

func (c *Client) request(ctx context.Context, method string, target []string, body any, out any, operation, ifMatch string, redact ...string) error {
	headers := make(http.Header)
	if ifMatch != "" {
		// The record may have been renamed after the search.
		headers.Set("If-Match", ifMatch)
	}
	accepted := []int{http.StatusOK}
	if method == http.MethodPut {
		accepted = []int{http.StatusNoContent}
	}
	err := c.api.JSON(ctx, method, target, body, out, apiclient.RequestOptions{Accepted: accepted, Headers: headers, Redact: redact})
	if err == nil {
		return nil
	}
	var he *apiclient.HTTPError
	if errors.As(err, &he) {
		title := he.Title
		if operation == "reveal" {
			title = ""
		}
		if title == "" {
			return fmt.Errorf("%s failed (%d %s)", operation, he.StatusCode, http.StatusText(he.StatusCode))
		}
		return fmt.Errorf("%s failed (%d %s): %s", operation, he.StatusCode, http.StatusText(he.StatusCode), title)
	}
	if errors.Is(err, apiclient.ErrInvalidJSON) {
		return fmt.Errorf("%s response: invalid JSON", operation)
	}
	if errors.Is(err, apiclient.ErrTooLarge) {
		return fmt.Errorf("%s response: %w", operation, err)
	}
	return fmt.Errorf("%s request: %w", operation, err)
}

func containsSecretItem(items []secretItem, id, field string) bool {
	for _, item := range items {
		if item.ID == id && item.Field == field {
			return true
		}
	}
	return false
}
