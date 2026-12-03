package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var magnetoSlots = map[int]int{0: 372100, 1: 372201, 2: 372301, 10: 372401}

type magnetoCast struct {
	pos        geometry.Point
	dest       geometry.Point
	slot       int
	power      *apd.Decimal
	generation int
	targets    []arena.ActorGenKey
	lifted     map[arena.ActorGenKey]bool
	hits       map[arena.ActorGenKey]bool
}

// MagnetoBehavior ports server/domain/actions/magneto_actions.py (10000097).
type MagnetoBehavior struct {
	arena.BaseBehavior
	ready *magnetoCast
}

func newMagnetoBehavior(_ *gamedata.Catalog) *MagnetoBehavior {
	return &MagnetoBehavior{}
}

func (m *MagnetoBehavior) HandlesSlot0Cast() bool {
	return true
}

func (m *MagnetoBehavior) IsReady() bool {
	return m.ready != nil
}

func (m *MagnetoBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range magnetoSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (m *MagnetoBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := magnetoSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (m *MagnetoBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	m.ready = nil
	m.syncCooldownSlots(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 372101, SourceID: self.ID}, nowMS)
}

func (m *MagnetoBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return m.ready != nil
}

func (m *MagnetoBehavior) SpeedOverride(_ *arena.Arena, _ *arena.TankActor, _ int64) (float64, bool) {
	if m.ready != nil {
		return 0, true
	}
	return 0, false
}

func (m *MagnetoBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if m.ready == nil {
		return
	}
	m.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 372401))
	self.SyncSpeed(a, nowMS)
}

func (m *MagnetoBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if m.ready != nil && self.SkillSealed(a, 10, nowMS) {
		m.Interrupt(a, self, "sealed", nowMS)
	}
}

func (m *MagnetoBehavior) skillHit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, school combatmath.School, nowMS int64) {
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:           school,
		SourceGeneration: gen,
		HasSourceGen:     true,
	}, nowMS)
	if a.Finished() {
		return
	}
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive && self.Generation == gen {
		applyBuffIDs(a, self, self, nowMS, 372102, 372103)
	}
}

func (m *MagnetoBehavior) areaTargets(a *arena.Arena, self *arena.TankActor, pos geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	water := a.WaterWallRects(nowMS)
	var out []*arena.TankActor
	for _, tgt := range areaEnemyTargets(a, self, pos, radius, nowMS) {
		if len(water) > 0 {
			if _, hit := geometry.RectContact(pos, tgt.PositionAt(nowMS), water, 0); hit {
				continue
			}
		}
		out = append(out, tgt)
	}
	return out
}

func isMagnetoNPC(ac *arena.TankActor) bool {
	return ac.IsNPC || ac.IsSummon || ac.IsMapObject || ac.NPCTemplateID != 0 || ac.IsBase || ac.IsRobo
}

func (m *MagnetoBehavior) spawnObj(a *arena.Arena, self *arena.TankActor, tmpl int, pos geometry.Point, dueMS int64, destroyed bool) {
	id := a.AddObject(tmpl, self.Camp, self.ID, intPoint(pos))
	a.Queue(dueMS, func(ar *arena.Arena, _ int64) {
		ar.RemoveObject(id, destroyed)
	})
}

