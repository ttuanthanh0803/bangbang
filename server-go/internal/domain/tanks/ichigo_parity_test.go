package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func ichigoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupIchigoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ichigo-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1064, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sIchigo, err := cat.TankStats(10000064, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000064): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Ichigo", TankID: 10000064, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sIchigo, Loadout: loadout, Behavior: tanks.NewBehavior(10000064, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestIchigoBehaviorCapabilitiesChargeRegenAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupIchigoArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("IchigoBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 3 {
		t.Fatalf("expected initial E charges == 3, got %+v", cs)
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("IchigoBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> charge skill inter-cast CD is 1500ms, charge regen gets 20% CDR (6000ms -> 4800ms), IsReady() == true during 50ms windup.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Ichigo IsReady() == true during E windup")
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 2 || cs.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected 2 charges and NextCharge %d, got charges=%v next=%d", now+4800, cs.Charges, cs.NextCharge.AtMS)
	}

	// Advance 4900ms -> verify eNextCharge deadline was registered in OnSpawn and regenerated E back to 3 charges.
	_ = ichigoAdvanceTo(ar, fc, now+4900)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 {
		t.Fatalf("expected E charge regen back to 3 after 4800ms, got %d", cs.Charges.Available)
	}

	// Slot 10 (R) -> 20% crystal CDR (8000ms -> 6400ms); aim +100px since E blinked p1 onto p2.
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X + 100), DY: int16(p2.Position.Y),
	}), now2)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now2+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now2+6400, cdEnd)
	}
}

