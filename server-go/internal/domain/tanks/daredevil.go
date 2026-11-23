package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var daredevilSlots = map[int]int{0: 391100, 1: 391201, 2: 391301, 10: 391401}

type dareCast struct {
	slot       int
	power      *apd.Decimal
	generation int
	empowered  bool
	rewarded   bool
	bullet     uint32
	end        arena.Deadline
}

type dareLedger struct {
	end        arena.Deadline
	damage     *apd.Decimal
	healing    *apd.Decimal
	generation int
}

// DaredevilBehavior implements tank 10000115 (Daredevil).
type DaredevilBehavior struct {
	arena.BaseBehavior
	counts         [3]int
	nextCharges    [3]arena.Deadline
	ready          *dareCast
	dash           *dareCast
	ledger         *dareLedger
	passiveReadyAt arena.Deadline
}

// NewDaredevilBehavior constructs a Daredevil tank behavior.
func NewDaredevilBehavior() arena.TankBehavior {
	return &DaredevilBehavior{counts: [3]int{2, 3, 2}}
}

func (t *DaredevilBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.nextCharges[0], &t.nextCharges[1], &t.nextCharges[2], &t.passiveReadyAt)
}

func dareSlotIdx(slot int) int {
	switch slot {
	case 1:
		return 0
	case 2:
		return 1
	case 10:
		return 2
	}
	return -1
}

func (t *DaredevilBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	sk := daredevilSlots[slot]
	cnt := -1
	var next int64
	if slot == 0 {
		if self.HasBuff(391111, nowMS) {
			sk = 391111
		} else if self.HasBuff(391307, nowMS) {
			sk = 391311
		}
	} else if idx := dareSlotIdx(slot); idx >= 0 {
		cnt = t.counts[idx]
		next = t.nextCharges[idx].AtMS
	}
	emitCooldownSlot(a, self, sk, slot, int8(cnt), self.CooldownEnd(slot), next, changed)
}

