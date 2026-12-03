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

func mikasaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMikasaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "mikasa-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1078, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMikasa, err := cat.TankStats(10000078, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000078): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Mikasa", TankID: 10000078, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMikasa, Loadout: loadout, Behavior: tanks.NewBehavior(10000078, cat),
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

func TestMikasaBehaviorCapabilitiesChargeRegenAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMikasaArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MikasaBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 3 {
		t.Fatalf("expected initial E charges == 3, got %+v", cs)
	}
	if cs, ok := p1.Cooldowns.Get(2); !ok || cs.Charges == nil || cs.Charges.Available != 3 {
		t.Fatalf("expected initial Space charges == 3, got %+v", cs)
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("MikasaBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> charge skill inter-cast CD stays 1500ms, charge regen gets 20% CDR (4000ms -> 3200ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+1500 {
		t.Fatalf("expected charge-skill slot 1 inter-cast CD (%d), got %d", now+1500, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 2 || cs.NextCharge.AtMS != now+3200 {
		t.Fatalf("expected 2 charges and NextCharge %d, got charges=%v next=%d", now+3200, cs.Charges, cs.NextCharge.AtMS)
	}

	// Advance 3300ms -> verify eNextCharge registered in OnSpawn regenerated E back to 3 charges.
	_ = mikasaAdvanceTo(ar, fc, now+3300)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 {
		t.Fatalf("expected E charge regen back to 3 after 3200ms, got %d", cs.Charges.Available)
	}

	// Slot 10 (R) -> IsReady() == true during 150ms windup.
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now2)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Mikasa IsReady() == true during R windup")
	}
	_ = mikasaAdvanceTo(ar, fc, now2+4500)
}

func TestMikasaResourceStasisAndBasicInverseArmor(t *testing.T) {
	ar, fc, p1, p2 := setupMikasaArena(t, nil)
	now := fc.Now().UnixMilli()

	if p1.MP != 150 {
		t.Fatalf("expected Mikasa initial MP == 150, got %d", p1.MP)
	}
	if !p1.HasBuff(352101, now) {
		t.Fatalf("expected passive buff 352101 on spawn")
	}
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("MikasaBehavior must implement arena.ResourceProvider")
	}

	// Spend 50 MP via E cast (aimed right along y=612 where no wall is within 720px so it misses).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p1.Position.X + 200), DY: int16(p1.Position.Y),
	}), now)
	if p1.MP != 100 {
		t.Fatalf("expected MP == 100 after E cast, got %d", p1.MP)
	}

	// DoraTravel must NOT suppress AddResource; NoelBoxID must suppress it.
	p1.DoraTravel = 1
	rp.AddResource(ar, p1, 5, now)
	p1.DoraTravel = 0
	if p1.MP != 105 {
		t.Fatalf("expected DoraTravel not to suppress AddResource (got %d)", p1.MP)
	}
	p1.NoelBoxID = 999
	rp.AddResource(ar, p1, 5, now)
	p1.NoelBoxID = 0
	if p1.MP != 105 {
		t.Fatalf("expected NoelBoxID to suppress AddResource (got %d)", p1.MP)
	}

	// Wait for 1000ms passive regen (+5 MP).
	_ = mikasaAdvanceTo(ar, fc, now+1000)
	if p1.MP != 110 {
		t.Fatalf("expected 1000ms passive MP regen to 110, got %d", p1.MP)
	}

	// Basic attack (C510) hits p2: +5 MP on hit and exact Python InverseArmor damage (309.178).
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	}), now2)
	_ = mikasaAdvanceTo(ar, fc, now2+200)
	if p1.MP != 115 {
		t.Fatalf("expected basic hit to grant +5 MP (to 115), got %d", p1.MP)
	}
	wantHP := "2506.822" // 2816 - 309.178
	if p2.HP.Text('f') != wantHP {
		t.Fatalf("expected enemy HP %s after InverseArmor basic hit, got %s", wantHP, p2.HP.Text('f'))
	}
}

