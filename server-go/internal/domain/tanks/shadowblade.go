package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var shadowbladeSlots = map[int]int{0: 383100, 1: 383201, 2: 383301, 10: 383401}

type shadowCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	hits       map[arena.ActorGenKey]bool
	index      int
	id         uint32
	pos        geometry.Point
	end        arena.Deadline
}

type shadowLink struct {
	targetID         int
	targetGeneration int
	generation       int
	power            *apd.Decimal
	end              arena.Deadline
	nextTickAt       arena.Deadline
	version          int
	debuffVersion    int
}

// ShadowbladeBehavior implements tank 10000108 (Shadowblade).
type ShadowbladeBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *shadowCast
	dash        *shadowCast
	links       map[int]*shadowLink
	assists     map[arena.ActorGenKey]int64
	hitting     arena.ActorGenKey
}

// NewShadowbladeBehavior constructs a Shadowblade tank behavior.
func NewShadowbladeBehavior() arena.TankBehavior {
	return &ShadowbladeBehavior{
		eCount:  2,
		links:   make(map[int]*shadowLink),
		assists: make(map[arena.ActorGenKey]int64),
	}
}

func (t *ShadowbladeBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *ShadowbladeBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *ShadowbladeBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.eNextCharge)
}

func (t *ShadowbladeBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := shadowbladeSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(383203, nowMS) {
		sk = 383211
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		next = t.eNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *ShadowbladeBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range shadowbladeSlots {
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *ShadowbladeBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if a.ActiveCaster == self {
		return
	}
	sk := shadowbladeSlots[slot]
	if slot == 0 && self.HasBuff(383203, nowMS) {
		sk = 383211
	}
	cnt := -1
	var next int64
	if slot == 1 {
		cnt = t.eCount
		next = t.eNextCharge.AtMS
	}
	emitCooldownSlot(a, self, sk, slot, int8(cnt), self.CooldownEnd(slot), next, changed)
}

func (t *ShadowbladeBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	next := self.MP + delta
	if next < 0 {
		next = 0
	} else if next > 100 {
		next = 100
	}
	if next != self.MP {
		self.MP = next
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	}
}

func (t *ShadowbladeBehavior) factor(a *arena.Arena, self *arena.TankActor) *apd.Decimal {
	return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(self.MP/10)), "0.05"))
}

func (t *ShadowbladeBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.dash != nil {
		return 0, true
	}
	return 0, false
}

func (t *ShadowbladeBehavior) Speed(a *arena.Arena, self *arena.TankActor, baseSpeed float64, nowMS int64) float64 {
	if baseSpeed == 0 {
		return 0
	}
	bonus := float64(pycompat.Round(float64(rowInt(self.Stats, "iSpeed", 180)) * 0.05 * float64(self.MP/10)))
	return math.Max(0, baseSpeed+bonus)
}

func (t *ShadowbladeBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *ShadowbladeBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.dash != nil || (t.ready != nil && t.ready.slot == 2)
}

func (t *ShadowbladeBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.dash != nil || (t.ready != nil && t.ready.slot == 2)
}

func (t *ShadowbladeBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.dash != nil || (t.ready != nil && t.ready.slot == 2)
}

func (t *ShadowbladeBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.dash == nil && (t.ready == nil || t.ready.slot != 2) {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *ShadowbladeBehavior) BlockHit(a *arena.Arena, self, source *arena.TankActor, amount *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	if opts.Basic && (self.HasBuff(383402, nowMS) || self.HasBuff(383345, nowMS)) {
		_, _ = self.RestoreHP(a, amount, self, nowMS)
		return true
	}
	return false
}

func (t *ShadowbladeBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eNextCharge)
	self.MP = 100
	t.ready, t.dash = nil, nil
	t.hitting = arena.ActorGenKey{}
	t.links = make(map[int]*shadowLink)
	t.assists = make(map[arena.ActorGenKey]int64)
	t.syncECharge(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.emitCD(a, self, 0, true, nowMS)
	for tmpl := 383101; tmpl <= 383107; tmpl++ {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
	t.stepEnergy(a, self.ID, self.Generation, nowMS+1000)
}

func (t *ShadowbladeBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, -5, dueMS)
	})
}

