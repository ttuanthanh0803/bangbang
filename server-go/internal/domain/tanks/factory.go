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
	case 10000002:
		return NewGrootBehavior()
	case 10000003:
		return NewPandaBehavior(cat)
	case 10000008:
		return NewSpiderBehavior()
	case 10000019:
		return newGundamBehavior(cat)
	case 10000029:
		return NewChopperBehavior(cat)
	case 10000030:
		return NewDarkKnightBehavior()
	case 10000031:
		return NewCaptainBehavior()
	case 10000032:
		return newTeddyBehavior(cat)
	case 10000033:
		return newPeaBehavior(cat)
	case 10000034:
		return NewHulkBehavior()
	case 10000035:
		return NewPegasusBehavior()
	case 10000036:
		return NewWukongBehavior()
	case 10000037:
		return newHuluBehavior(cat)
	case 10000038:
		return NewGhostBehavior()
	case 10000039:
		return newThorBehavior(cat)
	case 10000040:
		return NewWolfBehavior()
	case 10000041:
		return NewLegolasBehavior()
	case 10000042:
		return NewSongokuBehavior()
	case 10000043:
		return NewGiongBehavior()
	case 10000044:
		return NewNarutoBehavior()
	case 10000045:
		return newSpongeBehavior(cat)
	case 10000046:
		return NewLuffyBehavior()
	case 10000047:
		return newPikachuBehavior(cat)
	case 10000048:
		return newAssassinBehavior(cat)
	case 10000049:
		return NewTransformerBehavior()
	case 10000050:
		return NewTimeHunterBehavior()
	case 10000051:
		return NewSonTinhBehavior()
	case 10000052:
		return newPumpkinBehavior(cat)
	case 10000053:
		return NewSupermanBehavior()
	case 10000054:
		return newNoelBehavior(cat)
	case 10000055:
		return newKakashiBehavior(cat)
	case 10000056:
		return newQuanVuBehavior(cat)
	case 10000057:
		return newDraculaBehavior(cat)
	case 10000058:
		return newMedusaBehavior(cat)
	case 10000059:
		return NewPhoenixBehavior()
	case 10000060:
		return NewMinionBehavior()
	case 10000061:
		return NewAngelBehavior()
	case 10000062:
		return NewOptimusBehavior()
	case 10000063:
		return NewThachSanhBehavior()
	case 10000064:
		return NewIchigoBehavior()
	case 10000065:
		return NewMermaidBehavior()
	case 10000066:
		return NewEdwinaBehavior()
	case 10000067:
		return NewZhaoYunBehavior()
	case 10000069:
		return newScorpionBehavior(cat)
	case 10000070:
		return NewDeadpoolBehavior()
	case 10000071:
		return newJokerBehavior(cat)
	case 10000072:
		return newApocalypseBehavior(cat)
	case 10000073:
		return NewBaymaxBehavior()
	case 10000074:
		return newDiaoChanBehavior(cat)
	case 10000075:
		return NewLuBuBehavior()
	case 10000076:
		return newKanekiBehavior(cat)
	case 10000077:
		return NewZoroBehavior()
	case 10000078:
		return NewMikasaBehavior()
	case 10000079:
		return newThuyTinhBehavior(cat)
	case 10000080:
		return NewDoraemonBehavior()
	case 10000081:
		return NewSwordGodBehavior()
	case 10000082:
		return NewNezhaBehavior()
	case 10000083:
		return NewStrangeBehavior()
	case 10000084:
		return newZhugeBehavior(cat)
	case 10000085:
		return NewAthenaBehavior()
	case 10000086:
		return newFoxBehavior(cat)
	case 10000087:
		return newErlangBehavior(cat)
	case 10000088:
		return NewGilgameshBehavior()
	case 10000089:
		return newStarLordBehavior(cat)
	case 10000090:
		return newNatsuBehavior(cat)
	case 10000091:
		return NewCaoCaoBehavior()
	case 10000092:
		return NewHadesBehavior()
	case 10000093:
		return NewSasukeBehavior()
	case 10000094:
		return NewLacLongQuanBehavior()
	case 10000095:
		return NewKurumiBehavior()
	case 10000096:
		return NewKiritoBehavior()
	case 10000097:
		return newMagnetoBehavior(cat)
	case 10000098:
		return newSimayiBehavior(cat)
	case 10000099:
		return NewMulanBehavior()
	case 10000100:
		return newPantherBehavior(cat)
	case 10000101:
		return newSniperBehavior(cat)
	case 10000102:
		return NewSaitamaBehavior()
	case 10000103:
		return NewOxBehavior()
	case 10000104:
		return newFalconBehavior(cat)
	case 10000105:
		return newFireGodBehavior(cat)
	case 10000106:
		return newElsaBehavior(cat)
	case 10000107:
		return newHikariBehavior(cat)
	case 10000108:
		return NewShadowbladeBehavior()
	case 10000109:
		return NewStoneGodBehavior()
	case 10000110:
		return newAquamanBehavior(cat)
	case 10000111:
		return newTsubasaBehavior(cat)
	case 10000112:
		return newChuDuBehavior(cat)
	case 10000113:
		return NewTimeGoddessBehavior()
	case 10000114:
		return NewNightWingBehavior()
	case 10000115:
		return NewDaredevilBehavior()
	default:
		return &arena.BaseBehavior{}
	}
}

func skillRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(id)})
	if err != nil {
		return nil
	}
	return row
}

func effectRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRowRef("EffectTemplate_table.xml", map[string]string{"nId": strconv.Itoa(id)})
	if err != nil {
		return nil
	}
	return row
}

func buffRow(cat *gamedata.Catalog, id int) gamedata.Row {
	if cat == nil {
		return nil
	}
	row, err := cat.TableRowRef("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(id)})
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
	if a.ActiveCaster != nil {
		slot := -1
		if a.CurrentSlot == 0 {
			slot = 0
		}
		return a.ActiveCaster.SkillCooldown(a, baseMS, slot)
	}
	v, err := a.Calc.CooldownMS(baseMS, []*apd.Decimal{})
	if err != nil {
		return baseMS
	}
	return v
}

func emitCooldownSlot(a *arena.Arena, actor *arena.TankActor, skillID, slot int, count int8, endMS, nextChargeMS int64, changed bool) {
	if changed && actor.ID == 1 {
		// Mirror Python props emission: S1579 ownerless local slot cooldown update.
		pkt := arena.EncodeCooldownChg(uint32(skillID), uint8(slot), count, uint64(endMS), uint64(nextChargeMS))
		a.EmitPacket(pkt)
		return
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), count, uint64(endMS), uint64(nextChargeMS), uint32(actor.ID))
	a.EmitPacket(pkt)
}

func stripHitCircleDistance(pos, start, dest geometry.Point, maxLen, halfWidth float64) float64 {
	return geometry.StripHitCircleDistance(pos, start, dest, maxLen, halfWidth)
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

func aimedPoint(start, dest geometry.Point, distance float64, fixed bool) geometry.Point {
	length := geometry.Dist(start, dest)
	if length == 0 {
		return start
	}
	frac := distance / length
	if !fixed && frac > 1 {
		frac = 1
	}
	return roundPoint(geometry.PointAt(start, dest, frac))
}

func inCone(pos, start, dest geometry.Point, radius, degrees float64) bool {
	return geometry.InCone(pos, start, dest, radius, degrees)
}

func piercingStep(
	a *arena.Arena,
	self *arena.TankActor,
	proj *arena.FlightProjectile,
	nowMS int64,
	pierce bool,
	contactRadius float64,
	onHit func(target *arena.TankActor),
) {
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	proj.Pos = end

	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return
	}

	wallFrac := 2.0
	hasStaticWall := false
	waterFrac := 2.0
	hasWaterWall := false
	if !proj.ThroughWalls {
		if wf, ok := a.Map.WallContact(start, end, 0, nil, true); ok {
			wallFrac = wf
			hasStaticWall = true
		}
	}
	water := a.WaterWallRects(nowMS)
	if len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterFrac = wf
			hasWaterWall = true
		}
	}
	hasWall := hasStaticWall || hasWaterWall
	if hasWaterWall && (!hasStaticWall || waterFrac < wallFrac) {
		wallFrac = waterFrac
	}

	type hitEntry struct {
		frac   float64
		target *arena.TankActor
	}
	var contacts []hitEntry
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Camp == self.Camp || target.IsUntargetable(a, nowMS) {
			continue
		}
		if hasGenKey(proj.HitsGen, target.ID, target.Generation) {
			continue
		}
		if proj.SharedHits != nil {
			if _, ok := proj.SharedHits[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}]; ok {
				continue
			}
		}
		if hit, ok := arena.ActorContact(start, end, target, prevMS, nowMS, contactRadius); ok && (!hasWall || hit < wallFrac) {
			contacts = append(contacts, hitEntry{frac: hit, target: target})
		}
	}
	for i := 0; i < len(contacts); i++ {
		for j := i + 1; j < len(contacts); j++ {
			if contacts[j].frac < contacts[i].frac || (contacts[j].frac == contacts[i].frac && contacts[j].target.ID < contacts[i].target.ID) {
				contacts[i], contacts[j] = contacts[j], contacts[i]
			}
		}
	}
	for _, c := range contacts {
		if proj.Kind == "bullet" && self.ProjectileBlockedInArena(a, c.target, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return
		}
		key := arena.ActorGenKey{ID: c.target.ID, Generation: c.target.Generation}
		proj.HitsGen = append(proj.HitsGen, key)
		if proj.SharedHits != nil {
			proj.SharedHits[key] = struct{}{}
		}
		if onHit != nil {
			onHit(c.target)
		}
		if !pierce {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return
		}
	}
	if hasWall || nowMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		su := a.QueueSceneUpdate()
		if hasStaticWall && (!hasWaterWall || wallFrac == staticWallFrac(hasStaticWall, wallFrac, hasWaterWall, waterFrac)) {
			su.BlownBullets = append(su.BlownBullets, proj.ID)
		} else {
			su.ExpiredBullets = append(su.ExpiredBullets, proj.ID)
		}
		return
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		owner, ok := ar.Actor(ownerID)
		if !ok {
			ar.UnregisterProjectile(proj.ID)
			return
		}
		owner.FlightStep(ar, proj, dueMS)
	})
}

func staticWallFrac(hasStatic bool, staticF float64, hasWater bool, waterF float64) float64 {
	if hasWater && (!hasStatic || waterF < staticF) {
		return waterF
	}
	return staticF
}