func TestMikasaEHookLatchDashBuffsSpaceCritAndMoveEvent(t *testing.T) {
	ar, fc, p1, p2 := setupMikasaArena(t, nil)
	// Place Mikasa below wall (504, 432, 936, 504) with enemy in path.
	p1.Position = geometry.IntPoint{X: 720, Y: 640}
	p2.Position = geometry.IntPoint{X: 720, Y: 580}
	now := fc.Now().UnixMilli()

	// Fire E hook straight up into wall y=504.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 720, DY: 460,
	}), now)
	if !p1.HasBuff(352201, now) || !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected 352201 root and Blocked during hook flight")
	}

	// Step until hook latches onto wall y=504 (distance 136px at 1800px/s -> ~80ms).
	pkts := mikasaAdvanceTo(ar, fc, now+100)
	var dashMoves []arena.MoveEvent
	var blownCount int
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			t.Fatalf("DecodeSceneUpdate: %v", err)
		}
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(p1.ID) && mv.Kind == 3 {
				dashMoves = append(dashMoves, mv)
			}
		}
		blownCount += len(sc.BlownBullets)
	}
	if blownCount != 1 {
		t.Fatalf("expected 1 blown hook bullet on wall latch, got %d", blownCount)
	}
	if len(dashMoves) != 1 {
		t.Fatalf("expected exactly 1 dash MoveEvent on latch (no duplicate origin MoveEvent), got %d: %+v", len(dashMoves), dashMoves)
	}
	if dashMoves[0].Direction != 8 || dashMoves[0].Speed != 720 || dashMoves[0].Y >= 640 {
		t.Fatalf("unexpected dash MoveEvent: %+v", dashMoves[0])
	}

	tLatch := fc.Now().UnixMilli()
	if !p1.HasBuff(352502, tLatch) || !p1.HasBuff(352504, tLatch) || !p1.HasBuff(352601, tLatch) {
		t.Fatalf("expected 352502/352504/352601 active after latch")
	}
	if !p1.CCImmune(ar, true, tLatch) {
		t.Fatalf("expected CCImmune(slow=true) during E dash")
	}
	// Hostile stun should be rejected while dashing.
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: p2.ID}, tLatch); applied {
		t.Fatalf("expected hostile stun to be rejected during dash CCImmune")
	}

	// Cast Space DURING dash (with 352502 active -> 2x crit + lifesteal + 352302 stack 1).
	// First damage Mikasa slightly so we observe 50% lifesteal.
	p1.HP = pycompat.MustDecimal("3000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 720, DY: 580,
	}), tLatch)
	if !p2.HasBuff(352302, tLatch) {
		t.Fatalf("expected Space to apply 352302 mark on p2")
	}
	bMark, _ := p2.BuffByTemplate(352302, tLatch)
	if bMark.Stacks != 1 {
		t.Fatalf("expected 352302 stacks == 1, got %d", bMark.Stacks)
	}
	// Verify Space lifesteal healed Mikasa above 3000.
	if p1.HP.Cmp(pycompat.MustDecimal("3000")) <= 0 {
		t.Fatalf("expected Space 50%% lifesteal to heal Mikasa above 3000, got %s", p1.HP.Text('f'))
	}

	// Advance past dash end (~140ms total -> tLatch + 200ms).
	pktsEnd := mikasaAdvanceTo(ar, fc, tLatch+200)
	var expiredHook int
	for _, pkt := range pktsEnd {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				expiredHook += len(sc.ExpiredBullets)
			}
		}
	}
	if expiredHook != 1 {
		t.Fatalf("expected hook line ExpiredBullets on dash completion, got %d", expiredHook)
	}
	if p1.HasBuff(352601, fc.Now().UnixMilli()) {
		t.Fatalf("expected 352601 removed when dash completes")
	}
	if !p2.HasBuff(352602, fc.Now().UnixMilli()) {
		t.Fatalf("expected dash contact to apply 352602 slow on p2")
	}

	// Verify 352504 reduces incoming non-basic skill damage by 50%.
	hpBefore := p1.HP
	outReduced, _ := p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{
		School:      combatmath.SchoolEnergy,
		IgnoreArmor: true,
		Basic:       false,
	}, fc.Now().UnixMilli())
	if outReduced.Result.HPLoss.Text('f') != "100.000" {
		t.Fatalf("expected 352504 to reduce non-basic damage 200 -> 100.000, got %s (hpBefore=%s)", outReduced.Result.HPLoss.Text('f'), hpBefore.Text('f'))
	}

	// Cast 2nd Space at tLatch + 1600ms (352502 expired at +1000ms, 352302 stack 1 active -> 1.25x non-crit).
	_ = mikasaAdvanceTo(ar, fc, tLatch+1600)
	tSpace2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 720, DY: 580,
	}), tSpace2)
	bMark2, ok := p2.BuffByTemplate(352302, tSpace2)
	if !ok || bMark2.Stacks != 2 {
		t.Fatalf("expected 352302 stacks == 2 after second Space, got %+v", bMark2)
	}
}

