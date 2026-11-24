package pycompat

import (
	"fmt"
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// DefaultDecimalPrecision matches server/domain/battle/combat_math.py CTX = Context(prec=60, rounding=ROUND_HALF_UP).
const DefaultDecimalPrecision = 60

// DecimalContext executes deterministic Decimal arithmetic matching Python's combat_math.CTX.
// Instances are NOT goroutine-safe; create one per Arena goroutine (or per call) to reuse scratch state safely.
type DecimalContext struct {
	ctx     apd.Context
	ceilCtx apd.Context
	scratch apd.Decimal
}

// NewDecimalContext returns a fresh DecimalContext configured with prec=60 and ROUND_HALF_UP.
func NewDecimalContext() *DecimalContext {
	traps := apd.InvalidOperation | apd.DivisionByZero | apd.Overflow
	return &DecimalContext{
		ctx: apd.Context{
			Precision:   DefaultDecimalPrecision,
			MaxExponent: apd.MaxExponent,
			MinExponent: apd.MinExponent,
			Rounding:    apd.RoundHalfUp,
			Traps:       traps,
		},
		ceilCtx: apd.Context{
			Precision:   DefaultDecimalPrecision,
			MaxExponent: apd.MaxExponent,
			MinExponent: apd.MinExponent,
			Rounding:    apd.RoundCeiling,
			Traps:       traps,
		},
	}
}

// ParseDecimal parses an exact decimal string without floating-point coercion.
func ParseDecimal(s string) (*apd.Decimal, error) {
	d, _, err := apd.NewFromString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("parse decimal %q: %w", s, err)
	}
	return d, nil
}

// MustDecimal parses a decimal literal and panics on invalid input (for static constants/tests).
func MustDecimal(s string) *apd.Decimal {
	d, err := ParseDecimal(s)
	if err != nil {
		panic(err)
	}
	return d
}

// DecimalFromInt constructs an exact Decimal from an int64.
func DecimalFromInt(v int64) *apd.Decimal {
	return apd.New(v, 0)
}

// CloneDecimal returns an independent heap copy of an apd.Decimal.
func CloneDecimal(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return nil
	}
	return new(apd.Decimal).Set(d)
}

// Add sets dst = a + b using prec=60 ROUND_HALF_UP.
func (c *DecimalContext) Add(dst, a, b *apd.Decimal) error {
	_, err := c.ctx.Add(dst, a, b)
	return err
}

// Sub sets dst = a - b using prec=60 ROUND_HALF_UP.
func (c *DecimalContext) Sub(dst, a, b *apd.Decimal) error {
	_, err := c.ctx.Sub(dst, a, b)
	return err
}

// Mul sets dst = a * b using prec=60 ROUND_HALF_UP.
func (c *DecimalContext) Mul(dst, a, b *apd.Decimal) error {
	_, err := c.ctx.Mul(dst, a, b)
	return err
}

// Quo sets dst = a / b using prec=60 ROUND_HALF_UP.
func (c *DecimalContext) Quo(dst, a, b *apd.Decimal) error {
	_, err := c.ctx.Quo(dst, a, b)
	return err
}

// QuantizeMilli quantizes x to 3 decimal places (Q = 0.001) with ROUND_HALF_UP.
func (c *DecimalContext) QuantizeMilli(dst, x *apd.Decimal) error {
	_, err := c.ctx.Quantize(dst, x, -3)
	if err != nil {
		return err
	}
	// Normalize -0.000 -> 0.000 (consistent with Python quantize semantics for non-negative combat outputs).
	if dst.IsZero() && dst.Negative {
		dst.Negative = false
	}
	return nil
}

// CeilInt64 rounds x toward +infinity to an integer, matching Python's
// Decimal.to_integral_value(rounding=ROUND_CEILING).
func (c *DecimalContext) CeilInt64(x *apd.Decimal) (int64, error) {
	if _, err := c.ceilCtx.Quantize(&c.scratch, x, 0); err != nil {
		return 0, err
	}
	if c.scratch.IsZero() && c.scratch.Negative {
		c.scratch.Negative = false
	}
	return c.scratch.Int64()
}

// FormatString formats d in plain decimal notation matching Python str(Decimal) for combat values.
func FormatString(d *apd.Decimal) string {
	return d.Text('f')
}

// Reduce strips insignificant trailing fractional zeros from x into dst and returns the count removed.
func (c *DecimalContext) Reduce(dst, x *apd.Decimal) int {
	_, removed := dst.Reduce(x)
	return removed
}
