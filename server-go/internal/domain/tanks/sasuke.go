package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var sasukeSlots = map[int]int{0: 368100, 1: 368201, 2: 368301, 10: 368401}

type sasukeBlockKind uint8

const (
	sasukeBlockVolley sasukeBlockKind = iota + 1
	sasukeBlockBullet
	sasukeBlockContext
)

type sasukeBlockKey struct {
	kind     sasukeBlockKind
	ownerID  int
	gen      int
	template int
	beginMS  int64 `arena:"non_deadline"`
	id       uint32
}

func shiftSasukeTS(ts, deltaMS int64) int64 {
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

func sasukeHitKey(a *arena.Arena, source *arena.TankActor, opts arena.DamageOptions) (sasukeBlockKey, bool) {
	if !opts.Reflected && a != nil && a.CurrentFlight != nil && source != nil && a.CurrentFlight.OwnerID == source.ID {
		f := a.CurrentFlight
		if !f.Proc && !f.Reflected && (opts.BulletID == 0 || opts.BulletID == f.ID) {
			return sasukeBlockKey{
				kind:     sasukeBlockVolley,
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
		return sasukeBlockKey{kind: sasukeBlockBullet, ownerID: f.OwnerID, id: bid}, true
	}
	if !opts.Reflected && opts.BulletID != 0 && source != nil {
		return sasukeBlockKey{kind: sasukeBlockBullet, ownerID: source.ID, id: opts.BulletID}, true
	}
	if !opts.Reflected && a != nil && a.DamageContextID != 0 && source != nil && a.ActiveCaster == source {
		return sasukeBlockKey{kind: sasukeBlockContext, ownerID: source.ID, id: a.DamageContextID}, true
	}
	return sasukeBlockKey{}, false
}

type sasukeChain struct {
	end     arena.Deadline
	visited map[arena.ActorGenKey]bool
}

type sasukeDot struct {
	targetID         int
	targetGeneration int
	power            *apd.Decimal
	generation       int
	template         int
	version          int
	chain            *sasukeChain
	end              arena.Deadline
	form             bool
}

type sasukeCast struct {
	slot             int
	skill            int
	dest             geometry.Point
	power            *apd.Decimal
	generation       int
	end              arena.Deadline
	previous         arena.Deadline
	hits             map[arena.ActorGenKey]bool
	targetID         int
	targetGeneration int
	vx, vy           float64
}

type sasukeCounter struct {
	targetID         int
	targetGeneration int
	vx, vy           float64
	end              arena.Deadline
}

type sasukeShadowBehavior struct {
	arena.BaseBehavior
	stats   map[string]string
	hp      *apd.Decimal
	maxHP   *apd.Decimal
	ownerID int
}

func (s *sasukeShadowBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	return 0, true
}

func (s *sasukeShadowBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.NPCTemplateID = 368402
	if s.stats != nil {
		self.Stats = s.stats
	}
	if s.maxHP != nil {
		v := *s.maxHP
		self.MaxHP = &v
	}
	if s.hp != nil {
		v := *s.hp
		self.HP = &v
	}
	self.LastSpeed = 0
	self.RespawnDelayMS = 0
	for _, slot := range []int{0, 1, 2, 10} {
		self.Cooldowns.Delete(slot)
	}
	pos := self.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		368402,
		int16(pycompat.Round(pos.X)),
		int16(pycompat.Round(pos.Y)),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(s.ownerID),
	))
	id := self.ID
	gen := self.Generation
	a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
		if cl, ok := ar.Actor(id); ok && cl.Generation == gen && cl.Alive {
			cl.CommitHP(ar, zeroDecimal(), cl, false, dueMS)
		}
	})
}

func (s *sasukeShadowBehavior) OnDeath(a *arena.Arena, self, _ *arena.TankActor, nowMS int64) {
	pos := self.PositionAt(nowMS)
	emitSkillScene(a, self, 368421, pos, pos, 0)
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}

