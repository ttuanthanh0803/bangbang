package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// borrowedDonorRule encodes all per-donor rules from:
//   - server/domain/battle/borrowed_e_rules.py (38 disabled passives + 22 custom overrides)
//   - server/domain/battle/borrowed_e.py (resource/shield/buff/CD-refund rules)
type borrowedDonorRule struct {
	DisabledPassives    []string
	CustomOverrides     []string
	SuppressOnBulletHit bool
	SuppressOnDeathTgt  bool
	SuppressOnControl   bool
	AllowOnDamage       bool
	AllowOnSkillDamage  bool
	AllowOnTargetDeath  bool
	RejectBuffFalse     bool // 10000083: Strange's silence immunity is passive
	CapMP100            bool // 10000081: SwordGod consumes/scales at most 100 MP
	BlockMPGain         bool // 10000033: Pea cannot gain MP via borrowed E
	BlockLifesteal      bool // 10000033, 10000074: Pea/DiaoChan borrowed E cannot lifesteal
	BlockShieldID       string
	BlockBuffIDs        []int
	HasScaledERefund    bool
	ERefundScale        float64
}

var borrowedDonorRules = map[int]borrowedDonorRule{
	// 38 disabled passives from borrowed_e_rules.py
	10000019: {DisabledPassives: []string{"on_bullet_hit"}, SuppressOnBulletHit: true},
	10000030: {DisabledPassives: []string{"_poison"}, AllowOnDamage: true},
	10000031: {DisabledPassives: []string{"_inspire"}, HasScaledERefund: true, ERefundScale: 1.25},
	10000033: {DisabledPassives: []string{"_activity"}, BlockMPGain: true, BlockLifesteal: true},
	10000035: {DisabledPassives: []string{"_ward"}},
	10000036: {DisabledPassives: []string{"_empower"}, AllowOnSkillDamage: true, HasScaledERefund: true, ERefundScale: 1},
	10000041: {DisabledPassives: []string{"on_bullet_hit"}, SuppressOnBulletHit: true},
	10000045: {DisabledPassives: []string{"_passive"}},
	10000047: {DisabledPassives: []string{"_mark"}},
	10000049: {DisabledPassives: []string{"_passive"}},
	10000054: {DisabledPassives: []string{"_gift"}},
	10000057: {DisabledPassives: []string{"_dot"}, CustomOverrides: []string{"_hit:dracula_hit"}},
	10000058: {DisabledPassives: []string{"_curse"}, HasScaledERefund: true, ERefundScale: 1.25},
	10000059: {DisabledPassives: []string{"_burn"}},
	10000060: {DisabledPassives: []string{"drop_component"}},
	10000063: {DisabledPassives: []string{"_reward"}, HasScaledERefund: true, ERefundScale: 1},
	10000064: {DisabledPassives: []string{"_empower"}, CustomOverrides: []string{"_hit:ichigo_hit"}},
	10000069: {DisabledPassives: []string{"_poison"}},
	10000071: {DisabledPassives: []string{"_proc"}},
	10000073: {DisabledPassives: []string{"_emergency"}},
	10000074: {DisabledPassives: []string{"_mark"}, BlockLifesteal: true},
	10000075: {DisabledPassives: []string{"_empower"}},
	10000076: {DisabledPassives: []string{"_proc"}, HasScaledERefund: true, ERefundScale: 1},
	10000077: {DisabledPassives: []string{"_mark"}, CustomOverrides: []string{"cast:scatter_cast", "_flight:zoro_flight"}},
	10000079: {DisabledPassives: []string{"_mark"}},
	10000082: {DisabledPassives: []string{"_protection"}, SuppressOnControl: true, HasScaledERefund: true, ERefundScale: 1},
	10000083: {DisabledPassives: []string{"_grant_shield", "_reveal"}, AllowOnTargetDeath: true, RejectBuffFalse: true},
	10000085: {DisabledPassives: []string{"_passive"}},
	10000086: {DisabledPassives: []string{"_stack_fire"}, HasScaledERefund: true, ERefundScale: 10.0 / 6.0},
	10000089: {DisabledPassives: []string{"_burn"}},
	10000090: {DisabledPassives: []string{"_passive"}},
	10000093: {DisabledPassives: []string{"_ignite"}},
	10000096: {DisabledPassives: []string{"_empower"}},
	10000099: {DisabledPassives: []string{"_mark"}},
	10000104: {DisabledPassives: []string{"_precision", "_reload"}, CustomOverrides: []string{"cast:falcon_cast"}},
	10000105: {DisabledPassives: []string{"_burn"}, HasScaledERefund: true, ERefundScale: 1},
	10000107: {DisabledPassives: []string{"_mark", "_inspire"}},
	10000112: {DisabledPassives: []string{"_burn", "_reward"}, HasScaledERefund: true, ERefundScale: 1},

	// Additional custom overrides & borrowed_e.py rules
	10000008: {HasScaledERefund: true, ERefundScale: 1},
	10000039: {CustomOverrides: []string{"_hit:energy_hit"}},
	10000040: {CustomOverrides: []string{"_hit:wolf_hit"}},
	10000044: {CustomOverrides: []string{"_deal:naruto_deal", "_basic_hit:naruto_hit", "on_target_death:nothing"}, SuppressOnDeathTgt: true, HasScaledERefund: true, ERefundScale: 2},
	10000048: {CustomOverrides: []string{"update:borrowed_update", "_visibility:assassin_visibility"}},
	10000051: {CustomOverrides: []string{"_hit:sontinh_hit", "cast:scatter_cast"}, AllowOnTargetDeath: true},
	10000062: {CustomOverrides: []string{"_hit:optimus_hit"}},
	10000065: {CustomOverrides: []string{"_hit:energy_hit"}},
	10000072: {BlockBuffIDs: []int{346131, 346132}},
	10000081: {CustomOverrides: []string{"update:borrowed_update"}, CapMP100: true},
	10000087: {CustomOverrides: []string{"_hit:erlang_hit"}},
	10000088: {CustomOverrides: []string{"_hit:gil_hit"}},
	10000095: {CustomOverrides: []string{"damage:kurumi_damage", "_refund:nothing"}},
	10000097: {CustomOverrides: []string{"_skill_hit:magneto_hit"}},
	10000098: {CustomOverrides: []string{"_hit:sima_hit"}},
	10000101: {CustomOverrides: []string{"update:borrowed_update", "_activity:nothing"}},
	10000106: {CustomOverrides: []string{"_hit:energy_hit"}},
	10000108: {CustomOverrides: []string{"_deal:shadow_deal", "_factor:one", "on_target_death:nothing"}, SuppressOnDeathTgt: true},
	10000109: {BlockShieldID: "384111"},
	10000114: {CustomOverrides: []string{"_hit:night_hit"}, AllowOnDamage: true},
	10000115: {CustomOverrides: []string{"_cast_cost:dare_cost"}},
}

