package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupSniperArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sniper-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1101, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSniper, err := cat.TankStats(10000101, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000101): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sniper", TankID: 10000101, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSniper, Loadout: loadout, Behavior: tanks.NewBehavior(10000101, cat),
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

func stepSniperRange(ar *arena.Arena, fc *clock.FakeClock, fromMS, toMS int64) []arena.Packet {
	var pkts []arena.Packet
	for ts := fromMS + 20; ts <= toMS; ts += 20 {
		fc.Set(time.UnixMilli(ts))
		pkts = append(pkts, ar.Step(ts)...)
	}
	return pkts
}

func sniperS1579Skills(pkts []arena.Packet) []uint32 {
	var out []uint32
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if info, err := arena.DecodeCooldownChg(p.Payload); err == nil {
				out = append(out, info.SkillID)
			}
		}
	}
	return out
}

func sniperS1572Slot(pkts []arena.Packet, owner uint32, slot uint8) []arena.CooldownEvent {
	var out []arena.CooldownEvent
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil && ev.OwnerID == owner && ev.Slot == slot {
				out = append(out, ev)
			}
		}
	}
	return out
}

func TestSniperParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, snp, _ := setupSniperArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := snp.Behavior.(*tanks.SniperBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := snp.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): 6000ms with 20% crystal CDR -> 4800ms
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if snp.CooldownEnd(1)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (4800), got %d", snp.CooldownEnd(1)-now)
	}

	// Cast R (slot 10): IsReady() during 100ms windup, 8000ms with 20% CDR -> 6400ms
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	if snp.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (6400), got %d", snp.CooldownEnd(10)-now)
	}
	if pkt := beh.CooldownPacket(ar, snp, 0, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 0")
	}
}

