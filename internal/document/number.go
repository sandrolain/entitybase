package document

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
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

// CanonicalNumber normalizes decimal spellings without rounding large values
// or expanding large exponents.
func CanonicalNumber(number json.Number) json.Number {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number.String()), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	correction := int64(len(digits) - len(trimmed) - len(fraction))
	power := new(big.Int)
	if len(strings.TrimPrefix(strings.TrimPrefix(exponent, "+"), "-")) > 64 && decimalExponent(exponent) {
		exponent = addDecimal(exponent, correction)
	} else {
		if exponent != "" {
			power.SetString(exponent, 10)
		}
		power.Add(power, big.NewInt(correction))
		exponent = power.String()
	}
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed + "e" + exponent)
}

func decimalExponent(value string) bool {
	value = strings.TrimPrefix(strings.TrimPrefix(value, "+"), "-")
	if value == "" {
		return false
	}
	for i := range value {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func addDecimal(value string, correction int64) string {
	negative := strings.HasPrefix(value, "-")
	value = strings.TrimPrefix(strings.TrimPrefix(value, "+"), "-")
	value = strings.TrimLeft(value, "0")
	if value == "" {
		value = "0"
	}
	if correction == 0 {
		if negative && value != "0" {
			return "-" + value
		}
		return value
	}
	corrNegative := correction < 0
	corr := strconv.FormatInt(correction, 10)
	corr = strings.TrimPrefix(corr, "-")
	if negative == corrNegative {
		result := addMagnitude(value, corr)
		if negative {
			return "-" + result
		}
		return result
	}
	cmp := compareMagnitude(value, corr)
	if cmp == 0 {
		return "0"
	}
	if cmp > 0 {
		result := subtractMagnitude(value, corr)
		if negative {
			return "-" + result
		}
		return result
	}
	result := subtractMagnitude(corr, value)
	if corrNegative {
		return "-" + result
	}
	return result
}

func compareMagnitude(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}

func addMagnitude(a, b string) string {
	if len(a) < len(b) {
		a, b = b, a
	}
	out := []byte(a)
	carry := 0
	for i, j := len(out)-1, len(b)-1; i >= 0; i, j = i-1, j-1 {
		sum := int(out[i]-'0') + carry
		if j >= 0 {
			sum += int(b[j] - '0')
		}
		out[i] = byte(sum%10) + '0'
		carry = sum / 10
	}
	if carry != 0 {
		return "1" + string(out)
	}
	return string(out)
}

func subtractMagnitude(a, b string) string {
	out := []byte(a)
	borrow := 0
	for i, j := len(out)-1, len(b)-1; i >= 0; i, j = i-1, j-1 {
		digit := int(out[i]-'0') - borrow
		if j >= 0 {
			digit -= int(b[j] - '0')
		}
		if digit < 0 {
			digit += 10
			borrow = 1
		} else {
			borrow = 0
		}
		out[i] = byte(digit) + '0'
	}
	return strings.TrimLeft(string(out), "0")
}
