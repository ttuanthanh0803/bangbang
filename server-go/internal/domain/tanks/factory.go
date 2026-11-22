package tanks

import (
	"math"
	"strconv"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// NewBehavior constructs the TankBehavior for tankID using immutable gamedata.Catalog templates.
// Returns &arena.BaseBehavior{} for tank IDs not yet ported.
func NewBehavior(tankID int, cat *gamedata.Catalog) arena.TankBehavior {
	switch tankID {
	case 10000001:
		return newIronManBehavior(cat)
	case 10000019:
		return newGundamBehavior(cat)
	case 10000048:
		return newAssassinBehavior(cat)
	case 10000056:
		return newQuanVuBehavior(cat)
	case 10000100:
		return newPantherBehavior(cat)
	default:
		return &arena.BaseBehavior{}
	}
}

func skillRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRow("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(id)})
	if err != nil {
		return nil
	}
	return row
}

func effectRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRow("EffectTemplate_table.xml", map[string]string{"nId": strconv.Itoa(id)})
	if err != nil {
		return nil
	}
	return row
}

func buffRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(id)})
	if err != nil {
		return nil
	}
	return row
}

func rowInt(row gamedata.Row, key string, def int) int {
	if row == nil {
		return def
	}
	s := strings.TrimSpace(row[key])
	if s == "" {
		return def
	}
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int(pycompat.Round(f))
	}
	return def
}

func rowInt64(row gamedata.Row, key string, def int64) int64 {
	if row == nil {
		return def
	}
	s := strings.TrimSpace(row[key])
	if s == "" {
		return def
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return pycompat.Round(f)
	}
	return def
}

func rowDec(row gamedata.Row, key, def string) *apd.Decimal {
	if row != nil {
		if s := strings.TrimSpace(row[key]); s != "" {
			if d, err := pycompat.ParseDecimal(s); err == nil {
				return d
			}
		}
	}
	return pycompat.MustDecimal(def)
}

func decMul(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	var out apd.Decimal
	_ = dc.Mul(&out, a, b)
	return &out
}

func decMulStr(dc *pycompat.DecimalContext, a *apd.Decimal, s string) *apd.Decimal {
	return decMul(dc, a, pycompat.MustDecimal(s))
}

func decAdd(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	var out apd.Decimal
	_ = dc.Add(&out, a, b)
	return &out
}

func decSub(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	var out apd.Decimal
	_ = dc.Sub(&out, a, b)
	return &out
}

func roundPoint(pt geometry.Point) geometry.Point {
	return geometry.Point{
		X: float64(pycompat.Round(pt.X)),
		Y: float64(pycompat.Round(pt.Y)),
	}
}

func intPoint(pt geometry.Point) geometry.IntPoint {
	return geometry.IntPoint{
		X: int(pycompat.Round(pt.X)),
		Y: int(pycompat.Round(pt.Y)),
	}
}

func ptFromInt(p geometry.IntPoint) geometry.Point {
	return geometry.Point{X: float64(p.X), Y: float64(p.Y)}
}

func skillCooldown(a *arena.Arena, baseMS int64) int64 {
	if a == nil || a.Calc == nil {
		return baseMS
	}
	v, err := a.Calc.CooldownMS(baseMS, nil)
	if err != nil {
		return baseMS
	}
	return v
}

func emitCooldownSlot(a *arena.Arena, actor *arena.TankActor, skillID, slot int, count int8, endMS, nextChargeMS int64, changed bool) {
	msgID := uint16(1572)
	if changed && actor.ID == 1 {
		// Mirror Python props emission; client cooldown state uses endMS on slot.
		pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), count, uint64(endMS), uint64(nextChargeMS), uint32(actor.ID))
		pkt.MsgID = 1579
		pkt.Payload = pkt.Payload[:22]
		a.EmitPacket(pkt)
		return
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), count, uint64(endMS), uint64(nextChargeMS), uint32(actor.ID))
	pkt.MsgID = msgID
	a.EmitPacket(pkt)
}

func stripHitCircleDistance(pos, start, dest geometry.Point, maxLen, halfWidth float64) float64 {
	dx, dy := dest.X-start.X, dest.Y-start.Y
	length := math.Hypot(dx, dy)
	if length == 0 {
		return math.Inf(1)
	}
	ax, ay := pos.X-start.X, pos.Y-start.Y
	along := (ax*dx + ay*dy) / length
	side := (-ax*dy + ay*dx) / length
	outX := math.Max(0, math.Max(-along, along-maxLen))
	outY := math.Max(0, math.Abs(side)-halfWidth)
	return math.Hypot(outX, outY)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