func TestSniperParityStationaryAimConcealAndSlot0CDPackets(t *testing.T) {
	ar, fc, snp, enemy := setupSniperArena(t, nil)
	now := fc.Now().UnixMilli()
	if !snp.HasBuff(376111, now) || !snp.HasBuff(376112, now) || !snp.IsUntargetable(ar, now) {
		t.Fatalf("expected Sniper concealed and untargetable on spawn")
	}
	ar.FlushPackets()

	// Stay stationary for 1500ms -> gain 376142 and emit S1579(376151) even during Arena.Step Update.
	pktsAim := stepSniperRange(ar, fc, now, now+1500)
	t1500 := now + 1500
	if !snp.HasBuff(376142, t1500) {
		t.Fatalf("expected 376142 aimed buff at +1500ms stationary")
	}
	if skills := sniperS1579Skills(pktsAim); len(skills) != 1 || skills[0] != 376151 {
		t.Fatalf("expected S1579(376151) on entering aimed form, got %v", skills)
	}

	// Continue stationary to +2500ms -> 2 stacks of 376141 penetration.
	stepSniperRange(ar, fc, t1500, now+2500)
	t2500 := now + 2500
	if inst, ok := snp.BuffByTemplate(376141, t2500); !ok || inst.Stacks != 2 {
		t.Fatalf("expected 2 stacks of 376141 at +2500ms, got ok=%v stacks=%d", ok, inst.Stacks)
	}

	// Put Space on cooldown so we can verify aimed basic reduces remaining CD by 15%.
	snp.SetCooldown(2, 376301, t2500+10000)
	ar.FlushPackets()

	// Fire aimed basic (376151) at enemy (move enemy to 900, 612 to verify 960 range).
	enemy.Position = geometry.IntPoint{X: 900, Y: 612}
	enemyHPBefore := enemy.HP.String()
	pktsAttack := ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 900, DY: 612,
	}), t2500)
	if snp.HasBuff(376142, t2500) {
		t.Fatalf("expected 376142 consumed on aimed shot")
	}
	if !snp.HasBuff(376143, t2500) {
		t.Fatalf("expected 376143 reload buff after aimed shot")
	}
	if snp.HasBuff(376111, t2500) {
		t.Fatalf("expected stealth broken on cast")
	}
	if skills := sniperS1579Skills(pktsAttack); len(skills) != 1 || skills[0] != 376100 {
		t.Fatalf("expected S1579(376100) after firing aimed shot, got %v", skills)
	}

	// Wait for 376151 flight hit (~300ms for 456px at 1600px/s).
	stepSniperRange(ar, fc, t2500, t2500+400)
	tHit := t2500 + 400
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected 960-range aimed basic to hit enemy at 456px away")
	}
	if !enemy.HasBuff(376321, tHit) {
		t.Fatalf("expected 376321 applied on 376151 hit")
	}
	if rem := snp.CooldownEnd(2) - tHit; rem >= 9600 || rem <= 7800 {
		t.Fatalf("expected 15%% Space CD reduction (~8100ms remaining at +400ms), got %d", rem)
	}

	// Re-aim at +1500ms after aimed shot, then move to verify resetAim S1579(376100).
	stepSniperRange(ar, fc, tHit, t2500+1500)
	tReAim := t2500 + 1500
	if !snp.HasBuff(376142, tReAim) {
		t.Fatalf("expected 376142 regained 1500ms after aimed shot")
	}
	pktsMove := ar.HandleInput(snp.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 444, Y: 612, Direction: 3, SceneID: ar.SceneID,
	}), tReAim)
	pktsMove = append(pktsMove, stepSniperRange(ar, fc, tReAim, tReAim+20)...)
	if snp.HasBuff(376142, tReAim+20) || snp.HasBuff(376141, tReAim+20) {
		t.Fatalf("expected moving to clear 376142 and 376141")
	}
	if skills := sniperS1579Skills(pktsMove); len(skills) != 1 || skills[0] != 376100 {
		t.Fatalf("expected S1579(376100) on moving resetAim, got %v", skills)
	}

	// Out-of-combat stealth restores after 2000ms from last cast (t2500+2000 = tReAim+500).
	stepSniperRange(ar, fc, tReAim+20, tReAim+600)
	if !snp.HasBuff(376111, tReAim+600) {
		t.Fatalf("expected stealth restored 2000ms after cast")
	}

	// Taking HP loss via OnDamage breaks stealth for 2000ms.
	tDmg := tReAim + 620
	_, _ = enemy.Damage(ar, snp, pycompat.DecimalFromInt(50), arena.DamageOptions{School: "physical"}, tDmg)
	if snp.HasBuff(376111, tDmg) {
		t.Fatalf("expected OnDamage HP loss to break stealth")
	}
	stepSniperRange(ar, fc, tDmg, tDmg+2000)
	if !snp.HasBuff(376111, tDmg+2000) {
		t.Fatalf("expected stealth restored 2000ms after taking damage")
	}
}

