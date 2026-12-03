package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var edwinaSlots = map[int]int{0: 341100, 1: 341201, 2: 341301, 10: 341401}

type edwinaChannel struct {
	generation int
	slows      map[arena.ActorGenKey]edwinaSlow
}

type edwinaSlow struct {
	count int
	end   arena.Deadline
}

type edwinaSword struct {
	id         uint32
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	end        arena.Deadline
}

// EdwinaBehavior implements tank 10000066 (Edwina).
type EdwinaBehavior struct {
	arena.BaseBehavior
	channel     *edwinaChannel
	ready       *edwinaSword
	combatUntil arena.Deadline
}

// NewEdwinaBehavior constructs an Edwina tank behavior.
func NewEdwinaBehavior() arena.TankBehavior {
	return &EdwinaBehavior{}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *EdwinaBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Edwina is in 500ms Space sword windup (341301).
func (t *EdwinaBehavior) IsReady() bool { return t.ready != nil }

func (t *EdwinaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range edwinaSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *EdwinaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := edwinaSlots[slot]
	if !ok {
		return nil
	}
	if slot == 1 && t.channel != nil {
		skill = 341221
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *EdwinaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := edwinaSlots[slot]
	if slot == 1 && t.channel != nil {
		skill = 341221
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

// ShiftDeadlines shifts active dynamic slow-stack windows during Arena.ShiftAll.
func (t *EdwinaBehavior) ShiftDeadlines(deltaMS int64) {
	if t.channel == nil {
		return
	}
	for k, s := range t.channel.slows {
		s.end.Shift(deltaMS)
		t.channel.slows[k] = s
	}
}

func (t *EdwinaBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	if self.NoelBoxID != 0 {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *EdwinaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.combatUntil)
	self.MP = rowInt(self.Stats, "iMp", 100)
	t.combatUntil.Clear()
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 341101, 341102, 341103, 341104)
	t.emitCD(a, self, 1, true)
	t.stepIdle(a, self.ID, self.Generation, nowMS+1000)
}

func (t *EdwinaBehavior) stepIdle(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepIdle(ar, ownerID, gen, dueMS+1000)
		idle := t.channel == nil && t.ready == nil && !cur.HasBuff(341401, dueMS) && (!t.combatUntil.Active || dueMS >= t.combatUntil.AtMS)
		for _, tmpl := range []int{341111, 341112} {
			if idle && !cur.HasBuff(tmpl, dueMS) {
				applyBuffIDs(ar, cur, cur, dueMS, tmpl)
			}
			if !idle {
				removeBuffIDs(ar, cur, dueMS, tmpl)
			}
		}
		if idle {
			_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.03"), cur, dueMS)
			t.resource(ar, cur, 5, dueMS)
		}
	})
}

func (t *EdwinaBehavior) OnCombat(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.Alive {
		t.combatUntil.Set(nowMS + 5000)
	}
}

// OnDamageDealt refreshes Edwina's 5s combat window matching tank_actions.on_combat.
func (t *EdwinaBehavior) OnDamageDealt(a *arena.Arena, self, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if out.Result.PotentialDamage != nil && out.Result.PotentialDamage.Sign() > 0 {
		t.OnCombat(a, self, nowMS)
	}
}

func (t *EdwinaBehavior) BlockHit(a *arena.Arena, self, source *arena.TankActor, amount *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	if amount != nil && amount.Sign() > 0 {
		t.OnCombat(a, self, nowMS)
	}
	return false
}

func (t *EdwinaBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *EdwinaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *EdwinaBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.ready == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *EdwinaBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.ready != nil
}

func (t *EdwinaBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.ready != nil
}

func (t *EdwinaBehavior) endChannel(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.channel == nil {
		return
	}
	t.channel = nil
	cd := self.SkillCooldown(a, 1000, 1)
	self.SetCooldown(1, 341201, nowMS+cd)
	removeBuffIDs(a, self, nowMS, 341201, 341202, 341203, 341204)
	t.emitCD(a, self, 1, true)
	if a.ActiveCaster != self {
		t.emitCD(a, self, 1, false)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *EdwinaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive {
		return
	}
	t.ready = nil
	t.endChannel(a, self, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (t *EdwinaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if self.Alive && proj.SourceGeneration == self.Generation {
		t.resource(a, self, 5, nowMS)
	}
}

func (t *EdwinaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := edwinaSlots[slot]
	if !ok || !self.Alive || t.ready != nil || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if slot != 10 && self.Blocked(a, "attack", nowMS) {
		return false
	}
	if slot == 1 && t.channel != nil {
		t.endChannel(a, self, nowMS)
		return true
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 2 || slot == 10) && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1000, 2: self.SkillCooldown(a, 25000, 2), 10: self.SkillCooldown(a, 10000, 10)}[slot]
	self.SetCooldown(slot, skillID, nowMS+baseCD)
	if slot == 1 && self.MP < 10 {
		self.SetCooldown(1, 341201, nowMS)
		return false
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false)
	}
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 341100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		ch := &edwinaChannel{generation: self.Generation, slows: make(map[arena.ActorGenKey]edwinaSlow)}
		t.channel = ch
		applyBuffIDs(a, self, self, nowMS, 341201, 341202, 341203, 341204)
		t.stepAura(a, ownerID, ch, 1, nowMS+500)
		t.emitCD(a, self, 1, true)
	case 10:
		endpoint := aimedPoint(start, dest, 336, true)
		hadMotion := self.Motion != nil
		origin := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		if !(hadMotion && self.Motion == nil) {
			origin = start
		}
		dur := self.SetMotion(a, origin, endpoint, 600, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		ver := self.BuffVersion(341401) + 1
		gen := self.Generation
		for offset := int64(500); offset <= 2500; offset += 500 {
			a.Queue(nowMS+offset, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(341401) == ver {
					_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.03"), cur, dueMS)
					t.resource(ar, cur, 10, dueMS)
				}
			})
		}
		applyBuffIDs(a, self, self, nowMS, 341401, 341402, 341403, 341404)
		if self.Motion != nil {
			destPt := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(destPt.X),
				Y:         int16(destPt.Y),
				Speed:     600,
				Direction: 8,
				Kind:      3,
			})
		}
	case 2:
		hadMotion := self.Motion != nil
		origin := self.PrepareDisplacement(a, nowMS, false, false)
		if !(hadMotion && self.Motion == nil) {
			origin = req.Start
		}
		self.Position = origin
		self.Motion = nil
		sw := &edwinaSword{
			start:      start,
			dest:       aimedPoint(start, dest, 600, true),
			power:      power,
			generation: self.Generation,
		}
		a.RegisterDeadline(&sw.end)
		t.ready = sw
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != sw || !cur.Alive {
				return
			}
			t.ready = nil
			removeBuffIDs(ar, cur, dueMS, 341321)
			emitSkillScene(ar, cur, 341301, sw.start, sw.dest, 0)
			for _, tgt := range edwinaAreaEnemies(ar, cur, dueMS) {
				if geometry.InStrip(tgt.PositionAt(dueMS), sw.start, sw.dest, 600, 150) {
					dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, sw.power, "2.23"), combatmath.SchoolEnergy, 341301, dueMS)
				}
			}
			sw.id = ar.AddObject(341302, cur.Camp, cur.ID, intPoint(sw.start))
			sw.end.Set(dueMS + 6000)
			for idx := 1; idx <= 12; idx++ {
				fIdx := idx
				ar.Queue(dueMS+int64(idx)*500, func(a2 *arena.Arena, fMS int64) {
					c2, ok2 := a2.Actor(ownerID)
					if ok2 {
						for _, tgt := range edwinaAreaEnemies(a2, c2, fMS) {
							if !geometry.InStrip(tgt.PositionAt(fMS), sw.start, sw.dest, 600, 150) {
								continue
							}
							_, _ = c2.Damage(a2, tgt, decMulStr(a2.DecCtx, sw.power, "0.82"), arena.DamageOptions{
								School:   combatmath.SchoolEnergy,
								SkillID:  341301,
								Periodic: true,
							}, fMS)
							applyBuffDur(a2, c2, tgt, 341311, 550, fMS)
							applyBuffDur(a2, c2, tgt, 341312, 550, fMS)
						}
						if c2.Alive && c2.Generation == sw.generation && geometry.InStrip(c2.PositionAt(fMS), sw.start, sw.dest, 600, 150) {
							applyBuffDur(a2, c2, c2, 341313, min64(550, max64(1, sw.end.AtMS-fMS)), fMS)
							if fIdx%2 == 0 {
								_, _ = c2.RestoreHP(a2, decMulStr(a2.DecCtx, c2.MaxHP, "0.03"), c2, fMS)
								t.resource(a2, c2, 15, fMS)
							}
						}
					}
					if fIdx == 12 {
						a2.RemoveObject(sw.id, false)
					}
				})
			}
			cur.SyncSpeed(ar, dueMS)
		})
		applyBuffDur(a, self, self, 341321, 500, nowMS)
		emitSkillReadyScene(a, self, 341301, start, sw.dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	return true
}

