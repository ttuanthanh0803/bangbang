package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var songokuSlots = map[int]int{0: 316100, 1: 316201, 2: 316301}

type songokuTP struct {
	targetID         int
	targetGeneration int
	power            *apd.Decimal
}

// SongokuBehavior implements tank 10000042 (Songoku).
type SongokuBehavior struct {
	arena.BaseBehavior
	nearby   int
	teleport *songokuTP
}

// NewSongokuBehavior constructs a Songoku tank behavior.
func NewSongokuBehavior() arena.TankBehavior {
	return &SongokuBehavior{}
}

func (t *SongokuBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *SongokuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := songokuSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *SongokuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if a.ActiveCaster == self {
		return
	}
	emitCooldownSlot(a, self, songokuSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *SongokuBehavior) countNearby(a *arena.Arena, self *arena.TankActor, nowMS int64) int {
	cnt := 0
	pos := self.PositionAt(nowMS)
	for _, ac := range a.ActorsInOrder() {
		if ac.Alive && ac.Camp != self.Camp &&
			!ac.IsNPC && !ac.IsSummon && !ac.IsMapObject && !ac.IsBase && !ac.IsRobo && ac.NPCTemplateID == 0 &&
			geometry.Dist(pos, ac.PositionAt(nowMS)) <= 432 {
			cnt++
			if cnt == 3 {
				break
			}
		}
	}
	return cnt
}

func (t *SongokuBehavior) formIdx(self *arena.TankActor, nowMS int64) int {
	for i := 0; i < 4; i++ {
		if self.HasBuff(316311+i, nowMS) {
			return i
		}
	}
	return -1
}

func (t *SongokuBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 5 {
		if form := t.formIdx(self, nowMS); form >= 0 {
			mult := []string{"1", "1.1", "1.3", "1.5"}[form]
			return decSub(a.DecCtx, pycompat.DecimalFromInt(0), pycompat.MustDecimal(mult))
		}
	}
	return pycompat.DecimalFromInt(0)
}

func (t *SongokuBehavior) power(a *arena.Arena, self *arena.TankActor, nowMS int64) *apd.Decimal {
	en := self.CombatStat(a, "iEgAtk", nowMS)
	if form := t.formIdx(self, nowMS); form >= 0 {
		mult := []string{"2", "2.1", "2.3", "2.5"}[form]
		return decMulStr(a.DecCtx, en, mult)
	}
	return en
}

func emitSongokuMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *SongokuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.Cooldowns != nil {
		self.Cooldowns.Delete(10)
		for _, s := range []int{0, 1, 2} {
			sk := songokuSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	t.nearby = 0
	t.teleport = nil
	applyBuffIDs(a, self, self, nowMS, 316141)
	t.stepAura(a, self.ID, self.Generation, nowMS)
}

func (t *SongokuBehavior) stepAura(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepAura(ar, ownerID, gen, dueMS+1000)
		t.updateAura(ar, cur, dueMS)
	})
}

func (t *SongokuBehavior) updateAura(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cnt := 0
	if t.formIdx(self, nowMS) < 0 {
		cnt = t.countNearby(a, self, nowMS)
	}
	if cnt != t.nearby {
		if t.nearby > 0 {
			removeBuffIDs(a, self, nowMS, 316130+t.nearby)
		}
		t.nearby = cnt
	}
	if cnt > 0 {
		applyBuffIDs(a, self, self, nowMS, 316130+cnt)
	}
}

func (t *SongokuBehavior) StripDefenses(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, start := range []int{316311, 316321, 316331} {
		for tmpl := start; tmpl < start+4; tmpl++ {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	t.updateAura(a, self, nowMS)
}

func (t *SongokuBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !self.Alive {
		t.teleport = nil
	}
}

func (t *SongokuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := songokuSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot == 0 && start == dest {
		return false
	}
	var target *arena.TankActor
	if slot == 1 {
		t1, okT := a.Actor(req.TargetID)
		if !okT || !t1.Alive || t1.IsUntargetable(a, nowMS) || geometry.Dist(start, t1.PositionAt(nowMS)) > 432 {
			return false
		}
		if t1.Camp != self.Camp && !a.TeamVisible(self, t1, nowMS) {
			return false
		}
		target = t1
	}
	pwr := t.power(a, self, nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 316100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           pwr,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	t.emitCD(a, self, slot)
	emitSkillScene(a, self, skillID, start, dest, req.TargetID)
	if slot == 1 {
		tp := &songokuTP{targetID: target.ID, targetGeneration: target.Generation, power: pwr}
		t.teleport = tp
		applyBuffIDs(a, self, target, nowMS, 316201)
		ownerID := self.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.teleport != tp || !cur.Alive {
				return
			}
			t.teleport = nil
			tgt, okT := ar.Actor(tp.targetID)
			if !okT || !tgt.Alive || tgt.Generation != tp.targetGeneration {
				return
			}
			bDest := cur.BlinkDestination(ar, cur.PositionAt(dueMS), tgt.PositionAt(dueMS), dueMS)
			cur.Position = bDest
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			emitSongokuMove(ar, cur, bDest, 0, 5)
			if tgt.Camp != cur.Camp {
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, tp.power, "2"), combatmath.SchoolEnergy, 316201, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 316213)
			}
		})
		return true
	}
	cnt := t.countNearby(a, self, nowMS)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 144 {
			continue
		}
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, pwr, "2"), combatmath.SchoolEnergy, 316301, nowMS)
		if a.Finished() {
			break
		}
		applyBuffIDs(a, self, tgt, nowMS, 316302)
		if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
			origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
			aimTarget := origin
			if origin == start {
				aimTarget = geometry.Point{X: start.X + 1, Y: start.Y}
			}
			pushDest := aimedPoint(start, aimTarget, geometry.Dist(start, origin)+144, true)
			dur := tgt.SetMotion(a, origin, pushDest, 720, 8, 1, nowMS)
			tgt.ForcedUntil.Set(nowMS + dur)
			if tgt.Motion != nil {
				emitSongokuMove(a, tgt, intPoint(tgt.Motion.Dest), 720, 1)
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 316311+cnt, 316321+cnt, 316331+cnt)
	t.updateAura(a, self, nowMS)
	return true
}