func TestIchigoPassiveEnergyEnhancedSlashAndStacks(t *testing.T) {
	ar, fc, p1, p2 := setupIchigoArena(t, nil)
	now := fc.Now().UnixMilli()

	if p1.MP != 150 || !p1.HasBuff(339101, now) || !p1.HasBuff(339102, now) {
		t.Fatalf("expected MP=150 and passive buffs 339101/339102 on spawn, got MP=%d", p1.MP)
	}

	// Lower p1 HP to verify enhanced basic (339121) heal.
	p1.HP = pycompat.MustDecimal("2000")
	// Move p2 to 300px away (inside 408px outer strip, outside 240px inner strip -> tip hit!).
	p2.Position = geometry.IntPoint{X: 744, Y: 612}

	// Cast E (slot 1) on p2: costs 40 MP (110 left), applies 339207 basic silence, 50ms windup.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if p1.MP != 110 || !p1.HasBuff(339207, now) || !p1.SkillSealed(ar, 0, now) {
		t.Fatalf("expected MP=110 and 339207 slot-0 silence during E windup, MP=%d", p1.MP)
	}

	// Advance 60ms -> E lands: blinks onto p2, deals 1.25x AP, applies 339210 mark + 339204/339205/339206 + 339111 empower + 1 stack of 339112/339113/339114.
	_ = ichigoAdvanceTo(ar, fc, now+60)
	tAfterE := fc.Now().UnixMilli()
	if p2.HP.String() != "2491.268" {
		t.Fatalf("expected p2 HP 2491.268 after Shunpo E (Python oracle), got %s", p2.HP.String())
	}
	if !p2.HasBuff(339210, tAfterE) || p2.BuffSource(339210) != p1.ID {
		t.Fatalf("expected 339210 mark on p2 sourced by Ichigo")
	}
	if !p1.HasBuff(339204, tAfterE) || !p1.HasBuff(339205, tAfterE) || !p1.HasBuff(339206, tAfterE) || !p1.HasBuff(339111, tAfterE) {
		t.Fatalf("expected E buffs 339204..339206 and empower 339111 after Shunpo")
	}
	for _, bID := range []int{339112, 339113, 339114} {
		if b, ok := p1.BuffByTemplate(bID, tAfterE); !ok || b.Stacks != 1 {
			t.Fatalf("expected 1 stack of %d after E hit, ok=%v b=%+v", bID, ok, b)
		}
	}
	cd0, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 0, tAfterE).Payload)
	if cd0.SkillID != 339121 {
		t.Fatalf("expected slot 0 CooldownPacket skill 339121 while empowered, got %d", cd0.SkillID)
	}

	// E cannot re-target p2 while 339210 mark is active.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tAfterE)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 2 {
		t.Fatalf("expected E rejected on marked target (charges stay 2), got %d", cs.Charges.Available)
	}

	// Wait past 339207 (150ms) and place p2 300px away from p1 for tip enhanced slash (339121).
	_ = ichigoAdvanceTo(ar, fc, now+160)
	tSlash := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: p1.Position.X + 300, Y: p1.Position.Y}
	hpBeforeSlash := p1.HP.String()
	p2HPBeforeSlash := p2.HP.String()
	mpBeforeSlash := p1.MP

	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	}), tSlash)

	if p2.HP.String() == p2HPBeforeSlash || p2.HP.String() != "2052.927" {
		t.Fatalf("expected 339121 tip slash to reduce p2 HP to 2052.927 (Python oracle), got %s", p2.HP.String())
	}
	if !p2.HasBuff(339122, tSlash) || !p2.HasBuff(339127, tSlash) {
		t.Fatalf("expected tip stun 339122 (0.25s) and hit visual 339127 on p2")
	}
	if p2.HasBuff(339210, tSlash) {
		t.Fatalf("expected 339121 slash to clear 339210 mark on p2")
	}
	if p1.HasBuff(339111, tSlash) {
		t.Fatalf("expected 339111 empower consumed by 339121 slash")
	}
	if p1.HP.String() == hpBeforeSlash || p1.HP.String() != "2355.3" && p1.HP.String() != "2355.300" {
		t.Fatalf("expected 339121 slash to heal Ichigo to 2355.300 (Python oracle), got %s (was %s)", p1.HP.String(), hpBeforeSlash)
	}
	if p1.MP != mpBeforeSlash+15 {
		t.Fatalf("expected 339121 slash to restore +15 MP (%d -> %d), got %d", mpBeforeSlash, mpBeforeSlash+15, p1.MP)
	}

	// Passive energy regen: +5 MP every 3000ms (at now+3000).
	mpPreRegen := p1.MP
	_ = ichigoAdvanceTo(ar, fc, now+3020)
	if p1.MP != min(150, mpPreRegen+5) {
		t.Fatalf("expected +5 passive MP regen by +3020ms (%d -> %d), got %d", mpPreRegen, min(150, mpPreRegen+5), p1.MP)
	}

	// Stack ICD check: cast R (slot 10) twice/with E within 500ms -> only 1 stack gained per 500ms.
	p2.Position = geometry.IntPoint{X: p1.Position.X + 200, Y: p1.Position.Y}
	tR := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tR)
	_ = ichigoAdvanceTo(ar, fc, tR+300)
	tRHit := fc.Now().UnixMilli()
	stkAfterR := 0
	if b, ok := p1.BuffByTemplate(339112, tRHit); ok {
		stkAfterR = b.Stacks
	}
	if stkAfterR < 2 {
		t.Fatalf("expected R hit to increment passive stack to >=2, got %d", stkAfterR)
	}
	// Immediate E hit within 500ms of R hit (R hit at tR+220ms) must NOT increment stack due to 500ms ICD.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tRHit)
	_ = ichigoAdvanceTo(ar, fc, tRHit+60)
	if b, ok := p1.BuffByTemplate(339112, tRHit+60); !ok || b.Stacks != stkAfterR {
		t.Fatalf("expected 500ms ICD to hold stacks at %d, got %+v", stkAfterR, b)
	}
}