func ruleForDonor(tankID int) borrowedDonorRule {
	return borrowedDonorRules[tankID]
}

type donorRunSnapshot struct {
	realMP      int
	cappedMP    bool
	beforeMP    int
	beforeHP    *apd.Decimal
	beforeCD1   int64
	beforeCD2   int64
	beforeCD10  int64
	prevPen     *apd.Decimal
	shieldCount int
	buffCounts  map[int]int
	buffEnds    map[int]int64
}

func (k *KakashiBehavior) beginDonorRun(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, refunding bool, nowMS int64) donorRunSnapshot {
	rule := ruleForDonor(sess.tankID)
	snap := donorRunSnapshot{
		beforeMP:    self.MP,
		beforeHP:    cloneDec(self.HP),
		beforeCD1:   self.CooldownEnd(1),
		beforeCD2:   self.CooldownEnd(2),
		beforeCD10:  self.CooldownEnd(10),
		prevPen:     k.borrowPen,
		shieldCount: len(self.Shields),
		buffCounts:  make(map[int]int),
		buffEnds:    make(map[int]int64),
	}
	if sess.pen != nil {
		k.borrowPen = sess.pen
	} else if self.HasBuff(305201, nowMS) {
		k.borrowPen = pycompat.MustDecimal("0.25")
	} else {
		k.borrowPen = pycompat.DecimalFromInt(0)
	}
	for _, b := range self.Buffs.Values() {
		if b.SourceID == self.ID {
			snap.buffCounts[b.TemplateID]++
			if b.End.AtMS > snap.buffEnds[b.TemplateID] {
				snap.buffEnds[b.TemplateID] = b.End.AtMS
			}
		}
	}
	if rule.CapMP100 && self.MP > 100 {
		snap.realMP = self.MP
		snap.cappedMP = true
		self.MP = 100
	}
	_ = refunding
	_ = a
	_ = nowMS
	return snap
}

