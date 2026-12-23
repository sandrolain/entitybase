package document

import (
	"encoding/json"
	"math"
	"math/big"
)

// NumberInRange checks the magnitude against the SQLite signed integer limit.
// Only values rounded to the boundary need exact decimal comparison.
func NumberInRange(n json.Number) bool {
	const limit = 1 << 63
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.Abs(f) > limit {
		return false
	}
	if math.Abs(f) < limit {
		return true
	}
	exact, ok := new(big.Rat).SetString(n.String())
	if !ok {
		return false
	}
	return exact.Abs(exact).Cmp(new(big.Rat).SetUint64(limit)) < 0
}