func (m *MagnetoBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if a.Finished() {
		return false
	}
	slot := req.Slot
	skillID, ok := magnetoSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || (slot == 0 && start == dest)) {
		return false
	}
	if (slot == 1 || slot == 10) && geometry.Dist(start, dest) > 600 {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	var cd int64
	if slot == 0 {
		cd = self.FireIntervalMS(a, nowMS)
	} else {
		cd = self.SkillCooldown(a, map[int]int64{1: 8000, 2: 30000, 10: 6000}[slot], slot)
	}
	end := nowMS + cd
	self.SetCooldown(slot, skillID, end)
	if a.ActiveCaster != self {
		a.EmitPacket(arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(end), 0, uint32(self.ID)))
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 372100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	cast := &magnetoCast{
		pos:        dest,
		dest:       dest,
		slot:       slot,
		power:      power,
		generation: self.Generation,
		lifted:     make(map[arena.ActorGenKey]bool),
		hits:       make(map[arena.ActorGenKey]bool),
	}
	ownerID := self.ID
	if slot == 10 {
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		m.ready = cast
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || m.ready != cast {
				return
			}
			if !cur.Alive || cur.SkillSealed(ar, 10, dueMS) {
				m.Interrupt(ar, cur, "sealed", dueMS)
				return
			}
			m.ready = nil
			cur.SyncSpeed(ar, dueMS)
			emitSkillScene(ar, cur, 372401, cur.PositionAt(dueMS), cast.pos, 0)
			m.spawnObj(ar, cur, 372403, cast.pos, dueMS+100, true)
			for _, pair := range []struct {
				tmpl  int
				delay int64
				mult  string
			}{{372401, 700, "1.24"}, {372402, 1300, "1.83"}} {
				m.spawnObj(ar, cur, pair.tmpl, cast.pos, dueMS+pair.delay, false)
				p := pair
				ar.Queue(dueMS+p.delay, func(ar2 *arena.Arena, hitMS int64) {
					cur2, ok := ar2.Actor(ownerID)
					if !ok {
						return
					}
					for _, tgt := range m.areaTargets(ar2, cur2, cast.pos, 144, hitMS) {
						key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
						m.skillHit(ar2, cur2, tgt, decMulStr(ar2.DecCtx, cast.power, p.mult), cast.generation, combatmath.SchoolEnergy, hitMS)
						if ar2.Finished() {
							return
						}
						if p.tmpl == 372401 {
							cast.hits[key] = true
						} else if cast.hits[key] {
							m.skillHit(ar2, cur2, tgt, decMulStr(ar2.DecCtx, tgt.MaxHP, "0.1"), cast.generation, combatmath.SchoolTrue, hitMS)
							if ar2.Finished() {
								return
							}
						}
					}
				})
			}
		})
		emitSkillReadyScene(a, self, 372401, ptFromInt(body), dest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 1 {
		m.spawnObj(a, self, 372201, dest, nowMS+700, false)
		a.Queue(nowMS+700, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			targets := m.areaTargets(ar, cur, cast.pos, 108, dueMS)
			for _, tgt := range targets {
				key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
				cast.targets = append(cast.targets, key)
				applyBuffIDs(ar, cur, tgt, dueMS, 372202)
				if ar.Finished() {
					return
				}
				if tgt.HasBuff(372202, dueMS) {
					cast.lifted[key] = true
					applyBuffDur(ar, cur, tgt, 372204, 1500, dueMS)
				}
			}
			ar.Queue(dueMS+1500, func(ar2 *arena.Arena, landMS int64) {
				cur2, ok := ar2.Actor(ownerID)
				if !ok {
					return
				}
				direct := make(map[arena.ActorGenKey]bool)
				var lifted []*arena.TankActor
				var victims []*arena.TankActor
				seen := make(map[int]bool)
				for _, k := range cast.targets {
					tgt, ok := ar2.Actor(k.ID)
					if !ok || !tgt.Alive || tgt.Generation != k.Generation {
						continue
					}
					lifted = append(lifted, tgt)
					direct[k] = true
					if !seen[tgt.ID] {
						seen[tgt.ID] = true
						victims = append(victims, tgt)
					}
				}
				for _, tgt := range lifted {
					k := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
					if !cast.lifted[k] {
						continue
					}
					pos := tgt.PositionAt(landMS)
					applyBuffIDs(ar2, cur2, tgt, landMS, 372206)
					m.spawnObj(ar2, cur2, 372209, pos, landMS+400, false)
					for _, other := range m.areaTargets(ar2, cur2, pos, 108, landMS) {
						if !isMagnetoNPC(other) && !seen[other.ID] {
							seen[other.ID] = true
							victims = append(victims, other)
						}
					}
				}
				for _, tgt := range victims {
					m.skillHit(ar2, cur2, tgt, decMulStr(ar2.DecCtx, cast.power, "1.9"), cast.generation, combatmath.SchoolEnergy, landMS)
					if ar2.Finished() {
						return
					}
					key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
					if !direct[key] {
						applyBuffIDs(ar2, cur2, tgt, landMS, 372207)
					}
				}
			})
		})
	} else {
		applyBuffIDs(a, self, self, nowMS, 372301, 372302)
		for tick := 1; tick <= 8; tick++ {
			tk := tick
			a.Queue(nowMS+int64(750*tk), func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || !cur.Alive || cur.Generation != cast.generation {
					return
				}
				var targets, closeTgts []*arena.TankActor
				myPos := cur.PositionAt(dueMS)
				for _, ac := range ar.ActorsInOrder() {
					if !ac.Alive || ac.Camp == cur.Camp || isMagnetoNPC(ac) || ac.InStasis(dueMS) {
						continue
					}
					_, hasInvis26 := ac.BuffTypes(ar, dueMS)[26]
					if ac.IsUntargetable(ar, dueMS) && !hasInvis26 {
						continue
					}
					targets = append(targets, ac)
					if geometry.Dist(myPos, ac.PositionAt(dueMS)) <= 360 {
						closeTgts = append(closeTgts, ac)
					}
				}
				var enhanced *arena.TankActor
				if len(closeTgts) > 0 {
					enhanced = closeTgts[ar.RNG.Intn(len(closeTgts))]
				}
				for _, tgt := range targets {
					mult := "0.25"
					baseBuff := 372306
					if tgt == enhanced {
						mult = "1.5"
						baseBuff = 372316
					}
					m.skillHit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, mult), cast.generation, combatmath.SchoolEnergy, dueMS)
					if ar.Finished() {
						return
					}
					applyBuffIDs(ar, cur, tgt, dueMS, baseBuff+(tk-1)%3)
				}
			})
		}
	}
	return true
}
