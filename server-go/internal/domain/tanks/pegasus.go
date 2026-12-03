package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var pegasusSlots = map[int]int{0: 309100, 1: 309201, 2: 309301, 10: 309401}

type pegasusCast struct {
	begin      arena.Deadline
	power      *apd.Decimal
	generation int
	pos        geometry.Point
	dest       geometry.Point
	counts     map[arena.ActorGenKey]int
}

type pegasusCombat struct {
	end        arena.Deadline
	generation int
}

type pegasusAssist struct {
	endMS      int64
	generation int
}

type pegasusBlockKind uint8

const (
	pegasusBlockBullet pegasusBlockKind = iota + 1
	pegasusBlockVolley
	pegasusBlockContext
	pegasusBlockTag
)

type pegasusBlockKey struct {
	kind     pegasusBlockKind
	ownerID  int
	gen      int
	template int
	beginMS  int64
	id       uint32
	tag      string
}

func shiftPegasusTS(ts, deltaMS int64) int64 {
	if ts == math.MaxInt64 || deltaMS == 0 {
		return ts
	}
	if deltaMS > 0 && ts > math.MaxInt64-deltaMS {
		return math.MaxInt64
	}
	if deltaMS < 0 && ts < math.MinInt64-deltaMS {
		return math.MinInt64
	}
	return ts + deltaMS
}

// PegasusBehavior implements tank 10000035 (Pegasus).
type PegasusBehavior struct {
	arena.BaseBehavior
	vanish        *pegasusCast
	ready         *pegasusCast
	combat        *pegasusCombat
	wardCount     int
	shieldBlocked map[pegasusBlockKey]struct{}
	rCount        int
	rNextCharge   arena.Deadline
	assists       map[arena.ActorGenKey]pegasusAssist
	rewarded      map[arena.ActorGenKey]bool
	borrowed      bool
	removingWard  bool
}

// NewPegasusBehavior constructs a Pegasus tank behavior.
func NewPegasusBehavior() arena.TankBehavior {
	return &PegasusBehavior{
		shieldBlocked: make(map[pegasusBlockKey]struct{}),
		rCount:        2,
		assists:       make(map[arena.ActorGenKey]pegasusAssist),
		rewarded:      make(map[arena.ActorGenKey]bool),
	}
}

// SetBorrowedMode isolates Kakashi borrowed-E execution by disabling Pegasus's _ward passive.
func (t *PegasusBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts raw assist and volley block timestamps on Arena.ShiftAll without double-shifting registered Deadlines.
func (t *PegasusBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	for k, v := range t.assists {
		v.endMS = shiftPegasusTS(v.endMS, deltaMS)
		t.assists[k] = v
	}
	if len(t.shieldBlocked) > 0 {
		var shiftedVolleys []pegasusBlockKey
		for k := range t.shieldBlocked {
			if k.kind == pegasusBlockVolley {
				shiftedVolleys = append(shiftedVolleys, k)
			}
		}
		for _, oldKey := range shiftedVolleys {
			delete(t.shieldBlocked, oldKey)
			newKey := oldKey
			newKey.beginMS = shiftPegasusTS(oldKey.beginMS, deltaMS)
			t.shieldBlocked[newKey] = struct{}{}
		}
	}
}

func (t *PegasusBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *PegasusBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *PegasusBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge)
}