func (t *ShadowbladeBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 383203 && self.Alive {
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *ShadowbladeBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 2 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			if t.eCount < 2 {
				t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
			} else {
				t.eNextCharge.Clear()
			}
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1, false, nowMS)
	}
	for k, endMS := range t.assists {
		if endMS <= nowMS {
			delete(t.assists, k)
		}
	}
}

func (t *ShadowbladeBehavior) deal(a *arena.Arena, self, tgt *arena.TankActor, raw *apd.Decimal, gen int, basic, periodic bool, ls *apd.Decimal, nowMS int64) bool {
	current := self.Alive && self.Generation == gen
	if current {
		t.hitting = arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	} else {
		t.hitting = arena.ActorGenKey{}
	}
	out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{
		School:           combatmath.SchoolEnergy,
		Basic:            basic,
		Periodic:         periodic,
		Lifesteal:        ls,
		SourceGeneration: gen,
		HasSourceGen:     true,
	}, nowMS)
	t.hitting = arena.ActorGenKey{}
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if current && lost && tgt.Alive && !tgt.IsNPC {
		t.assists[arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}] = nowMS + 5000
	}
	return lost
}

func roundHalfEvenMul(rem int64, factorStr string) int64 {
	ctx := &apd.Context{
		Precision:   60,
		MaxExponent: apd.MaxExponent,
		MinExponent: apd.MinExponent,
		Rounding:    apd.RoundHalfEven,
	}
	prod := new(apd.Decimal)
	_, _ = ctx.Mul(prod, pycompat.DecimalFromInt(rem), pycompat.MustDecimal(factorStr))
	q := new(apd.Decimal)
	_, _ = ctx.Quantize(q, prod, 0)
	v, _ := q.Int64()
	return v
}

func (t *ShadowbladeBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	markEnd, hasMark := t.assists[key]
	delete(t.assists, key)
	if !self.Alive || target.Camp == self.Camp || target.IsNPC || (t.hitting != key && (!hasMark || markEnd < nowMS)) {
		return
	}
	ratio := "0.05"
	oneMinusRatio := "0.95"
	mpGain := 5
	if t.hitting == key {
		ratio = "0.15"
		oneMinusRatio = "0.85"
		mpGain = 15
	}
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, ratio), self, nowMS)
	t.resource(a, self, mpGain, nowMS)
	for _, slot := range []int{2, 10} {
		rem := max64(0, self.CooldownEnd(slot)-nowMS)
		self.SetCooldown(slot, shadowbladeSlots[slot], nowMS+roundHalfEvenMul(rem, oneMinusRatio))
		t.emitCD(a, self, slot, false, nowMS)
	}
	if t.eNextCharge.Active {
		rem := max64(0, t.eNextCharge.AtMS-nowMS)
		t.eNextCharge.Set(nowMS + roundHalfEvenMul(rem, oneMinusRatio))
		t.syncECharge(self)
		t.emitCD(a, self, 1, false, nowMS)
	}
}

func (t *ShadowbladeBehavior) bounceHit(a *arena.Arena, self, tgt *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	cast, _ := proj.Context.(*shadowCast)
	if cast == nil {
		return
	}
	pos := tgt.PositionAt(nowMS)
	cast.hits[arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}] = true
	current := self.Alive && self.Generation == cast.generation
	var ls *apd.Decimal
	if current {
		ls = pycompat.MustDecimal("0.25")
	}
	mult := "1"
	switch cast.index {
	case 1:
		mult = "0.75"
	case 2:
		mult = "0.5625"
	case 3:
		mult = "0.421875"
	}
	raw := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, "1.97"), pycompat.MustDecimal(mult))
	for _, en := range a.ActorsInOrder() {
		if !en.Alive || en.Camp == self.Camp || en.IsUntargetable(a, nowMS) || geometry.Dist(pos, en.PositionAt(nowMS)) > 96 {
			continue
		}
		t.deal(a, self, en, raw, cast.generation, true, false, ls, nowMS)
		applyBuffIDs(a, self, en, nowMS, 383212, 383213)
	}
	if current {
		t.resource(a, self, 10, nowMS)
	}
	cast.index++
	if cast.index < 4 {
		var best *arena.TankActor
		bestD := math.Inf(1)
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
				continue
			}
			if cast.hits[arena.ActorGenKey{ID: cand.ID, Generation: cand.Generation}] || !a.TeamVisible(self, cand, nowMS) {
				continue
			}
			d := geometry.Dist(pos, cand.PositionAt(nowMS))
			if d > 300 {
				continue
			}
			if best == nil || d < bestD || (d == bestD && cand.ID < best.ID) {
				best = cand
				bestD = d
			}
		}
		if best != nil {
			self.Shoot(a, best.PositionAt(nowMS), arena.ShootOptions{
				SkillTemplate: 383221,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Raw:           zeroDecimal(),
				Start:         &pos,
				Target:        best,
				ThroughWalls:  true,
				Context:       cast,
			}, nowMS)
		}
	}
}