func (t *DaredevilBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready, t.dash, t.ledger = nil, nil, nil
	t.counts = [3]int{2, 3, 2}
	t.nextCharges[0].Clear()
	t.nextCharges[1].Clear()
	t.nextCharges[2].Clear()
	t.passiveReadyAt.Clear()
	t.emitCD(a, self, 0, true, nowMS)
	for tmpl := 391101; tmpl <= 391105; tmpl++ {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *DaredevilBehavior) missingBonus(a *arena.Arena, self *arena.TankActor) *apd.Decimal {
	if self.MaxHP.Sign() <= 0 {
		return zeroDecimal()
	}
	r := new(apd.Decimal)
	_ = a.DecCtx.Quo(r, self.HP, self.MaxHP)
	b := decSub(a.DecCtx, pycompat.DecimalFromInt(1), r)
	if b.Sign() < 0 {
		return zeroDecimal()
	}
	return b
}

func (t *DaredevilBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 10 {
		return t.missingBonus(a, self)
	}
	return pycompat.DecimalFromInt(0)
}

func (t *DaredevilBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.dash != nil {
		return 0, true
	}
	return 0, false
}

func (t *DaredevilBehavior) Speed(a *arena.Arena, self *arena.TankActor, baseSpeed float64, nowMS int64) float64 {
	if baseSpeed == 0 {
		return 0
	}
	mb, _ := t.missingBonus(a, self).Float64()
	bonus := float64(pycompat.Round(float64(rowInt(self.Stats, "iSpeed", 180)) * mb))
	return math.Max(0, baseSpeed+bonus)
}

func (t *DaredevilBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if action == "skill:2" {
		return !self.Alive || self.InStasis(nowMS) || t.ready != nil || t.dash != nil || self.HasBuff(366801, nowMS)
	}
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *DaredevilBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	specs := []struct {
		slot int
		maxC int
		dur  int64
	}{{1, 2, 8000}, {2, 3, 8000}, {10, 2, 6000}}
	for idx, sp := range specs {
		if t.nextCharges[idx].Active && nowMS >= t.nextCharges[idx].AtMS {
			for t.counts[idx] < sp.maxC && nowMS >= t.nextCharges[idx].AtMS {
				t.counts[idx]++
				if t.counts[idx] < sp.maxC {
					t.nextCharges[idx].Set(t.nextCharges[idx].AtMS + skillCooldown(a, sp.dur))
				} else {
					t.nextCharges[idx].Clear()
				}
			}
			t.emitCD(a, self, sp.slot, false, nowMS)
		}
	}
}

func (t *DaredevilBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && (buff.TemplateID == 391111 || buff.TemplateID == 391307) {
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *DaredevilBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 391301))
	}
	if t.dash != nil {
		if t.dash.bullet != 0 {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, t.dash.bullet)
			t.dash.bullet = 0
		}
		self.Position = self.StopPosition(a, nowMS, false)
		self.Motion = nil
		self.ForcedUntil.Clear()
		t.dash = nil
		emitMoveScene(a, self, self.Position, 0, 5)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *DaredevilBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	row := buffRow(a.Catalog, buff.TemplateID)
	et := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	if t.dash != nil && (et == 30 || et == 35 || et == 66) && (mask == 0 || (mask&2) != 0) {
		t.Interrupt(a, self, "control", nowMS)
	} else if t.ready != nil && (et == 35 || et == 66) && (mask == 0 || (mask&4) != 0) {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *DaredevilBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 391100 && proj.SkillTemplate != 391111 && proj.SkillTemplate != 391311 && proj.SkillTemplate != 391211 && proj.SkillTemplate != 391411 {
		return false
	}
	rad := 36.0
	switch proj.SkillTemplate {
	case 391411:
		rad = 96.0
	case 391211:
		rad = 48.0
	}
	piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 391411, rad, func(tgt *arena.TankActor) {
		current := self.Alive && proj.SourceGeneration == self.Generation
		vamp := zeroDecimal()
		if proj.Basic && current {
			vamp = t.missingBonus(a, self)
			if self.HasBuff(391306, nowMS) {
				vamp = decAdd(a.DecCtx, vamp, pycompat.MustDecimal("0.25"))
			}
		}
		raw := proj.Raw
		if proj.Basic && tgt.HasBuff(391413, nowMS) && tgt.BuffSource(391413) == self.ID {
			raw = decMulStr(a.DecCtx, raw, "1.25")
		}
		out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{
			School:           combatmath.SchoolPhysical,
			Basic:            proj.Basic,
			SkillID:          proj.SkillTemplate,
			Lifesteal:        vamp,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return
		}
		lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
		cast, _ := proj.Context.(*dareCast)
		if proj.Basic {
			if cast != nil && cast.empowered {
				applyBuffIDs(a, self, tgt, nowMS, 391122)
				if lost && current && !cast.rewarded {
					cast.rewarded = true
					_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, decSub(a.DecCtx, self.MaxHP, self.HP), "0.1"), self, nowMS)
				}
			}
		} else if proj.SkillTemplate == 391211 {
			applyBuffIDs(a, self, tgt, nowMS, 391212)
			if current && !self.Blocked(a, "attack", nowMS) && !self.SkillSealed(a, 1, nowMS) {
				dStart := self.PositionAt(nowMS)
				dDest := tgt.PositionAt(nowMS)
				dur := self.SetMotion(a, dStart, dDest, 720, 0, 3, nowMS)
				self.ForcedUntil.Set(nowMS + dur)
				dc := &dareCast{generation: self.Generation, bullet: proj.ID}
				dc.end.Set(nowMS + dur)
				a.RegisterDeadline(&dc.end)
				t.dash = dc
				ownerID := self.ID
				a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
					cur, ok := ar.Actor(ownerID)
					if !ok || t.dash != dc {
						return
					}
					if dc.bullet != 0 {
						ar.QueueSceneUpdate().ExpiredBullets = append(ar.QueueSceneUpdate().ExpiredBullets, dc.bullet)
						dc.bullet = 0
					}
					cur.Position = intPoint(cur.PositionAt(dueMS))
					cur.Motion = nil
					cur.ForcedUntil.Clear()
					t.dash = nil
					cur.SyncSpeed(ar, dueMS)
				})
				applyBuffIDs(a, self, self, nowMS, 391214)
				if self.Motion != nil {
					emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 3)
				}
				self.SyncSpeed(a, nowMS)
			}
		} else {
			applyBuffIDs(a, self, tgt, nowMS, 391412, 391413, 391414)
		}
	})
	return true
}

