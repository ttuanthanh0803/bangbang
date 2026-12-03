package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

func isNonTankActor(t *arena.TankActor) bool {
	return t.NPCTemplateID != 0 || t.IsNPC || t.IsSummon || t.IsMapObject
}

func loadSlotsSkills(cat *gamedata.Catalog, slots map[int]int) map[int]gamedata.Row {
	m := make(map[int]gamedata.Row, len(slots))
	for _, sid := range slots {
		m[sid] = skillRow(cat, sid)
	}
	return m
}

func emitSkillScene(a *arena.Arena, self *arena.TankActor, skillID int, start, dest geometry.Point, targetID int) {
	s := intPoint(start)
	d := intPoint(dest)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner:   uint32(self.ID),
		Target:  uint32(targetID),
		SkillID: uint32(skillID),
		SX:      int16(s.X),
		SY:      int16(s.Y),
		DX:      int16(d.X),
		DY:      int16(d.Y),
	})
}

func emitSkillReadyScene(a *arena.Arena, self *arena.TankActor, skillID int, start, dest geometry.Point, targetID int) {
	s := intPoint(start)
	d := intPoint(dest)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner:   uint32(self.ID),
		Target:  uint32(targetID),
		SkillID: uint32(skillID),
		SX:      int16(s.X),
		SY:      int16(s.Y),
		DX:      int16(d.X),
		DY:      int16(d.Y),
		Ready:   1,
	})
}

func emitMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func emitFireScene(a *arena.Arena, bulletID uint32, self *arena.TankActor, start, dest geometry.Point, speed int16, skillID int) {
	s := intPoint(start)
	d := intPoint(dest)
	a.QueueSceneUpdate().Fires = append(a.QueueSceneUpdate().Fires, arena.FireEvent{
		BulletID:      bulletID,
		Owner:         uint32(self.ID),
		SX:            int16(s.X),
		SY:            int16(s.Y),
		DX:            int16(d.X),
		DY:            int16(d.Y),
		Speed:         speed,
		SkillTemplate: uint32(skillID),
	})
}

func startSlotCooldown(a *arena.Arena, self *arena.TankActor, skillID, slot int, baseMS, nowMS int64) int64 {
	cd := skillCooldown(a, baseMS)
	end := nowMS + cd
	self.SetCooldown(slot, skillID, end)
	emitCooldownSlot(a, self, skillID, slot, -1, end, 0, true)
	emitCooldownSlot(a, self, skillID, slot, -1, end, 0, false)
	return end
}

func applyBuffIDs(a *arena.Arena, caster, target *arena.TankActor, nowMS int64, templates ...int) {
	if target == nil {
		return
	}
	for _, tmpl := range templates {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: caster.ID}, nowMS)
	}
}

func applyBuffDur(a *arena.Arena, caster, target *arena.TankActor, tmpl int, durMS, nowMS int64) {
	if target == nil {
		return
	}
	target.ApplyBuff(a, arena.BuffSpec{
		TemplateID:  tmpl,
		SourceID:    caster.ID,
		DurationMS:  durMS,
		HasDuration: true,
	}, nowMS)
}

func removeBuffIDs(a *arena.Arena, target *arena.TankActor, nowMS int64, templates ...int) {
	if target == nil {
		return
	}
	for _, tmpl := range templates {
		target.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
}

func areaEnemyTargets(a *arena.Arena, self *arena.TankActor, center geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if !t.Alive || t.Camp == self.Camp || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if radius < 0 || geometry.Dist(center, t.PositionAt(nowMS)) <= radius {
			out = append(out, t)
		}
	}
	return out
}

func areaAllyTargets(a *arena.Arena, self *arena.TankActor, center geometry.Point, radius float64, includeSelf bool, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if !t.Alive || t.Camp != self.Camp {
			continue
		}
		if !includeSelf && t.ID == self.ID {
			continue
		}
		if radius < 0 || geometry.Dist(center, t.PositionAt(nowMS)) <= radius {
			out = append(out, t)
		}
	}
	return out
}

