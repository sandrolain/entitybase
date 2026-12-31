package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/sandrolain/entitybase/internal/document"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

const maxDefinitionSize = 256 << 10

// schemaURL names the schema in error messages. It is absolute, because a
// relative name would be completed with the working directory of the server.
const schemaURL = "entitybase:///schema"

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type Definition struct {
	Name      string                 `json:"name"`
	Schema    json.RawMessage        `json:"schema"`
	Defaults  map[string]any         `json:"defaults,omitempty"`
	Indexes   []Index                `json:"indexes,omitempty"`
	Search    []string               `json:"search,omitempty"`
	Relations map[string]Relation    `json:"relations,omitempty"`
	Unique    [][]string             `json:"unique,omitempty"`
	Query     Query                  `json:"query,omitempty"`
	Rules     Rules                  `json:"rules,omitempty"`
	Trash     *Trash                 `json:"trash,omitempty"`
	Files     map[string]FileField   `json:"files,omitempty"`
	Secrets   map[string]SecretField `json:"secrets,omitempty"`
	Webhooks  []Webhook              `json:"webhooks,omitempty"`
	Tests     []RuleTest             `json:"tests,omitempty"`
	Display   *Display               `json:"display,omitempty"`
}

type Display struct {
	Label   *string  `json:"label,omitempty"`
	Title   string   `json:"title,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Order   []string `json:"order,omitempty"`
}

func (d *Display) UnmarshalJSON(data []byte) error {
	if strings.TrimSpace(string(data)) == "null" {
		return fmt.Errorf("display must be a non-empty object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || len(fields) == 0 {
		return fmt.Errorf("display must be a non-empty object")
	}
	type display Display
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*display)(d))
}

type Relation struct {
	Entity   string `json:"entity"`
	Kind     string `json:"kind"`
	OnDelete string `json:"onDelete,omitempty"`
}

// Index accepts either a single field name or a compound field list.
type Index struct {
	Fields []string
	Array  bool
	// Fold marks a case insensitive index on a single string field.
	Fold bool
}

func (i *Index) UnmarshalJSON(b []byte) error {
	var one string
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		*i = Index{Fields: []string{one}}
		return nil
	}
	if len(b) > 0 && b[0] == '{' {
		var object struct {
			Fields []string `json:"fields"`
			Fold   bool     `json:"fold"`
		}
		decoder := json.NewDecoder(bytes.NewReader(b))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&object); err != nil {
			return err
		}
		*i = Index{Fields: object.Fields, Array: len(object.Fields) > 1, Fold: object.Fold}
		return nil
	}
	i.Array = true
	return json.Unmarshal(b, &i.Fields)
}

type RuleTest struct {
	Name         string                    `json:"name,omitempty"`
	As           *TestIdentity             `json:"as"`
	Record       map[string]any            `json:"record"`
	Related      map[string]map[string]any `json:"related,omitempty"`
	RecordTenant *string                   `json:"record_tenant,omitempty"`
	Changes      map[string]any            `json:"changes,omitempty"`
	Expect       TestExpectation           `json:"expect"`
}
type TestIdentity struct {
	Subject string   `json:"sub"`
	Roles   []string `json:"roles,omitempty"`
	Tenant  string   `json:"tenant,omitempty"`
}
type TestExpectation struct {
	Read    *bool `json:"read,omitempty"`
	Create  *bool `json:"create,omitempty"`
	Update  *bool `json:"update,omitempty"`
	Delete  *bool `json:"delete,omitempty"`
	Restore *bool `json:"restore,omitempty"`
	Reveal  *bool `json:"reveal,omitempty"`
}
type Rules struct {
	Read    *string         `json:"read,omitempty"`
	Create  *string         `json:"create,omitempty"`
	Update  *string         `json:"update,omitempty"`
	Delete  *string         `json:"delete,omitempty"`
	Restore json.RawMessage `json:"restore,omitempty"`
	Reveal  *string         `json:"reveal,omitempty"`
}
type Query struct {
	Unindexed bool `json:"unindexed,omitempty"`
}
type FieldInfo struct {
	Kind              string
	ItemsKind         string
	Indexed, ReadOnly bool
	Folded            bool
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
	rules  map[string]*query.Rule
	public map[string]bool
}

func Parse(data []byte) (*Entity, error) {
	if len(data) > maxDefinitionSize {
		return nil, fmt.Errorf("definition exceeds 256 KiB")
	}
	if err := rejectDuplicateKeys(data); err != nil {
		return nil, err
	}
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("definition must be an object")
	}
	if displayRaw, ok := raw["display"]; ok {
		var displayFields map[string]json.RawMessage
		if err := json.Unmarshal(displayRaw, &displayFields); err != nil || len(displayFields) == 0 {
			return nil, fmt.Errorf("display must be a non-empty object")
		}
	}
	if err := ensureEOF(dec); err != nil {
		return nil, err
	}
	for k := range raw {
		switch k {
		case "name", "schema", "defaults", "indexes", "search", "relations", "unique", "query", "rules", "tests", "trash", "files", "secrets", "webhooks", "display":
		default:
			return nil, fmt.Errorf("unknown field %q", k)
		}
	}
	if testsRaw, ok := raw["tests"]; ok {
		var tests []map[string]json.RawMessage
		if err := json.Unmarshal(testsRaw, &tests); err != nil {
			return nil, fmt.Errorf("tests must be an array: %w", err)
		}
		for i, test := range tests {
			if test == nil {
				return nil, fmt.Errorf("tests[%d] must be an object", i)
			}
			for _, required := range []string{"as", "record", "expect"} {
				if _, ok := test[required]; !ok {
					return nil, fmt.Errorf("tests[%d].%s is required", i, required)
				}
			}
		}
	}
	var d Definition
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	strict.UseNumber()
	if err := strict.Decode(&d); err != nil {
		return nil, err
	}
	if _, present := raw["trash"]; present && d.Trash == nil {
		return nil, fmt.Errorf("trash must be an object")
	}
	if _, present := raw["files"]; present && d.Files == nil {
		return nil, fmt.Errorf("files must be an object")
	}
	if _, present := raw["secrets"]; present && d.Secrets == nil {
		return nil, fmt.Errorf("secrets must be an object")
	}
	if _, present := raw["webhooks"]; present && d.Webhooks == nil {
		return nil, fmt.Errorf("webhooks must be an array")
	}
	if !validName.MatchString(d.Name) || d.Name == "schema" || d.Name == "system" || d.Name == "admin" {
		return nil, fmt.Errorf("invalid or reserved entity name")
	}
	if len(d.Schema) == 0 {
		return nil, fmt.Errorf("schema is required")
	}
	for field, relation := range d.Relations {
		if !validName.MatchString(field) {
			return nil, fmt.Errorf("invalid relation field %q", field)
		}
		if !validName.MatchString(relation.Entity) {
			return nil, fmt.Errorf("invalid relation entity %q", relation.Entity)
		}
		if relation.Kind != "one" && relation.Kind != "many" {
			return nil, fmt.Errorf("relation %q kind must be one or many", field)
		}
		if relation.OnDelete == "" {
			relation.OnDelete = "restrict"
			d.Relations[field] = relation
		}
		if relation.OnDelete != "restrict" && relation.OnDelete != "cascade" {
			return nil, fmt.Errorf("relation %q onDelete must be restrict or cascade", field)
		}
		if relation.Kind == "many" && relation.OnDelete == "cascade" {
			return nil, fmt.Errorf("relation %q cascade requires kind one", field)
		}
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
	if err := c.AddResource(schemaURL, resource); err != nil {
		return nil, err
	}
	compiled, err := c.Compile(schemaURL)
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
		itemsKind := ""
		if kind == "array" {
			if items, ok := pmap["items"].(map[string]any); ok {
				itemsKind = scalarKind(items)
			}
		}
		fields[n] = FieldInfo{Kind: kind, ItemsKind: itemsKind, ReadOnly: pmap["readOnly"] == true}
		if err := addNestedFields(fields, n, pmap, 1); err != nil {
			return nil, err
		}
	}
	if err := validateFiles(d.Files, props, d.Relations); err != nil {
		return nil, err
	}
	if err := validateSecrets(d.Secrets, props, d.Relations, d.Files); err != nil {
		return nil, err
	}
	if err := validateDisplay(d.Display, props, d.Files, d.Secrets); err != nil {
		return nil, err
	}
	if d.Rules.Reveal != nil {
		if len(d.Secrets) == 0 {
			return nil, fmt.Errorf("reveal rule requires secrets")
		}
		if *d.Rules.Reveal == "public" {
			return nil, fmt.Errorf("reveal rule must not be public")
		}
	}
	for name, relation := range d.Relations {
		field, ok := fields[name]
		if !ok {
			return nil, fmt.Errorf("relation field %q does not exist", name)
		}
		if relation.Kind == "one" && field.Kind != "string" {
			return nil, fmt.Errorf("relation field %q must be a string", name)
		}
		if relation.Kind == "many" && (field.Kind != "array" || field.ItemsKind != "string") {
			return nil, fmt.Errorf("relation field %q must be an array of strings", name)
		}
	}
	indexed := map[string]bool{}
	for i, index := range d.Indexes {
		if len(index.Fields) < 1 || len(index.Fields) > 5 || (index.Array && len(index.Fields) < 2) {
			return nil, fmt.Errorf("indexes[%d] must contain 1 to 5 fields", i)
		}
		seen := map[string]bool{}
		for _, n := range index.Fields {
			if seen[n] {
				return nil, fmt.Errorf("duplicate field %q in index", n)
			}
			seen[n] = true
			field, ok := fields[n]
			if !ok {
				return nil, fmt.Errorf("index field %q does not exist", n)
			}
			membership := len(index.Fields) == 1 && field.Kind == "array" && scalarRuleKind(field.ItemsKind)
			if !membership && !scalarIndex(d.Schema, n) {
				return nil, fmt.Errorf("index field %q must be scalar or a standalone array of scalars", n)
			}
		}
		if index.Fold && (len(index.Fields) != 1 || fields[index.Fields[0]].Kind != "string") {
			return nil, fmt.Errorf("indexes[%d]: fold requires a single string field", i)
		}
		key := strings.Join(index.Fields, "\x00")
		if index.Fold {
			key = "fold\x00" + key
		}
		if indexed[key] {
			return nil, fmt.Errorf("duplicate index %q", strings.Join(index.Fields, ","))
		}
		indexed[key] = true
		f := fields[index.Fields[0]]
		if index.Fold {
			f.Folded = true
		} else {
			f.Indexed = true
		}
		fields[index.Fields[0]] = f
	}
	for name := range d.Relations {
		f := fields[name]
		f.Indexed = true
		fields[name] = f
	}
	if err := validateWebhooks(d.Webhooks, d.Schema, d.Indexes, fields); err != nil {
		return nil, err
	}
	if err := validateSearch(d.Search, fields); err != nil {
		return nil, err
	}
	if len(d.Unique) > 10 {
		return nil, fmt.Errorf("at most 10 unique constraints are allowed")
	}
	seenUnique := map[string]bool{}
	for i, constraint := range d.Unique {
		if len(constraint) < 1 || len(constraint) > 5 {
			return nil, fmt.Errorf("unique[%d] must contain 1 to 5 fields", i)
		}
		seen := map[string]bool{}
		for _, n := range constraint {
			if seen[n] {
				return nil, fmt.Errorf("duplicate field %q in unique constraint", n)
			}
			seen[n] = true
			if _, ok := fields[n]; !ok {
				return nil, fmt.Errorf("unique field %q does not exist", n)
			}
			if !scalarIndex(d.Schema, n) {
				return nil, fmt.Errorf("unique field %q must be scalar", n)
			}
		}
		key := strings.Join(constraint, "\x00")
		if seenUnique[key] {
			return nil, fmt.Errorf("duplicate unique constraint")
		}
		seenUnique[key] = true
	}
	for n, v := range d.Defaults {
		_, ok := fields[n]
		if !ok {
			return nil, fmt.Errorf("default field %q does not exist", n)
		}
		if s, ok := v.(string); ok && strings.HasPrefix(s, "$auth.") {
			if s != "$auth.sub" && s != "$auth.tenant" {
				return nil, fmt.Errorf("unsupported auth default for %q", n)
			}
			if fields[n].Kind != "string" {
				return nil, fmt.Errorf("auth default for %q requires a string property", n)
			}
			continue
		}
		prop := compiledProperty(compiled, n)
		if prop != nil {
			if err := prop.Validate(v); err != nil {
				return nil, fmt.Errorf("invalid default for %q: %w", n, err)
			}
		}
	}
	var restore *string
	if d.Rules.Restore != nil {
		if err := json.Unmarshal(d.Rules.Restore, &restore); err != nil {
			return nil, fmt.Errorf("invalid restore rule: %w", err)
		}
	}
	rules := map[string]*query.Rule{}
	public := map[string]bool{}
	for op, value := range map[string]*string{"read": d.Rules.Read, "create": d.Rules.Create, "update": d.Rules.Update, "delete": d.Rules.Delete, "restore": restore, "reveal": d.Rules.Reveal} {
		if value == nil {
			continue
		}
		if *value == "public" {
			public[op] = true
			continue
		}
		rule, err := query.ParseRule(*value)
		if err != nil {
			return nil, fmt.Errorf("invalid %s rule: %w", op, err)
		}
		validationErr := validateRule(rule, op, fields, d.Relations)
		if validationErr != nil {
			return nil, fmt.Errorf("invalid %s rule: %w", op, validationErr)
		}
		rules[op] = rule
	}
	if len(d.Tests) > 50 {
		return nil, fmt.Errorf("at most 50 tests are allowed")
	}
	for i, test := range d.Tests {
		if test.Record == nil {
			return nil, fmt.Errorf("tests[%d].record must be an object", i)
		}
		if test.As != nil && test.As.Subject == "" {
			return nil, fmt.Errorf("tests[%d].as.sub is required", i)
		}
		for field := range test.Related {
			relation, ok := d.Relations[field]
			if !ok || relation.Kind != "one" {
				return nil, fmt.Errorf("tests[%d].related.%s must name a one relation", i, field)
			}
		}
		if test.Expect.Reveal != nil && len(d.Secrets) == 0 {
			return nil, fmt.Errorf("tests[%d].expect.reveal requires secrets", i)
		}
		if test.Expect.Read == nil && test.Expect.Create == nil && test.Expect.Update == nil && test.Expect.Delete == nil && test.Expect.Restore == nil && test.Expect.Reveal == nil {
			return nil, fmt.Errorf("tests[%d].expect must not be empty", i)
		}
		if test.Expect.Read != nil || test.Expect.Update != nil || test.Expect.Delete != nil || test.Expect.Restore != nil || test.Expect.Reveal != nil {
			if err := compiled.Validate(test.Record); err != nil {
				return nil, fmt.Errorf("tests[%d]: record does not match schema: %w", i, err)
			}
		}
	}
	if err := rejectSecretTestData(d.Tests, d.Secrets); err != nil {
		return nil, err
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
	return &Entity{Definition: d, hash: hex.EncodeToString(sum[:]), schema: compiled, fields: fields, rules: rules, public: public}, nil
}

func compiledProperty(root *jsonschema.Schema, path string) *jsonschema.Schema {
	current := root
	for _, part := range strings.Split(path, ".") {
		if current == nil {
			return nil
		}
		current = current.Properties[part]
	}
	return current
}

// rejectDuplicateKeys walks the token stream so duplicate keys are caught in
// nested objects too, before decoding into maps can discard them.
func rejectDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value func() error
	value = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				keyToken, err := dec.Token()
				if err != nil {
					return err
				}
				key := keyToken.(string)
				if seen[key] {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				seen[key] = true
				if err := value(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for dec.More() {
				if err := value(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		default:
			return fmt.Errorf("invalid JSON delimiter")
		}
	}
	if err := value(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

func scalarKind(p map[string]any) string {
	valid := func(k string) bool { return k == "string" || k == "number" || k == "integer" || k == "boolean" }
	if k, ok := p["type"].(string); ok && valid(k) {
		return k
	}
	if types, ok := p["type"].([]any); ok {
		found := ""
		for _, value := range types {
			k, _ := value.(string)
			if k == "null" {
				continue
			}
			if !valid(k) || found != "" {
				return ""
			}
			found = k
		}
		if found != "" {
			return found
		}
	}
	if values, ok := p["enum"].([]any); ok && len(values) > 0 {
		found := ""
		for _, value := range values {
			k := enumScalarKind(value)
			if k == "" {
				continue
			} // null is allowed alongside one scalar type
			if found != "" && found != k {
				return ""
			}
			found = k
		}
		if found != "" {
			return found
		}
	}
	return ""
}

func enumScalarKind(value any) string {
	switch value.(type) {
	case string:
		return "string"
	case json.Number, float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return ""
	default:
		return "invalid"
	}
}

func validateRule(r *query.Rule, op string, fields map[string]FieldInfo, relations map[string]Relation) error {
	if r == nil {
		return nil
	}
	for _, child := range r.And {
		if err := validateRule(child, op, fields, relations); err != nil {
			return err
		}
	}
	for _, child := range r.Or {
		if err := validateRule(child, op, fields, relations); err != nil {
			return err
		}
	}
	refs := []query.Operand{r.Left, r.Right}
	for _, ref := range refs {
		if ref.Kind == query.RuleRelated && relations[ref.Relation].Kind == "one" && (r.Left.Kind == query.RuleOld || r.Right.Kind == query.RuleOld) {
			return relatedRuleError(ref, "cannot be compared with $old")
		}
		if ref.Kind == query.RuleOld && op != "update" {
			return fmt.Errorf("$old is only allowed in update rules")
		}
		if ref.Kind == query.RuleRelated {
			if relation, exists := relations[ref.Relation]; exists {
				if relation.Kind != "one" {
					return relatedRuleError(ref, "requires a relation of kind one")
				}
				continue
			}
			path := ref.Relation + "." + ref.Name
			if _, ok := fields[path]; !ok {
				return relatedRuleError(ref, "references an unknown relation or field")
			}
			converted := query.Operand{Kind: query.RuleField, Name: path}
			if r.Left.Kind == query.RuleRelated && r.Left.Relation == ref.Relation && r.Left.Name == ref.Name {
				r.Left = converted
			} else {
				r.Right = converted
			}
			ref = converted
		}
		if ref.Kind != query.RuleField && ref.Kind != query.RuleOld {
			continue
		}
		field, ok := fields[ref.Name]
		if !ok {
			return fmt.Errorf("rule references unknown field %q", ref.Name)
		}
		if r.Op == "contains" && (ref.Kind != query.RuleField || r.Left.Kind != query.RuleField || r.Left.Name != ref.Name || field.Kind != "array") {
			return fmt.Errorf("contains requires an array field")
		}
		if field.Kind == "array" {
			if r.Op != "contains" || ref.Kind != query.RuleField || r.Left.Kind != query.RuleField || r.Left.Name != ref.Name || field.ItemsKind == "" {
				return fmt.Errorf("array field %q is only allowed with contains on an array of scalars", ref.Name)
			}
		} else if field.Kind != "string" && field.Kind != "number" && field.Kind != "integer" && field.Kind != "boolean" {
			return fmt.Errorf("rule field %q must be scalar", ref.Name)
		}
	}
	return nil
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
	p := schemaProperty(root, n)
	declared := ""
	if v, ok := p["type"].(string); ok {
		declared = v
	}
	if types, ok := p["type"].([]any); ok {
		for _, v := range types {
			if v == "null" {
				continue
			}
			k, valid := v.(string)
			if !valid || declared != "" {
				return false
			}
			declared = k
		}
	}
	enumType := ""
	if en, ok := p["enum"].([]any); ok {
		for _, v := range en {
			k := enumScalarKind(v)
			if k == "invalid" {
				return false
			}
			if k == "" {
				continue
			}
			if enumType != "" && enumType != k {
				return false
			}
			enumType = k
		}
	}
	if enumType != "" && declared != "" && declared != enumType {
		integerEnum := declared == "integer" && enumType == "number"
		if !integerEnum {
			return false
		}
	}
	kind := declared
	if kind == "" {
		kind = enumType
	}
	return kind == "string" || kind == "number" || kind == "integer" || kind == "boolean"
}

func schemaProperty(root map[string]any, path string) map[string]any {
	parts := strings.Split(path, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return nil
	}
	current := root
	for i, part := range parts {
		props, _ := current["properties"].(map[string]any)
		current, _ = props[part].(map[string]any)
		if current == nil || i < len(parts)-1 && !isObjectSchema(current) {
			return nil
		}
	}
	return current
}

func isObjectSchema(property map[string]any) bool {
	if property["type"] == "object" {
		return true
	}
	if types, ok := property["type"].([]any); ok {
		for _, typ := range types {
			if typ == "object" {
				return true
			}
		}
	}
	return false
}

func addNestedFields(fields map[string]FieldInfo, prefix string, property map[string]any, depth int) error {
	if depth >= 4 || !isObjectSchema(property) {
		return nil
	}
	props, _ := property["properties"].(map[string]any)
	for name, raw := range props {
		if !validName.MatchString(name) {
			continue
		}
		child, _ := raw.(map[string]any)
		path := prefix + "." + name
		kind, itemsKind := scalarKind(child), ""
		if child["type"] == "array" {
			kind = "array"
		}
		if types, ok := child["type"].([]any); ok && len(types) == 2 &&
			(types[0] == "array" && types[1] == "null" || types[0] == "null" && types[1] == "array") {
			kind = "array"
		}
		if kind == "array" {
			items, _ := child["items"].(map[string]any)
			itemsKind = scalarKind(items)
		}
		fields[path] = FieldInfo{Kind: kind, ItemsKind: itemsKind, ReadOnly: property["readOnly"] == true || child["readOnly"] == true}
		if isObjectSchema(child) {
			if err := addNestedFields(fields, path, child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
func (e *Entity) Hash() string { return e.hash }

// HasRestoreRule reports whether restore was specified, including explicit null.
func (e *Entity) HasRestoreRule() bool { return e.Rules.Restore != nil }

func (e *Entity) Rule(op string) (rule *query.Rule, public, allowed bool) {
	if e.public[op] {
		return nil, true, true
	}
	rule, allowed = e.rules[op]
	return rule, false, allowed
}

// ResolveFold reports whether case insensitive operators may filter a field.
func (e *Entity) ResolveFold(name string) bool {
	f, ok := e.fields[name]
	return ok && f.Kind == "string" && (f.Folded || e.Query.Unindexed)
}
func (e *Entity) Field(name string) (FieldInfo, bool) { f, ok := e.fields[name]; return f, ok }
func (e *Entity) Fields() map[string]FieldInfo {
	out := make(map[string]FieldInfo, len(e.fields))
	for name, field := range e.fields {
		out[name] = field
	}
	return out
}
func (e *Entity) ResolveField(name string) (query.Kind, bool, bool) {
	f, declared := e.fields[name]
	scalar := f.Kind == "string" || f.Kind == "number" || f.Kind == "integer" || f.Kind == "boolean"
	return query.Kind(f.Kind), (scalar || f.Kind == "array") && (f.Indexed || e.Query.Unindexed), declared && (scalar || f.Kind == "array")
}
func (e *Entity) ResolveArrayItem(name string) (query.Kind, bool) {
	f, ok := e.fields[name]
	if !ok || f.Kind != "array" {
		return "", false
	}
	if scalarRuleKind(f.ItemsKind) {
		return query.Kind(f.ItemsKind), true
	}
	return "", false
}
func (e *Entity) Validate(doc map[string]any) []Violation {
	if violations := e.secretViolations(doc); len(violations) > 0 {
		return violations
	}
	if violations := numberViolations(doc, ""); len(violations) > 0 {
		sort.Slice(violations, func(i, j int) bool { return violations[i].Path < violations[j].Path })
		return violations
	}
	if violations := e.uniqueNumberViolations(doc); len(violations) > 0 {
		return violations
	}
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

func (e *Entity) uniqueNumberViolations(doc map[string]any) []Violation {
	limit := new(big.Rat).SetInt64(1<<53 - 1)
	var out []Violation
	for _, constraint := range e.Unique {
		for _, name := range constraint {
			f := e.fields[name]
			if f.Kind != "number" && f.Kind != "integer" {
				continue
			}
			value, ok := getPath(doc, name)
			if !ok || value == nil {
				continue
			}
			n, ok := new(big.Rat).SetString(fmt.Sprint(value))
			if ok && new(big.Rat).Abs(n).Cmp(limit) > 0 {
				out = append(out, Violation{Path: pointerPath(name), Message: "unique numeric value must have absolute value at most 2^53-1"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
func numberViolations(value any, path string) []Violation {
	var out []Violation
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			part := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			out = append(out, numberViolations(child, path+"/"+part)...)
		}
	case []any:
		for i, child := range v {
			out = append(out, numberViolations(child, fmt.Sprintf("%s/%d", path, i))...)
		}
	case json.Number, float32, float64, int, int64, uint, uint64:
		if !document.NumberInRange(json.Number(fmt.Sprint(v))) {
			out = append(out, Violation{Path: path, Message: "number must have absolute value less than 2^63"})
		}
	}
	return out
}

func (e *Entity) PrepareCreate(input map[string]any, subject, tenant string) (map[string]any, []Violation) {
	out, violations := e.PrepareCreateInput(input, subject, tenant)
	if len(violations) > 0 {
		return nil, violations
	}
	return out, e.Validate(out)
}

// PrepareCreateInput applies defaults and checks which fields the caller can supply.
func (e *Entity) PrepareCreateInput(input map[string]any, subject, tenant string) (map[string]any, []Violation) {
	out := cloneObject(input)
	var violations []Violation
	for path, field := range e.fields {
		if !field.ReadOnly || !pathSupplied(input, path) {
			continue
		}
		violations = append(violations, Violation{Path: pointerPath(path), Message: "field is read-only"})
	}
	for k, v := range e.Defaults {
		if value, ok := v.(string); ok && (value == "$auth.sub" || value == "$auth.tenant") {
			if _, supplied := getPath(input, k); supplied {
				if f, ok := e.fields[k]; !ok || !f.ReadOnly {
					violations = append(violations, Violation{Path: pointerPath(k), Message: "field is set by authentication"})
				}
			}
			deletePath(out, k)
			claim := subject
			if value == "$auth.tenant" {
				claim = tenant
			}
			if claim != "" {
				setPath(out, k, claim)
			}
			continue
		}
		if _, ok := getPath(out, k); !ok && !blockedPath(out, k) {
			setPath(out, k, v)
		}
	}
	sort.Slice(violations, func(i, j int) bool { return violations[i].Path < violations[j].Path })
	return out, violations
}

// AssignedFields returns the paths that a create request must not contain,
// because they are read-only or taken from the access token.
func (e *Entity) AssignedFields() []string {
	paths := make(map[string]struct{})
	for path, field := range e.fields {
		if field.ReadOnly {
			paths[path] = struct{}{}
		}
	}
	for path, value := range e.Defaults {
		if value == "$auth.sub" || value == "$auth.tenant" {
			paths[path] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(paths))
}

func (e *Entity) CheckPatch(patch map[string]any) []Violation {
	out := e.secretViolations(patch)
	for path, field := range e.fields {
		if !field.ReadOnly || !pathSupplied(patch, path) {
			continue
		}
		out = append(out, Violation{Path: pointerPath(path), Message: "field is read-only"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// CheckPatchDocument reports read-only fields whose values changed in a patched document.
func (e *Entity) CheckPatchDocument(before, after map[string]any) []Violation {
	var out []Violation
	for path, field := range e.fields {
		if !field.ReadOnly {
			continue
		}
		oldValue, oldPresent := getPath(before, path)
		newValue, newPresent := getPath(after, path)
		if oldPresent != newPresent || (oldPresent && !reflect.DeepEqual(oldValue, newValue)) {
			out = append(out, Violation{Path: pointerPath(path), Message: "field is read-only"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func pointerPath(path string) string {
	parts := strings.Split(path, ".")
	for i, part := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~", "~0"), "/", "~1")
	}
	return "/" + strings.Join(parts, "/")
}

func getPath(object map[string]any, path string) (any, bool) {
	var current any = object
	for _, part := range strings.Split(path, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func pathSupplied(object map[string]any, path string) bool {
	parts := strings.Split(path, ".")
	var current any = object
	for i, part := range parts {
		m, ok := current.(map[string]any)
		if !ok {
			return false
		}
		value, exists := m[part]
		if !exists {
			return false
		}
		if i == len(parts)-1 {
			return true
		}
		if value == nil {
			return true
		}
		if _, ok := value.(map[string]any); !ok {
			return true
		}
		current = value
	}
	return false
}

func cloneObject(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneObject(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = cloneValue(v[i])
		}
		return out
	default:
		return value
	}
}

// blockedPath reports whether a parent of path was given a value that is not an
// object, which a default must not replace.
func blockedPath(object map[string]any, path string) bool {
	parts := strings.Split(path, ".")
	current := object
	for _, part := range parts[:len(parts)-1] {
		value, ok := current[part]
		if !ok {
			return false
		}
		if current, ok = value.(map[string]any); !ok {
			return true
		}
	}
	return false
}

func setPath(object map[string]any, path string, value any) {
	parts := strings.Split(path, ".")
	current := object
	for _, part := range parts[:len(parts)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	current[parts[len(parts)-1]] = cloneValue(value)
}

func deletePath(object map[string]any, path string) {
	parts := strings.Split(path, ".")
	current := object
	for _, part := range parts[:len(parts)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			return
		}
		current = next
	}
	delete(current, parts[len(parts)-1])
}

// Operations lists the supported data access operations.
func Operations() []string {
	return []string{"read", "create", "update", "delete", "restore", "reveal"}
}

// validateSearch checks the fields of the text search indexes.
func validateSearch(names []string, fields map[string]FieldInfo) error {
	if len(names) > 10 {
		return fmt.Errorf("at most 10 search fields are allowed")
	}
	seen := map[string]bool{}
	for _, name := range names {
		if field, ok := fields[name]; !ok || field.Kind != "string" || seen[name] {
			return fmt.Errorf("search field %q must be a distinct string field", name)
		}
		seen[name] = true
	}
	return nil
}
