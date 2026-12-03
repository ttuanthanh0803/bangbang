package tanks

import (
	"math"
	"slices"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	sniperSlots = map[int]int{0: 376100, 1: 376201, 2: 376301, 10: 376401}
	sniperShots = []int{376310, 376320, 376330}
)

type sniperReady struct {
	slot  int
	skill int
	start geometry.Point
	dest  geometry.Point
	power *apd.Decimal
}

type sniperTrap struct {
	id        uint32
	pos       geometry.Point
	power     *apd.Decimal
	triggered bool
	previous  arena.Deadline
	end       arena.Deadline
}

type sniperWallCast struct {
	targetID  int
	targetGen int
	end       arena.Deadline
	motion    *arena.MotionState
	wall      bool
}

// SniperBehavior ports server/domain/actions/sniper_actions.py (10000101).
type SniperBehavior struct {
	arena.BaseBehavior
	cat          *gamedata.Catalog
	ready        *sniperReady
	hasSpecial   bool
	specialIdx   int
	specialGen   int
	traps        map[uint32]*sniperTrap
	aimBegin     arena.Deadline
	aimNextStack arena.Deadline
	aimPos       geometry.Point
	aimCount     int
	combatEnd    arena.Deadline
	untargetable bool
}

func newSniperBehavior(cat *gamedata.Catalog) *SniperBehavior {
	return &SniperBehavior{
		cat:   cat,
		traps: make(map[uint32]*sniperTrap),
	}
}

func (s *SniperBehavior) HandlesSlot0Cast() bool {
	return true
}

func (s *SniperBehavior) IsReady() bool {
	return s.ready != nil
}