// SasukeBehavior implements tank 10000093 (Sasuke).
type SasukeBehavior struct {
	arena.BaseBehavior
	ready          *sasukeCast
	dash           *sasukeCast
	counter        *sasukeCounter
	dots           map[arena.ActorGenKey]*sasukeDot
	wardCount      int
	blockedAttacks map[sasukeBlockKey]struct{}
}

// NewSasukeBehavior constructs a Sasuke tank behavior.
func NewSasukeBehavior() arena.TankBehavior {
	return &SasukeBehavior{
		dots:           make(map[arena.ActorGenKey]*sasukeDot),
		blockedAttacks: make(map[sasukeBlockKey]struct{}),
	}
}

// ShiftDeadlines shifts unregistered volley timestamps in blockedAttacks on Arena.ShiftAll.
func (t *SasukeBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 || len(t.blockedAttacks) == 0 {
		return
	}
	var shifted []sasukeBlockKey
	for k := range t.blockedAttacks {
		if k.kind == sasukeBlockVolley {
			shifted = append(shifted, k)
		}
	}
	for _, oldKey := range shifted {
		delete(t.blockedAttacks, oldKey)
		newKey := oldKey
		newKey.beginMS = shiftSasukeTS(oldKey.beginMS, deltaMS)
		t.blockedAttacks[newKey] = struct{}{}
	}
}

func (t *SasukeBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *SasukeBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *SasukeBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if _, ok := sasukeSlots[slot]; !ok {
		return nil
	}
	sk := t.skill(self, slot, nowMS)
	endMS := self.CooldownEnd(slot)
	if sk == 368320 || sk == 368410 {
		endMS = 0
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, endMS)), 0, uint32(self.ID))
	return &pkt
}

func (t *SasukeBehavior) skill(self *arena.TankActor, slot int, nowMS int64) int {
	if slot == 0 && self.HasBuff(368301, nowMS) {
		return 368310
	}
	if slot == 2 && self.HasBuff(368304, nowMS) {
		return 368320
	}
	if slot == 10 && self.HasBuff(368404, nowMS) {
		return 368410
	}
	return sasukeSlots[slot]
}

func (t *SasukeBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0 {
		return
	}
	sk := t.skill(self, slot, nowMS)
	endMS := self.CooldownEnd(slot)
	if sk == 368320 || sk == 368410 {
		endMS = 0
	}
	emitCooldownSlot(a, self, sk, slot, -1, endMS, 0, changed)
}

func (t *SasukeBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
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

func (t *SasukeBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.MP = 100
	t.ready, t.dash, t.counter = nil, nil, nil
	t.wardCount = 0
	if t.dots == nil {
		t.dots = make(map[arena.ActorGenKey]*sasukeDot)
	}
	t.blockedAttacks = make(map[sasukeBlockKey]struct{})
	if self.Cooldowns != nil {
		for s, sk := range sasukeSlots {
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 368101)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	for _, s := range []int{0, 1, 2, 10} {
		t.emitCD(a, self, s, true, nowMS)
	}
	t.stepEnergy(a, self.ID, self.Generation, nowMS+1000)
}

func (t *SasukeBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, 2, dueMS)
	})
}

func (t *SasukeBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	switch buff.TemplateID {
	case 368403:
		if self.Alive {
			t.wardCount = 3
			applyBuffIDs(a, self, self, nowMS, 368414)
		}
	case 368414:
		t.wardCount = 0
	case 368401:
		if self.Alive {
			applyBuffIDs(a, self, self, nowMS, 368408)
		}
	case 368301:
		t.emitCD(a, self, 0, true, nowMS)
	case 368304:
		t.emitCD(a, self, 2, true, nowMS)
	case 368404:
		t.emitCD(a, self, 10, true, nowMS)
	}
}

