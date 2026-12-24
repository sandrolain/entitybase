package query

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
)

type Kind string
type FieldResolver interface {
	ResolveField(name string) (Kind, bool, bool)
}

// ArrayFieldResolver exposes the scalar element type for array fields.
type ArrayFieldResolver interface {
	ResolveArrayItem(name string) (Kind, bool)
}

// FoldFieldResolver reports whether a field accepts case insensitive operators.
type FoldFieldResolver interface {
	ResolveFold(name string) bool
}

func stringOperator(op string) bool { return op == "ieq" || op == "prefix" || op == "iprefix" }

type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

type SortKey struct {
	Field string
	Desc  bool
}
type Filter struct {
	And   []*Filter `json:"and,omitempty"`
	Or    []*Filter `json:"or,omitempty"`
	Field string    `json:"field,omitempty"`
	Op    string    `json:"op,omitempty"`
	Value any       `json:"value,omitempty"`
}

func ParseFilter(data []byte) (*Filter, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var raw any
	if err := d.Decode(&raw); err != nil {
		return nil, &Error{"invalid filter JSON"}
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, &Error{"trailing filter data"}
	}
	return parseNode(raw, 1, new(int))
}
func parseNode(v any, depth int, count *int) (*Filter, error) {
	if depth > 5 {
		return nil, &Error{"filter depth exceeds 5"}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, &Error{"filter node must be an object"}
	}
	n := 0
	for k := range m {
		if k == "and" || k == "or" {
			n++
		}
		if k != "and" && k != "or" && k != "field" && k != "op" && k != "value" {
			return nil, &Error{"unknown filter key"}
		}
	}
	if n > 1 || (n == 1 && (has(m, "field") || has(m, "op") || has(m, "value"))) || (n == 0 && (!has(m, "field") || !has(m, "op"))) {
		return nil, &Error{"filter node must have exactly one form"}
	}
	if a, ok := m["and"]; ok {
		return parseGroup(a, true, depth, count)
	}
	if a, ok := m["or"]; ok {
		return parseGroup(a, false, depth, count)
	}
	f, ok := m["field"].(string)
	o, ok2 := m["op"].(string)
	v, has := m["value"]
	if !ok || !ok2 || !has {
		return nil, &Error{"condition requires field, op, and value"}
	}
	*count++
	if *count > 50 {
		return nil, &Error{"too many filter conditions"}
	}
	if o != "eq" && o != "ne" && o != "lt" && o != "lte" && o != "gt" && o != "gte" && o != "in" && o != "contains" && !stringOperator(o) {
		return nil, &Error{"unsupported filter operator"}
	}
	if o == "in" {
		a, ok := v.([]any)
		if !ok || len(a) == 0 || len(a) > 100 {
			return nil, &Error{"in requires 1 to 100 values"}
		}
		for _, x := range a {
			if x == nil {
				return nil, &Error{"in values cannot be null"}
			}
			if s, ok := x.(string); ok && len(s) > 4096 {
				return nil, &Error{"filter string exceeds 4096 bytes"}
			}
		}
	}
	if s, ok := v.(string); ok && len(s) > 4096 {
		return nil, &Error{"filter string exceeds 4096 bytes"}
	}
	return &Filter{Field: f, Op: o, Value: v}, nil
}
func has(m map[string]any, k string) bool { _, ok := m[k]; return ok }
func parseGroup(v any, and bool, d int, c *int) (*Filter, error) {
	a, ok := v.([]any)
	if !ok || len(a) == 0 {
		return nil, &Error{"and/or must not be empty"}
	}
	f := &Filter{}
	for _, x := range a {
		n, e := parseNode(x, d+1, c)
		if e != nil {
			return nil, e
		}
		if and {
			f.And = append(f.And, n)
		} else {
			f.Or = append(f.Or, n)
		}
	}
	return f, nil
}
func ParseSort(s string) ([]SortKey, error) {
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > 3 {
		return nil, &Error{"sort supports at most 3 fields"}
	}
	seen := map[string]bool{}
	out := make([]SortKey, 0, len(parts))
	for _, p := range parts {
		desc := strings.HasPrefix(p, "-")
		name := strings.TrimPrefix(p, "-")
		if name == "" || seen[name] {
			return nil, &Error{"invalid or duplicate sort field"}
		}
		seen[name] = true
		out = append(out, SortKey{name, desc})
	}
	return out, nil
}
func (f *Filter) Validate(r FieldResolver) error {
	var walk func(*Filter) error
	walk = func(n *Filter) error {
		if len(n.And) > 0 {
			for _, c := range n.And {
				if e := walk(c); e != nil {
					return e
				}
			}
			return nil
		}
		if len(n.Or) > 0 {
			for _, c := range n.Or {
				if e := walk(c); e != nil {
					return e
				}
			}
			return nil
		}
		k, allowed, declared := r.ResolveField(n.Field)
		if n.Op == "ieq" || n.Op == "iprefix" {
			// Case insensitive operators need their own index.
			fold, ok := r.(FoldFieldResolver)
			allowed = ok && fold.ResolveFold(n.Field)
		}
		if n.Field == "id" || n.Field == "created_at" || n.Field == "updated_at" {
			k = "string"
			allowed = true
			declared = true
		}
		if !declared {
			return &Error{"unknown filter field"}
		}
		if !allowed {
			return &Error{"filter field is not indexed"}
		}
		if k == "array" {
			if n.Op != "contains" {
				return &Error{"array fields only support contains"}
			}
			resolver, ok := r.(ArrayFieldResolver)
			item, itemOK := Kind(""), false
			if ok {
				item, itemOK = resolver.ResolveArrayItem(n.Field)
			}
			if !itemOK {
				return &Error{"array field items must be scalar"}
			}
			return validateValue(item, "contains", n.Field, n.Value)
		}
		if n.Op == "contains" {
			return &Error{"contains requires an array field"}
		}
		if stringOperator(n.Op) {
			s, ok := n.Value.(string)
			if k != "string" || !ok || n.Field == "id" || n.Field == "created_at" || n.Field == "updated_at" {
				return &Error{n.Op + " requires a string field and value"}
			}
			if s == "" && n.Op != "ieq" {
				return &Error{n.Op + " requires a non-empty value"}
			}
			return nil
		}
		values := []any{n.Value}
		if n.Op == "in" {
			values = n.Value.([]any)
		}
		for _, v := range values {
			if err := validateValue(k, n.Op, n.Field, v); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(f)
}
func validateValue(k Kind, op, field string, v any) error {
	if v == nil {
		if op == "eq" || op == "ne" {
			return nil
		}
		return &Error{"null only supports eq/ne"}
	}
	if field == "created_at" || field == "updated_at" {
		s, ok := v.(string)
		if !ok {
			return &Error{"system field requires string"}
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return &Error{"invalid timestamp"}
		}
		return nil
	}
	if op == "lt" || op == "lte" || op == "gt" || op == "gte" {
		if k == "boolean" {
			return &Error{"boolean fields do not support ordering"}
		}
	}
	valid := false
	switch k {
	case "string":
		_, valid = v.(string)
	case "boolean":
		_, valid = v.(bool)
	case "number":
		if n, ok := v.(json.Number); ok {
			_, err := n.Float64()
			valid = err == nil
		}
	case "integer":
		if n, ok := v.(json.Number); ok {
			_, err := n.Float64()
			valid = err == nil && integralNumber(string(n))
		}
	case "scalar", "enum", "mixed":
		switch v.(type) {
		case string, bool, json.Number:
			valid = true
		}
	}
	if !valid {
		return &Error{"filter value type does not match field"}
	}
	return nil
}
func ValidateSort(keys []SortKey, r FieldResolver) error {
	for _, key := range keys {
		kind, allowed, declared := r.ResolveField(key.Field)
		if key.Field == "id" || key.Field == "created_at" || key.Field == "updated_at" {
			continue
		}
		if !declared {
			return &Error{"unknown sort field"}
		}
		if kind == "array" {
			return &Error{"array fields cannot be sorted"}
		}
		if !allowed {
			return &Error{"sort field is not indexed"}
		}
	}
	return nil
}

// integralNumber checks the decimal representation without allocating a large rational.
func integralNumber(s string) bool {
	mantissa, exponent, found := strings.Cut(strings.ToLower(s), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimPrefix(whole, "-") + fraction
	significant := strings.TrimRight(digits, "0")
	if significant == "" {
		return true
	}
	trailing := len(digits) - len(significant)
	power := 0
	if found {
		var err error
		power, err = strconv.Atoi(exponent)
		if err != nil {
			return false
		}
	}
	return power >= len(fraction)-trailing
}
