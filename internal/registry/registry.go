package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

const maxDefinitionSize = 256 << 10

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type Definition struct {
	Name     string          `json:"name"`
	Schema   json.RawMessage `json:"schema"`
	Defaults map[string]any  `json:"defaults,omitempty"`
	Indexes  []string        `json:"indexes,omitempty"`
	Query    Query           `json:"query,omitempty"`
}
type Query struct {
	Unindexed bool `json:"unindexed,omitempty"`
}
type FieldInfo struct {
	Kind              string
	Indexed, ReadOnly bool
}
type Violation struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}
type Entity struct {
	Definition
	hash   string
	schema *jsonschema.Schema
	fields map[string]FieldInfo
}

func Parse(data []byte) (*Entity, error) {
	if len(data) > maxDefinitionSize {
		return nil, fmt.Errorf("definition exceeds 256 KiB")
	}
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("definition must be an object")
	}
	if err := ensureEOF(dec); err != nil {
		return nil, err
	}
	for k := range raw {
		switch k {
		case "rules", "relations", "tests", "files", "webhooks":
			return nil, fmt.Errorf("%s is not supported yet", k)
		case "name", "schema", "defaults", "indexes", "query":
		default:
			return nil, fmt.Errorf("unknown field %q", k)
		}
	}
	var d Definition
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	strict.UseNumber()
	if err := strict.Decode(&d); err != nil {
		return nil, err
	}
	if !validName.MatchString(d.Name) || d.Name == "schema" || d.Name == "system" || d.Name == "admin" {
		return nil, fmt.Errorf("invalid or reserved entity name")
	}
	if len(d.Schema) == 0 {
		return nil, fmt.Errorf("schema is required")
	}
	if err := checkDepth(data, 32); err != nil {
		return nil, err
	}
	var schObj map[string]json.RawMessage
	if err := json.Unmarshal(d.Schema, &schObj); err != nil {
		return nil, err
	}
	var typ string
	_ = json.Unmarshal(schObj["type"], &typ)
	if typ != "object" || len(schObj["properties"]) == 0 {
		return nil, fmt.Errorf("schema must be an object schema with properties")
	}
	if err := checkSchemaComplexity(d.Schema); err != nil {
		return nil, err
	}
	if err := rejectExternalRefs(d.Schema); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(rejectLoader{})
	resource, err := jsonschema.UnmarshalJSON(bytes.NewReader(d.Schema))
	if err != nil {
		return nil, err
	}
	if err := c.AddResource("entity.json", resource); err != nil {
		return nil, err
	}
	compiled, err := c.Compile("entity.json")
	if err != nil {
		return nil, fmt.Errorf("invalid schema: %w", err)
	}
	var props map[string]json.RawMessage
	_ = json.Unmarshal(schObj["properties"], &props)
	fields := map[string]FieldInfo{}
	reserved := map[string]bool{"id": true, "tenant_id": true, "invalid_since": true, "revision": true, "schema_version": true, "created_at": true, "updated_at": true}
	for n, p := range props {
		if !validName.MatchString(n) || reserved[n] {
			return nil, fmt.Errorf("invalid or reserved field name %q", n)
		}
		var pmap map[string]any
		_ = json.Unmarshal(p, &pmap)
		kind, _ := pmap["type"].(string)
		if types, ok := pmap["type"].([]any); ok {
			for _, v := range types {
				if v != "null" {
					kind, _ = v.(string)
					break
				}
			}
		}
		if kind == "" {
			if en, ok := pmap["enum"].([]any); ok && len(en) > 0 {
				switch en[0].(type) {
				case string:
					kind = "string"
				case json.Number, float64:
					kind = "number"
				case bool:
					kind = "boolean"
				}
			}
		}
		fields[n] = FieldInfo{Kind: kind, ReadOnly: pmap["readOnly"] == true}
	}
	indexed := map[string]bool{}
	for _, n := range d.Indexes {
		if indexed[n] {
			return nil, fmt.Errorf("duplicate index %q", n)
		}
		indexed[n] = true
		_, ok := fields[n]
		if !ok {
			return nil, fmt.Errorf("index field %q does not exist", n)
		}
		if !scalarIndex(d.Schema, n) {
			return nil, fmt.Errorf("index field %q must be scalar", n)
		}
		f := fields[n]
		f.Indexed = true
		fields[n] = f
	}
	for n, v := range d.Defaults {
		_, ok := fields[n]
		if !ok {
			return nil, fmt.Errorf("default field %q does not exist", n)
		}
		if s, ok := v.(string); ok && strings.HasPrefix(s, "$auth.") {
			return nil, fmt.Errorf("auth defaults are not supported yet")
		}
		prop := compiled.Properties[n]
		if prop != nil {
			if err := prop.Validate(v); err != nil {
				return nil, fmt.Errorf("invalid default for %q: %w", n, err)
			}
		}
	}
	var document any
	canonicalDecoder := json.NewDecoder(bytes.NewReader(data))
	canonicalDecoder.UseNumber()
	if err := canonicalDecoder.Decode(&document); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	return &Entity{Definition: d, hash: hex.EncodeToString(sum[:]), schema: compiled, fields: fields}, nil
}

