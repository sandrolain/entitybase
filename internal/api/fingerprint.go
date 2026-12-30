package api

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/sandrolain/entitybase/internal/document"
)

// createFingerprint hashes the client input before applying defaults, binding it
// to the identity. Marshal sorts object keys, including nested objects.
func createFingerprint(input map[string]any, subject, tenant string) ([32]byte, error) {
	encoded, err := json.Marshal([]any{canonicalValue(input), subject, tenant})
	return sha256.Sum256(encoded), err
}

func canonicalValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = canonicalValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = canonicalValue(item)
		}
		return out
	case json.Number:
		return document.CanonicalNumber(v)
	default:
		return value
	}
}
