package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Reject expensive reference graphs before invoking the schema compiler.
func checkSchemaComplexity(raw []byte) error {
	var root any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&root); err != nil {
		return err
	}
	nodes := map[string]any{}
	anchors := map[string]string{}
	refs := 0
	var visit func(any, string) error
	visit = func(v any, path string) error {
		nodes[path] = v
		if len(nodes) > 4096 {
			return fmt.Errorf("schema has too many nodes")
		}
		switch x := v.(type) {
		case map[string]any:
			if _, ok := x["readOnly"]; ok && !isEnforcedProperty(nodes, path) {
				return fmt.Errorf("readOnly is only supported on properties of objects")
			}
			for _, key := range []string{"$anchor", "$dynamicAnchor", "$id"} {
				if a, ok := x[key].(string); ok {
					if key == "$id" && path != "" {
						return fmt.Errorf("nested schema IDs are not supported")
					}
					if key != "$id" {
						if _, exists := anchors[a]; exists {
							return fmt.Errorf("duplicate schema anchor")
						}
						anchors[a] = path
					}
				}
			}
			for k, y := range x {
				if k == "$ref" || k == "$dynamicRef" || k == "$recursiveRef" {
					refs++
					if refs > 128 {
						return fmt.Errorf("too many schema references")
					}
				}
				child := path + "/" + escapePointer(k)
				if err := visit(y, child); err != nil {
					return err
				}
			}
		case []any:
			for i, y := range x {
				if err := visit(y, path+"/"+strconv.Itoa(i)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(root, ""); err != nil {
		return err
	}
	visiting := map[string]bool{}
	memo := map[string]int{}
	var cost func(string) (int, error)
	cost = func(path string) (int, error) {
		if visiting[path] {
			return 0, fmt.Errorf("recursive schema reference")
		}
		if n, ok := memo[path]; ok {
			return n, nil
		}
		v, ok := nodes[path]
		if !ok {
			return 0, fmt.Errorf("unresolved schema reference")
		}
		visiting[path] = true
		defer delete(visiting, path)
		total := 1
		add := func(p string) error {
			n, err := cost(p)
			if err != nil {
				return err
			}
			total += n
			if total > 16384 {
				return fmt.Errorf("expanded schema exceeds complexity limit")
			}
			return nil
		}
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				if k == "$ref" || k == "$dynamicRef" || k == "$recursiveRef" {
					ref, ok := y.(string)
					if !ok || !strings.HasPrefix(ref, "#") {
						return 0, fmt.Errorf("invalid schema reference")
					}
					target, err := url.PathUnescape(strings.TrimPrefix(ref, "#"))
					if err != nil {
						return 0, err
					}
					if target != "" && !strings.HasPrefix(target, "/") {
						var exists bool
						target, exists = anchors[target]
						if !exists {
							return 0, fmt.Errorf("unresolved schema anchor")
						}
					}
					if err = add(target); err != nil {
						return 0, err
					}
				} else if err := add(path + "/" + escapePointer(k)); err != nil {
					return 0, err
				}
			}
		case []any:
			for i := range x {
				if err := add(path + "/" + strconv.Itoa(i)); err != nil {
					return 0, err
				}
			}
		}
		memo[path] = total
		return total, nil
	}
	_, err := cost("")
	return err
}
func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// isEnforcedProperty reports whether the node at path is a field on which
// readOnly is checked: a property reached only through object properties.
// Anywhere else the keyword would be silently ignored.
func isEnforcedProperty(nodes map[string]any, path string) bool {
	parts := strings.Split(path, "/")[1:]
	if len(parts) == 0 || len(parts)%2 != 0 || len(parts) > 8 {
		return false
	}
	prefix := ""
	for i := 0; i < len(parts); i += 2 {
		if parts[i] != "properties" || !validName.MatchString(parts[i+1]) {
			return false
		}
		prefix += "/" + parts[i] + "/" + parts[i+1]
		if i+2 < len(parts) {
			parent, ok := nodes[prefix].(map[string]any)
			if !ok || !isObjectSchema(parent) {
				return false
			}
		}
	}
	return true
}