func (t *DaredevilBehavior) spend(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) {
	idx := dareSlotIdx(slot)
	durs := []int64{8000, 8000, 6000}
	gaps := []int64{4000, 5000, 3000}
	t.counts[idx]--
	if !t.nextCharges[idx].Active {
		t.nextCharges[idx].Set(nowMS + skillCooldown(a, durs[idx]))
	}
	self.SetCooldown(slot, daredevilSlots[slot], nowMS+gaps[idx])
	nextHP, _ := a.Calc.Quantize(decMulStr(a.DecCtx, self.HP, "0.85"))
	self.CommitHP(a, nextHP, self, false, nowMS)
	applyBuffIDs(a, self, self, nowMS, 391111)
	if t.ledger == nil {
		l := &dareLedger{damage: zeroDecimal(), healing: zeroDecimal(), generation: self.Generation}
		l.end.Set(nowMS + 1000)
		a.RegisterDeadline(&l.end)
		t.ledger = l
		applyBuffIDs(a, self, self, nowMS, 391113)
		ownerID := self.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ledger != l {
				return
			}
			t.ledger = nil
			if !cur.Alive || l.generation != cur.Generation {
				return
			}
			cur.RemoveBuffByTemplate(ar, 391113, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
	}
	t.emitCD(a, self, 0, true, nowMS)
	t.emitCD(a, self, slot, false, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (t *DaredevilBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := daredevilSlots[slot]
	if !ok || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) || self.Blocked(a, "skill:"+string(rune('0'+slot)), nowMS) {
		return false
	}
	if slot != 2 {
		if self.Blocked(a, "attack", nowMS) {
			return false
		}
	}
	if idx := dareSlotIdx(slot); idx >= 0 && t.counts[idx] == 0 {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if slot == 0 {
		enh := self.HasBuff(391111, nowMS)
		spread := self.HasBuff(391307, nowMS)
		tmpl := 391100
		if enh {
			tmpl = 391111
		} else if spread {
			tmpl = 391311
		}
		self.SetCooldown(0, 391100, nowMS+self.FireIntervalMS(a, nowMS))
		raw := power
		if enh {
			raw = decMulStr(a.DecCtx, power, "1.5")
		}
		cast := &dareCast{empowered: enh}
		angles := []float64{0}
		if spread {
			angles = []float64{0, 15, -15}
		}
		ang := math.Atan2(dest.Y-start.Y, dest.X-start.X)
		for _, deg := range angles {
			rad := ang + deg*math.Pi/180.0
			aim := geometry.Point{X: float64(pycompat.Round(start.X + 480*math.Cos(rad))), Y: float64(pycompat.Round(start.Y + 480*math.Sin(rad)))}
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: tmpl,
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				Raw:           raw,
				Start:         &start,
				Context:       cast,
			}, nowMS)
		}
		if enh {
			self.RemoveBuffByTemplate(a, 391111, nowMS)
		}
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	t.spend(a, self, slot, nowMS)
	if slot == 1 {
		applyBuffIDs(a, self, self, nowMS, 391201)
		emitSkillScene(a, self, 391201, start, dest, 0)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 391211,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.58"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		return true
	}
	if slot == 10 {
		emitSkillScene(a, self, 391401, start, dest, 0)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 391411,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.87"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		return true
	}
	cast := &dareCast{slot: 2, power: power, generation: self.Generation}
	t.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast {
			return
		}
		t.ready = nil
		if !cur.Alive {
			return
		}
		pos := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 391301, pos, pos, 0)
		for _, tgt := range areaEnemyTargets(ar, cur, pos, 192, dueMS) {
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.06"), combatmath.SchoolPhysical, 391301, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 391302)
		}
		applyBuffIDs(ar, cur, cur, dueMS, 391303, 391305, 391306, 391307, 391308)
		t.emitCD(ar, cur, 0, true, dueMS)
		cur.SyncSpeed(ar, dueMS)
	})
	emitSkillReadyScene(a, self, skillID, start, start, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