func (k *KakashiBehavior) endDonorRun(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, snap donorRunSnapshot, refunding bool, nowMS int64) {
	k.borrowPen = snap.prevPen
	rule := ruleForDonor(sess.tankID)

	// SwordGod (81) MP cap: restore real MP minus whatever was consumed from the 100 cap.
	if snap.cappedMP {
		spent := 100 - self.MP
		if spent < 0 {
			spent = 0
		}
		self.MP = max(0, snap.realMP-spent)
	}

	// Pea (33) MP gain block: revert any positive MP delta.
	if rule.BlockMPGain && self.MP > snap.beforeMP {
		self.MP = snap.beforeMP
	}

	// StoneGod (109) shield 384111 block (remove both shield entry and buff if newly added).
	if rule.BlockShieldID != "" {
		if len(self.Shields) > snap.shieldCount {
			filtered := self.Shields[:0]
			for i, sh := range self.Shields {
				if i >= snap.shieldCount && sh.ShieldID == rule.BlockShieldID {
					continue
				}
				filtered = append(filtered, sh)
			}
			self.Shields = filtered
		}
		if sid, err := strconv.Atoi(rule.BlockShieldID); err == nil && snap.buffCounts[sid] == 0 && self.HasBuff(sid, nowMS) {
			self.RemoveBuffByTemplate(a, sid, nowMS)
		}
	}

	// Apocalypse (72) buffs 346131 / 346132 block.
	for _, blockedBuff := range rule.BlockBuffIDs {
		if self.HasBuff(blockedBuff, nowMS) && snap.buffCounts[blockedBuff] == 0 {
			self.RemoveBuffByTemplate(a, blockedBuff, nowMS)
		}
	}

	// Track borrow_buff_owners for any newly applied or refreshed buffs owned by Kakashi.
	if k.borrowBuffOwners == nil {
		k.borrowBuffOwners = make(map[int]int)
	}
	for _, b := range self.Buffs.Values() {
		if b.SourceID == self.ID {
			if snap.buffCounts[b.TemplateID] == 0 || b.End.AtMS > snap.buffEnds[b.TemplateID] {
				k.borrowBuffOwners[b.TemplateID] = sess.serial
			}
		}
	}

	// Scaled E CD refunds for the 11 donors in borrowed_e.py:279-297.
	if refunding && self.Alive {
		if rule.HasScaledERefund {
			afterCD1 := self.CooldownEnd(1)
			if afterCD1 >= 0 && afterCD1 < snap.beforeCD1 {
				reduction := pycompat.Round(float64(snap.beforeCD1-afterCD1) * rule.ERefundScale)
				scaledEnd := max64(nowMS, snap.beforeCD1-int64(reduction))
				skill := 330201
				if cs, ok := self.Cooldowns.Get(1); ok && cs.SkillID != 0 {
					skill = cs.SkillID
				}
				self.SetCooldown(1, skill, scaledEnd)
			}
		} else {
			// Non-refunding donors cannot reduce K's E CD via passive hooks.
			if self.CooldownEnd(1) < snap.beforeCD1 {
				skill := 330201
				if cs, ok := self.Cooldowns.Get(1); ok && cs.SkillID != 0 {
					skill = cs.SkillID
				}
				self.SetCooldown(1, skill, snap.beforeCD1)
			}
		}
	}
}