func TestMikasaRStunCastCleanseShieldCooldownAndDeath(t *testing.T) {
	ar, fc, p1, p2 := setupMikasaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Apply both an iAspect=-1 stun (216) and a hostile iAspect=1 stun (511205).
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: p2.ID}, now)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 511205, SourceID: p2.ID}, now)
	if !p1.HasBuff(216, now) || !p1.HasBuff(511205, now) {
		t.Fatalf("expected both 216 and 511205 stuns active on Mikasa")
	}

	// R (slot 10) must be castable while stunned and immediately cleanse both hostile CCs.
	p1.MP = 20
	pktsCast := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X + 200), DY: int16(p1.Position.Y),
	}), now)
	if len(pktsCast) == 0 {
		t.Fatalf("expected R cast to succeed while stunned")
	}
	if p1.HasBuff(216, now) || p1.HasBuff(511205, now) {
		t.Fatalf("expected R cleanse to clear both iAspect=-1 (216) and hostile iAspect=1 (511205)")
	}

	// Interrupt during 150ms windup via external Interrupt -> emits S1583, clears ready, no R cooldown.
	p1.Behavior.Interrupt(ar, p1, "cc", now+50)
	flushed := ar.FlushPackets()
	sawInterrupt := false
	for _, pkt := range flushed {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 352401 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected MsgSBattleInterrupt(352401) when R windup interrupted")
	}
	if p1.CooldownEnd(10) > now+50 {
		t.Fatalf("expected no R cooldown when windup interrupted, got %d", p1.CooldownEnd(10))
	}

	// Recast R and let 150ms windup complete.
	tR := now + 100
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X + 200), DY: int16(p1.Position.Y),
	}), tR)
	pktsWindup := mikasaAdvanceTo(ar, fc, tR+150)
	var rMoves []arena.MoveEvent
	for _, pkt := range pktsWindup {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, mv := range sc.Moves {
					if mv.Owner == uint32(p1.ID) && mv.Kind == 3 {
						rMoves = append(rMoves, mv)
					}
				}
			}
		}
	}
	if len(rMoves) != 1 || rMoves[0].Direction != 8 || rMoves[0].Speed != 960 {
		t.Fatalf("expected exactly 1 R dash MoveEvent (dir=8, speed=960), got %+v", rMoves)
	}
	tActive := fc.Now().UnixMilli()
	if p1.MP != 95 {
		t.Fatalf("expected R windup completion to restore +75 MP (20 -> 95), got %d", p1.MP)
	}
	if !p1.HasBuff(352404, tActive) || !p1.HasBuff(352405, tActive) || !p1.HasBuff(352406, tActive) || !p1.HasBuff(352407, tActive) {
		t.Fatalf("expected 352404/352405/352406/352407 active after R windup")
	}
	if !p1.CCImmune(ar, true, tActive) {
		t.Fatalf("expected CCImmune(slow=true) during R 352404")
	}
	if p1.CooldownEnd(10) > tActive {
		t.Fatalf("expected R cooldown NOT to start while shield 352406 is active")
	}

	// Break 352406 shield (25% of 3648 = 912) -> immediately starts 7000ms CD and removes 352404/352405/352407.
	tBreak := tActive + 200
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(1000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, tBreak)
	if p1.HasBuff(352406, tBreak) || p1.HasBuff(352404, tBreak) || p1.HasBuff(352405, tBreak) || p1.HasBuff(352407, tBreak) {
		t.Fatalf("expected shield break to end reload and remove 352404/352405/352407")
	}
	if p1.CooldownEnd(10) != tBreak+7000 {
		t.Fatalf("expected R cooldown %d after shield break, got %d", tBreak+7000, p1.CooldownEnd(10))
	}

	// Wait for R cooldown and verify death while 352406 is active also triggers endReload + clean respawn.
	_ = mikasaAdvanceTo(ar, fc, tBreak+7100)
	tR2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X - 200), DY: int16(p1.Position.Y),
	}), tR2)
	_ = mikasaAdvanceTo(ar, fc, tR2+150)
	tKill := fc.Now().UnixMilli()
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(10000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, tKill)
	if p1.Alive {
		t.Fatalf("expected Mikasa dead after lethal true damage")
	}
	if p1.CooldownEnd(10) != tKill+7000 {
		t.Fatalf("expected death during reload to start R cooldown %d, got %d", tKill+7000, p1.CooldownEnd(10))
	}
	_ = mikasaAdvanceTo(ar, fc, tKill+p1.RespawnDelayMS+100)
	if !p1.Alive || p1.MP != 150 || !p1.HasBuff(352101, fc.Now().UnixMilli()) {
		t.Fatalf("expected clean respawn with MP=150 and passive 352101")
	}
}

func TestMikasaGuildReduceENextChargeAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupMikasaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spend 2 E charges so eCount == 1 and eNextCharge == now + 4000.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y + 200),
	}), now)
	_ = mikasaAdvanceTo(ar, fc, now+1500)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y + 200),
	}), now+1500)
	cs, _ := p1.Cooldowns.Get(1)
	if cs.Charges.Available != 1 {
		t.Fatalf("expected 1 E charge after 2 casts, got %d", cs.Charges.Available)
	}

	// ShiftAll (+5000ms) while pausing, then advance fake clock by 5000ms to match resumed timeline.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()
	p1.Update(ar, shiftedNow)
	csAfterShift, _ := p1.Cooldowns.Get(1)
	if csAfterShift.Charges.Available != 1 {
		t.Fatalf("expected ShiftAll(5000) to preserve charge wait without premature regen, got %d", csAfterShift.Charges.Available)
	}

	// Guild 3300 ENextChargeReducer reduces eNextCharge by 10000ms clamped at shiftedNow -> +1 charge on Update.
	red, ok := p1.Behavior.(arena.ENextChargeReducer)
	if !ok {
		t.Fatalf("MikasaBehavior must implement arena.ENextChargeReducer")
	}
	red.ReduceENextCharge(ar, p1, 10000, shiftedNow)
	p1.Update(ar, shiftedNow)
	csAfterGuild, _ := p1.Cooldowns.Get(1)
	if csAfterGuild.Charges.Available != 2 {
		t.Fatalf("expected ReduceENextCharge + Update to restore 1 E charge (to 2), got %d", csAfterGuild.Charges.Available)
	}
}