func TestSniperParityEKnockbackWallStunSingleMoveAndMark(t *testing.T) {
	ar, fc, snp, enemy := setupSniperArena(t, nil)
	now := fc.Now().UnixMilli()

	// Place enemy near right wall of map 101 and give enemy kind=0 walk motion.
	snp.Position = geometry.IntPoint{X: 840, Y: 612}
	enemy.Position = geometry.IntPoint{X: 980, Y: 612}
	enemy.SetMotion(ar, geometry.Point{X: 980, Y: 612}, geometry.Point{X: 1004, Y: 612}, 180, 8, 0, now)
	ar.FlushPackets()

	// Cast E (slot 1) while NOT aimed -> marks enemy (376410), pushes into wall, grants Sniper 376203 speed buff.
	pkts := ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 980, DY: 612,
	}), now)
	pkts = append(pkts, stepSniperRange(ar, fc, now, now+160)...)

	// Verify only ONE MoveEvent (Kind=1, Speed=720) was emitted for the E push.
	moveCount := 0
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, mv := range su.Moves {
					if mv.Owner == uint32(enemy.ID) && mv.Kind == 1 {
						moveCount++
						if mv.Speed != 720 {
							t.Fatalf("expected E push speed 720, got %d", mv.Speed)
						}
					}
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 MoveEvent (Kind=1) for E knockback, got %d", moveCount)
	}
	if !snp.HasBuff(376203, now+160) {
		t.Fatalf("expected Sniper to gain 376203 speed buff on non-aimed E hit")
	}
	if !enemy.HasBuff(376410, now+160) {
		t.Fatalf("expected enemy to receive Sniper mark 376410")
	}
	if !enemy.HasBuff(376202, now+160) {
		t.Fatalf("expected enemy to have wall-watch buff 376202 during knockback")
	}

	// ShiftAll +5000ms mid-push: wall stun (376210) must NOT fire early, must fire after shifted push end!
	ar.ShiftAll(5000)
	shiftedNow := now + 160 + 5000
	fc.Set(time.UnixMilli(shiftedNow))
	ar.Step(shiftedNow)
	if enemy.HasBuff(376210, shiftedNow) {
		t.Fatalf("wall stun 376210 must not fire immediately after ShiftAll")
	}
	stepSniperRange(ar, fc, shiftedNow, shiftedNow+400)
	tAfterWall := shiftedNow + 400
	if !enemy.HasBuff(376210, tAfterWall) {
		t.Fatalf("expected wall stun 376210 after push completed against wall")
	}
	if enemy.HasBuff(376202, tAfterWall) {
		t.Fatalf("expected 376202 removed when wall check finishes")
	}

	// Wait until E off CD at now+5000+6000 = now+11000 and stationary > 1500ms (aimed 376142 active).
	stepSniperRange(ar, fc, tAfterWall, now+11200)
	tE2 := now + 11200
	if !snp.HasBuff(376142, tE2) {
		t.Fatalf("expected Sniper aimed (376142) before 2nd E")
	}
	snp.RemoveBuffByTemplate(ar, 376203, tE2)
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), tE2)
	stepSniperRange(ar, fc, tE2, tE2+200)
	if snp.HasBuff(376203, tE2+200) {
		t.Fatalf("aimed Sniper must NOT gain 376203 speed buff from E hit")
	}
}

