package sqlite

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func jsonExpr(field string) string { return "json_extract(data,'$." + field + "')" }

type fieldSQL struct{ value, kind, guard string }

func resolve(s store.EntitySchema, name string) (fieldSQL, error) {
	switch name {
	case "id", "created_at", "updated_at", "tenant_id":
		return fieldSQL{quote(name), "string", "1"}, nil
	case "revision", "schema_version", "invalid_since":
		return fieldSQL{quote(name), "integer", "1"}, nil
	}
	for _, f := range s.Fields {
		if f.Name != name {
			continue
		}
		typ := "json_type(data,'$." + name + "')"
		guard := ""
		switch f.Kind {
		case "string":
			guard = typ + "='text'"
		case "integer":
			guard = "(" + typ + "='integer' OR (" + typ + "='real' AND " + jsonExpr(name) + " = round(" + jsonExpr(name) + ",0)))"
		case "number":
			guard = typ + " IN ('integer','real')"
		case "boolean":
			guard = typ + " IN ('true','false')"
		}
		return fieldSQL{jsonExpr(name), f.Kind, guard}, nil
	}
	return fieldSQL{}, fmt.Errorf("unknown field %q", name)
}
func bindValue(f fieldSQL, name string, v any) (any, error) {
	switch f.kind {
	case "string":
		if s, ok := v.(string); ok {
			if name == "created_at" || name == "updated_at" {
				t, err := time.Parse(time.RFC3339Nano, s)
				if err != nil {
					return nil, err
				}
				return stamp(t), nil
			}
			return s, nil
		}
	case "boolean":
		if b, ok := v.(bool); ok {
			if b {
				return int64(1), nil
			}
			return int64(0), nil
		}
	case "integer", "number":
		switch n := v.(type) {
		case json.Number:
			if i, ok := exactInt64(n); ok {
				return i, nil
			}
			return n.Float64()
		case int:
			return int64(n), nil
		case int64:
			return n, nil
		case float64:
			return n, nil
		}
	}
	return nil, fmt.Errorf("invalid value for %q", name)
}
func compileFilter(s store.EntitySchema, f *query.Filter) (string, []any, error) {
	if f == nil {
		return "1", nil, nil
	}
	if len(f.And) > 0 || len(f.Or) > 0 {
		group, join := f.And, " AND "
		if len(f.Or) > 0 {
			group, join = f.Or, " OR "
		}
		parts := make([]string, 0, len(group))
		var args []any
		for _, child := range group {
			part, values, err := compileFilter(s, child)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, part)
			args = append(args, values...)
		}
		return "(" + strings.Join(parts, join) + ")", args, nil
	}
	field, err := resolve(s, f.Field)
	if err != nil {
		return "", nil, err
	}
	expr := field.value
	if f.Value == nil {
		switch f.Op {
		case "eq":
			return expr + " IS NULL", nil, nil
		case "ne":
			return expr + " IS NOT NULL", nil, nil
		default:
			return "", nil, fmt.Errorf("invalid null operator")
		}
	}
	if f.Op == "in" {
		values, ok := f.Value.([]any)
		if !ok || len(values) == 0 {
			return "", nil, fmt.Errorf("invalid in values")
		}
		args := make([]any, 0, len(values))
		marks := make([]string, 0, len(values))
		for _, v := range values {
			arg, e := bindValue(field, f.Field, v)
			if e != nil {
				return "", nil, e
			}
			args = append(args, arg)
			marks = append(marks, "?")
		}
		return "(" + field.guard + " AND " + expr + " IN (" + strings.Join(marks, ",") + "))", args, nil
	}
	ops := map[string]string{"eq": "=", "ne": "<>", "lt": "<", "lte": "<=", "gt": ">", "gte": ">="}
	op, ok := ops[f.Op]
	if !ok {
		return "", nil, fmt.Errorf("unknown operator %q", f.Op)
	}
	arg, err := bindValue(field, f.Field, f.Value)
	if err != nil {
		return "", nil, err
	}
	predicate := "(" + field.guard + " AND " + expr + " " + op + " ?)"
	if f.Op == "ne" {
		predicate = "(" + expr + " IS NULL OR " + predicate + ")"
	}
	return predicate, []any{arg}, nil
}

type orderKey struct {
	expr string
	desc bool
}

func orderKeys(s store.EntitySchema, sort []query.SortKey) ([]query.SortKey, []orderKey, error) {
	if len(sort) == 0 {
		sort = []query.SortKey{{Field: "created_at", Desc: true}}
	}
	sort = append([]query.SortKey(nil), sort...)
	if sort[len(sort)-1].Field != "id" {
		sort = append(sort, query.SortKey{Field: "id"})
	}
	keys := make([]orderKey, 0, len(sort))
	for _, k := range sort {
		f, err := resolve(s, k.Field)
		if err != nil {
			return nil, nil, err
		}
		expr := f.value
		if f.guard != "1" {
			expr = "CASE WHEN " + f.guard + " THEN " + expr + " END"
		}
		keys = append(keys, orderKey{expr, k.Desc})
	}
	return sort, keys, nil
}

// exactInt64 handles integral decimal and exponent spellings without rounding.
func exactInt64(n json.Number) (int64, bool) {
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	if len(n) > 4096 {
		return 0, false
	}
	_, exponent, found := strings.Cut(strings.ToLower(string(n)), "e")
	if found {
		power, err := strconv.Atoi(exponent)
		if err != nil || power < -4096 || power > 4096 {
			return 0, false
		}
	}
	rational, ok := new(big.Rat).SetString(string(n))
	if !ok || !rational.IsInt() || !rational.Num().IsInt64() {
		return 0, false
	}
	return rational.Num().Int64(), true
}
