package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	ironManSlots        = map[int]int{0: 363100, 1: 363201, 2: 363301, 10: 363401}
	ironManSlotOrder    = []int{0, 1, 2, 10}
	ironManChannelBuffs = []int{363301, 363303, 363304, 363302, 363308, 363309}
)

type ironManCast struct {
	slot       int
	generation int
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	began      arena.Deadline
	beamAim    arena.Deadline
	beamAngle  float64
	beamGoal   float64
	hasAngle   bool
}

// IronManBehavior ports server/domain/actions/ironman_actions.py (10000001).
type IronManBehavior struct {
	arena.BaseBehavior
	skills map[int]gamedata.Row
	beamDB gamedata.Row

	ready           *ironManCast
	channel         *ironManCast
	shieldEpoch     int
	cancelAvailable bool
}

func newIronManBehavior(cat *gamedata.Catalog) *IronManBehavior {
	skills := make(map[int]gamedata.Row, len(ironManSlots))
	for _, sid := range ironManSlots {
		skills[sid] = skillRow(cat, sid)
	}
	return &IronManBehavior{
		skills: skills,
		beamDB: buffRow(cat, 363301),
	}
}

func (im *IronManBehavior) HandlesSlot0Cast() bool {
	return true
}

func (im *IronManBehavior) IsReady() bool {
	return im.ready != nil
}

// IsChanneling reports whether IronMan is actively channeling Space (363301).
func (im *IronManBehavior) IsChanneling() bool {
	return im.channel != nil
}

func (im *IronManBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range ironManSlotOrder {
		skillID := ironManSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (im *IronManBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := ironManSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 2 && im.cancelAvailable {
		skill = 363601
		end = 0
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

// CooldownPacket returns the active cooldown packet for slot, overriding slot 2 with 363601 (end=0)
// while Space beam cancel is available.
func (im *IronManBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := ironManSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && im.cancelAvailable {
		skillID = 363601
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

// ShiftDeadlines shifts active channel timestamps when Arena.ShiftAll runs on pause/resume.
func (im *IronManBehavior) ShiftDeadlines(deltaMS int64) {
	if im.channel != nil {
		im.channel.began.Shift(deltaMS)
		im.channel.beamAim.Shift(deltaMS)
	}
}

func (im *IronManBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	im.shieldEpoch++
	im.syncCooldownSlots(self)
	amount := decMulStr(a.DecCtx, self.MaxHP, "0.3")
	self.AddBuffShield(a, 363102, amount, self, 0, false, nowMS)
}

func (im *IronManBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return im.ready != nil || im.channel != nil
}

func (im *IronManBehavior) SpeedOverride(_ *arena.Arena, _ *arena.TankActor, _ int64) (float64, bool) {
	if im.channel != nil {
		return 0, true
	}
	return 0, false
}

func (im *IronManBehavior) OnShieldBreak(a *arena.Arena, self *arena.TankActor, shieldID string, nowMS int64) {
	if shieldID != "363102" {
		return
	}
	im.shieldEpoch++
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 363104, SourceID: self.ID}, nowMS)
	if self.Alive {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 363103, SourceID: self.ID}, nowMS)
		gen := self.Generation
		epoch := im.shieldEpoch
		id := self.ID
		a.Queue(nowMS+15000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(id)
			if !ok || !cur.Alive || cur.Generation != gen || im.shieldEpoch != epoch {
				return
			}
			im.OnSpawn(ar, cur, dueMS)
		})
	}
	for _, target := range a.ActorsInOrder() {
		if target.Alive && target.Camp != self.Camp && target.IsAreaTargetable(a, nowMS) &&
			geometry.Dist(self.PositionAt(nowMS), target.PositionAt(nowMS)) <= 300.0 {
			raw := decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "2.36")
			_, _ = self.Damage(a, target, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		}
	}
}

func (im *IronManBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	im.interrupt(a, self, nowMS, true)
}

func (im *IronManBehavior) interrupt(a *arena.Arena, self *arena.TankActor, nowMS int64, emitFinalCD bool) {
	if im.ready != nil {
		slot := im.ready.slot
		im.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(ironManSlots[slot])))
	}
	if im.channel != nil {
		im.channel = nil
		im.cancelAvailable = false
		for _, tmpl := range append(append([]int(nil), ironManChannelBuffs...), 363601) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
		im.emitCD(a, self, 2, true)
		if emitFinalCD {
			im.emitCD(a, self, 2, false)
		}
	}
}

func (im *IronManBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	im.ready = nil
	im.channel = nil
	im.cancelAvailable = false
	im.shieldEpoch++
}

func (im *IronManBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 363401 {
		return
	}
	if target.HasBuff(363206, nowMS) {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 363203, SourceID: self.ID}, nowMS)
	}
	target.ApplyBuff(a, arena.BuffSpec{TemplateID: 363402, SourceID: self.ID}, nowMS)
	target.ApplyBuff(a, arena.BuffSpec{TemplateID: 363403, SourceID: self.ID}, nowMS)
}