func coneEnemyTargets(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, radius, degrees float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if !t.Alive || t.Camp == self.Camp || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if inCone(t.PositionAt(nowMS), start, dest, radius, degrees) {
			out = append(out, t)
		}
	}
	return out
}

func stripEnemyTargets(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, maxLen, halfWidth float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if !t.Alive || t.Camp == self.Camp || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if stripHitCircleDistance(t.PositionAt(nowMS), start, dest, maxLen, halfWidth) <= 36.0 {
			out = append(out, t)
		}
	}
	return out
}

func inStripEnemyTargets(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, length, width float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if !t.Alive || t.Camp == self.Camp || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if geometry.InStrip(t.PositionAt(nowMS), start, dest, length, width) {
			out = append(out, t)
		}
	}
	return out
}

func findTargetActor(a *arena.Arena, self *arena.TankActor, targetID int, maxRange float64, nowMS int64) *arena.TankActor {
	t, ok := a.Actor(targetID)
	if !ok || !t.Alive || t.Camp == self.Camp || t.IsUntargetable(a, nowMS) {
		return nil
	}
	if maxRange > 0 && geometry.Dist(self.PositionAt(nowMS), t.PositionAt(nowMS)) > maxRange {
		return nil
	}
	return t
}

func findAllyTargetActor(a *arena.Arena, self *arena.TankActor, targetID int, maxRange float64, allowSelf bool, nowMS int64) *arena.TankActor {
	t, ok := a.Actor(targetID)
	if !ok || !t.Alive || t.Camp != self.Camp {
		return nil
	}
	if !allowSelf && t.ID == self.ID {
		return nil
	}
	if maxRange > 0 && geometry.Dist(self.PositionAt(nowMS), t.PositionAt(nowMS)) > maxRange {
		return nil
	}
	return t
}

func apPower(a *arena.Arena, self *arena.TankActor, mult string, nowMS int64) *apd.Decimal {
	ap := self.CombatStat(a, "iAttack", nowMS)
	return decMulStr(a.DecCtx, ap, mult)
}

func enPower(a *arena.Arena, self *arena.TankActor, mult string, nowMS int64) *apd.Decimal {
	en := self.CombatStat(a, "iEgAtk", nowMS)
	return decMulStr(a.DecCtx, en, mult)
}

func dealSchoolDamage(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, school combatmath.School, skillID int, nowMS int64) arena.HitOutcome {
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:  school,
		SkillID: skillID,
	}, nowMS)
	return out
}

func skillCDMS(row gamedata.Row, def int64) int64 {
	if v := rowInt64(row, "iCoolTime", 0); v > 0 {
		return v
	}
	if v := rowInt64(row, "iCdTime", 0); v > 0 {
		return v
	}
	if v := rowInt64(row, "nCdTime", 0); v > 0 {
		return v
	}
	return def
}

func skillRangeVal(row gamedata.Row, def float64) float64 {
	if v := rowInt(row, "iRange", 0); v > 0 {
		return float64(v)
	}
	if v := rowInt(row, "nRange", 0); v > 0 {
		return float64(v)
	}
	return def
}

func clampDistDest(start, dest geometry.Point, maxDist float64) geometry.Point {
	d := geometry.Dist(start, dest)
	if d <= 0 || d <= maxDist {
		return dest
	}
	return roundPoint(geometry.PointAt(start, dest, maxDist/d))
}

func angleStepDest(start, dest geometry.Point, degOffset, dist float64) geometry.Point {
	ang := math.Atan2(dest.Y-start.Y, dest.X-start.X) + degOffset*(math.Pi/180.0)
	return geometry.Point{
		X: float64(pycompat.Round(start.X + math.Cos(ang)*dist)),
		Y: float64(pycompat.Round(start.Y + math.Sin(ang)*dist)),
	}
}