func (t *ShadowbladeBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 383100 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
			t.deal(a, self, tgt, proj.Raw, proj.SourceGeneration, true, false, nil, nowMS)
			if self.Alive && self.Generation == proj.SourceGeneration {
				t.resource(a, self, 5, nowMS)
			}
		})
		return true
	}
	if proj.SkillTemplate != 383211 && proj.SkillTemplate != 383221 {
		return false
	}
	if cast, ok := proj.Context.(*shadowCast); ok && cast != nil {
		proj.SourceGeneration = cast.generation
	}
	var start, end geometry.Point
	var choices []*arena.TankActor
	if tgt, ok := a.Actor(proj.TargetID); ok && proj.TargetID != 0 {
		if !tgt.Alive || tgt.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start = proj.Pos
		dest := tgt.PositionAt(nowMS)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, geometry.Dist(start, dest)))
		end = geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
			proj.End = dest
		}
		proj.Pos = end
		choices = []*arena.TankActor{tgt}
	} else {
		total := float64(proj.Finish.AtMS - proj.Begin.AtMS)
		start = geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
		end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
		for _, cand := range a.ActorsInOrder() {
			if cand.Alive && cand.Camp != self.Camp && !cand.IsUntargetable(a, nowMS) {
				choices = append(choices, cand)
			}
		}
	}
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, cand := range choices {
		if !cand.Alive || cand.IsUntargetable(a, nowMS) {
			continue
		}
		if f, okC := arena.ActorContact(start, end, cand, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); okC {
			if best == nil || f < bestF || (f == bestF && cand.ID < best.ID) {
				best = cand
				bestF = f
			}
		}
	}
	if best != nil {
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) || self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		t.bounceHit(a, self, best, proj, nowMS)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (t *ShadowbladeBehavior) clearForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready, t.dash = nil, nil
	removeBuffIDs(a, self, nowMS, 383302, 383303, 383304, 383305, 383312, 383313, 383314)
	self.SyncSpeed(a, nowMS)
}

func (t *ShadowbladeBehavior) endLink(a *arena.Arena, self, tgt *arena.TankActor, cast *shadowLink, pull bool, nowMS int64) {
	delete(t.links, tgt.ID)
	if tgt.Generation != cast.targetGeneration || tgt.BuffSource(383403) != self.ID || (tgt.HasBuff(383403, nowMS) && tgt.BuffVersion(383403) != cast.version) {
		return
	}
	removeBuffIDs(a, tgt, nowMS, 383403, 383404, 383405, 383421, 383431)
	if pull && tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
		pos := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
		dest := self.PositionAt(nowMS)
		dist := math.Min(72, math.Max(0, geometry.Dist(pos, dest)-72))
		dur := tgt.SetMotion(a, pos, aimedPoint(pos, dest, dist, false), 720, 0, 1, nowMS)
		tgt.ForcedUntil.Set(nowMS + dur)
		if tgt.Motion != nil {
			emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 720, 1)
		}
		tID, tGen := tgt.ID, tgt.Generation
		ownerID := self.ID
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			t2, okT := ar.Actor(tID)
			if ok && okT && t2.Alive && t2.Generation == tGen {
				applyBuffIDs(ar, cur, t2, dueMS, 383461)
			}
		})
	}
}

func (t *ShadowbladeBehavior) stepLink(a *arena.Arena, ownerID int, cast *shadowLink, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(cast.targetID)
		if !ok || !okT || t.links[tgt.ID] != cast {
			return
		}
		if !cur.Alive || cur.Generation != cast.generation || !tgt.Alive || tgt.Generation != cast.targetGeneration || dueMS > cast.end.AtMS || tgt.BuffVersion(383403) != cast.version || tgt.BuffVersion(383404) != cast.debuffVersion {
			t.endLink(ar, cur, tgt, cast, false, dueMS)
			return
		}
		if geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) > 300 {
			t.endLink(ar, cur, tgt, cast, true, dueMS)
			return
		}
		if dueMS >= cast.nextTickAt.AtMS {
			t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "0.5"), cast.generation, false, true, nil, dueMS)
			cast.nextTickAt.Set(cast.nextTickAt.AtMS + 1000)
		}
		if dueMS >= cast.end.AtMS {
			t.endLink(ar, cur, tgt, cast, false, dueMS)
		} else {
			t.stepLink(ar, ownerID, cast, min64(dueMS+100, cast.end.AtMS))
		}
	})
}