func (t *SasukeBehavior) BlockHit(a *arena.Arena, self, source *arena.TankActor, amount *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	if amount == nil || amount.Sign() <= 0 {
		return false
	}
	key, keyed := sasukeHitKey(a, source, opts)
	if keyed {
		if _, seen := t.blockedAttacks[key]; seen {
			return true
		}
	}
	if opts.Basic && self.HasBuff(368401, nowMS) && source != nil {
		if keyed {
			if t.blockedAttacks == nil {
				t.blockedAttacks = make(map[sasukeBlockKey]struct{})
			}
			t.blockedAttacks[key] = struct{}{}
		}
		removeBuffIDs(a, self, nowMS, 368401, 368406)
		pos := self.PositionAt(nowMS)
		origin := source.PositionAt(nowMS)
		endpoint := pos
		if a.CurrentFlight != nil {
			origin = a.CurrentFlight.Start
			endpoint = a.CurrentFlight.End
		}
		vx, vy := endpoint.X-origin.X, endpoint.Y-origin.Y
		if vx == 0 && vy == 0 {
			vx = 1
		}
		cnt := &sasukeCounter{targetID: source.ID, targetGeneration: source.Generation, vx: vx, vy: vy}
		cnt.end.Set(nowMS + 3000)
		a.RegisterDeadline(&cnt.end)
		t.counter = cnt
		applyBuffIDs(a, self, self, nowMS, 368403, 368404)
		applyBuffIDs(a, self, source, nowMS, 368405)
		rem := max64(0, self.CooldownEnd(1)-nowMS)
		self.SetCooldown(1, 368201, nowMS+int64(pycompat.Round(float64(rem)*0.25)))
		hpDec := decMulStr(a.DecCtx, self.MaxHP, "0.00001")
		if q, errQ := a.Calc.Quantize(hpDec); errQ == nil {
			hpDec = q
		}
		minHP := apd.New(1, -3)
		if hpDec.Cmp(minHP) < 0 {
			hpDec = minHP
		}
		shadowStats := make(map[string]string, len(self.Stats)+8)
		for k, v := range self.Stats {
			shadowStats[k] = v
		}
		shadowStats["iHp"] = hpDec.String()
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			shadowStats[k] = self.CombatStat(a, k, nowMS).String()
		}
		_, _ = a.SpawnSummon(self, arena.SummonConfig{
			TankID:     self.TankID,
			Level:      self.TankLevel,
			Camp:       self.Camp,
			Position:   intPoint(pos),
			DurationMS: 0,
			IsNPC:      true,
			Name:       self.Name,
			Behavior: &sasukeShadowBehavior{
				stats:   shadowStats,
				hp:      hpDec,
				maxHP:   hpDec,
				ownerID: self.ID,
			},
		}, nowMS)
		t.emitCD(a, self, 1, false, nowMS)
		t.emitCD(a, self, 10, true, nowMS)
		return true
	}
	if !opts.Periodic && t.wardCount > 0 && self.HasBuff(368414, nowMS) {
		t.wardCount--
		if keyed {
			if t.blockedAttacks == nil {
				t.blockedAttacks = make(map[sasukeBlockKey]struct{})
			}
			t.blockedAttacks[key] = struct{}{}
		}
		if t.wardCount == 0 {
			self.RemoveBuffByTemplate(a, 368414, nowMS)
		}
		return true
	}
	return false
}

func (t *SasukeBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	_, ok32 := self.BuffTypes(a, nowMS)[32]
	return self.HasBuff(368403, nowMS) && !ok32
}