func (t *PegasusBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := pegasusSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && t.vanish != nil {
		skill = 309211
		end = t.vanish.begin.AtMS + 1000
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(max64(0, end)), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *PegasusBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range pegasusSlots {
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *PegasusBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed || (a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0) {
		return
	}
	skill := pegasusSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 1 && t.vanish != nil {
		skill = 309211
		end = t.vanish.begin.AtMS + 1000
	}
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, skill, slot, int8(cnt), end, next, false)
}

func (t *PegasusBehavior) ward(a *arena.Arena, self *arena.TankActor, skill bool, nowMS int64) {
	if t.borrowed {
		return
	}
	t.wardCount = 3
	t.removingWard = true
	removeBuffIDs(a, self, nowMS, 309111, 309131)
	t.removingWard = false
	if skill {
		applyBuffIDs(a, self, self, nowMS, 309131)
	} else {
		applyBuffIDs(a, self, self, nowMS, 309111)
	}
}

func (t *PegasusBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if !t.removingWard && !t.borrowed && buff != nil && buff.TemplateID == 309131 && buff.End.Active && nowMS >= buff.End.AtMS && self.Alive && t.combat == nil {
		t.ward(a, self, false, nowMS)
	}
}

func (t *PegasusBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge)
	t.assists = make(map[arena.ActorGenKey]pegasusAssist)
	t.rewarded = make(map[arena.ActorGenKey]bool)
	t.shieldBlocked = make(map[pegasusBlockKey]struct{})
	t.combat = nil
	t.syncRCharge(self)
	applyBuffIDs(a, self, self, nowMS, 309101, 309102, 309103, 309104, 309105)
	t.ward(a, self, false, nowMS)
	emitCooldownSlot(a, self, 309201, 1, -1, self.CooldownEnd(1), 0, true)
}

func (t *PegasusBehavior) engage(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	c := &pegasusCombat{generation: self.Generation}
	c.end.Set(nowMS + 5000)
	a.RegisterDeadline(&c.end)
	t.combat = c
	ownerID := self.ID
	a.Queue(nowMS+5000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if ok && t.combat == c && cur.Alive && cur.Generation == c.generation {
			t.combat = nil
			t.ward(ar, cur, false, dueMS)
		}
	})
}

func (t *PegasusBehavior) OnCombat(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !t.borrowed && self.Alive {
		t.engage(a, self, nowMS)
	}
}

func (t *PegasusBehavior) OnDamageDealt(a *arena.Arena, self, target *arena.TankActor, out arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if t.borrowed || !self.Alive {
		return
	}
	if opts.HasSourceGen && opts.SourceGeneration != self.Generation {
		return
	}
	if out.Result.PotentialDamage != nil && out.Result.PotentialDamage.Sign() > 0 {
		t.engage(a, self, nowMS)
	}
	if out.Killed {
		t.ward(a, self, false, nowMS)
	}
}

func pegasusHitKey(a *arena.Arena, source *arena.TankActor, opts arena.DamageOptions) (pegasusBlockKey, bool) {
	if !opts.Reflected && a != nil && a.CurrentFlight != nil && source != nil && a.CurrentFlight.OwnerID == source.ID {
		f := a.CurrentFlight
		if !f.Proc && !f.Reflected && f.SkillTemplate != 309301 && (opts.BulletID == 0 || opts.BulletID == f.ID) {
			return pegasusBlockKey{
				kind:     pegasusBlockVolley,
				ownerID:  f.OwnerID,
				gen:      f.SourceGeneration,
				template: f.SkillTemplate,
				beginMS:  f.Begin.AtMS,
			}, true
		}
		bid := f.ID
		if opts.BulletID != 0 {
			bid = opts.BulletID
		}
		return pegasusBlockKey{kind: pegasusBlockBullet, ownerID: f.OwnerID, id: bid}, true
	}
	if !opts.Reflected && opts.BulletID != 0 && source != nil {
		return pegasusBlockKey{kind: pegasusBlockBullet, ownerID: source.ID, id: opts.BulletID}, true
	}
	if !opts.Reflected && a != nil && a.DamageContextID != 0 && source != nil && a.ActiveCaster == source {
		return pegasusBlockKey{kind: pegasusBlockContext, ownerID: source.ID, id: a.DamageContextID}, true
	}
	if opts.Tag != "" {
		return pegasusBlockKey{kind: pegasusBlockTag, tag: opts.Tag}, true
	}
	return pegasusBlockKey{}, false
}