func (im *IronManBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID != protocol.MsgCBattleAim {
		return false
	}
	if len(payload) == 8 && im.channel != nil && self.Alive {
		in, err := arena.DecodeAimInput(payload)
		if err == nil && in.SceneID == a.SceneID {
			cur := self.PositionAt(nowMS)
			pt := geometry.Point{X: float64(in.X), Y: float64(in.Y)}
			if pt != cur {
				im.channel.dest = pt
			}
		}
	}
	return true
}

func (im *IronManBehavior) botBeamDest(self *arena.TankActor, nowMS int64) geometry.Point {
	c := im.channel
	start := self.PositionAt(nowMS)
	if !c.hasAngle {
		c.beamAngle = math.Atan2(c.dest.Y-start.Y, c.dest.X-start.X)
		c.beamGoal = c.beamAngle
		c.hasAngle = true
	}
	delta := math.Mod(c.beamGoal-c.beamAngle+math.Pi, 2*math.Pi)
	if delta < 0 {
		delta += 2 * math.Pi
	}
	delta -= math.Pi
	degPerSec := float64(rowInt(im.beamDB, "fEffectValB", 30))
	speedRad := degPerSec * math.Pi / 180.0
	refMS := c.began.AtMS
	if c.beamAim.Active {
		refMS = c.beamAim.AtMS
	}
	step := speedRad * float64(max64(0, nowMS-refMS)) / 1000.0
	if delta > step {
		delta = step
	} else if delta < -step {
		delta = -step
	}
	c.beamAngle += delta
	c.beamAim.Set(nowMS)
	return roundPoint(geometry.Point{
		X: start.X + 2000.0*math.Cos(c.beamAngle),
		Y: start.Y + 2000.0*math.Sin(c.beamAngle),
	})
}

// AimBotChannel updates the bot's beam target angle and emits MsgSBattleBeamAim (1603).
func (im *IronManBehavior) AimBotChannel(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, nowMS int64) {
	if im.channel == nil {
		return
	}
	_ = im.botBeamDest(self, nowMS)
	start := self.PositionAt(nowMS)
	im.channel.beamGoal = math.Atan2(float64(dest.Y)-start.Y, float64(dest.X)-start.X)
	a.EmitPacket(arena.EncodeBeamAim(uint32(self.ID), int16(dest.X), int16(dest.Y)))
}

func (im *IronManBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot == 2 && im.channel != nil && im.cancelAvailable && self.Alive {
		// executeCast emits CooldownPacket (S1572) when Cast emits packets; suppress duplicate final S1572.
		im.interrupt(a, self, nowMS, a.ActiveCaster != self)
		return true
	}
	skillID, ok := ironManSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return true
	}
	dest := ptFromInt(req.Dest)
	start := ptFromInt(req.Start)
	if !a.Map.Inside(dest) || (start == dest && req.Slot != 1) {
		return true
	}
	row := im.skills[skillID]
	if req.Slot == 1 && geometry.Dist(start, dest) > float64(rowInt(row, "iRange", 600)) {
		return true
	}
	var cdMS int64
	if req.Slot == 0 {
		cdMS = self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0)
	} else {
		defaultCD := int64(8000)
		switch req.Slot {
		case 2:
			defaultCD = 20000
		case 10:
			defaultCD = 6000
		}
		cdMS = self.SkillCooldown(a, rowInt64(row, "iCoolTime", defaultCD), req.Slot)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)
	power := self.CombatStat(a, "iAttack", nowMS)

	if req.Slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 363100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Start:         &start,
			Raw:           power,
		}, nowMS)
		if a.ActiveCaster != self {
			im.emitCD(a, self, 0, false)
		}
		return true
	}

	prevMotion := self.Motion
	body := self.PrepareDisplacement(a, nowMS, false, false)
	if prevMotion != nil && self.Motion == nil {
		self.Position = body
	} else {
		self.Position = req.Start
	}
	self.Motion = nil
	cast := &ironManCast{
		slot:       req.Slot,
		generation: self.Generation,
		start:      start,
		dest:       dest,
		power:      power,
	}
	im.ready = cast
	defaultReady := int64(100)
	if req.Slot == 2 {
		defaultReady = 50
	}
	readyTime := rowInt64(row, "iReadyTime", defaultReady)
	actorID := self.ID
	a.Queue(nowMS+readyTime, func(ar *arena.Arena, dueMS int64) {
		cur, exists := ar.Actor(actorID)
		if !exists || !cur.Alive || im.ready != cast || cur.Generation != cast.generation {
			return
		}
		im.onPrepared(ar, cur, cast, dueMS)
	})
	startInt := intPoint(start)
	destInt := intPoint(dest)
	su := a.QueueSceneUpdate()
	su.Moves = append(su.Moves, arena.MoveEvent{
		Owner: uint32(self.ID), X: int16(startInt.X), Y: int16(startInt.Y), Speed: 0, Direction: 8, Kind: 5,
	})
	su.Skills = append(su.Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: uint32(skillID),
		SX: int16(startInt.X), SY: int16(startInt.Y), DX: int16(destInt.X), DY: int16(destInt.Y), Ready: 1,
	})
	if a.ActiveCaster != self {
		im.emitCD(a, self, req.Slot, false)
	}
	return true
}

