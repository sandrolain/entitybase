// Package document provides shared JSON document operations.
package document

// Merge applies a JSON merge patch to doc.
func Merge(doc, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(doc, k)
			continue
		}
		if obj, ok := v.(map[string]any); ok {
			old, ok := doc[k].(map[string]any)
			if !ok {
				old = map[string]any{}
			}
			Merge(old, obj)
			doc[k] = old
		} else {
			doc[k] = v
		}
	}
}
