package tanks

import (
	"encoding/binary"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var kakashiSlots = map[int]int{0: 330100, 1: 330201, 2: 330301, 10: 330401}

type kakashiReadyState struct {
	slot       int
	skill      int
	dest       geometry.Point
	pos        geometry.Point
	power      *apd.Decimal
	generation int
}

type kakashiDashState struct {
	start      geometry.Point
	previous   arena.Deadline
	generation int
	power      *apd.Decimal
}

type kakashiKamuiState struct {
	pos        geometry.Point
	power      *apd.Decimal
	generation int
	begin      arena.Deadline
	end        arena.Deadline
	objects    []uint32
}

type kakashiBorrowSession struct {
	serial        int
	tankID        int
	generation    int
	baseSkill     int
	used          bool
	scatterCount  int
	enhancedCount int
	pen           *apd.Decimal
	comboUntil    arena.Deadline
	donor         arena.TankBehavior
}

// KakashiBehavior ports server/domain/actions/kakashi_actions.py + kakashi_borrowing.py (10000055).
type KakashiBehavior struct {
	arena.BaseBehavior
	cat *gamedata.Catalog

	ready          *kakashiReadyState
	dash           *kakashiDashState
	vanish         *kakashiReadyState
	kamui          *kakashiKamuiState
	passiveReadyAt arena.Deadline

	borrowedSerial   int
	activeBorrow     *kakashiBorrowSession
	sessions         []*kakashiBorrowSession
	borrowBuffOwners map[int]int
	borrowPen        *apd.Decimal
}

func newKakashiBehavior(cat *gamedata.Catalog) *KakashiBehavior {
	return &KakashiBehavior{cat: cat}
}

func (k *KakashiBehavior) HandlesSlot0Cast() bool {
	return true
}

func (k *KakashiBehavior) IsReady() bool {
	return k.ready != nil
}

func (k *KakashiBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range kakashiSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// BorrowedKitTankID reports the active borrowed donor tank ID if Kakashi currently holds a copied E.
func (k *KakashiBehavior) BorrowedKitTankID(_ int64) (int, bool) {
	if k.activeBorrow == nil {
		return 0, false
	}
	return k.activeBorrow.tankID, true
}

// WaterWallRects delegates temporary water walls if Kakashi has a borrowed ThuyTinh E active.
func (k *KakashiBehavior) WaterWallRects(nowMS int64) []geometry.Rect {
	var rects []geometry.Rect
	for _, s := range k.sessions {
		if !s.used {
			continue
		}
		if wp, ok := s.donor.(arena.WaterWallProvider); ok {
			rects = append(rects, wp.WaterWallRects(nowMS)...)
		}
	}
	return rects
}

// AbsorbProjectile delegates projectile absorption to any active borrowed Aquaman/Tsubasa E.
func (k *KakashiBehavior) AbsorbProjectile(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	for i := len(k.sessions) - 1; i >= 0; i-- {
		s := k.sessions[i]
		if !s.used || s.generation != self.Generation {
			continue
		}
		if ab, ok := s.donor.(arena.ProjectileAbsorber); ok {
			snap := k.beginDonorRun(a, self, s, false, nowMS)
			absorbed := ab.AbsorbProjectile(a, self, proj, start, end, prevMS, nowMS)
			k.endDonorRun(a, self, s, snap, false, nowMS)
			if absorbed {
				if k.activeBorrow != nil && k.activeBorrow.used {
					k.borrowFinished(a, self, k.activeBorrow, nowMS)
				}
				return true
			}
		}
	}
	return false
}

// OnTargetCleanse forwards target cleanse notifications to any borrowed donor behaviors (e.g. Naruto eHits).
func (k *KakashiBehavior) OnTargetCleanse(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, nowMS int64) {
	for _, s := range k.sessions {
		if s.donor != nil {
			if obs, ok := s.donor.(arena.CleanseTargetObserver); ok {
				obs.OnTargetCleanse(a, self, target, nowMS)
			}
		}
	}
}

func (k *KakashiBehavior) donorSlotSkill(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, slot int, nowMS int64) int {
	if sess == nil {
		return 0
	}
	if slot == 0 && (sess.tankID == 10000051 || sess.tankID == 10000077) {
		return 330100
	}
	if pkt := sess.donor.CooldownPacket(a, self, slot, nowMS); pkt != nil && len(pkt.Payload) >= 4 {
		return int(binary.LittleEndian.Uint32(pkt.Payload[0:4]))
	}
	if k.cat != nil {
		field := map[int]string{0: "nBullet", 1: "nSkill1", 2: "nSkill2", 10: "nSkill4"}[slot]
		if field != "" {
			if row, err := k.cat.TableRowRef("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(sess.tankID)}); err == nil {
				if sid := rowInt(row, field, 0); sid > 0 {
					return sid
				}
			}
		}
	}
	return 0
}

func (k *KakashiBehavior) slotCooldownSpec(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) (int, int8, int64) {
	if slot == 1 && k.activeBorrow != nil {
		if sid := k.donorSlotSkill(a, self, k.activeBorrow, 1, nowMS); sid > 0 {
			end := self.CooldownEnd(1)
			if !k.activeBorrow.used {
				end = 0
			}
			return sid, -1, end
		}
	}
	if slot == 0 {
		if bs := k.borrowedBasicSession(self, nowMS); bs != nil {
			if sid := k.donorSlotSkill(a, self, bs, 0, nowMS); sid > 0 {
				return sid, -1, self.CooldownEnd(0)
			}
		}
	}
	skill := kakashiSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 0 && self.HasBuff(330111, nowMS) {
		skill = 330141
	} else if slot == 2 && k.kamui != nil {
		skill = 330311
		end = k.kamui.begin.AtMS + 1000
	}
	return skill, -1, end
}

// CooldownPacket returns the active or borrowed cooldown packet matching kakashi_borrowing.py::borrowed_slot.
func (k *KakashiBehavior) CooldownPacket(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, count, end := k.slotCooldownSpec(a, self, slot, nowMS)
	if skill == 0 {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), count, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (k *KakashiBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill, count, end := k.slotCooldownSpec(a, self, slot, a.Clock.NowMillis())
	emitCooldownSlot(a, self, skill, slot, count, end, 0, changed)
}

// ShiftDeadlines forwards pause/resume deadline shifts to any active or used borrowed donor behaviors.
func (k *KakashiBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if k.activeBorrow != nil {
		k.activeBorrow.comboUntil.Shift(deltaMS)
		if sh, ok := k.activeBorrow.donor.(arena.DeadlineShifter); ok {
			sh.ShiftDeadlines(deltaMS)
		}
	}
	for _, s := range k.sessions {
		s.comboUntil.Shift(deltaMS)
		if s.used {
			if sh, ok := s.donor.(arena.DeadlineShifter); ok {
				sh.ShiftDeadlines(deltaMS)
			}
		}
	}
}

// HandleInput forwards Tsubasa reflect/steer packets (C510/C514) to borrowed Tsubasa sessions.
func (k *KakashiBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == 510 || msgID == 514 {
		for _, s := range k.sessions {
			if s.used && s.tankID == 10000111 {
				snap := k.beginDonorRun(a, self, s, msgID == 510, nowMS)
				handled := s.donor.HandleInput(a, self, msgID, payload, nowMS)
				k.endDonorRun(a, self, s, snap, msgID == 510, nowMS)
				if handled {
					if k.activeBorrow != nil && k.activeBorrow.used {
						k.borrowFinished(a, self, k.activeBorrow, nowMS)
					}
					return true
				}
			}
		}
	}
	return false
}

func (k *KakashiBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	k.passiveReadyAt.Clear()
	a.RegisterDeadline(&k.passiveReadyAt)
	k.syncCooldownSlots(self)
	self.MP = 150
	self.MaxMP = 150
	k.ready = nil
	k.dash = nil
	k.vanish = nil
	k.kamui = nil
	k.activeBorrow = nil
	k.sessions = nil
	k.borrowBuffOwners = make(map[int]int)
	k.borrowPen = nil
	self.AddMP(a, 0, true)
	for _, tmpl := range []int{330101, 330102, 330103} {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
	}
	for _, s := range []int{0, 1, 2, 10} {
		k.emitCD(a, self, s, true)
	}
	id, gen := self.ID, self.Generation
	var regenFn func(*arena.Arena, int64)
	regenFn = func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		ar.Queue(dueMS+1000, regenFn)
		cur.AddMP(ar, 5, false)
	}
	a.Queue(nowMS+1000, regenFn)
}

func (k *KakashiBehavior) AttrBonus(_ *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 34 {
		if k.borrowPen != nil {
			return k.borrowPen
		}
		if self.HasBuff(305201, nowMS) {
			return pycompat.MustDecimal("0.25")
		}
	}
	return nil
}

func (k *KakashiBehavior) DamageBonus(a *arena.Arena, self, _ *arena.TankActor, _ arena.DamageOptions, nowMS int64) *apd.Decimal {
	if b, ok := self.BuffByTemplate(330122, nowMS); ok && b.Stacks > 0 {
		bonus := decMul(a.DecCtx, pycompat.MustDecimal("0.1"), pycompat.DecimalFromInt(int64(b.Stacks)))
		return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), bonus)
	}
	return pycompat.DecimalFromInt(1)
}