func (t *SasukeBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *SasukeBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *SasukeBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if t.dash != nil {
		self.Position = self.StopPosition(a, nowMS, false)
		self.Motion = nil
		self.ForcedUntil.Clear()
		t.dash = nil
		emitMoveScene(a, self, self.Position, 0, 5)
		removeBuffIDs(a, self, nowMS, 368201)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *SasukeBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if (t.ready == nil && t.dash == nil) || buff == nil {
		return
	}
	et := buff.EffectType
	if et == 0 && a.Catalog != nil {
		et = rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
	}
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *SasukeBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for k, d := range t.dots {
		if d.end.AtMS <= nowMS {
			delete(t.dots, k)
		}
	}
	if len(t.blockedAttacks) > 0 {
		live := make(map[sasukeBlockKey]struct{})
		for _, p := range a.ActiveProjectiles() {
			if !p.Proc && !p.Reflected {
				live[sasukeBlockKey{
					kind:     sasukeBlockVolley,
					ownerID:  p.OwnerID,
					gen:      p.SourceGeneration,
					template: p.SkillTemplate,
					beginMS:  p.Begin.AtMS,
				}] = struct{}{}
			}
			live[sasukeBlockKey{kind: sasukeBlockBullet, ownerID: p.OwnerID, id: p.ID}] = struct{}{}
		}
		for k := range t.blockedAttacks {
			if _, ok := live[k]; !ok {
				delete(t.blockedAttacks, k)
			}
		}
	}
	if t.ready != nil && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *SasukeBehavior) ignite(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, chain *sasukeChain, form bool, nowMS int64) {
	if !target.Alive {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	if chain == nil {
		chain = &sasukeChain{visited: make(map[arena.ActorGenKey]bool)}
		chain.end.Set(nowMS + 12000)
		a.RegisterDeadline(&chain.end)
	}
	if nowMS >= chain.end.AtMS || chain.visited[key] {
		return
	}
	chain.visited[key] = true
	tmpl, spread := 368102, 368103
	if form {
		tmpl, spread = 368311, 368312
	}
	removeBuffIDs(a, target, nowMS, 368102, 368103, 368311, 368312)
	dur := min64(4000, chain.end.AtMS-nowMS)
	applyBuffDur(a, self, target, tmpl, dur, nowMS)
	applyBuffDur(a, self, target, spread, dur, nowMS)
	if !target.HasBuff(tmpl, nowMS) {
		return
	}
	dot := &sasukeDot{
		targetID:         target.ID,
		targetGeneration: target.Generation,
		power:            power,
		generation:       gen,
		template:         tmpl,
		version:          target.BuffVersion(tmpl),
		chain:            chain,
		form:             form,
	}
	dot.end.Set(nowMS + dur)
	a.RegisterDeadline(&dot.end)
	if t.dots == nil {
		t.dots = make(map[arena.ActorGenKey]*sasukeDot)
	}
	t.dots[key] = dot
	t.dotHit(a, self, dot, nowMS)
	t.stepDot(a, self.ID, dot, 1, nowMS+1000)
	t.stepSpread(a, self.ID, dot, nowMS+250)
}

func (t *SasukeBehavior) dotTarget(a *arena.Arena, dot *sasukeDot, nowMS int64) *arena.TankActor {
	tgt, ok := a.Actor(dot.targetID)
	key := arena.ActorGenKey{ID: dot.targetID, Generation: dot.targetGeneration}
	if !ok || !tgt.Alive || tgt.Generation != dot.targetGeneration || nowMS >= dot.end.AtMS || t.dots[key] != dot || tgt.BuffVersion(dot.template) != dot.version {
		return nil
	}
	return tgt
}

func (t *SasukeBehavior) dotHit(a *arena.Arena, self *arena.TankActor, dot *sasukeDot, nowMS int64) {
	tgt := t.dotTarget(a, dot, nowMS)
	if tgt == nil {
		return
	}
	prevCtx := a.DamageContextID
	a.DamageContextID = a.NewObjectID(arena.ObjectTypeBullet)
	defer func() { a.DamageContextID = prevCtx }()
	_, _ = self.Damage(a, tgt, decMulStr(a.DecCtx, dot.power, "0.75"), arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Periodic: true,
	}, nowMS)
}

func (t *SasukeBehavior) stepDot(a *arena.Arena, ownerID int, dot *sasukeDot, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		t.dotHit(ar, cur, dot, dueMS)
		if idx < 3 && t.dotTarget(ar, dot, dueMS) != nil {
			t.stepDot(ar, ownerID, dot, idx+1, dueMS+1000)
		}
	})
}

