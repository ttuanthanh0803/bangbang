package tanks

import (
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var teddySlots = map[int]int{0: 306100, 1: 306201, 2: 306301}

// TeddyBehavior ports server/domain/actions/teddy_actions.py (10000032).
type TeddyBehavior struct {
	arena.BaseBehavior
}

func newTeddyBehavior(_ *gamedata.Catalog) *TeddyBehavior {
	return &TeddyBehavior{}
}

func (t *TeddyBehavior) HandlesSlot0Cast() bool { return true }

func (t *TeddyBehavior) OnSpawn(_ *arena.Arena, self *arena.TankActor, _ int64) {
	self.Cooldowns.Delete(10)
}

func (t *TeddyBehavior) CooldownPacket(a *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := teddySlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (t *TeddyBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate == 306100 {
		applyBuffIDs(a, self, target, nowMS, 306101, 306102, 306103)
	}
}

func (t *TeddyBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 306301 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if nowMS < finishMS {
		proj.Previous.Set(nowMS)
		ownerID := self.ID
		a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		return true
	}
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Camp == self.Camp {
			continue
		}
		dist := geometry.Dist(proj.End, target.PositionAt(nowMS))
		if dist > 216 {
			continue
		}
		dealSchoolDamage(a, self, target, proj.Raw, combatmath.SchoolEnergy, 306301, nowMS)
		if dist <= 144 {
			applyBuffIDs(a, self, target, nowMS, 306311, 306321, 306331, 306341)
		}
	}
	return true
}

func (t *TeddyBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := teddySlots[slot]
	if !ok || !self.Alive || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	if slot != 1 && self.Blocked(a, "attack", nowMS) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 1 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	if slot == 2 && geometry.Dist(start, dest) > 528 {
		return false
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000}[slot]
	startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 306100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           self.CombatStat(a, "iEgAtk", nowMS),
			Start:         &start,
		}, nowMS)
	case 1:
		emitSkillScene(a, self, 306201, start, start, self.ID)
		type allyDist struct {
			dist float64
			id   int
			act  *arena.TankActor
		}
		var allies []allyDist
		for _, cand := range a.ActorsInOrder() {
			if cand.ID != self.ID && cand.Camp == self.Camp && cand.Alive && !cand.IsNPC {
				allies = append(allies, allyDist{dist: geometry.Dist(start, cand.PositionAt(nowMS)), id: cand.ID, act: cand})
			}
		}
		sort.SliceStable(allies, func(i, j int) bool {
			if allies[i].dist != allies[j].dist {
				return allies[i].dist < allies[j].dist
			}
			return allies[i].id < allies[j].id
		})
		if len(allies) > 2 {
			allies = allies[:2]
		}
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.2"), self, nowMS)
		for _, al := range allies {
			_, _ = al.act.RestoreHP(a, decMulStr(a.DecCtx, al.act.MaxHP, "0.2"), self, nowMS)
		}
		self.Cleanse(a, nowMS)
	case 2:
		ident := a.NewObjectID(2)
		factor := 1.0
		if self.HasBuff(10400233, nowMS) {
			factor = 1.15
		}
		speed := math.Max(1, float64(pycompat.Round(geometry.Dist(start, dest)*factor)))
		proj := &arena.FlightProjectile{
			ID:               ident,
			Kind:             "bullet",
			OwnerID:          self.ID,
			SkillTemplate:    306301,
			School:           combatmath.SchoolEnergy,
			Raw:              enPower(a, self, "3.79", nowMS),
			Start:            start,
			End:              dest,
			Pos:              start,
			Speed:            speed,
			SourceGeneration: self.Generation,
		}
		proj.Begin.Set(nowMS)
		proj.Previous.Set(nowMS)
		proj.Finish.Set(nowMS + pycompat.Round(1000.0/factor))
		a.RegisterProjectile(proj)
		ownerID := self.ID
		a.Queue(nowMS+20, func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		emitFireScene(a, ident, self, start, dest, int16(speed), 306301)
	}
	return true
}