func TestSniperParitySpace3ShotsCooldownAndCancel(t *testing.T) {
	ar, fc, snp, enemy := setupSniperArena(t, nil)
	cat := loadCatalogForTanks(t)
	sgStats, err := cat.TankStats(10000109, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000109): %v", err)
	}
	// Add StoneGod (10000109) near enemy to verify IsAreaTargetable while burrowed (IsUntargetable=true, IsAreaTargetable=true).
	sg := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "StoneGod", TankID: 10000109, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: sgStats, Behavior: tanks.NewBehavior(10000109, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(sg, now)
	// Burrow StoneGod via slot 1.
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 560, DY: 612,
	}), now)
	stepSniperRange(ar, fc, now, now+1000)
	t0 := now + 1000
	if !sg.IsUntargetable(ar, t0) || !sg.IsAreaTargetable(ar, t0) {
		t.Fatalf("expected burrowed StoneGod to be IsUntargetable=true and IsAreaTargetable=true")
	}
	ar.FlushPackets()

	// 1. Cast Space (slot 2): emits S1579(376310) and S1572(slot 2, end=0).
	pkts := ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), t0)
	if skills := sniperS1579Skills(pkts); len(skills) != 1 || skills[0] != 376310 {
		t.Fatalf("expected S1579(376310) on Space activation, got %v", skills)
	}
	if cds := sniperS1572Slot(pkts, uint32(snp.ID), 2); len(cds) != 1 || cds[0].EndMS != 0 {
		t.Fatalf("expected S1572 slot 2 end=0 on Space activation, got %+v", cds)
	}
	if !snp.HasBuff(376301, t0) || !snp.HasBuff(376304, t0) || !snp.HasBuff(376305, t0) || !snp.HasBuff(376306, t0) {
		t.Fatalf("expected Space buffs 376301/376304/376305/376306 active")
	}

	// 2. Fire Space Shot 1 (376310): emits S1579(376320), 50ms windup, hits enemy with mark + 376311 + 376421.
	pktsShot1 := ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), t0)
	if skills := sniperS1579Skills(pktsShot1); len(skills) != 1 || skills[0] != 376320 {
		t.Fatalf("expected S1579(376320) after Shot 1 cast, got %v", skills)
	}
	stepSniperRange(ar, fc, t0, t0+150)
	t1 := t0 + 150
	if !enemy.HasBuff(376311, t1) || !enemy.HasBuff(376421, t1) || !enemy.HasBuff(376410, t1) {
		t.Fatalf("expected Shot 1 to apply 376311, 376421, and 376410 mark on enemy")
	}

	// 3. Fire Space Shot 2 (376320) after 1250ms fixed interval: emits S1579(376330), splashes burrowed StoneGod!
	tShot2 := t0 + 1260
	stepSniperRange(ar, fc, t1, tShot2)
	sgHPBefore := sg.HP.String()
	enemyHPBeforeShot2 := enemy.HP.String()
	pktsShot2 := ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), tShot2)
	if skills := sniperS1579Skills(pktsShot2); len(skills) != 1 || skills[0] != 376330 {
		t.Fatalf("expected S1579(376330) after Shot 2 cast, got %v", skills)
	}
	stepSniperRange(ar, fc, tShot2, tShot2+160)
	t2 := tShot2 + 160
	if sg.HP.String() == sgHPBefore {
		t.Fatalf("expected Shot 2 splash to hit burrowed StoneGod (IsAreaTargetable=true)")
	}
	if !enemy.HasBuff(376412, t2) {
		t.Fatalf("expected Shot 2 to consume 376410 mark (applying 376412) and deal bonus true damage (before=%s after=%s)", enemyHPBeforeShot2, enemy.HP.String())
	}

	// 4. Fire Space Shot 3 (376330) after 1250ms: emits S1579(376100) AND S1572(slot 2, 15000ms CD)!
	tShot3 := tShot2 + 1260
	stepSniperRange(ar, fc, t2, tShot3)
	pkts3 := ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), tShot3)
	if skills := sniperS1579Skills(pkts3); len(skills) != 1 || skills[0] != 376100 {
		t.Fatalf("expected S1579(376100) when ending Space on Shot 3, got %v", skills)
	}
	if cds := sniperS1572Slot(pkts3, uint32(snp.ID), 2); len(cds) != 1 || int64(cds[0].EndMS) != tShot3+15000 {
		t.Fatalf("expected S1572 slot 2 15000ms CD (%d) on Shot 3 cast, got %+v", tShot3+15000, cds)
	}
	// Test ShiftAll during Shot 3's 100ms windup:
	ar.ShiftAll(500)
	tShot3Shift := tShot3 + 500
	sgHPBeforeShot3 := sg.HP.String()
	stepSniperRange(ar, fc, tShot3Shift, tShot3Shift+100)
	if sg.HP.String() == sgHPBeforeShot3 {
		t.Fatalf("expected Shot 3 strip to hit burrowed StoneGod after ShiftAll windup")
	}

	// 5. Verify 3000ms Space expiration after Shot 2 with ShiftAll.
	tSpace2 := tShot3Shift + 15000
	stepSniperRange(ar, fc, tShot3Shift+100, tSpace2)
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tSpace2)
	ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), tSpace2)
	tS2 := tSpace2 + 1260
	stepSniperRange(ar, fc, tSpace2, tS2)
	ar.HandleInput(snp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), tS2)
	ar.ShiftAll(2000)
	stepSniperRange(ar, fc, tS2+2000, tS2+2000+2900)
	if !snp.HasBuff(376303, tS2+2000+2900) {
		t.Fatalf("expected 376303 still active at +2900ms after ShiftAll")
	}
	pktsExpire := stepSniperRange(ar, fc, tS2+2000+2900, tS2+2000+3000)
	if snp.HasBuff(376303, tS2+2000+3000) {
		t.Fatalf("expected Space to expire at +3000ms")
	}
	if skills := sniperS1579Skills(pktsExpire); len(skills) != 2 || skills[0] != 376100 || skills[1] != 376151 {
		t.Fatalf("expected S1579 [376100, 376151] on Space timeout while stationary >= 1500ms, got %v", skills)
	}
}