func (t *SasukeBehavior) stepSpread(a *arena.Arena, ownerID int, dot *sasukeDot, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		tgt := t.dotTarget(ar, dot, dueMS)
		if tgt == nil {
			return
		}
		pos := tgt.PositionAt(dueMS)
		for _, en := range ar.ActorsInOrder() {
			if !en.Alive || en.Camp == cur.Camp || !en.IsAreaTargetable(ar, dueMS) || geometry.Dist(pos, en.PositionAt(dueMS)) > 144 {
				continue
			}
			if (en.IsNPC || en.NPCTemplateID != 0) && !dot.form {
				continue
			}
			t.ignite(ar, cur, en, dot.power, dot.generation, dot.chain, dot.form, dueMS)
		}
		if dueMS+900 < dot.end.AtMS {
			t.stepSpread(ar, ownerID, dot, dueMS+900)
		}
	})
}

func (t *SasukeBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, gen, skillID int, nowMS int64) {
	dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, skillID, nowMS)
	t.ignite(a, self, target, power, gen, nil, false, nowMS)
}

func (t *SasukeBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate == 368310 {
		t.ignite(a, self, target, proj.Power, proj.SourceGeneration, nil, true, nowMS)
	}
}

func (t *SasukeBehavior) stepDash(a *arena.Arena, ownerID int, cast *sasukeCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if cast.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			cast.hits[key] = true
			t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.06"), cast.power, cast.generation, 368201, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 368203)
			if tgt.HasBuff(368305, dueMS) {
				applyBuffIDs(ar, cur, tgt, dueMS, 368204)
			}
			_, _ = cur.RestoreHP(ar, cast.power, cur, dueMS)
			t.resource(ar, cur, 20, dueMS)
		}
		if cur.Motion == nil || dueMS >= min64(cast.end.AtMS, cur.Motion.End.AtMS) {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 368201)
		} else {
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, min64(cast.end.AtMS, cur.Motion.End.AtMS)))
		}
	})
}