func (t *EdwinaBehavior) stepAura(a *arena.Arena, ownerID int, ch *edwinaChannel, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.channel != ch || !cur.Alive {
			return
		}
		if cur.MP < 10 {
			t.endChannel(ar, cur, dueMS)
			return
		}
		t.resource(ar, cur, -10, dueMS)
		if idx%2 == 0 {
			start := cur.PositionAt(dueMS)
			for _, tgt := range edwinaAreaEnemies(ar, cur, dueMS) {
				if geometry.Dist(start, tgt.PositionAt(dueMS)) > 144 {
					continue
				}
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cur.CombatStat(ar, "iEgAtk", dueMS), "1.52"), arena.DamageOptions{
					School:    combatmath.SchoolEnergy,
					SkillID:   341201,
					Lifesteal: pycompat.MustDecimal("0.3"),
				}, dueMS)
				key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
				last := ch.slows[key]
				cnt := 0
				if last.end.Active && dueMS <= last.end.AtMS {
					cnt = last.count
				}
				nextCnt := cnt + 1
				if nextCnt > 2 {
					nextCnt = 2
				}
				tgt.ApplyBuff(ar, arena.BuffSpec{
					TemplateID:  341212,
					SourceID:    cur.ID,
					DurationMS:  1000,
					HasDuration: true,
					Stacks:      nextCnt,
					HasStacks:   true,
				}, dueMS)
				if tgt.HasBuff(341212, dueMS) {
					var dl arena.Deadline
					dl.Set(dueMS + 1000)
					ch.slows[key] = edwinaSlow{count: nextCnt, end: dl}
				}
			}
		}
		t.stepAura(ar, ownerID, ch, idx+1, dueMS+500)
	})
}

func edwinaAreaEnemies(a *arena.Arena, self *arena.TankActor, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
			continue
		}
		out = append(out, tgt)
	}
	return out
}

var _ = math.Abs