func TestSniperParityRMineFriendlyVisibilityAreaAndShiftAll(t *testing.T) {
	ar, fc, snp, enemy := setupSniperArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	ar.FlushPackets()

	// Cast R (slot 10): 100ms windup, spawns 376401 visible ONLY to camp 1.
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	pkts := stepSniperRange(ar, fc, now, now+100)
	sawFriendlyMine := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if ev, err := arena.DecodeSpawnObject(p.Payload); err == nil && ev.TemplateID == 376401 {
				sawFriendlyMine = true
				if p.ViewerID != snp.ID {
					t.Fatalf("expected hidden R mine 376401 S1556 ViewerID=%d (friendly-only), got %d", snp.ID, p.ViewerID)
				}
			}
		}
	}
	if !sawFriendlyMine {
		t.Fatalf("expected friendly S1556 spawn for R mine 376401")
	}

	// Pause via ShiftAll(+5000ms) while mine is armed: mine must survive past original 15s and trigger when enemy walks in!
	ar.ShiftAll(5000)
	tShifted := now + 100 + 5000
	stepSniperRange(ar, fc, tShifted, tShifted+14000)
	tTrigger := tShifted + 14000
	// Move enemy onto mine (444, 612).
	enemy.Position = geometry.IntPoint{X: 460, Y: 612}
	enemyHPBefore := enemy.HP.String()
	pktsTrig := stepSniperRange(ar, fc, tTrigger, tTrigger+20)
	tTrigAt := tTrigger + 20
	if !enemy.HasBuff(376404, tTrigAt) {
		t.Fatalf("expected R mine trigger to apply 376404 slow after ShiftAll (mine must still be armed)")
	}
	// Check 376402 triggered mine broadcast publicly (ViewerID == 0).
	sawPublicTriggered := false
	for _, p := range pktsTrig {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if ev, err := arena.DecodeSpawnObject(p.Payload); err == nil && ev.TemplateID == 376402 {
				sawPublicTriggered = true
				if p.ViewerID != 0 {
					t.Fatalf("expected triggered mine 376402 S1556 public (ViewerID=0), got %d", p.ViewerID)
				}
			}
		}
	}
	if !sawPublicTriggered {
		t.Fatalf("expected public S1556 spawn for triggered mine 376402")
	}

	// Verify blast after 1000ms damages enemy and applies mark 376410 without revealing concealed Sniper.
	if !snp.HasBuff(376111, tTrigAt) {
		t.Fatalf("expected Sniper to remain concealed before trap blast")
	}
	stepSniperRange(ar, fc, tTrigAt, tTrigAt+1000)
	tBlast := tTrigAt + 1000
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected R mine blast to damage enemy after 1000ms delay")
	}
	if !enemy.HasBuff(376410, tBlast) {
		t.Fatalf("expected R mine blast to apply Sniper mark 376410")
	}
	if !snp.HasBuff(376111, tBlast) {
		t.Fatalf("expected R mine blast NOT to break Sniper stealth (on_combat no-op)")
	}

	// Verify Falcon radar ClearHiddenTraps removes armed trap without triggering blast.
	stepSniperRange(ar, fc, tBlast, tBlast+1000)
	tR2 := tBlast + 1000
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), tR2)
	stepSniperRange(ar, fc, tR2, tR2+100)
	beh := snp.Behavior.(*tanks.SniperBehavior)
	beh.ClearHiddenTraps(ar, geometry.Point{X: 444, Y: 612}, 192)
	enemy.Position = geometry.IntPoint{X: 444, Y: 612}
	enemyHPAfterClear := enemy.HP.String()
	stepSniperRange(ar, fc, tR2+100, tR2+1300)
	if enemy.HP.String() != enemyHPAfterClear {
		t.Fatalf("expected ClearHiddenTraps to disarm trap without dealing damage")
	}

	// Verify S1583 interrupt packet when stunned during R ready windup.
	stepSniperRange(ar, fc, tR2+1300, tR2+9000)
	tR3 := tR2 + 9000
	ar.FlushPackets()
	ar.HandleInput(snp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), tR3)
	// Stun Sniper (376210 has nEffectType=30).
	snp.ApplyBuff(ar, arena.BuffSpec{TemplateID: 376210, SourceID: enemy.ID}, tR3+20)
	if beh.IsReady() {
		t.Fatalf("expected stun to interrupt R windup")
	}
	sawInterrupt := false
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			if ev, err := arena.DecodeInterrupt(p.Payload); err == nil && ev.OwnerID == uint32(snp.ID) && ev.SkillID == 376401 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet for R windup")
	}
}