func (t *ShadowbladeBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive && (t.dash != nil || (t.ready != nil && t.ready.slot == 2)) {
		return
	}
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(shadowbladeSlots[t.ready.slot])))
	}
	t.clearForm(a, self, nowMS)
	if !self.Alive {
		for _, tgt := range a.ActorsInOrder() {
			if cast, ok := t.links[tgt.ID]; ok {
				t.endLink(a, self, tgt, cast, false, nowMS)
			}
		}
	}
}

func (t *ShadowbladeBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready == nil || t.ready.slot != 1 || buff == nil {
		return
	}
	et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *ShadowbladeBehavior) fieldHit(a *arena.Arena, self, tgt *arena.TankActor, cast *shadowCast, raw *apd.Decimal, periodic bool, nowMS int64) {
	lost := t.deal(a, self, tgt, raw, cast.generation, false, periodic, nil, nowMS)
	key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	if lost && !cast.hits[key] {
		cast.hits[key] = true
		if self.Alive && self.Generation == cast.generation {
			applyBuffIDs(a, self, self, nowMS, 383323)
		}
	}
}

func (t *ShadowbladeBehavior) stepField(a *arena.Arena, ownerID int, cast *shadowCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		cast.index++
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) || geometry.Dist(cast.pos, tgt.PositionAt(dueMS)) > 216 {
				continue
			}
			t.fieldHit(ar, cur, tgt, cast, decMulStr(ar.DecCtx, cast.power, "0.18"), true, dueMS)
			if dueMS < cast.end.AtMS {
				dur := min64(300, cast.end.AtMS-dueMS)
				applyBuffDur(ar, cur, tgt, 383342, dur, dueMS)
				applyBuffDur(ar, cur, tgt, 383343, dur, dueMS)
			}
		}
		if cur.Alive && cur.Generation == cast.generation && geometry.Dist(cast.pos, cur.PositionAt(dueMS)) <= 216 {
			t.resource(ar, cur, 5, dueMS)
			if dueMS < cast.end.AtMS {
				applyBuffDur(ar, cur, cur, 383345, min64(300, cast.end.AtMS-dueMS), dueMS)
			}
		}
		if dueMS < cast.end.AtMS {
			t.stepField(ar, ownerID, cast, dueMS+250)
		} else {
			ar.RemoveObject(cast.id, true)
		}
	})
}