// donorCastCustom implements custom slot-0 basic overrides from borrowed_e_rules.py:
//   - 10000051 (SonTinh) & 10000077 (Zoro): scatter_cast
//   - 10000104 (Falcon): falcon_cast
func (k *KakashiBehavior) donorCastCustom(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, req arena.CastRequest, nowMS int64) (handled bool, acted bool) {
	if req.Slot != 0 {
		return false, false
	}
	switch sess.tankID {
	case 10000051, 10000077:
		start := ptFromInt(req.Start)
		dest := ptFromInt(req.Dest)
		if start == dest || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) || nowMS < self.CooldownEnd(0) {
			return true, false
		}
		self.SetCooldown(0, 330100, nowMS+self.FireIntervalMS(a, nowMS))
		zoro := sess.tankID == 10000077
		if zoro {
			sess.scatterCount--
			if sess.scatterCount <= 0 {
				self.RemoveBuffByTemplate(a, 351204, nowMS)
			}
		}
		angle := math.Atan2(dest.Y-start.Y, dest.X-start.X)
		sharedHits := make(map[arena.ActorGenKey]struct{})
		raw := self.CombatStat(a, "iEgAtk", nowMS)
		var ls *apd.Decimal
		if !zoro {
			ls = pycompat.MustDecimal("0.25")
		}
		for _, offsetDeg := range []float64{0, -15, 15} {
			heading := angle + offsetDeg*math.Pi/180.0
			aim := geometry.Point{
				X: float64(pycompat.Round(start.X + 600.0*math.Cos(heading))),
				Y: float64(pycompat.Round(start.Y + 600.0*math.Sin(heading))),
			}
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: 330100,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Start:         &start,
				Raw:           raw,
				SharedHits:    sharedHits,
				Lifesteal:     ls,
			}, nowMS)
		}
		k.emitCD(a, self, 0, false)
		return true, true

	case 10000104:
		start := ptFromInt(req.Start)
		dest := ptFromInt(req.Dest)
		if start == dest || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) || nowMS < self.CooldownEnd(0) {
			return true, false
		}
		power := self.CombatStat(a, "iEgAtk", nowMS)
		self.SetCooldown(0, 379211, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 379211,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           power,
			Power:         power,
			Lifesteal:     pycompat.MustDecimal("0.5"),
		}, nowMS)
		sess.enhancedCount--
		if sess.enhancedCount <= 0 {
			self.RemoveBuffByTemplate(a, 379203, nowMS)
			self.RemoveBuffByTemplate(a, 379204, nowMS)
		}
		k.emitCD(a, self, 0, true)
		return true, true
	}
	return false, false
}

// isDonorPending reports whether a borrowed E still has a pending recast, ready, dash, or flight.
func isDonorPending(a *arena.Arena, self *arena.TankActor, sess *kakashiBorrowSession, nowMS int64) bool {
	if sess.donor.Blocked(a, self, "attack", nowMS) {
		return true
	}
	if sess.tankID == 10000070 || sess.tankID == 10000049 {
		for _, proj := range a.ActiveProjectiles() {
			if proj.OwnerID == self.ID && proj.SourceGeneration == sess.generation && proj.Kind == "bullet" {
				return true
			}
		}
	}
	return false
}

// borrowedBasicActive checks whether a used session currently provides an enhanced basic attack.
func (k *KakashiBehavior) borrowedBasicActive(self *arena.TankActor, sess *kakashiBorrowSession, nowMS int64) bool {
	owned := func(tmpl int) bool {
		if !self.HasBuff(tmpl, nowMS) {
			return false
		}
		if owner, ok := k.borrowBuffOwners[tmpl]; ok {
			return owner == sess.serial
		}
		return true
	}
	switch sess.tankID {
	case 10000044:
		return owned(318201)
	case 10000051:
		return owned(326201)
	case 10000069:
		return owned(343201)
	case 10000077:
		return sess.scatterCount > 0 && owned(351204)
	case 10000095:
		return owned(370203) || owned(370207)
	case 10000104:
		return sess.enhancedCount > 0 && owned(379203)
	case 10000108:
		return owned(383203)
	case 10000114:
		return owned(390204)
	default:
		return false
	}
}

// donorRuleTableCount returns the number of donor rules registered (used in parity tests).
func donorRuleTableCount() int {
	return len(borrowedDonorRules)
}

func donorBaseSkillFromCatalog(k *KakashiBehavior, tankID int) int {
	if k.cat == nil {
		return 0
	}
	if row, err := k.cat.TableRowRef("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(tankID)}); err == nil {
		return rowInt(row, "nSkill1", 0)
	}
	return 0
}