func (im *IronManBehavior) onPrepared(a *arena.Arena, self *arena.TankActor, cast *ironManCast, nowMS int64) {
	im.ready = nil
	skillID := ironManSlots[cast.slot]
	startInt := intPoint(cast.start)
	destInt := intPoint(cast.dest)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: uint32(skillID),
		SX: int16(startInt.X), SY: int16(startInt.Y), DX: int16(destInt.X), DY: int16(destInt.Y),
	})
	actorID := self.ID

	switch cast.slot {
	case 1:
		obj1 := a.AddObject(363201, self.Camp, self.ID, destInt)
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(obj1, true)
			obj2 := ar.AddObject(363204, self.Camp, actorID, destInt)
			for off := int64(500); off <= 3000; off += 500 {
				ar.Queue(dueMS+off, func(ar2 *arena.Arena, tickMS int64) {
					owner, ok := ar2.Actor(actorID)
					if !ok {
						return
					}
					dmg := decMulStr(ar2.DecCtx, cast.power, "0.75")
					for _, target := range ar2.ActorsInOrder() {
						if !target.Alive || target.Camp == owner.Camp || !target.IsAreaTargetable(ar2, tickMS) {
							continue
						}
						if geometry.Dist(cast.dest, target.PositionAt(tickMS)) > 144.0 {
							continue
						}
						_, _ = owner.Damage(ar2, target, dmg, arena.DamageOptions{School: combatmath.SchoolPhysical}, tickMS)
						if target.HasBuff(363402, tickMS) {
							target.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 363203, SourceID: owner.ID}, tickMS)
						}
						target.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 363206, SourceID: owner.ID}, tickMS)
					}
				})
			}
			ar.Queue(dueMS+3000, func(ar2 *arena.Arena, _ int64) {
				ar2.RemoveObject(obj2, true)
			})
		})

	case 10:
		self.Shoot(a, cast.dest, arena.ShootOptions{
			SkillTemplate: 363401,
			School:        combatmath.SchoolPhysical,
			Start:         &cast.start,
			Raw:           decMulStr(a.DecCtx, cast.power, "2.67"),
		}, nowMS)

	case 2:
		im.channel = cast
		cast.began.Set(nowMS)
		if !self.Human {
			_ = im.botBeamDest(self, nowMS)
			a.EmitPacket(arena.EncodeBeamAim(uint32(self.ID), int16(cast.dest.X), int16(cast.dest.Y)))
		}
		im.shieldEpoch++
		self.RemoveBuffByTemplate(a, 363103, nowMS)
		self.AddBuffShield(a, 363102, decMulStr(a.DecCtx, self.MaxHP, "0.3"), self, 0, false, nowMS)
		for _, buffID := range ironManChannelBuffs {
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: buffID, SourceID: self.ID}, nowMS)
		}
		for off := int64(200); off <= 4000; off += 200 {
			a.Queue(nowMS+off, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(actorID)
				if !ok || !cur.Alive || im.channel != cast {
					return
				}
				start := cur.PositionAt(dueMS)
				dest := cast.dest
				if !cur.Human {
					dest = im.botBeamDest(cur, dueMS)
				}
				if dest == start {
					return
				}
				bStartInt := intPoint(start)
				bDestInt := intPoint(dest)
				ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
					Owner: uint32(cur.ID), SkillID: 363501,
					SX: int16(bStartInt.X), SY: int16(bStartInt.Y), DX: int16(bDestInt.X), DY: int16(bDestInt.Y),
				})
				dmg := decMulStr(ar.DecCtx, cast.power, "1.25")
				ls := pycompat.MustDecimal("0.25")
				for _, target := range ar.ActorsInOrder() {
					if !target.Alive || target.Camp == cur.Camp || !target.IsAreaTargetable(ar, dueMS) {
						continue
					}
					if stripHitCircleDistance(target.PositionAt(dueMS), start, dest, 600.0, 24.0) <= geometry.TankContactRadius {
						_, _ = cur.Damage(ar, target, dmg, arena.DamageOptions{
							School:    combatmath.SchoolPhysical,
							Lifesteal: ls,
						}, dueMS)
					}
				}
			})
		}
		a.Queue(nowMS+1000, func(ar *arena.Arena, _ int64) {
			cur, ok := ar.Actor(actorID)
			if !ok || !cur.Alive || im.channel != cast {
				return
			}
			im.cancelAvailable = true
			im.emitCD(ar, cur, 2, true)
			im.emitCD(ar, cur, 2, false)
		})
		a.Queue(nowMS+4000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if !ok || !cur.Alive || im.channel != cast {
				return
			}
			im.Interrupt(ar, cur, "channel_end", dueMS)
		})
	}
}
