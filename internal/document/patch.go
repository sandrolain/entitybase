package document

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
)

// PatchErrorKind identifies why a patch failed.
type PatchErrorKind string

const (
	// PatchInvalidJSON means the input is not one valid JSON value.
	PatchInvalidJSON PatchErrorKind = "invalid_json"
	// PatchInvalidOperation means the patch or an operation is invalid.
	PatchInvalidOperation PatchErrorKind = "invalid_operation"
	// PatchTestFailed means an existing target differs from its test value.
	PatchTestFailed PatchErrorKind = "test_failed"
)

// PatchError describes a JSON Patch failure.
type PatchError struct {
	Kind    PatchErrorKind
	Path    string
	Message string
}

func (e *PatchError) Error() string {
	if e.Path == "" {
		return e.Message
	}
	return e.Path + ": " + e.Message
}

type patchOperation struct {
	op    string
	path  string
	value any
}

// Patch is a parsed JSON Patch document.
type Patch struct{ operations []patchOperation }

const (
	maxPatchOperations = 100
	// SQLite's json_valid rejects documents nested deeper than 1000 levels.
	maxDocumentDepth = 1000
)

func patchError(kind PatchErrorKind, path, message string) *PatchError {
	return &PatchError{Kind: kind, Path: path, Message: message}
}

// ParsePatch parses a supported JSON Patch document.
func ParsePatch(raw []byte) (Patch, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var value json.RawMessage
	if err := dec.Decode(&value); err != nil {
		return Patch{}, patchError(PatchInvalidJSON, "", "invalid patch JSON: "+err.Error())
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("trailing data")
		}
		return Patch{}, patchError(PatchInvalidJSON, "", "invalid trailing data: "+err.Error())
	}
	if len(value) == 0 || value[0] != '[' {
		return Patch{}, patchError(PatchInvalidOperation, "", "patch must be a JSON array")
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	if _, err := decoder.Token(); err != nil {
		return Patch{}, patchError(PatchInvalidJSON, "", "invalid patch JSON: "+err.Error())
	}
	patch := Patch{operations: make([]patchOperation, 0, maxPatchOperations)}
	for i := 0; decoder.More(); i++ {
		if i == maxPatchOperations {
			return Patch{}, patchError(PatchInvalidOperation, "", "patch may contain at most 100 operations")
		}
		var rawOp json.RawMessage
		if err := decoder.Decode(&rawOp); err != nil {
			return Patch{}, patchError(PatchInvalidJSON, "", "invalid patch JSON: "+err.Error())
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawOp, &obj); err != nil || obj == nil {
			return Patch{}, patchError(PatchInvalidOperation, "", fmt.Sprintf("operation %d must be an object", i))
		}
		var op patchOperation
		if err := json.Unmarshal(obj["op"], &op.op); err != nil || obj["op"] == nil {
			return Patch{}, patchError(PatchInvalidOperation, "", fmt.Sprintf("operation %d has invalid op", i))
		}
		if op.op == "move" || op.op == "copy" {
			return Patch{}, patchError(PatchInvalidOperation, "", op.op+" operation is not supported")
		}
		if op.op != "add" && op.op != "remove" && op.op != "replace" && op.op != "test" {
			return Patch{}, patchError(PatchInvalidOperation, "", "unknown operation "+strconv.Quote(op.op))
		}
		if err := json.Unmarshal(obj["path"], &op.path); err != nil || obj["path"] == nil {
			return Patch{}, patchError(PatchInvalidOperation, "", fmt.Sprintf("operation %d has invalid path", i))
		}
		if op.path == "" {
			return Patch{}, patchError(PatchInvalidOperation, op.path, "root operations are not supported")
		}
		if _, err := pointerParts(op.path); err != nil {
			return Patch{}, patchError(PatchInvalidOperation, op.path, err.Error())
		}
		rawValue, exists := obj["value"]
		if op.op == "add" || op.op == "replace" || op.op == "test" {
			if !exists {
				return Patch{}, patchError(PatchInvalidOperation, op.path, "value is required")
			}
			decoder := json.NewDecoder(bytes.NewReader(rawValue))
			decoder.UseNumber()
			if err := decoder.Decode(&op.value); err != nil {
				return Patch{}, patchError(PatchInvalidJSON, op.path, "invalid value: "+err.Error())
			}
		}
		patch.operations = append(patch.operations, op)
	}
	return patch, nil
}

func pointerParts(path string) ([]string, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("path must be a JSON Pointer")
	}
	parts := strings.Split(path[1:], "/")
	for i, part := range parts {
		var b strings.Builder
		for j := 0; j < len(part); j++ {
			if part[j] != '~' {
				b.WriteByte(part[j])
				continue
			}
			if j+1 >= len(part) || (part[j+1] != '0' && part[j+1] != '1') {
				return nil, errors.New("invalid JSON Pointer escape")
			}
			j++
			if part[j] == '0' {
				b.WriteByte('~')
			} else {
				b.WriteByte('/')
			}
		}
		parts[i] = b.String()
	}
	return parts, nil
}