func (t *PegasusBehavior) BlockHit(a *arena.Arena, self, source *arena.TankActor, amount *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	if t.borrowed || opts.ResolvedDamage != nil || amount == nil || amount.Sign() <= 0 {
		return false
	}
	t.engage(a, self, nowMS)
	key, keyed := pegasusHitKey(a, source, opts)
	if keyed {
		if _, seen := t.shieldBlocked[key]; seen {
			return true
		}
	}
	if t.wardCount > 0 && (self.HasBuff(309111, nowMS) || self.HasBuff(309131, nowMS)) {
		t.wardCount--
		if keyed {
			t.shieldBlocked[key] = struct{}{}
		}
		if t.wardCount == 0 {
			t.removingWard = true
			removeBuffIDs(a, self, nowMS, 309111, 309131)
			t.removingWard = false
		}
		return true
	}
	return false
}

func (t *PegasusBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.vanish != nil
}

func (t *PegasusBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.vanish != nil
}

func (t *PegasusBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.vanish == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *PegasusBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *PegasusBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *PegasusBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *PegasusBehavior) appear(a *arena.Arena, self *arena.TankActor, dead bool, nowMS int64) {
	cast := t.vanish
	t.vanish = nil
	if cast == nil {
		return
	}
	self.SetCooldown(1, 309201, nowMS+self.SkillCooldown(a, 8000, 1))
	for tmpl := 309201; tmpl <= 309210; tmpl++ {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	if !dead {
		cast.pos = self.PositionAt(nowMS)
		ownerID := self.ID
		a.Queue(nowMS+200, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(cast.pos, tgt.PositionAt(dueMS)) > 144 {
					continue
				}
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.17"), combatmath.SchoolEnergy, 309211, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 309222)
			}
		})
		applyBuffIDs(a, self, self, nowMS, 309211, 309214, 309215)
		t.ward(a, self, true, nowMS)
		emitSkillScene(a, self, 309211, cast.pos, cast.pos, self.ID)
	}
	if !t.borrowed {
		emitCooldownSlot(a, self, 309201, 1, -1, self.CooldownEnd(1), 0, true)
		t.emitCD(a, self, 1)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *PegasusBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 309301))
	}
	if !self.Alive {
		t.appear(a, self, true, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *PegasusBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		if t.rCount < 2 {
			t.rCount++
		}
		if t.rCount < 2 {
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.rNextCharge.Clear()
		}
		t.syncRCharge(self)
		t.emitCD(a, self, 10)
	}
	if len(t.shieldBlocked) > 0 {
		projs := a.ActiveProjectiles()
		if len(projs) == 0 {
			clear(t.shieldBlocked)
		} else {
			live := make(map[pegasusBlockKey]struct{}, len(projs))
			for _, f := range projs {
				if !f.Proc && !f.Reflected && f.SkillTemplate != 309301 {
					live[pegasusBlockKey{
						kind:     pegasusBlockVolley,
						ownerID:  f.OwnerID,
						gen:      f.SourceGeneration,
						template: f.SkillTemplate,
						beginMS:  f.Begin.AtMS,
					}] = struct{}{}
				} else {
					live[pegasusBlockKey{
						kind:    pegasusBlockBullet,
						ownerID: f.OwnerID,
						id:      f.ID,
					}] = struct{}{}
				}
			}
			for k := range t.shieldBlocked {
				if _, ok := live[k]; !ok {
					delete(t.shieldBlocked, k)
				}
			}
		}
	}
}

func (t *PegasusBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	mark, ok := t.assists[key]
	if !ok {
		return
	}
	delete(t.assists, key)
	if !self.Alive || mark.generation != self.Generation || mark.endMS < nowMS || t.rewarded[key] {
		return
	}
	t.rewarded[key] = true
	self.SetCooldown(1, 309201, nowMS)
	t.emitCD(a, self, 1)
}