func (t *ShadowbladeBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := shadowbladeSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if (slot == 1 && t.eCount == 0) || (slot == 0 && req.Start == req.Dest) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	power := decMul(a.DecCtx, self.CombatStat(a, "iEgAtk", nowMS), t.factor(a, self))
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 3000, 2: 25000, 10: 10000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		if !self.HasBuff(383203, nowMS) {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: 383100,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
		} else {
			cast := &shadowCast{power: power, generation: self.Generation, hits: make(map[arena.ActorGenKey]bool)}
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: 383211,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Raw:           zeroDecimal(),
				Start:         &start,
				ThroughWalls:  true,
				Context:       cast,
			}, nowMS)
			removeBuffIDs(a, self, nowMS, 383203, 383204)
		}
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	ownerID := self.ID
	if slot == 1 || slot == 2 {
		dist := 720.0
		var delay int64 = 500
		if slot == 1 {
			dist = 240.0
			delay = 100
			t.eCount--
			if !t.eNextCharge.Active {
				t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
			}
			t.syncECharge(self)
		}
		pos := aimedPoint(start, dest, dist, false)
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		cast := &shadowCast{slot: slot, dest: pos, power: power, generation: self.Generation}
		a.RegisterDeadline(&cast.end)
		t.ready = cast
		if slot == 2 {
			id := a.AddObject(383311, self.Camp, self.ID, intPoint(pos))
			a.Queue(nowMS+1000, func(ar *arena.Arena, _ int64) { ar.RemoveObject(id, false) })
			applyBuffIDs(a, self, self, nowMS, 383312, 383313, 383314)
		}
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			cPos := cur.PositionAt(dueMS)
			if cast.slot == 1 {
				bDest := cur.BlinkDestination(ar, cPos, cast.dest, dueMS)
				cur.Position = bDest
				cur.Motion = nil
				cur.ForcedUntil.Set(dueMS)
				emitMoveScene(ar, cur, bDest, 0, 5)
				emitSkillScene(ar, cur, 383201, cPos, ptFromInt(bDest), 0)
				applyBuffIDs(ar, cur, cur, dueMS, 383201, 383203, 383204, 383205)
				t.emitCD(ar, cur, 0, true, dueMS)
				cur.SyncSpeed(ar, dueMS)
				return
			}
			removeBuffIDs(ar, cur, dueMS, 383312, 383313, 383314)
			applyBuffIDs(ar, cur, cur, dueMS, 383302, 383303, 383304, 383305)
			dur := cur.SetMotion(ar, cPos, cast.dest, 960, 0, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			t.dash = cast
			if cur.Motion != nil {
				emitMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
			}
			ar.Queue(dueMS+dur, func(a2 *arena.Arena, aMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || t.dash != cast || !c2.Alive {
					return
				}
				fPos := c2.PositionAt(aMS)
				c2.Position = intPoint(fPos)
				c2.Motion = nil
				c2.ForcedUntil.Set(aMS)
				emitMoveScene(a2, c2, c2.Position, 0, 5)
				t.clearForm(a2, c2, aMS)
				emitSkillScene(a2, c2, 383311, fPos, fPos, 0)
				applyBuffIDs(a2, c2, c2, aMS, 383315)
				id1 := a2.AddObject(383321, c2.Camp, c2.ID, c2.Position)
				a2.Queue(aMS+250, func(ax *arena.Arena, _ int64) { ax.RemoveObject(id1, false) })
				id2 := a2.AddObject(383331, c2.Camp, c2.ID, c2.Position)
				cast.id = id2
				cast.pos = fPos
				cast.end.Set(aMS + 3000)
				cast.hits = make(map[arena.ActorGenKey]bool)
				for _, tgt := range a2.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == c2.Camp || tgt.IsUntargetable(a2, aMS) || geometry.Dist(fPos, tgt.PositionAt(aMS)) > 216 {
						continue
					}
					t.fieldHit(a2, c2, tgt, cast, decMulStr(a2.DecCtx, cast.power, "3.19"), false, aMS)
					applyBuffIDs(a2, c2, tgt, aMS, 383342, 383343)
				}
				if c2.Alive {
					applyBuffIDs(a2, c2, c2, aMS, 383345)
				}
				t.stepField(a2, ownerID, cast, aMS+250)
			})
		})
		emitSkillReadyScene(a, self, skillID, start, pos, 0)
		t.emitCD(a, self, slot, false, nowMS)
		self.SyncSpeed(a, nowMS)
		return true
	}
	emitSkillScene(a, self, 383401, start, start, 0)
	lostAny := false
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 216 {
			continue
		}
		if t.deal(a, self, tgt, decMulStr(a.DecCtx, power, "1.5"), self.Generation, false, false, nil, nowMS) {
			lostAny = true
		}
		if !tgt.Alive {
			continue
		}
		applyBuffIDs(a, self, tgt, nowMS, 383403, 383404, 383405)
		if tgt.HasBuff(383403, nowMS) {
			lnk := &shadowLink{
				targetID:         tgt.ID,
				targetGeneration: tgt.Generation,
				generation:       self.Generation,
				power:            power,
				version:          tgt.BuffVersion(383403),
				debuffVersion:    tgt.BuffVersion(383404),
			}
			lnk.end.Set(nowMS + 3000)
			lnk.nextTickAt.Set(nowMS + 1000)
			a.RegisterDeadline(&lnk.end, &lnk.nextTickAt)
			t.links[tgt.ID] = lnk
			t.stepLink(a, ownerID, lnk, nowMS+100)
		}
	}
	if len(t.links) > 0 {
		applyBuffIDs(a, self, self, nowMS, 383406)
	}
	if lostAny {
		applyBuffIDs(a, self, self, nowMS, 383402)
	}
	t.emitCD(a, self, 10, false, nowMS)
	return true
}
