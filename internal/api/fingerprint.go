package api

import (
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"strings"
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
		return canonicalNumber(v)
	default:
		return value
	}
}

// Normalize decimal spellings exactly, without rounding large integers or
// expanding large exponents. The decoder has already checked JSON syntax.
func canonicalNumber(number json.Number) json.Number {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number.String()), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	power := new(big.Int)
	if exponent != "" {
		power.SetString(exponent, 10)
	}
	power.Add(power, big.NewInt(int64(len(digits)-len(trimmed)-len(fraction))))
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed + "e" + power.String())
}
