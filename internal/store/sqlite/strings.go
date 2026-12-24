package sqlite

import (
	"database/sql/driver"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/sandrolain/entitybase/internal/query"
	modernc "modernc.org/sqlite"
)

// foldFunction is used inside index expressions, so its result for a given
// input must never change: otherwise the indexes need to be rebuilt.
const foldFunction = "eb_fold"

func init() {
	modernc.MustRegisterDeterministicScalarFunction(foldFunction, 1,
		func(_ *modernc.FunctionContext, args []driver.Value) (driver.Value, error) {
			if s, ok := args[0].(string); ok {
				return strings.ToLower(s), nil
			}
			return nil, nil
		})
}

// compileString compiles the string operators as indexable comparisons.
func compileString(field fieldSQL, f *query.Filter) (string, []any, error) {
	value, ok := f.Value.(string)
	if !ok || field.kind != "string" {
		return "", nil, fmt.Errorf("%s requires a string field and value", f.Op)
	}
	expr := field.canonical()
	if f.Op != "prefix" {
		expr, value = foldFunction+"("+expr+")", strings.ToLower(value)
	}
	if f.Op == "ieq" {
		return expr + " = ?", []any{value}, nil
	}
	upper, bounded := prefixEnd(value)
	if !bounded {
		return expr + " >= ?", []any{value}, nil
	}
	return "(" + expr + " >= ? AND " + expr + " < ?)", []any{value, upper}, nil
}

// prefixEnd returns the smallest string above every string with the prefix.
// SQLite compares UTF-8 bytes, which keeps code point order.
func prefixEnd(prefix string) (string, bool) {
	runes := []rune(prefix)
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == utf8.MaxRune {
			continue
		}
		runes[i]++
		if runes[i] == 0xD800 {
			runes[i] = 0xE000
		}
		return string(runes[:i+1]), true
	}
	return "", false
}