// Apply applies the patch to a copy of doc.
func (p Patch) Apply(doc map[string]any) (map[string]any, error) {
	work, _ := cloneValue(doc).(map[string]any)
	if work == nil {
		work = map[string]any{}
	}
	for _, op := range p.operations {
		parts, _ := pointerParts(op.path)
		parent, key, err := locateParent(work, parts)
		if err != nil {
			return nil, patchError(PatchInvalidOperation, op.path, err.Error())
		}
		switch container := parent.(type) {
		case map[string]any:
			old, exists := container[key]
			switch op.op {
			case "add":
				container[key] = cloneValue(op.value)
			case "remove":
				if !exists {
					return nil, patchError(PatchInvalidOperation, op.path, "target does not exist")
				}
				delete(container, key)
			case "replace":
				if !exists {
					return nil, patchError(PatchInvalidOperation, op.path, "target does not exist")
				}
				container[key] = cloneValue(op.value)
			case "test":
				if !exists {
					return nil, patchError(PatchInvalidOperation, op.path, "target does not exist")
				}
				if !equalJSON(old, op.value) {
					return nil, patchError(PatchTestFailed, op.path, "test failed")
				}
			}
		case []any:
			idx, _, e := arrayIndex(key, len(container), op.op == "add")
			if e != nil {
				return nil, patchError(PatchInvalidOperation, op.path, e.Error())
			}
			switch op.op {
			case "add":
				container = append(container, nil)
				copy(container[idx+1:], container[idx:])
				container[idx] = cloneValue(op.value)
				if e := setParent(work, parts[:len(parts)-1], container); e != nil {
					return nil, patchError(PatchInvalidOperation, op.path, e.Error())
				}
			case "remove":
				container = append(container[:idx], container[idx+1:]...)
				if e := setParent(work, parts[:len(parts)-1], container); e != nil {
					return nil, patchError(PatchInvalidOperation, op.path, e.Error())
				}
			case "replace":
				container[idx] = cloneValue(op.value)
			case "test":
				if !equalJSON(container[idx], op.value) {
					return nil, patchError(PatchTestFailed, op.path, "test failed")
				}
			}
		default:
			return nil, patchError(PatchInvalidOperation, op.path, "parent is not a container")
		}
	}
	if documentDepth(work) > maxDocumentDepth {
		return nil, patchError(PatchInvalidOperation, "", "document exceeds maximum JSON nesting depth")
	}
	return work, nil
}

func documentDepth(value any) int {
	if !isContainer(value) {
		return 0
	}
	maxDepth := 1
	switch node := value.(type) {
	case map[string]any:
		for _, child := range node {
			if childDepth := 1 + documentDepth(child); childDepth > maxDepth {
				maxDepth = childDepth
			}
		}
	case []any:
		for _, child := range node {
			if childDepth := 1 + documentDepth(child); childDepth > maxDepth {
				maxDepth = childDepth
			}
		}
	}
	return maxDepth
}

func isContainer(value any) bool {
	switch value.(type) {
	case map[string]any, []any:
		return true
	default:
		return false
	}
}

func locateParent(root any, parts []string) (any, string, error) {
	current := root
	for _, part := range parts[:len(parts)-1] {
		switch node := current.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, "", errors.New("parent does not exist")
			}
			current = next
		case []any:
			idx, appendAt, err := arrayIndex(part, len(node), false)
			if err != nil || appendAt {
				return nil, "", errors.New("invalid array index in parent")
			}
			current = node[idx]
		default:
			return nil, "", errors.New("parent is not a container")
		}
	}
	return current, parts[len(parts)-1], nil
}

func setParent(root any, parts []string, value any) error {
	if len(parts) == 0 {
		return errors.New("root operations are not supported")
	}
	parent, key, err := locateParent(root, parts)
	if err != nil {
		return err
	}
	if obj, ok := parent.(map[string]any); ok {
		obj[key] = value
		return nil
	}
	if arr, ok := parent.([]any); ok {
		idx, appendAt, err := arrayIndex(key, len(arr), false)
		if err != nil || appendAt {
			return errors.New("invalid array index")
		}
		arr[idx] = value
		return nil
	}
	return errors.New("parent is not a container")
}

func arrayIndex(key string, length int, allowEnd bool) (int, bool, error) {
	if key == "-" {
		if allowEnd {
			return length, true, nil
		}
		return 0, false, errors.New("'-' is only valid for add")
	}
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false, errors.New("invalid array index")
	}
	for _, c := range key {
		if c < '0' || c > '9' {
			return 0, false, errors.New("invalid array index")
		}
	}
	i, err := strconv.Atoi(key)
	if err != nil || i > length || (!allowEnd && i == length) {
		return 0, false, errors.New("array index out of bounds")
	}
	return i, false, nil
}

func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = cloneValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}

func equalJSON(a, b any) bool {
	if an, ok := a.(json.Number); ok {
		if bn, ok := b.(json.Number); ok {
			return CanonicalNumber(an) == CanonicalNumber(bn)
		}
	}
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, value := range av {
			other, ok := bv[k]
			if !ok || !equalJSON(value, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equalJSON(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}