func (t *PegasusBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 309100 {
		return false
	}
	if proj.SkillTemplate != 309301 && proj.SkillTemplate != 309401 {
		return false
	}
	rad := 36.0
	if proj.SkillTemplate == 309401 {
		rad = 84.0
	}
	piercingStep(a, self, proj, nowMS, true, rad, func(target *arena.TankActor) {
		raw := proj.Raw
		if proj.SkillTemplate == 309301 {
			if cast, ok := proj.Context.(*pegasusCast); ok {
				key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
				cnt := cast.counts[key]
				for i := 0; i < cnt; i++ {
					raw = decMulStr(a.DecCtx, raw, "0.95")
				}
				cast.counts[key] = cnt + 1
				if proj.SourceGeneration == self.Generation && self.Alive {
					t.assists[key] = pegasusAssist{endMS: nowMS + 5000, generation: self.Generation}
				}
			}
		}
		_, _ = self.Damage(a, target, raw, arena.DamageOptions{
			School:           combatmath.SchoolEnergy,
			SkillID:          proj.SkillTemplate,
			BulletID:         proj.ID,
			HasSourceGen:     true,
			SourceGeneration: proj.SourceGeneration,
		}, nowMS)
		if proj.SkillTemplate == 309401 {
			applyBuffIDs(a, self, target, nowMS, 309402)
		}
	})
	return true
}

func (t *PegasusBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := pegasusSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	if slot == 1 && t.vanish != nil {
		if nowMS >= t.vanish.begin.AtMS+1000 {
			t.appear(a, self, false, nowMS)
			return true
		}
		return false
	}
	if t.vanish != nil || nowMS < self.CooldownEnd(slot) || (slot == 10 && t.rCount == 0) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 2 || slot == 10) && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 0, 2: 20000, 10: 3000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 309100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	t.ward(a, self, true, nowMS)
	ownerID := self.ID
	switch slot {
	case 1:
		cast := &pegasusCast{power: power, generation: self.Generation}
		cast.begin.Set(nowMS)
		a.RegisterDeadline(&cast.begin)
		t.vanish = cast
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && t.vanish == cast && cur.Alive {
				t.appear(ar, cur, false, dueMS)
			}
		})
		for tmpl := 309201; tmpl <= 309210; tmpl++ {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
		emitSkillScene(a, self, 309201, start, start, self.ID)
		if !t.borrowed {
			emitCooldownSlot(a, self, 309211, 1, -1, nowMS+1000, 0, true)
		}
	case 10:
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncRCharge(self)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 309401,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "2.26"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
	case 2:
		self.PrepareDisplacement(a, nowMS, false, false)
		cast := &pegasusCast{
			power:      power,
			generation: self.Generation,
			dest:       dest,
			counts:     make(map[arena.ActorGenKey]int),
		}
		t.ready = cast
		a.Queue(nowMS+150, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			if t.ready != cast || !cur.Alive || cur.SkillSealed(ar, 2, dueMS) {
				if t.ready == cast {
					t.Interrupt(ar, cur, "sealed", dueMS)
				}
				return
			}
			t.ready = nil
			curStart := cur.PositionAt(dueMS)
			theta := math.Atan2(cast.dest.Y-curStart.Y, cast.dest.X-curStart.X)
			emitSkillScene(ar, cur, 309301, curStart, cast.dest, 0)
			for idx := 0; idx < 12; idx++ {
				ang := theta + float64(idx)*30.0*(math.Pi/180.0)
				mDest := geometry.Point{
					X: curStart.X + float64(pycompat.Round(480.0*math.Cos(ang))),
					Y: curStart.Y + float64(pycompat.Round(480.0*math.Sin(ang))),
				}
				cur.Shoot(ar, mDest, arena.ShootOptions{
					SkillTemplate: 309301,
					School:        combatmath.SchoolEnergy,
					Raw:           decMulStr(ar.DecCtx, cast.power, "2.1"),
					Start:         &curStart,
					ThroughWalls:  true,
					Context:       cast,
				}, dueMS)
			}
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 309301, start, dest, 0)
	}
	t.emitCD(a, self, slot)
	self.SyncSpeed(a, nowMS)
	return true
}