func TestIchigoBankaiCleanseRRecastAndBlackCutCritFury(t *testing.T) {
	ar, fc, p1, p2 := setupIchigoArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add a second enemy near p2 to verify Bankai basic splash (339106) and Black Cut 96px AoE.
	sEnemy, err := ar.Catalog.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: p2.Position.X + 60, Y: p2.Position.Y},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)

	// Drain some MP and put slot 10 on CD, then stun Ichigo (306301).
	p1.MP = 40
	p1.SetCooldown(10, 339401, now+7000)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306301, SourceID: p2.ID, EffectType: 30, DurationMS: 3000, HasDuration: true}, now)
	if !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected Ichigo stunned by 306301")
	}

	// Cast Space (slot 2 -> 339301 Bankai) WHILE STUNNED via raw C503.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Bankai 50ms ready state even while stunned")
	}

	// Advance 60ms -> Bankai completes: cleanses stun, +75 MP (115), resets R CD, swaps slots 0/2/10.
	_ = ichigoAdvanceTo(ar, fc, now+60)
	tBankai := fc.Now().UnixMilli()
	if p1.Blocked(ar, "attack", tBankai) || p1.HasBuff(306301, tBankai) {
		t.Fatalf("expected Bankai to cleanse stun 306301")
	}
	if p1.MP != 115 {
		t.Fatalf("expected Bankai +75 MP (40 -> 115), got %d", p1.MP)
	}
	if p1.CooldownEnd(10) != 0 {
		t.Fatalf("expected Bankai to reset slot 10 cooldown, got %d", p1.CooldownEnd(10))
	}
	for _, bID := range []int{339301, 339302, 339303, 339308, 339309, 339111} {
		if !p1.HasBuff(bID, tBankai) {
			t.Fatalf("expected Bankai buff %d active", bID)
		}
	}
	cd2, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, tBankai).Payload)
	cd10, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, tBankai).Payload)
	if cd2.SkillID != 339306 || cd2.EndMS != 0 || cd10.SkillID != 339305 {
		t.Fatalf("expected slot 2=339306 (end=0) and slot 10=339305, got cd2=%+v cd10=%+v", cd2, cd10)
	}

	// Cast Bankai R (339305) toward p2 -> knocks up p2 & p3 (339315), consumes 339302 (slot 10 reverts to 339401).
	p2.Position = geometry.IntPoint{X: p1.Position.X + 200, Y: p1.Position.Y}
	p3.Position = geometry.IntPoint{X: p2.Position.X + 50, Y: p2.Position.Y}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tBankai)
	if p1.HasBuff(339302, tBankai) {
		t.Fatalf("expected 339305 cast to remove 339302")
	}
	_ = ichigoAdvanceTo(ar, fc, tBankai+400)
	tKnock := fc.Now().UnixMilli()
	if !p2.HasBuff(339315, tKnock) || !p3.HasBuff(339315, tKnock) {
		t.Fatalf("expected piercing 339305 wave to apply 339315 airborne to p2 and p3")
	}

	// Cast Black Cut (slot 2 -> 339306) on airborne p2/p3: vanish + 4 slashes at +375ms intervals with FuryFlag=1.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tKnock)
	if !p1.IsUntargetable(ar, tKnock) || !p1.DamageImmune(ar, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, tKnock) || !p1.CCImmune(ar, false, tKnock) || p1.Speed(ar, tKnock) != 0 {
		t.Fatalf("expected Ichigo vanished (untargetable, damage/CC immune, speed=0) during Black Cut")
	}
	if !p2.HasBuff(339306, tKnock) || !p3.HasBuff(339306, tKnock) {
		t.Fatalf("expected Black Cut 339306 airborne on p2 and p3")
	}

	// Collect packets across all 4 slashes (+375, +750, +1125, +1500ms).
	pkts := ichigoAdvanceTo(ar, fc, tKnock+1520)
	critHitsP2 := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			list, err := arena.DecodeCombatTextList(pkt.Payload)
			if err == nil {
				for _, ev := range list {
					if ev.TargetID == uint32(p2.ID) && ev.DeltaHP < 0 && ev.FuryFlag == 1 {
						critHitsP2++
					}
				}
			}
		}
	}
	if critHitsP2 != 4 {
		t.Fatalf("expected 4 critical-display (FuryFlag=1) Black Cut hits on p2, got %d", critHitsP2)
	}
	tAfterVanish := fc.Now().UnixMilli()
	if p1.IsUntargetable(ar, tAfterVanish) || p1.Speed(ar, tAfterVanish) == 0 {
		t.Fatalf("expected vanish ended cleanly after 4th Black Cut slash")
	}

	// Bankai splash basic (339106): consume 339111 first, then fire 339106 -> hits both p2 and p3 within 96px.
	p1.RemoveBuffByTemplate(ar, 339111, tAfterVanish)
	_ = ichigoAdvanceTo(ar, fc, tAfterVanish+1000)
	tBasic := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: p1.Position.X + 200, Y: p1.Position.Y}
	p3.Position = geometry.IntPoint{X: p2.Position.X + 60, Y: p2.Position.Y}
	p2HPPre := p2.HP.String()
	p3HPPre := p3.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tBasic)
	_ = ichigoAdvanceTo(ar, fc, tBasic+400)
	if p2.HP.String() == p2HPPre || p3.HP.String() == p3HPPre {
		t.Fatalf("expected Bankai 339106 splash basic to damage both p2 and p3")
	}
}

func TestIchigoInterruptDeathRespawnAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupIchigoArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Stun during E 50ms windup cancels ready.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306301, SourceID: p2.ID, EffectType: 30, DurationMS: 500, HasDuration: true}, now+20)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected stun Interrupt to clear IsReady()")
	}
	p2HPBefore := p2.HP.String()
	_ = ichigoAdvanceTo(ar, fc, now+100)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("expected cancelled E windup not to deal damage")
	}

	// 2. ShiftAll during E charge regen shifts deadlines cleanly (6000ms base charge CD without Crystal CDR).
	const shiftMS = int64(20_000)
	ar.ShiftAll(shiftMS)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)
	_ = ichigoAdvanceTo(ar, fc, fc.Now().UnixMilli()+4900)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 2 {
		t.Fatalf("expected E charge NOT regenerated early at +5000ms, got %d", cs.Charges.Available)
	}
	_ = ichigoAdvanceTo(ar, fc, fc.Now().UnixMilli()+1100)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 {
		t.Fatalf("expected E charge regen to 3 after ShiftAll + 6000ms, got %d", cs.Charges.Available)
	}

	// 3. Death + Respawn resets MP=150, Generation, and re-applies passive buffs.
	tDeath := fc.Now().UnixMilli()
	p1.MP = 35
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, tDeath)
	if p1.Alive {
		t.Fatalf("expected Ichigo dead after lethal damage")
	}
	_ = ichigoAdvanceTo(ar, fc, tDeath+2500)
	tRespawn := fc.Now().UnixMilli()
	if !p1.Alive || p1.MP != 150 || !p1.HasBuff(339101, tRespawn) || !p1.HasBuff(339102, tRespawn) {
		t.Fatalf("expected Ichigo respawned with MP=150 and passive buffs, alive=%v MP=%d", p1.Alive, p1.MP)
	}
}

func TestIchigoKakashiBorrowedEIsolation(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ichigo-borrowed",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1064, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKakashi, _ := cat.TankStats(10000055, 5, 0)
	sIchigo, _ := cat.TankStats(10000064, 5, 0)
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKakashi, Behavior: tanks.NewBehavior(10000055, cat),
	})
	enemyIchigo := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "EnemyIchigo", TankID: 10000064, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sIchigo, Behavior: tanks.NewBehavior(10000064, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(kakashi, now)
	ar.AddActor(enemyIchigo, now)

	// Step 1: Kakashi borrows Ichigo's E (330201).
	ar.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemyIchigo.ID), DX: int16(enemyIchigo.Position.X), DY: int16(enemyIchigo.Position.Y),
	}), now)
	// Step 2: Kakashi casts borrowed Ichigo E (339201) onto enemyIchigo.
	ar.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemyIchigo.ID), DX: int16(enemyIchigo.Position.X), DY: int16(enemyIchigo.Position.Y),
	}), now+20)
	_ = ichigoAdvanceTo(ar, fc, now+100)
	tAfter := fc.Now().UnixMilli()

	if !enemyIchigo.HasBuff(339210, tAfter) {
		t.Fatalf("expected borrowed Ichigo E to apply 339210 mark to enemy")
	}
	if !kakashi.HasBuff(339204, tAfter) || !kakashi.HasBuff(339205, tAfter) || !kakashi.HasBuff(339206, tAfter) {
		t.Fatalf("expected borrowed Ichigo E to apply 339204..339206 to Kakashi")
	}
	if kakashi.HasBuff(339111, tAfter) {
		t.Fatalf("borrowed Ichigo E must NOT grant Ichigo empower 339111 to Kakashi")
	}
	for _, bID := range []int{339112, 339113, 339114} {
		if kakashi.HasBuff(bID, tAfter) {
			t.Fatalf("borrowed Ichigo E must NOT grant passive stack %d to Kakashi", bID)
		}
	}
	if cs, _ := kakashi.Cooldowns.Get(1); cs.Charges != nil {
		t.Fatalf("borrowed Ichigo E must NOT overwrite Kakashi Cooldowns[1].Charges, got %+v", cs.Charges)
	}
}

