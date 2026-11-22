// Package pycompat reproduces Python arithmetic, Decimal(prec=60), and ordered dict semantics
// required for tiered parity with the Python Oracle (ADR-0005).
package pycompat

import (
	"fmt"
	"math"
)

// Round matches Python's built-in round(float) (IEEE 754 round-half-to-even).
// Callers must pass finite values within int64 range; NaN or Inf panics.
func Round(x float64) int64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		panic(fmt.Sprintf("pycompat.Round: non-finite input %v", x))
	}
	r := math.RoundToEven(x)
	if r == 0 {
		return 0 // normalize -0.0
	}
	return int64(r)
}

// IntTrunc matches Python's int(float), truncating toward zero.
func IntTrunc(x float64) int64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		panic(fmt.Sprintf("pycompat.IntTrunc: non-finite input %v", x))
	}
	t := math.Trunc(x)
	if t == 0 {
		return 0 // normalize -0.0
	}
	return int64(t)
}

// FloorDiv matches Python's integer floor division (a // b), rounding toward -infinity.
// Panics when b == 0 (analogous to Python ZeroDivisionError).
func FloorDiv(a, b int64) int64 {
	if b == 0 {
		panic("pycompat.FloorDiv: integer division by zero")
	}
	q := a / b
	r := a % b
	if r != 0 && (r < 0) != (b < 0) {
		q--
	}
	return q
}

// Mod matches Python's integer modulo (a % b), retaining the sign of b when non-zero.
// Invariant: a == b*FloorDiv(a, b) + Mod(a, b).
func Mod(a, b int64) int64 {
	if b == 0 {
		panic("pycompat.Mod: integer modulo by zero")
	}
	r := a % b
	if r != 0 && (r < 0) != (b < 0) {
		r += b
	}
	return r
}

// DivMod matches Python's divmod(a, b) for integers.
func DivMod(a, b int64) (int64, int64) {
	if b == 0 {
		panic("pycompat.DivMod: integer division or modulo by zero")
	}
	q := a / b
	r := a % b
	if r != 0 && (r < 0) != (b < 0) {
		q--
		r += b
	}
	return q, r
}