func (t *SasukeBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := sasukeSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	skill := t.skill(self, slot, nowMS)
	if skill != 368320 && skill != 368410 && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && start == dest) || (skill == 368301 && self.MP < 100) {
		return false
	}
	if skill == 368320 && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 600) {
		return false
	}
	if skill == 368410 {
		cnt := t.counter
		if cnt == nil || !cnt.end.Active || cnt.end.AtMS <= nowMS {
			return false
		}
		tgt, okT := a.Actor(cnt.targetID)
		if !okT || !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || tgt.Generation != cnt.targetGeneration || !tgt.HasBuff(368405, nowMS) || tgt.BuffSource(368405) != self.ID || geometry.Dist(start, tgt.PositionAt(nowMS)) > 720 || (req.TargetID != 0 && req.TargetID != tgt.ID) || !a.TeamVisible(self, tgt, nowMS) {
			return false
		}
	}
	self.RemoveBuffByTemplate(a, 368403, nowMS)
	power := self.CombatStat(a, "iEgAtk", nowMS)
	if skill != 368320 && skill != 368410 {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000, 10: 8000}[slot]
		self.SetCooldown(slot, skill, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Power:         power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	ownerID := self.ID
	if skill == 368201 || skill == 368320 || skill == 368410 {
		var dur int64 = 50
		if skill == 368201 {
			dur = 100
		}
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		cast := &sasukeCast{slot: slot, skill: skill, dest: dest, power: power, generation: self.Generation}
		cast.end.Set(nowMS + dur)
		a.RegisterDeadline(&cast.end, &cast.previous)
		switch skill {
		case 368410:
			cast.targetID = t.counter.targetID
			cast.targetGeneration = t.counter.targetGeneration
			cast.vx = t.counter.vx
			cast.vy = t.counter.vy
			self.RemoveBuffByTemplate(a, 368404, nowMS)
			t.counter = nil
		case 368320:
			self.RemoveBuffByTemplate(a, 368304, nowMS)
		}
		t.ready = cast
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			cur.SyncSpeed(ar, dueMS)
			cStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, cStart, cast.dest, cast.targetID)
			switch cast.skill {
			case 368201:
				mDur := cur.SetMotion(ar, cStart, aimedPoint(cStart, cast.dest, 432, true), 960, 0, 3, dueMS)
				cur.ForcedUntil.Set(dueMS + mDur)
				cast.hits = make(map[arena.ActorGenKey]bool)
				cast.previous.Set(dueMS)
				cast.end.Set(dueMS + mDur)
				t.dash = cast
				applyBuffIDs(ar, cur, cur, dueMS, 368201)
				if cur.Motion != nil {
					emitMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
				}
				t.stepDash(ar, ownerID, cast, dueMS+min64(20, mDur))
			case 368320:
				id1 := ar.AddObject(368320, cur.Camp, cur.ID, intPoint(cast.dest))
				id2 := ar.AddObject(368323, cur.Camp, cur.ID, intPoint(cast.dest))
				ar.Queue(dueMS+500, func(a2 *arena.Arena, artMS int64) {
					a2.RemoveObject(id1, false)
					a3 := a2.AddObject(368321, cur.Camp, cur.ID, intPoint(cast.dest))
					a4 := a2.AddObject(368322, cur.Camp, cur.ID, intPoint(cast.dest))
					a2.Queue(artMS+1000, func(ax *arena.Arena, _ int64) { ax.RemoveObject(a3, false) })
					a2.Queue(artMS+300, func(ax *arena.Arena, _ int64) { ax.RemoveObject(a4, false) })
				})
				ar.Queue(dueMS+800, func(a2 *arena.Arena, hMS int64) {
					a2.RemoveObject(id2, false)
					c2, ok2 := a2.Actor(ownerID)
					if !ok2 {
						return
					}
					for _, tgt := range a2.ActorsInOrder() {
						if !tgt.Alive || tgt.Camp == c2.Camp || !tgt.IsAreaTargetable(a2, hMS) || geometry.Dist(cast.dest, tgt.PositionAt(hMS)) > 192 {
							continue
						}
						t.hit(a2, c2, tgt, decMulStr(a2.DecCtx, cast.power, "3.87"), cast.power, cast.generation, 368320, hMS)
					}
				})
			default:
				tgt, okT := ar.Actor(cast.targetID)
				if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
					return
				}
				tPos := tgt.PositionAt(dueMS)
				l := math.Hypot(cast.vx, cast.vy)
				bDest := cur.BlinkDestination(ar, cStart, geometry.Point{
					X: float64(pycompat.Round(tPos.X - 72*cast.vx/l)),
					Y: float64(pycompat.Round(tPos.Y - 72*cast.vy/l)),
				}, dueMS)
				cur.Position = bDest
				cur.Motion = nil
				cur.ForcedUntil.Set(dueMS)
				emitMoveScene(ar, cur, bDest, 0, 5)
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2"), cast.power, cast.generation, 368410, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 368412, 368415)
				applyBuffIDs(ar, cur, cur, dueMS, 368413)
				t.resource(ar, cur, 30, dueMS)
			}
		})
		emitSkillReadyScene(a, self, skill, start, dest, 0)
		self.SyncSpeed(a, nowMS)
		t.emitCD(a, self, slot, true, nowMS)
		return true
	}
	emitSkillScene(a, self, skill, start, dest, 0)
	if skill == 368401 {
		applyBuffIDs(a, self, self, nowMS, 368401, 368406)
	} else {
		t.resource(a, self, -100, nowMS)
		applyBuffIDs(a, self, self, nowMS, 368301, 368302, 368304)
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 192 {
				continue
			}
			t.hit(a, self, tgt, decMulStr(a.DecCtx, power, "2.46"), power, self.Generation, 368301, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 368305, 368306)
		}
		t.emitCD(a, self, 0, true, nowMS)
	}
	t.emitCD(a, self, slot, true, nowMS)
	return true
}