type ichigoControlCounterBehavior struct {
	arena.BaseBehavior
	sawUntargetable  bool
	sawDamageImmune  bool
	sawCCImmune      bool
	enemyBuffApplied bool
}

func (b *ichigoControlCounterBehavior) OnControl(a *arena.Arena, self, src *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 339306 && src != nil {
		b.sawUntargetable = src.IsUntargetable(a, nowMS)
		b.sawDamageImmune = src.DamageImmune(a, self, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		b.sawCCImmune = src.CCImmune(a, false, nowMS)
		_, b.enemyBuffApplied = src.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  306301,
			SourceID:    self.ID,
			EffectType:  30,
			DurationMS:  500,
			HasDuration: true,
		}, nowMS)
	}
}

func TestIchigoResourceProviderStasisVanishOrderAndMultiChargeRegen(t *testing.T) {
	ar, fc, p1, p2 := setupIchigoArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. ResourceProvider interface + NoelBoxID vs DoraTravel stasis parity.
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("IchigoBehavior must implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, -60, now)
	if p1.MP != 90 {
		t.Fatalf("expected MP=90 after AddResource(-60), got %d", p1.MP)
	}
	rp.AddResource(ar, p1, 100, now)
	if p1.MP != 150 {
		t.Fatalf("expected MP clamped to 150 after AddResource(+100), got %d", p1.MP)
	}
	p1.NoelBoxID = 999
	rp.AddResource(ar, p1, -50, now)
	if p1.MP != 150 {
		t.Fatalf("expected NoelBoxID to suppress AddResource, got MP=%d", p1.MP)
	}
	p1.NoelBoxID = 0
	p1.DoraTravel = 1
	rp.AddResource(ar, p1, -30, now)
	if p1.MP != 120 {
		t.Fatalf("expected DoraTravel NOT to suppress AddResource (matches Python _resource), got MP=%d", p1.MP)
	}
	p1.DoraTravel = 0

	// 2. Multi-charge regeneration emits one S1572 per regenerated charge when advancing across multiple intervals.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = ichigoAdvanceTo(ar, fc, now+1600)
	p2.RemoveBuffByTemplate(ar, 339210, fc.Now().UnixMilli())
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fc.Now().UnixMilli())
	// Jump 13s at once so 2 charges regenerate in one Step/Update.
	fc.Advance(13_000 * time.Millisecond)
	regenPkts := ar.Step(fc.Now().UnixMilli())
	cd1Count := 0
	for _, pkt := range regenPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.Slot == 1 {
				cd1Count++
			}
		}
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 || cs.NextCharge.Active {
		t.Fatalf("expected all 3 charges regenerated and NextCharge cleared, got avail=%d next=%v", cs.Charges.Available, cs.NextCharge)
	}
	if cd1Count != 2 {
		t.Fatalf("expected 2 S1572 cooldown packets for 2 regenerated charges, got %d", cd1Count)
	}

	// 3. Black Cut (339306) sets vanish BEFORE applying 339306 to targets so OnControl sees Ichigo vanished.
	counterBeh := &ichigoControlCounterBehavior{}
	p2.Behavior = counterBeh
	p2.RemoveBuffByTemplate(ar, 339210, fc.Now().UnixMilli())
	tBankai := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tBankai)
	_ = ichigoAdvanceTo(ar, fc, tBankai+60)
	p2.Position = geometry.IntPoint{X: p1.Position.X + 100, Y: p1.Position.Y}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 339315, SourceID: p1.ID}, fc.Now().UnixMilli())
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), fc.Now().UnixMilli())
	if !counterBeh.sawUntargetable || !counterBeh.sawDamageImmune || !counterBeh.sawCCImmune || counterBeh.enemyBuffApplied {
		t.Fatalf("expected Ichigo already vanished during 339306 OnControl (untargetable=%v dmgImmune=%v ccImmune=%v enemyBuffApplied=%v)",
			counterBeh.sawUntargetable, counterBeh.sawDamageImmune, counterBeh.sawCCImmune, counterBeh.enemyBuffApplied)
	}
}