func (s *SniperBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot {
		return
	}
	skill := sniperSlots[slot]
	if slot == 0 {
		if s.hasSpecial {
			skill = sniperShots[s.specialIdx]
		} else if self.HasBuff(376142, nowMS) {
			skill = 376151
		}
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && s.hasSpecial {
		end = 0
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (s *SniperBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := sniperSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 {
		if s.hasSpecial {
			skill = sniperShots[s.specialIdx]
		} else if self.HasBuff(376142, nowMS) {
			skill = 376151
		}
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && s.hasSpecial {
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (s *SniperBehavior) updateVis(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	_, revealed := self.BuffTypes(a, nowMS)[32]
	s.untargetable = self.HasBuff(376111, nowMS) && !revealed
}

func (s *SniperBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	s.updateVis(a, self, nowMS)
	return s.untargetable
}

func (s *SniperBehavior) conceal(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.HasBuff(376111, nowMS) {
		applyBuffIDs(a, self, self, nowMS, 376111, 376112)
	}
	s.updateVis(a, self, nowMS)
}

func (s *SniperBehavior) activity(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	s.combatEnd.Set(nowMS + 2000)
	removeBuffIDs(a, self, nowMS, 376111, 376112)
	applyBuffIDs(a, self, self, nowMS, 376121)
	s.updateVis(a, self, nowMS)
}

func (s *SniperBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&s.aimBegin, &s.aimNextStack, &s.combatEnd)
	if self.Cooldowns != nil {
		for sl, sk := range sniperSlots {
			cs, ok := self.Cooldowns.Get(sl)
			if !ok {
				self.Cooldowns.Set(sl, &arena.CooldownSlot{Slot: sl, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	s.ready = nil
	s.hasSpecial = false
	s.specialIdx = 0
	s.specialGen++
	s.aimBegin.Set(nowMS)
	s.aimNextStack.Set(nowMS + 2000)
	s.aimPos = self.PositionAt(nowMS)
	s.aimCount = 0
	s.combatEnd.Clear()
	for tmpl := 376101; tmpl <= 376107; tmpl++ {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
	s.conceal(a, self, nowMS)
	s.emitCD(a, self, 0, true, nowMS)
}

func (s *SniperBehavior) OnDamage(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if self.Alive && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		s.activity(a, self, nowMS)
	}
}

func (s *SniperBehavior) resetAim(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	changed := self.HasBuff(376142, nowMS)
	s.aimBegin.Set(nowMS)
	s.aimNextStack.Set(nowMS + 2000)
	s.aimPos = self.PositionAt(nowMS)
	s.aimCount = 0
	removeBuffIDs(a, self, nowMS, 376142, 376141)
	if changed {
		s.emitCD(a, self, 0, true, nowMS)
	}
}

func (s *SniperBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive {
		return
	}
	pos := self.PositionAt(nowMS)
	if pos != s.aimPos || (self.Motion != nil && nowMS < self.Motion.End.AtMS) {
		s.resetAim(a, self, nowMS)
	} else {
		if nowMS >= s.aimBegin.AtMS+1500 && !s.hasSpecial && !self.HasBuff(376142, nowMS) {
			applyBuffIDs(a, self, self, nowMS, 376142)
			s.emitCD(a, self, 0, true, nowMS)
		}
		if nowMS >= s.aimNextStack.AtMS {
			cnt := 1 + int((nowMS-s.aimNextStack.AtMS)/500)
			s.aimNextStack.Set(s.aimNextStack.AtMS + int64(500*cnt))
			s.aimCount = min(10, s.aimCount+cnt)
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 376141, SourceID: self.ID, Stacks: s.aimCount, HasStacks: true}, nowMS)
		}
	}
	if s.hasSpecial || (s.combatEnd.Active && nowMS < s.combatEnd.AtMS) {
		if self.HasBuff(376111, nowMS) {
			removeBuffIDs(a, self, nowMS, 376111, 376112)
		}
	} else {
		s.conceal(a, self, nowMS)
	}
	s.updateVis(a, self, nowMS)
	if s.ready != nil {
		slot := s.ready.slot
		mask := 1
		if slot == 10 {
			mask = 8
		}
		for _, bk := range self.Buffs.Keys() {
			b, ok := self.Buffs.Get(bk)
			if !ok || !b.End.Active || b.End.AtMS <= nowMS || b.TemplateID == 376305 || b.TemplateID == 376313 {
				continue
			}
			row := buffRow(s.cat, b.TemplateID)
			eff := rowInt(row, "nEffectType", 0)
			if eff == 0 {
				eff = b.EffectType
			}
			bits := rowInt(row, "fEffectValB", 0)
			if (eff == 66 || (eff == 35 && slot != 0)) && (bits == 0 || (bits&mask) != 0) {
				s.Interrupt(a, self, "silenced", nowMS)
				break
			}
		}
	}
}

func (s *SniperBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if s.ready != nil {
		return 0
	}
	return base
}

func (s *SniperBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return s.ready != nil
}

func (s *SniperBehavior) endSpecial(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !s.hasSpecial {
		return
	}
	s.hasSpecial = false
	s.specialGen++
	self.SetCooldown(2, 376301, nowMS+self.SkillCooldown(a, 15000, 2))
	removeBuffIDs(a, self, nowMS, 376301, 376302, 376303, 376304, 376305, 376306)
	s.emitCD(a, self, 0, true, nowMS)
	s.emitCD(a, self, 2, false, nowMS)
}

func (s *SniperBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if s.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(s.ready.skill)))
		s.ready = nil
	}
	if !self.Alive {
		s.endSpecial(a, self, nowMS)
		s.untargetable = false
	}
	self.SyncSpeed(a, nowMS)
}

func (s *SniperBehavior) markHit(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, nowMS int64) arena.HitOutcome {
	marked := target.HasBuff(376410, nowMS) && target.BuffSource(376410) == self.ID
	out := dealSchoolDamage(a, self, target, raw, combatmath.SchoolPhysical, 0, nowMS)
	if marked {
		target.RemoveBuffByTemplate(a, 376410, nowMS)
		out2 := dealSchoolDamage(a, self, target, power, combatmath.SchoolTrue, 0, nowMS)
		if out2.Applied && out2.Result.HPLoss != nil && out2.Result.HPLoss.Sign() > 0 {
			out = out2
		}
		applyBuffIDs(a, self, target, nowMS, 376412)
	}
	applyBuffIDs(a, self, target, nowMS, 376410)
	return out
}

func (s *SniperBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 376100, 376151, 376201, 376310, 376320:
	default:
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(target *arena.TankActor) {
		tmpl := proj.SkillTemplate
		current := self.Alive && self.Generation == proj.SourceGeneration
		if proj.Basic {
			out, _ := self.Damage(a, target, proj.Raw, arena.DamageOptions{
				School: combatmath.SchoolPhysical,
				Basic:  true,
			}, nowMS)
			if tmpl == 376151 {
				applyBuffIDs(a, self, target, nowMS, 376321)
				if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && current {
					rem := max64(0, self.CooldownEnd(2)-nowMS)
					self.SetCooldown(2, 376301, nowMS+pycompat.Round(float64(rem)*0.85))
					s.emitCD(a, self, 2, false, nowMS)
				}
			}
			return
		}
		if tmpl == 376201 {
			if target.Alive && !target.CCImmune(a, false, nowMS) {
				cur := target.PositionAt(nowMS)
				curInt := intPoint(cur)
				stopped := target.PeekStopPosition(a, nowMS)
				start := ptFromInt(stopped)
				dx, dy := proj.End.X-proj.Start.X, proj.End.Y-proj.Start.Y
				dest := aimedPoint(start, geometry.Point{X: start.X + dx, Y: start.Y + dy}, 240, true)
				hitWall := false
				if wf, hit := a.Map.WallContact(start, dest, 36, nil, false); hit {
					dest = geometry.PointAt(start, dest, math.Max(0, wf-0.0001))
					hitWall = true
				}
				requested := dest
				if stopped != curInt {
					target.Position = stopped
					target.Motion = nil
				}
				target.Behavior.Interrupt(a, target, "displacement", nowMS)
				if stopped != curInt {
					a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(stopped.X), int16(stopped.Y)))
				}
				dur := target.SetMotion(a, start, dest, 720, 8, 1, nowMS)
				target.ForcedUntil.Set(nowMS + dur)
				if !hitWall && target.Motion != nil && geometry.Dist(requested, target.Motion.Dest) > 0.1 {
					hitWall = true
				}
				applyBuffIDs(a, self, target, nowMS, 376202)
				if target.Motion != nil {
					emitMoveScene(a, target, intPoint(target.Motion.Dest), 720, 1)
				}
				wallCast := &sniperWallCast{
					targetID:  target.ID,
					targetGen: target.Generation,
					motion:    target.Motion,
					wall:      hitWall,
				}
				wallCast.end.Set(nowMS + dur)
				a.RegisterDeadline(&wallCast.end)
				s.stepWall(a, self.ID, wallCast, nowMS+min64(20, dur))
			}
			out := s.markHit(a, self, target, proj.Raw, proj.Power, nowMS)
			if aimedCast, ok := proj.Context.(bool); ok && !aimedCast && out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && current {
				applyBuffIDs(a, self, self, nowMS, 376203)
			}
			return
		}
		var targets []*arena.TankActor
		if tmpl == 376310 {
			targets = []*arena.TankActor{target}
		} else {
			tPos := target.PositionAt(nowMS)
			for _, cand := range a.ActorsInOrder() {
				if cand.Alive && cand.Camp != self.Camp && cand.IsAreaTargetable(a, nowMS) && geometry.Dist(tPos, cand.PositionAt(nowMS)) <= 120 {
					targets = append(targets, cand)
				}
			}
		}
		for _, v := range targets {
			s.markHit(a, self, v, proj.Raw, proj.Power, nowMS)
			if tmpl == 376310 {
				applyBuffIDs(a, self, v, nowMS, 376311, 376312, 376421)
			} else {
				applyBuffIDs(a, self, v, nowMS, 376321, 376421)
			}
		}
	})
	return true
}

func (s *SniperBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := sniperSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && start == dest {
		return false
	}
	s.activity(a, self, nowMS)
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID
	if slot == 0 && s.hasSpecial {
		idx := s.specialIdx
		sk := sniperShots[idx]
		self.SetCooldown(0, sk, nowMS+1250)
		cast := &sniperReady{slot: 0, skill: sk, start: start, dest: dest, power: power}
		s.ready = cast
		delay := int64(50)
		if idx == 2 {
			delay = 100
		}
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || s.ready != cast || !cur.Alive {
				return
			}
			s.ready = nil
			cur.SyncSpeed(ar, dueMS)
			curStart := cur.PositionAt(dueMS)
			if cast.skill == 376330 {
				end := aimedPoint(curStart, cast.dest, 960, true)
				water := ar.WaterWallRects(dueMS)
				if len(water) > 0 {
					if wf, hit := geometry.RectContact(curStart, end, water, 0); hit {
						end = geometry.PointAt(curStart, end, math.Max(0, wf-0.0001))
					}
				}
				emitSkillScene(ar, cur, cast.skill, curStart, end, 0)
				stripLen := geometry.Dist(curStart, end)
				for _, tgt := range areaEnemyTargets(ar, cur, curStart, -1, dueMS) {
					if geometry.InStrip(tgt.PositionAt(dueMS), curStart, end, stripLen, 48) {
						s.markHit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "3.5"), cast.power, dueMS)
						applyBuffIDs(ar, cur, tgt, dueMS, 376312, 376421)
					}
				}
			} else {
				mult := "3"
				if cast.skill == 376310 {
					mult = "2.5"
				}
				cur.Shoot(ar, cast.dest, arena.ShootOptions{
					SkillTemplate: cast.skill,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(ar.DecCtx, cast.power, mult),
					Start:         &curStart,
					Power:         cast.power,
					ThroughWalls:  true,
				}, dueMS)
			}
		})
		emitSkillReadyScene(a, self, sk, start, dest, 0)
		applyBuffIDs(a, self, self, nowMS, 376313)
		self.RemoveBuffByTemplate(a, 376301+idx, nowMS)
		if idx == 2 {
			s.endSpecial(a, self, nowMS)
		} else {
			s.specialIdx++
			applyBuffIDs(a, self, self, nowMS, 376302+idx)
			if idx == 1 {
				gen := s.specialGen
				a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
					if cur, ok := ar.Actor(ownerID); ok && s.hasSpecial && s.specialGen == gen {
						s.endSpecial(ar, cur, dueMS)
					}
				})
			}
			s.emitCD(a, self, 0, true, nowMS)
		}
	} else if slot == 0 {
		isAimed := self.HasBuff(376142, nowMS)
		self.SetCooldown(0, 376100, nowMS+self.FireIntervalMS(a, nowMS))
		tmpl := 376100
		raw := power
		if isAimed {
			tmpl = 376151
			raw = decMulStr(a.DecCtx, power, "2")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: tmpl,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           raw,
			Start:         &start,
		}, nowMS)
		if isAimed {
			self.RemoveBuffByTemplate(a, 376142, nowMS)
			applyBuffIDs(a, self, self, nowMS, 376143)
			s.aimBegin.Set(nowMS)
			s.emitCD(a, self, 0, true, nowMS)
		}
	} else if slot == 1 {
		self.SetCooldown(1, 376201, nowMS+self.SkillCooldown(a, 6000, 1))
		aimedFlag := self.HasBuff(376142, nowMS) || s.hasSpecial
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 376201,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.75"),
			Start:         &start,
			Power:         power,
			ThroughWalls:  true,
			Context:       aimedFlag,
		}, nowMS)
	} else if slot == 2 {
		if s.hasSpecial {
			return false
		}
		s.hasSpecial = true
		s.specialIdx = 0
		s.specialGen++
		self.RemoveBuffByTemplate(a, 376142, nowMS)
		applyBuffIDs(a, self, self, nowMS, 376301, 376304, 376305, 376306)
		s.emitCD(a, self, 0, true, nowMS)
	} else {
		self.SetCooldown(10, 376401, nowMS+self.SkillCooldown(a, 8000, 10))
		self.Position = intPoint(start)
		self.Motion = nil
		cast := &sniperReady{slot: 10, skill: 376401, start: start, dest: start, power: power}
		s.ready = cast
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || s.ready != cast || !cur.Alive {
				return
			}
			s.ready = nil
			cur.SyncSpeed(ar, dueMS)
			id := ar.AddFriendlyObjectWithType(arena.ObjectTypeMapObject, 376401, cur.Camp, cur.ID, intPoint(cast.start))
			tr := &sniperTrap{id: id, pos: cast.start, power: cast.power}
			tr.previous.Set(dueMS)
			tr.end.Set(dueMS + 15000)
			ar.RegisterDeadline(&tr.previous, &tr.end)
			s.traps[id] = tr
			s.checkTrap(ar, ownerID, tr, dueMS+20)
		})
		emitSkillReadyScene(a, self, 376401, start, start, 0)
	}
	s.emitCD(a, self, slot, false, nowMS)
	self.SyncSpeed(a, nowMS)
	return true
}