func (k *KakashiBehavior) OnDamageDealt(a *arena.Arena, self, target *arena.TankActor, out arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if a.Finished() || opts.SkipPassive || opts.Basic || opts.Reflected || target.IsNPC || target.IsSummon || target.Camp == self.Camp {
		return
	}
	if !self.Alive || (opts.HasSourceGen && opts.SourceGeneration != self.Generation) {
		return
	}
	if out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		self.AddMP(a, 10, false)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 330122, SourceID: self.ID}, nowMS)
	}
}

func (k *KakashiBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 330111, SourceID: self.ID}, nowMS)
	k.emitCD(a, self, 0, true)
}

func (k *KakashiBehavior) activeSessions(self *arena.TankActor) []*kakashiBorrowSession {
	if self == nil {
		return nil
	}
	var active []*kakashiBorrowSession
	for _, s := range k.sessions {
		if s != nil && s.used && s.generation == self.Generation {
			active = append(active, s)
		}
	}
	return active
}

func (k *KakashiBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	if k.vanish != nil {
		return true
	}
	if self.HasBuff(330131, nowMS) {
		types := self.BuffTypes(a, nowMS)
		if _, revealed := types[32]; !revealed {
			return true
		}
	}
	for _, s := range k.sessions {
		if s.used && s.donor.IsUntargetable(a, self, nowMS) {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) IsAreaTargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	if k.vanish != nil {
		return false
	}
	for _, s := range k.sessions {
		if s.used && !s.donor.IsAreaTargetable(a, self, nowMS) {
			return false
		}
	}
	return true
}

func (k *KakashiBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	if k.vanish != nil {
		return true
	}
	for _, s := range k.sessions {
		if s.used && s.donor.CCImmune(a, self, slow, nowMS) {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	if k.vanish != nil {
		return true
	}
	for _, s := range k.sessions {
		if s.used && s.donor.DamageImmune(a, self, src, opts, nowMS) {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if k.ready != nil || k.dash != nil || k.vanish != nil {
		return true
	}
	for _, s := range k.sessions {
		if s.used && s.donor.Blocked(a, self, action, nowMS) {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if k.ready != nil || k.dash != nil || k.vanish != nil {
		return 0, true
	}
	var best float64
	overridden := false
	for _, s := range k.sessions {
		if !s.used {
			continue
		}
		if so, ok := s.donor.(interface {
			SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
		}); ok {
			if v, ov := so.SpeedOverride(a, self, nowMS); ov && (!overridden || v < best) {
				best = v
				overridden = true
			}
		}
	}
	return best, overridden
}

func (k *KakashiBehavior) Speed(a *arena.Arena, self *arena.TankActor, base float64, nowMS int64) float64 {
	if k.ready != nil || k.dash != nil || k.vanish != nil {
		return 0
	}
	spd := base
	for _, s := range k.sessions {
		if !s.used {
			continue
		}
		if v := s.donor.Speed(a, self, spd, nowMS); v < spd {
			spd = v
		}
	}
	return spd
}

func (k *KakashiBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	for _, s := range k.sessions {
		if !s.used {
			continue
		}
		if ruleForDonor(s.tankID).RejectBuffFalse {
			continue
		}
		if s.donor.RejectBuff(a, self, spec, nowMS) {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 330111 {
		k.emitCD(a, self, 0, true)
	}
	if buff != nil && k.borrowBuffOwners != nil {
		if serial, ok := k.borrowBuffOwners[buff.TemplateID]; ok {
			delete(k.borrowBuffOwners, buff.TemplateID)
			for _, s := range k.sessions {
				if s.serial == serial && s.used {
					snap := k.beginDonorRun(a, self, s, false, nowMS)
					s.donor.RemoveBuff(a, self, buff, nowMS)
					k.endDonorRun(a, self, s, snap, false, nowMS)
					if k.activeBorrow != nil && k.activeBorrow.used {
						k.borrowFinished(a, self, k.activeBorrow, nowMS)
					}
					return
				}
			}
			return
		}
	}
	for _, s := range k.sessions {
		if s.used {
			s.donor.RemoveBuff(a, self, buff, nowMS)
		}
	}
}

func (k *KakashiBehavior) substitute(a *arena.Arena, self *arena.TankActor, lethal bool, nowMS int64) {
	if lethal {
		k.passiveReadyAt.Set(nowMS + 30000)
		self.Cleanse(a, nowMS)
	}
	pos := self.PositionAt(nowMS)
	posInt := intPoint(pos)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: 330101,
		SX: int16(posInt.X), SY: int16(posInt.Y), DX: int16(posInt.X), DY: int16(posInt.Y),
	})
	for _, tmpl := range []int{330131, 330132, 330133, 330135} {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
	}
	woodStats := make(gamedata.Row, len(self.Stats)+4)
	for key, val := range self.Stats {
		woodStats[key] = val
	}
	for _, key := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
		woodStats[key] = pycompat.FormatString(self.CombatStat(a, key, nowMS))
	}
	woodStats["iHp"] = pycompat.FormatString(self.MaxHP)
	wood, err := a.SpawnSummon(self, arena.SummonConfig{
		TankID:     self.TankID,
		Level:      self.TankLevel,
		Camp:       self.Camp,
		Position:   posInt,
		DurationMS: 2500,
		Behavior:   &KakashiWoodBehavior{stats: woodStats, hpDec: cloneDec(self.MaxHP)},
		Name:       self.Name,
	}, nowMS)
	if err == nil && wood != nil {
		wood.MaxHP = cloneDec(self.MaxHP)
		wood.HP = cloneDec(self.MaxHP)
	}
}

func (k *KakashiBehavior) PreventLethalHit(a *arena.Arena, self *arena.TankActor, _ combatmath.HitResult, _ *arena.TankActor, _ arena.DamageOptions, nowMS int64) (*apd.Decimal, bool) {
	if !self.Alive || (k.passiveReadyAt.Active && nowMS < k.passiveReadyAt.AtMS) {
		return nil, false
	}
	k.substitute(a, self, true, nowMS)
	return pycompat.DecimalFromInt(1), true
}

func (k *KakashiBehavior) OnDamage(a *arena.Arena, self *arena.TankActor, src *arena.TankActor, out arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && ruleForDonor(s.tankID).AllowOnDamage {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnDamage(a, self, src, out, opts, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
}

func (k *KakashiBehavior) OnSkillDamage(a *arena.Arena, self *arena.TankActor, src *arena.TankActor, out arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && ruleForDonor(s.tankID).AllowOnSkillDamage {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnSkillDamage(a, self, src, out, opts, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
	if self.Alive && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.HasBuff(330403, nowMS) {
		self.RemoveBuffByTemplate(a, 330403, nowMS)
		k.substitute(a, self, false, nowMS)
	}
}

func (k *KakashiBehavior) OnControl(a *arena.Arena, self, src *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && !ruleForDonor(s.tankID).SuppressOnControl {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnControl(a, self, src, buff, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
	if buff != nil && buff.TemplateID != 330304 && (buff.EffectType == 30 || buff.EffectType == 35 || buff.EffectType == 66) {
		k.Interrupt(a, self, "cc", nowMS)
	}
}

func (k *KakashiBehavior) endKamui(a *arena.Arena, self *arena.TankActor, explode bool, nowMS int64) {
	cast := k.kamui
	k.kamui = nil
	if cast == nil {
		return
	}
	blast := explode && self.Alive && self.Generation == cast.generation
	for i, objID := range cast.objects {
		a.RemoveObject(objID, blast && i == 0)
	}
	for _, tgt := range a.ActorsInOrder() {
		for _, tmpl := range []int{330304, 330305} {
			if tgt.BuffSource(tmpl) == self.ID {
				tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
	}
	for _, tmpl := range []int{330307, 330308, 330310} {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	k.emitCD(a, self, 2, true)
	if blast {
		raw := decMulStr(a.DecCtx, cast.power, "3.39")
		for _, tgt := range a.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != self.Camp && tgt.IsAreaTargetable(a, nowMS) && geometry.Dist(cast.pos, tgt.PositionAt(nowMS)) <= 192.0 {
				_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
			}
		}
	}
}

func (k *KakashiBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, reason string, nowMS int64) {
	if k.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(k.ready.skill)))
		k.ready = nil
	}
	if k.dash != nil {
		origin := k.dash.start
		if self.Motion != nil {
			origin = self.Motion.Start
		}
		self.Position = self.MoveDestination(a, origin, self.PositionAt(nowMS), nowMS)
		self.Motion = nil
		k.dash = nil
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(self.Position.X), int16(self.Position.Y)))
		self.RemoveBuffByTemplate(a, 330402, nowMS)
		self.RemoveBuffByTemplate(a, 50353, nowMS)
	}
	if !self.Alive {
		k.vanish = nil
		if k.kamui != nil {
			k.endKamui(a, self, false, nowMS)
		}
	}
	for _, s := range k.sessions {
		if s.used {
			s.donor.Interrupt(a, self, reason, nowMS)
		}
	}
	self.SyncSpeed(a, nowMS)
}

func (k *KakashiBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	k.activeBorrow = nil
	k.borrowBuffOwners = make(map[int]int)
	for _, s := range k.sessions {
		if s.used {
			s.donor.OnDeath(a, self, killer, nowMS)
		}
	}
}

func (k *KakashiBehavior) sessionHasLiveBuff(self *arena.TankActor, sess *kakashiBorrowSession, nowMS int64) bool {
	for tmpl, serial := range k.borrowBuffOwners {
		if serial == sess.serial && self.HasBuff(tmpl, nowMS) {
			return true
		}
	}
	return k.borrowedBasicActive(self, sess, nowMS)
}

func (k *KakashiBehavior) sessionHasLiveSummon(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession) bool {
	if sess.tankID != 10000060 {
		return false
	}
	for _, act := range a.ActorsInOrder() {
		if act.Alive && act.IsSummon && act.OwnerID == self.ID {
			return true
		}
	}
	return false
}

func (k *KakashiBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && s.generation == self.Generation {
			snap := k.beginDonorRun(a, self, s, false, nowMS)
			s.donor.Update(a, self, nowMS)
			k.endDonorRun(a, self, s, snap, false, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
	// Prune expired borrow sessions (kakashi_borrowing.py:240-250).
	if len(k.sessions) > 0 {
		kept := k.sessions[:0]
		keptSerials := make(map[int]bool, len(k.sessions))
		for _, s := range k.sessions {
			keep := s == k.activeBorrow ||
				isDonorPending(a, self, s, nowMS) ||
				k.sessionHasLiveBuff(self, s, nowMS) ||
				k.sessionHasLiveSummon(a, self, s) ||
				(s.comboUntil.Active && s.comboUntil.AtMS > nowMS)
			if keep {
				kept = append(kept, s)
				keptSerials[s.serial] = true
			}
		}
		k.sessions = kept
		for tmpl, serial := range k.borrowBuffOwners {
			if !keptSerials[serial] {
				delete(k.borrowBuffOwners, tmpl)
			}
		}
	}
}

func (k *KakashiBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 330100 {
		return false
	}
	for _, s := range k.sessions {
		if s.used && s.generation == self.Generation {
			snap := k.beginDonorRun(a, self, s, false, nowMS)
			handled := s.donor.HandleFlight(a, self, proj, nowMS)
			k.endDonorRun(a, self, s, snap, false, nowMS)
			if handled {
				return true
			}
		}
	}
	return false
}

func (k *KakashiBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, out arena.HitOutcome, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && !ruleForDonor(s.tankID).SuppressOnBulletHit {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnBulletHit(a, self, target, proj, out, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
}

func (k *KakashiBehavior) OnDashHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, out arena.HitOutcome, nowMS int64) {
	for _, s := range k.sessions {
		if s.used {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnDashHit(a, self, target, proj, out, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
}

func (k *KakashiBehavior) OnTargetDeath(a *arena.Arena, self, victim *arena.TankActor, nowMS int64) {
	for _, s := range k.sessions {
		if s.used && ruleForDonor(s.tankID).AllowOnTargetDeath {
			snap := k.beginDonorRun(a, self, s, true, nowMS)
			s.donor.OnTargetDeath(a, self, victim, nowMS)
			k.endDonorRun(a, self, s, snap, true, nowMS)
		}
	}
	if k.activeBorrow != nil && k.activeBorrow.used {
		k.borrowFinished(a, self, k.activeBorrow, nowMS)
	}
}

func (k *KakashiBehavior) breakBorrowedStealth(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, tmpl := range []int{330131, 322201, 305202, 390201} {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
}

func (k *KakashiBehavior) borrowedBasicSession(self *arena.TankActor, nowMS int64) *kakashiBorrowSession {
	for i := len(k.sessions) - 1; i >= 0; i-- {
		s := k.sessions[i]
		if !s.used || s.generation != self.Generation {
			continue
		}
		if k.borrowedBasicActive(self, s, nowMS) {
			return s
		}
	}
	return nil
}

func (k *KakashiBehavior) borrowFinished(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, nowMS int64) {
	if sess == nil || k.activeBorrow != sess || !sess.used {
		return
	}
	skill := k.donorSlotSkill(a, self, sess, 1, nowMS)
	if skill == sess.baseSkill && !isDonorPending(a, self, sess, nowMS) {
		k.activeBorrow = nil
		k.emitCD(a, self, 1, true)
	}
}

func (k *KakashiBehavior) castBorrowed(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if k.ready != nil || k.dash != nil || k.vanish != nil || self.SkillSealed(a, 1, nowMS) {
		return true
	}
	for _, s := range k.sessions {
		if s != k.activeBorrow && s.used && s.donor.Blocked(a, self, "attack", nowMS) {
			return true
		}
	}
	if k.activeBorrow == nil && self.Blocked(a, "attack", nowMS) {
		return true
	}
	start := ptFromInt(req.Start)
	if k.activeBorrow == nil {
		if nowMS < self.CooldownEnd(1) || self.MP < 10 {
			return true
		}
		target, ok := a.Actor(req.TargetID)
		if !ok || !target.Alive || target.IsUntargetable(a, nowMS) || target.IsNPC || target.IsSummon || target.TankID == 10000055 || geometry.Dist(start, target.PositionAt(nowMS)) > 960.0 {
			return true
		}
		if target.Camp != self.Camp && !a.TeamVisible(self, target, nowMS) {
			return true
		}
		donor := NewBehavior(target.TankID, k.cat)
		if _, isBase := donor.(*arena.BaseBehavior); isBase {
			return true
		}
		k.borrowedSerial++
		if bb, okB := donor.(arena.BorrowableBehavior); okB {
			bb.SetBorrowedMode(true)
		}
		sess := &kakashiBorrowSession{
			serial:        k.borrowedSerial,
			tankID:        target.TankID,
			generation:    self.Generation,
			scatterCount:  3,
			enhancedCount: 2,
			donor:         donor,
		}
		sess.baseSkill = k.donorSlotSkill(a, self, sess, 1, nowMS)
		k.activeBorrow = sess
		self.SetCooldown(1, 330201, nowMS+self.SkillCooldown(a, 10000, 1))
		k.breakBorrowedStealth(a, self, nowMS)
		self.AddMP(a, -10, false)
		k.empower(a, self, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 330203, SourceID: self.ID, DurationMS: -1, HasDuration: true}, nowMS)
		tPos := intPoint(target.PositionAt(nowMS))
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(target.ID), SkillID: 330201,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(tPos.X), DY: int16(tPos.Y),
		})
		k.emitCD(a, self, 1, true)
		k.emitCD(a, self, 1, false)
		return true
	}

	sess := k.activeBorrow
	savedCDEnd := self.CooldownEnd(1)
	savedSkill := 330201
	if cs, ok := self.Cooldowns.Get(1); ok && cs.SkillID != 0 {
		savedSkill = cs.SkillID
	}
	if !sess.used {
		self.SetCooldown(1, savedSkill, 0)
	}
	su := a.QueueSceneUpdate()
	beforeSkills, beforeFires, beforeMoves, beforeHP, beforeShields := len(su.Skills), len(su.Fires), len(su.Moves), len(su.HP), len(su.Shields)
	beforeBuffs := len(self.Buffs.Values())
	stealthVers := [4]int{
		self.BuffVersion(330131),
		self.BuffVersion(322201),
		self.BuffVersion(305202),
		self.BuffVersion(390201),
	}
	if self.HasBuff(305201, nowMS) {
		sess.pen = pycompat.MustDecimal("0.25")
	} else {
		sess.pen = pycompat.DecimalFromInt(0)
	}
	snap := k.beginDonorRun(a, self, sess, false, nowMS)
	used := sess.donor.Cast(a, self, req, nowMS)
	k.endDonorRun(a, self, sess, snap, false, nowMS)
	su = a.QueueSceneUpdate()
	castDidAct := len(su.Skills) > beforeSkills || len(su.Fires) > beforeFires || len(su.Moves) > beforeMoves || len(su.HP) > beforeHP || len(su.Shields) > beforeShields || len(self.Buffs.Values()) > beforeBuffs || self.CooldownEnd(1) > 0
	self.SetCooldown(1, savedSkill, savedCDEnd)
	if used && castDidAct {
		if !sess.used {
			sess.used = true
			k.sessions = append(k.sessions, sess)
		}
		for i, tmpl := range []int{330131, 322201, 305202, 390201} {
			if self.HasBuff(tmpl, nowMS) && self.BuffVersion(tmpl) == stealthVers[i] {
				self.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
		k.empower(a, self, nowMS)
		k.borrowFinished(a, self, sess, nowMS)
		if k.activeBorrow == sess {
			k.emitCD(a, self, 1, true)
		}
	}
	return true
}

func (k *KakashiBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot == 1 {
		return k.castBorrowed(a, self, req, nowMS)
	}
	if req.Slot == 2 && k.kamui != nil {
		if !self.Alive || self.InStasis(nowMS) || nowMS < k.kamui.begin.AtMS+1000 {
			return true
		}
		k.endKamui(a, self, false, nowMS)
		return true
	}
	skillID, ok := kakashiSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return true
	}
	if req.Slot == 0 {
		if bs := k.borrowedBasicSession(self, nowMS); bs != nil {
			if handled, acted := k.donorCastCustom(a, self, bs, req, nowMS); handled {
				if acted {
					k.breakBorrowedStealth(a, self, nowMS)
				}
				return true
			}
			su := a.QueueSceneUpdate()
			beforeSkills, beforeFires, beforeMoves := len(su.Skills), len(su.Fires), len(su.Moves)
			snap := k.beginDonorRun(a, self, bs, false, nowMS)
			used := bs.donor.Cast(a, self, req, nowMS)
			k.endDonorRun(a, self, bs, snap, false, nowMS)
			if used {
				su = a.QueueSceneUpdate()
				if len(su.Skills) > beforeSkills || len(su.Fires) > beforeFires || len(su.Moves) > beforeMoves {
					k.breakBorrowedStealth(a, self, nowMS)
					k.emitCD(a, self, 0, true)
					return true
				}
			}
			return true
		}
	}
	fee := map[int]int{0: 0, 2: 75, 10: 25}[req.Slot]
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if self.MP < fee || ((req.Slot == 0 || req.Slot == 10) && start == dest) {
		return true
	}

	power := self.CombatStat(a, "iEgAtk", nowMS)
	k.breakBorrowedStealth(a, self, nowMS)
	self.AddMP(a, -fee, false)

	var cdMS int64
	switch req.Slot {
	case 0:
		cdMS = self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0)
	case 2:
		cdMS = self.SkillCooldown(a, 30000, 2)
	case 10:
		cdMS = self.SkillCooldown(a, 8000, 10)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)

	if req.Slot == 0 && !self.HasBuff(330111, nowMS) {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 330100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           power,
		}, nowMS)
		if a.ActiveCaster != self {
			k.emitCD(a, self, 0, false)
		}
		return true
	}
	if req.Slot == 0 {
		self.RemoveBuffByTemplate(a, 330111, nowMS)
		skillID = 330141
		warnPos := self.BlinkDestination(a, start, aimedPoint(start, dest, 300.0, false), nowMS)
		warnObj := a.AddObject(330151, self.Camp, self.ID, warnPos)
		a.Queue(nowMS+450, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(warnObj, false)
		})
	} else {
		k.empower(a, self, nowMS)
	}

	body := self.PrepareDisplacement(a, nowMS, false, false)
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(body.X), int16(body.Y)))
	bodyPt := ptFromInt(body)
	if req.Slot == 10 {
		dur := self.SetMotion(a, bodyPt, aimedPoint(start, dest, 480.0, false), 720, 8, 3, nowMS)
		emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 3)
		dash := &kakashiDashState{start: start, generation: self.Generation, power: power}
		dash.previous.Set(nowMS)
		a.RegisterDeadline(&dash.previous)
		k.dash = dash
		id := self.ID
		var dashStepFn func(ar *arena.Arena, dueMS int64)
		dashStepFn = func(ar *arena.Arena, dueMS int64) {
			cur, ok2 := ar.Actor(id)
			if !ok2 || k.dash != dash || !cur.Alive {
				return
			}
			if cur.Motion == nil {
				k.dash = nil
				ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
				cur.RemoveBuffByTemplate(ar, 330402, dueMS)
				cur.RemoveBuffByTemplate(ar, 50353, dueMS)
				cur.SyncSpeed(ar, dueMS)
				return
			}
			prevMS := dash.previous.AtMS
			sPt, ePt := cur.PositionAt(prevMS), cur.PositionAt(dueMS)
			var best *arena.TankActor
			bestFrac := 2.0
			for _, cand := range ar.ActorsInOrder() {
				if !cand.Alive || cand.Camp == cur.Camp || cand.IsUntargetable(ar, dueMS) {
					continue
				}
				if h, ok3 := arena.ActorContact(sPt, ePt, cand, prevMS, dueMS, geometry.TankContactRadius); ok3 {
					if best == nil || h < bestFrac || (h == bestFrac && cand.ID < best.ID) {
						best = cand
						bestFrac = h
					}
				}
			}
			if best != nil {
				hitPt := roundPoint(geometry.PointAt(sPt, ePt, bestFrac))
				stoppedPos := cur.MoveDestination(ar, cur.Motion.Start, hitPt, dueMS)
				cur.Position = stoppedPos
				cur.Motion = nil
				ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(stoppedPos.X), int16(stoppedPos.Y)))
				ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
					Owner: uint32(cur.ID), Target: uint32(best.ID), SkillID: 330411,
					SX: int16(stoppedPos.X), SY: int16(stoppedPos.Y), DX: int16(stoppedPos.X), DY: int16(stoppedPos.Y),
				})
				dmg := decMulStr(ar.DecCtx, dash.power, "1.75")
				stoppedPt := ptFromInt(stoppedPos)
				for _, tgt := range ar.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) || geometry.Dist(stoppedPt, tgt.PositionAt(dueMS)) > 144.0 {
						continue
					}
					_, _ = cur.Damage(ar, tgt, dmg, arena.DamageOptions{
						School:           combatmath.SchoolEnergy,
						SourceGeneration: dash.generation,
						HasSourceGen:     true,
					}, dueMS)
					if ar.Finished() {
						break
					}
					tgt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 330412, SourceID: cur.ID}, dueMS)
					if tgt.Alive && !tgt.CCImmune(ar, false, dueMS) {
						p := tgt.PositionAt(dueMS)
						knockDest := geometry.Point{X: p.X + 72, Y: p.Y}
						if p != stoppedPt {
							knockDest = aimedPoint(stoppedPt, p, geometry.Dist(stoppedPt, p)+72.0, true)
						}
						kDur := tgt.SetMotion(ar, p, knockDest, 480, 8, 1, dueMS)
						tgt.ForcedUntil.Set(dueMS + kDur)
						emitMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 480, 1)
					}
				}
			}
			if best != nil || cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
				if best == nil {
					cur.Position = intPoint(cur.PositionAt(dueMS))
					cur.Motion = nil
					ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
				}
				k.dash = nil
				cur.RemoveBuffByTemplate(ar, 330402, dueMS)
				cur.RemoveBuffByTemplate(ar, 50353, dueMS)
				cur.SyncSpeed(ar, dueMS)
				return
			}
			dash.previous.Set(dueMS)
			ar.Queue(min64(dueMS+20, cur.Motion.End.AtMS), dashStepFn)
		}
		a.Queue(nowMS+min64(20, dur), dashStepFn)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 50353, SourceID: self.ID}, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 330402, SourceID: self.ID}, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 330403, SourceID: self.ID}, nowMS)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: uint32(skillID),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
		})
	} else {
		self.Position = body
		self.Motion = nil
		cast := &kakashiReadyState{slot: req.Slot, skill: skillID, dest: dest, power: power, generation: self.Generation}
		k.ready = cast
		id := self.ID
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok2 := ar.Actor(id)
			if !ok2 || k.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			k.ready = nil
			cStart := cur.PositionAt(dueMS)
			ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(cur.ID), SkillID: uint32(cast.skill),
				SX: int16(cStart.X), SY: int16(cStart.Y), DX: int16(cast.dest.X), DY: int16(cast.dest.Y),
			})
			if cast.skill == 330141 {
				bDest := cur.BlinkDestination(ar, cStart, aimedPoint(cStart, cast.dest, 300.0, false), dueMS)
				cur.Position = bDest
				cur.Motion = nil
				k.vanish = cast
				cast.pos = ptFromInt(bDest)
				cur.ApplyBuff(ar, arena.BuffSpec{TemplateID: 330143, SourceID: cur.ID}, dueMS)
				ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(bDest.X), int16(bDest.Y)))
				o1 := ar.AddObject(330142, cur.Camp, cur.ID, intPoint(cStart))
				ar.Queue(dueMS+700, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(o1, false) })
				o2 := ar.AddObject(330144, cur.Camp, cur.ID, bDest)
				ar.Queue(dueMS+500, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(o2, false) })
				ar.Queue(dueMS+500, func(ar2 *arena.Arena, tMS int64) {
					cur2, ok3 := ar2.Actor(id)
					if !ok3 || k.vanish != cast || !cur2.Alive || cur2.Generation != cast.generation {
						return
					}
					k.vanish = nil
					cur2.RemoveBuffByTemplate(ar2, 330143, tMS)
					for _, tgt := range ar2.ActorsInOrder() {
						if tgt.Alive && tgt.Camp != cur2.Camp && tgt.IsAreaTargetable(ar2, tMS) && geometry.Dist(cast.pos, tgt.PositionAt(tMS)) <= 120.0 {
							tgt.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 330145, SourceID: cur2.ID}, tMS)
							_, _ = cur2.Damage(ar2, tgt, cast.power, arena.DamageOptions{School: combatmath.SchoolTrue, Basic: true}, tMS)
						}
					}
					cur2.SyncSpeed(ar2, tMS)
				})
				cur.SyncSpeed(ar, dueMS)
				return
			}
			// Kamui windup
			openObj := ar.AddObject(330301, cur.Camp, cur.ID, intPoint(cStart))
			ar.Queue(dueMS+250, func(ar2 *arena.Arena, kMS int64) {
				ar2.RemoveObject(openObj, false)
				cur2, ok3 := ar2.Actor(id)
				if !ok3 || !cur2.Alive || cur2.Generation != cast.generation {
					return
				}
				kamui := &kakashiKamuiState{pos: cStart, power: cast.power, generation: cast.generation}
				kamui.begin.Set(kMS)
				kamui.end.Set(kMS + 3000)
				ar2.RegisterDeadline(&kamui.begin, &kamui.end)
				k.kamui = kamui
				for _, objTmpl := range []int{330302, 330303} {
					kamui.objects = append(kamui.objects, ar2.AddObject(objTmpl, cur2.Camp, cur2.ID, intPoint(cStart)))
				}
				cur2.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 330307, SourceID: cur2.ID}, kMS)
				cur2.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 330308, SourceID: cur2.ID}, kMS)
				k.emitCD(ar2, cur2, 2, true)
				for i := 1; i <= 3; i++ {
					ar2.Queue(kMS+int64(i)*1000, func(ar3 *arena.Arena, hMS int64) {
						if cur3, ok4 := ar3.Actor(id); ok4 && k.kamui == kamui && cur3.Alive && geometry.Dist(cur3.PositionAt(hMS), kamui.pos) <= 192.0 {
							_, _ = cur3.RestoreHP(ar3, decMulStr(ar3.DecCtx, kamui.power, "0.75"), cur3, hMS)
						}
					})
				}
				var fieldFn func(*arena.Arena, int64)
				fieldFn = func(ar3 *arena.Arena, fMS int64) {
					cur3, ok4 := ar3.Actor(id)
					if k.kamui != kamui {
						return
					}
					if !ok4 || !cur3.Alive || cur3.Generation != kamui.generation {
						if ok4 {
							k.endKamui(ar3, cur3, false, fMS)
						}
						return
					}
					if fMS >= kamui.end.AtMS {
						k.endKamui(ar3, cur3, true, fMS)
						return
					}
					dur := min64(300, kamui.end.AtMS-fMS)
					for _, tgt := range ar3.ActorsInOrder() {
						if !tgt.Alive || !tgt.IsAreaTargetable(ar3, fMS) || geometry.Dist(kamui.pos, tgt.PositionAt(fMS)) > 192.0 {
							continue
						}
						if !tgt.CCImmune(ar3, false, fMS) {
							tgt.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 330304, SourceID: cur3.ID, DurationMS: dur, HasDuration: true}, fMS)
						}
						tgt.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 330305, SourceID: cur3.ID, DurationMS: dur, HasDuration: true}, fMS)
					}
					ar3.Queue(min64(fMS+250, kamui.end.AtMS), fieldFn)
				}
				fieldFn(ar2, kMS)
			})
			cur.SyncSpeed(ar, dueMS)
		})
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: uint32(skillID),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y), Ready: 1,
		})
	}
	if a.ActiveCaster != self {
		k.emitCD(a, self, req.Slot, false)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

// KakashiWoodBehavior implements the wooden substitute summon (NPC 20003 visual / tank 10000055).
type KakashiWoodBehavior struct {
	arena.BaseBehavior
	stats gamedata.Row
	hpDec *apd.Decimal
}

func (w *KakashiWoodBehavior) OnSpawn(_ *arena.Arena, self *arena.TankActor, _ int64) {
	if w.stats != nil {
		self.Stats = w.stats
		self.MaxHP = cloneDec(w.hpDec)
		self.HP = cloneDec(w.hpDec)
	}
}

func (w *KakashiWoodBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, _ *arena.TankActor, _ int64) {
	if beforeHP.Sign() > 0 && nextHP.IsZero() {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}