type rejectLoader struct{}

func (rejectLoader) Load(string) (any, error) {
	return nil, fmt.Errorf("external schema references are not allowed")
}
func ensureEOF(d *json.Decoder) error {
	var x any
	err := d.Decode(&x)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	if err == nil {
		return fmt.Errorf("trailing data after definition")
	}
	return nil
}
func checkDepth(b []byte, max int) error {
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return err
	}
	var walk func(any, int) error
	walk = func(x any, n int) error {
		if n > max {
			return fmt.Errorf("JSON depth exceeds %d", max)
		}
		switch y := x.(type) {
		case map[string]any:
			for _, z := range y {
				if e := walk(z, n+1); e != nil {
					return e
				}
			}
		case []any:
			for _, z := range y {
				if e := walk(z, n+1); e != nil {
					return e
				}
			}
		}
		return nil
	}
	return walk(v, 1)
}
func rejectExternalRefs(b []byte) error {
	var v any
	_ = json.Unmarshal(b, &v)
	var walk func(any) error
	walk = func(x any) error {
		switch y := x.(type) {
		case map[string]any:
			for k, z := range y {
				if k == "$ref" || k == "$dynamicRef" || k == "$recursiveRef" {
					s, _ := z.(string)
					if !strings.HasPrefix(s, "#") {
						return fmt.Errorf("external schema references are not allowed")
					}
				}
				if e := walk(z); e != nil {
					return e
				}
			}
		case []any:
			for _, z := range y {
				if e := walk(z); e != nil {
					return e
				}
			}
		}
		return nil
	}
	return walk(v)
}
func scalarIndex(b []byte, n string) bool {
	var root map[string]any
	_ = json.Unmarshal(b, &root)
	props, _ := root["properties"].(map[string]any)
	p, _ := props[n].(map[string]any)
	t, _ := p["type"].(string)
	if types, ok := p["type"].([]any); ok {
		for _, v := range types {
			if v != "null" {
				if t != "" {
					return false
				}
				t, _ = v.(string)
				if t == "" {
					return false
				}
			}
		}
	}
	if t == "string" || t == "number" || t == "integer" || t == "boolean" {
		return true
	}
	en, ok := p["enum"].([]any)
	if !ok {
		return false
	}
	for _, v := range en {
		switch v.(type) {
		case string, json.Number, float64, bool:
		default:
			return false
		}
	}
	return true
}
func (e *Entity) Hash() string                        { return e.hash }
func (e *Entity) Field(name string) (FieldInfo, bool) { f, ok := e.fields[name]; return f, ok }
func (e *Entity) ResolveField(name string) (query.Kind, bool, bool) {
	f, declared := e.fields[name]
	scalar := f.Kind == "string" || f.Kind == "number" || f.Kind == "integer" || f.Kind == "boolean"
	return query.Kind(f.Kind), scalar && (f.Indexed || e.Query.Unindexed), declared && scalar
}
func (e *Entity) Validate(doc map[string]any) []Violation {
	err := e.schema.Validate(doc)
	if err == nil {
		return nil
	}
	var validationErr *jsonschema.ValidationError
	if !errors.As(err, &validationErr) {
		return []Violation{{Message: err.Error()}}
	}
	var out []Violation
	printer := message.NewPrinter(language.English)
	var walk func(*jsonschema.ValidationError)
	walk = func(v *jsonschema.ValidationError) {
		if len(v.Causes) > 0 {
			for _, cause := range v.Causes {
				walk(cause)
			}
			return
		}
		path := ""
		for _, part := range v.InstanceLocation {
			path += "/" + strings.ReplaceAll(strings.ReplaceAll(part, "~", "~0"), "/", "~1")
		}
		add := func(name, msg string) {
			out = append(out, Violation{Path: path + "/" + strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1"), Message: msg})
		}
		switch k := v.ErrorKind.(type) {
		case *kind.Required:
			for _, name := range k.Missing {
				add(name, "missing required property")
			}
		case *kind.AdditionalProperties:
			for _, name := range k.Properties {
				add(name, "additional property not allowed")
			}
		default:
			out = append(out, Violation{Path: path, Message: v.ErrorKind.LocalizedString(printer)})
		}
	}
	walk(validationErr)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path == out[j].Path {
			return out[i].Message < out[j].Message
		}
		return out[i].Path < out[j].Path
	})
	unique := out[:0]
	for _, v := range out {
		if len(unique) == 0 || unique[len(unique)-1] != v {
			unique = append(unique, v)
		}
	}
	out = unique
	return out
}
func (e *Entity) PrepareCreate(input map[string]any) (map[string]any, []Violation) {
	out := map[string]any{}
	for k, v := range input {
		if f, ok := e.fields[k]; ok && f.ReadOnly {
			return nil, []Violation{{Path: "/" + k, Message: "field is read-only"}}
		}
		out[k] = v
	}
	for k, v := range e.Defaults {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out, e.Validate(out)
}
func (e *Entity) CheckPatch(patch map[string]any) []Violation {
	var out []Violation
	for k := range patch {
		if f, ok := e.fields[k]; ok && f.ReadOnly {
			out = append(out, Violation{Path: "/" + k, Message: "field is read-only"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