func (s *SniperBehavior) checkTrap(a *arena.Arena, ownerID int, tr *sniperTrap, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if s.traps[tr.id] != tr {
			return
		}
		if dueMS >= tr.end.AtMS {
			delete(s.traps, tr.id)
			ar.RemoveObject(tr.id, false)
			return
		}
		cur, ok := ar.Actor(ownerID)
		if !ok {
			delete(s.traps, tr.id)
			ar.RemoveObject(tr.id, false)
			return
		}
		hit := false
		for _, tgt := range ar.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != cur.Camp && !tgt.IsUntargetable(ar, dueMS) {
				if _, ok := arena.ActorContact(tr.pos, tr.pos, tgt, tr.previous.AtMS, dueMS, 96); ok {
					hit = true
					break
				}
			}
		}
		if hit {
			delete(s.traps, tr.id)
			ar.RemoveObject(tr.id, false)
			id2 := ar.AddObject(376402, cur.Camp, cur.ID, intPoint(tr.pos))
			tr.id = id2
			tr.triggered = true
			tr.end.Set(dueMS + 1000)
			s.traps[id2] = tr
			for _, tgt := range ar.ActorsInOrder() {
				if tgt.Alive && tgt.Camp != cur.Camp && tgt.IsAreaTargetable(ar, dueMS) && geometry.Dist(tr.pos, tgt.PositionAt(dueMS)) <= 120 {
					applyBuffIDs(ar, cur, tgt, dueMS, 376404)
				}
			}
			ar.Queue(dueMS+1000, func(ar2 *arena.Arena, blastMS int64) {
				if s.traps[id2] != tr {
					return
				}
				delete(s.traps, id2)
				ar2.RemoveObject(id2, true)
				if cur2, ok := ar2.Actor(ownerID); ok {
					for _, tgt := range ar2.ActorsInOrder() {
						if tgt.Alive && tgt.Camp != cur2.Camp && tgt.IsAreaTargetable(ar2, blastMS) && geometry.Dist(tr.pos, tgt.PositionAt(blastMS)) <= 120 {
							s.markHit(ar2, cur2, tgt, decMulStr(ar2.DecCtx, tr.power, "2.05"), tr.power, blastMS)
						}
					}
				}
			})
			return
		}
		tr.previous.Set(dueMS)
		s.checkTrap(ar, ownerID, tr, min64(dueMS+20, tr.end.AtMS))
	})
}

func (s *SniperBehavior) stepWall(a *arena.Arena, ownerID int, cast *sniperWallCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(cast.targetID)
		if !ok || !tgt.Alive || tgt.Generation != cast.targetGen {
			return
		}
		if tgt.Motion != cast.motion {
			tgt.RemoveBuffByTemplate(ar, 376202, dueMS)
			return
		}
		if dueMS < cast.end.AtMS {
			s.stepWall(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
			return
		}
		tgt.RemoveBuffByTemplate(ar, 376202, dueMS)
		if cast.wall {
			if cur, ok := ar.Actor(ownerID); ok {
				applyBuffIDs(ar, cur, tgt, dueMS, 376210)
			}
		}
	})
}

// ClearHiddenTraps destroys armed enemy traps within radius without triggering damage (Falcon radar).
func (s *SniperBehavior) ClearHiddenTraps(a *arena.Arena, center geometry.Point, radius float64) {
	ids := make([]uint32, 0, len(s.traps))
	for id := range s.traps {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		tr := s.traps[id]
		if tr == nil || tr.triggered {
			continue
		}
		if geometry.Dist(center, tr.pos) <= radius {
			delete(s.traps, id)
			a.RemoveObject(id, false)
		}
	}
}
