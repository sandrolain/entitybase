package registry

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validateDisplay(display *Display, properties map[string]json.RawMessage, files map[string]FileField, secrets map[string]SecretField) error {
	if display == nil {
		return nil
	}
	if display.Label != nil {
		label := strings.TrimSpace(*display.Label)
		if n := utf8.RuneCountInString(label); n < 1 || n > 100 {
			return fmt.Errorf("display.label must contain 1 to 100 characters")
		}
		for _, r := range *display.Label {
			if unicode.IsControl(r) {
				return fmt.Errorf("display.label must not contain control characters")
			}
		}
		*display.Label = label
	}
	blocked := make(map[string]bool, len(files)+len(secrets))
	for field := range files {
		blocked[field] = true
	}
	for field := range secrets {
		blocked[field] = true
	}
	fieldExists := func(field string) bool {
		_, declared := properties[field]
		return declared && !blocked[field]
	}
	if display.Title != "" {
		raw, ok := properties[display.Title]
		if !ok || blocked[display.Title] {
			return fmt.Errorf("display.title must name a declared top-level string field")
		}
		var property map[string]any
		_ = json.Unmarshal(raw, &property)
		if scalarKind(property) != "string" {
			return fmt.Errorf("display.title must name a declared top-level string field")
		}
	}
	for _, list := range []struct {
		name string
		max  int
		data []string
	}{{"columns", 10, display.Columns}, {"order", 100, display.Order}} {
		if len(list.data) > list.max {
			return fmt.Errorf("display.%s may contain at most %d fields", list.name, list.max)
		}
		seen := map[string]bool{}
		for _, field := range list.data {
			if !fieldExists(field) {
				return fmt.Errorf("display.%s field %q must be a declared top-level field", list.name, field)
			}
			if seen[field] {
				return fmt.Errorf("duplicate field %q in display.%s", field, list.name)
			}
			seen[field] = true
		}
	}
	return nil
}
