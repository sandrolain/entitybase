package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

type cursor struct {
	Entity string          `json:"entity"`
	Sort   []query.SortKey `json:"sort"`
	Values []any           `json:"values,omitempty"`
	ID     string          `json:"id,omitempty"`
}

const maxCursorLength = 4096

func encodeCursor(entity string, sort []query.SortKey, values []any, id string) (string, error) {
	c := cursor{Entity: entity, Sort: sort, Values: append([]any(nil), values...)}
	for i, v := range c.Values {
		switch x := v.(type) {
		case float64:
			// Exponent notation keeps SQLite REAL values distinct from INTEGER values.
			if math.IsInf(x, 0) || math.IsNaN(x) {
				c.ID = id
			} else {
				c.Values[i] = json.Number(strconv.FormatFloat(x, 'e', -1, 64))
			}
		case string:
			if len(x) > maxCursorLength {
				c.ID = id
			}
		}
	}
	// Large sort keys are recovered from the boundary record on continuation.
	if c.ID != "" {
		c.Values = nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	if base64.RawURLEncoding.EncodedLen(len(b)) > maxCursorLength {
		c.Values = nil
		c.ID = id
		b, err = json.Marshal(c)
	}
	return base64.RawURLEncoding.EncodeToString(b), err
}
func decodeCursor(ctx context.Context, tx *sql.Tx, tbl, encoded string, schema store.EntitySchema, sort []query.SortKey, keys []orderKey, accessWhere string, accessArgs []any) ([]any, error) {
	if len(encoded) > maxCursorLength {
		return nil, store.ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, store.ErrInvalidCursor
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	var c cursor
	if err = d.Decode(&c); err != nil || d.Decode(new(any)) != io.EOF || c.Entity != schema.Name || !reflect.DeepEqual(c.Sort, sort) {
		return nil, store.ErrInvalidCursor
	}
	if c.ID != "" {
		if len(c.Values) != 0 {
			return nil, store.ErrInvalidCursor
		}
		exprs := make([]string, len(keys))
		values := make([]any, len(keys))
		dest := make([]any, len(keys))
		for i, key := range keys {
			exprs[i] = key.expr
			dest[i] = &values[i]
		}
		err = tx.QueryRowContext(ctx, "SELECT "+strings.Join(exprs, ",")+" FROM "+tbl+" WHERE id=? AND ("+accessWhere+")", append([]any{c.ID}, accessArgs...)...).Scan(dest...)
		if err == sql.ErrNoRows {
			return nil, store.ErrInvalidCursor
		}
		return values, mapError(err)
	}
	if len(c.Values) != len(sort) {
		return nil, store.ErrInvalidCursor
	}
	for i, v := range c.Values {
		name := sort[i].Field
		field, err := resolve(schema, name)
		if err != nil {
			return nil, store.ErrInvalidCursor
		}
		if v == nil {
			if field.guard == "1" && name != "tenant_id" {
				return nil, store.ErrInvalidCursor
			}
			continue
		}
		if field.kind == "boolean" {
			n, ok := v.(json.Number)
			if !ok || (n != "0" && n != "1") {
				return nil, store.ErrInvalidCursor
			}
			c.Values[i], _ = n.Int64()
			continue
		}
		// A REAL cursor has an exponent even when mathematically integral.
		if n, ok := v.(json.Number); ok && (field.kind == "number" || field.kind == "integer") && strings.ContainsAny(string(n), ".eE") {
			f, err := n.Float64()
			if err != nil {
				return nil, store.ErrInvalidCursor
			}
			c.Values[i] = f
			continue
		}
		value, err := bindValue(field, name, v)
		if err != nil {
			return nil, store.ErrInvalidCursor
		}
		if name == "created_at" || name == "updated_at" {
			if _, err := time.Parse(timestampLayout, v.(string)); err != nil {
				return nil, store.ErrInvalidCursor
			}
		}
		c.Values[i] = value
	}
	return c.Values, nil
}

// Each disjunct matches an equal prefix followed by a strictly later key.
func afterCursor(keys []orderKey, values []any) (string, []any) {
	var disjuncts []string
	var args []any
	for i, k := range keys {
		var comparison string
		var tail []any
		v := values[i]
		switch {
		case v == nil && k.desc:
			continue
		case v == nil:
			comparison = k.expr + " IS NOT NULL"
		case k.desc:
			comparison = "(" + k.expr + " < ? OR " + k.expr + " IS NULL)"
			tail = []any{v}
		default:
			comparison = k.expr + " > ?"
			tail = []any{v}
		}
		parts := make([]string, 0, i+1)
		for j := 0; j < i; j++ {
			parts = append(parts, keys[j].expr+" IS ?")
			args = append(args, values[j])
		}
		parts = append(parts, comparison)
		args = append(args, tail...)
		disjuncts = append(disjuncts, "("+strings.Join(parts, " AND ")+")")
	}
	if len(disjuncts) == 0 {
		return "0", nil
	}
	return "(" + strings.Join(disjuncts, " OR ") + ")", args
}
