package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func mermaidAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMermaidArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "mermaid-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1065, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMermaid, err := cat.TankStats(10000065, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000065): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Mermaid", TankID: 10000065, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMermaid, Loadout: loadout, Behavior: tanks.NewBehavior(10000065, cat),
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

func TestMermaidBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMermaidArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MermaidBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("MermaidBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+6400, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 500ms windup, 20% crystal CDR (25000ms -> 20000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Mermaid IsReady() == true during Space windup")
	}
	if cdEnd := p1.CooldownEnd(2); cdEnd != now+100+20000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now+100+20000, cdEnd)
	}
	_ = mermaidAdvanceTo(ar, fc, now+1000)
}

func TestMermaidSlot1GeyserLifecycle(t *testing.T) {
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	castPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if len(castPkts) == 0 {
		t.Fatalf("expected cast packets for slot 1")
	}

	// Advance to 1000800ms when geyser triggers.
	stepPkts := mermaidAdvanceTo(ar, fc, now+800)

	var (
		sawExpireWarn bool
		spawnIndex    = -1
		removeIndex   = -1
		spawnObjID    uint32
	)

	for idx, p := range stepPkts {
		switch p.MsgID {
		case protocol.MsgSBattleScene:
			u, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate error: %v", err)
			}
			if len(u.ExpiredBullets) > 0 {
				sawExpireWarn = true
			}
			if len(u.Removed) > 0 {
				for _, rem := range u.Removed {
					if spawnObjID != 0 && rem == spawnObjID {
						removeIndex = idx
					}
				}
			}
		case protocol.MsgSBattleSpawnObj:
			sp, err := arena.DecodeSpawnObject(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSpawnObject error: %v", err)
			}
			if sp.TemplateID == 340202 {
				spawnIndex = idx
				spawnObjID = sp.ObjectID
			}
		}
	}

	if !sawExpireWarn {
		t.Fatalf("expected warning object (340201) to be expired in step packets")
	}
	if spawnIndex < 0 {
		t.Fatalf("expected geyser object (340202) spawn packet")
	}
	if removeIndex < 0 {
		t.Fatalf("expected geyser object (340202) remove packet")
	}
	if spawnIndex >= removeIndex {
		t.Fatalf("geyser spawn packet (index %d) must precede remove packet (index %d) so client removes the circle", spawnIndex, removeIndex)
	}
}

func TestMermaidPassiveAndBasicIsolation(t *testing.T) {
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add a second Mermaid ally (p3) to verify 340104 25% damage reduction applies only toward Mermaid (source of 340104).
	sAlly, err := ar.Catalog.TankStats(10000065, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AllyMermaid", TankID: 10000065, TankLevel: 5,
		Camp: 1, Human: false, Position: geometry.IntPoint{X: 444, Y: 700},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000065, ar.Catalog),
	})
	ar.AddActor(p3, now)

	// Pre-mark p2 with 340103 from p1: basic attack (340100) must NOT proc 340103 true dmg or apply 340102/340104.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 340103, SourceID: p1.ID}, now)
	hpBeforeBasic := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+20)
	_ = mermaidAdvanceTo(ar, fc, now+300)
	if p2.HP.String() == hpBeforeBasic {
		t.Fatalf("expected basic 340100 to deal damage")
	}
	if p2.HasBuff(340102, now+300) || p2.HasBuff(340104, now+300) {
		t.Fatalf("basic 340100 must NOT apply passive debuffs 340102/340104")
	}

	// Remove mark, then verify E geyser (skill hit) applies 340102/340103/340104, and second skill hit procs 10% MaxHP true dmg.
	p2.RemoveBuffByTemplate(ar, 340103, now+300)
	baseSpeed := p2.Speed(ar, now+300)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+320)
	_ = mermaidAdvanceTo(ar, fc, now+1120) // erupts at now+320+800 = now+1120
	if !p2.HasBuff(340102, now+1120) || !p2.HasBuff(340103, now+1120) || !p2.HasBuff(340104, now+1120) || !p2.HasBuff(340212, now+1120) {
		t.Fatalf("expected E geyser to apply 340102, 340103, 340104, 340212")
	}
	// Verify decaying slow: -50% at 0ms elapsed, -47% at 500ms, -44% at 1000ms.
	if got := p2.Speed(ar, now+1120); got != float64(pycompat.Round(baseSpeed*0.50)) {
		t.Fatalf("expected 50%% slow at 0ms elapsed (want %.0f, got %.0f)", baseSpeed*0.50, got)
	}
	if got := p2.Speed(ar, now+1620); got != float64(pycompat.Round(baseSpeed*0.53)) {
		t.Fatalf("expected 47%% slow at 500ms elapsed (want %.0f, got %.0f)", baseSpeed*0.53, got)
	}
	if got := p2.Speed(ar, now+2120); got != float64(pycompat.Round(baseSpeed*0.56)) {
		t.Fatalf("expected 44%% slow at 1000ms elapsed (want %.0f, got %.0f)", baseSpeed*0.56, got)
	}

	// Verify 340104 reduces p2's energy damage toward Mermaid (p1) by 25%, but NOT toward AllyMermaid (p3).
	rawTest := pycompat.MustDecimal("100")
	outToMermaid, _ := p2.Damage(ar, p1, rawTest, arena.DamageOptions{School: combatmath.SchoolEnergy}, now+1140)
	outToAlly, _ := p2.Damage(ar, p3, rawTest, arena.DamageOptions{School: combatmath.SchoolEnergy}, now+1140)
	var expectedReduced, quantReduced apd.Decimal
	_ = ar.DecCtx.Mul(&expectedReduced, outToAlly.Result.HPLoss, pycompat.MustDecimal("0.75"))
	qr, _ := ar.Calc.Quantize(&expectedReduced)
	quantReduced = *qr
	if outToMermaid.Result.HPLoss.Cmp(&quantReduced) != 0 {
		t.Fatalf("expected 340104 25%% reduction toward Mermaid (want %s, got %s; unreduced=%s)", quantReduced.String(), outToMermaid.Result.HPLoss.String(), outToAlly.Result.HPLoss.String())
	}

	// Verify R hit on marked p2 deals BOTH energy hit AND 10% MaxHP true damage, and refreshes mark.
	// Compare against unmarked identical hit on a fresh target p4.
	sUnmarked, _ := ar.Catalog.TankStats(10000019, 5, 0)
	p4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Unmarked", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sUnmarked, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p4, now+1200)
	p2HPBeforeR := pycompat.MustDecimal(p2.HP.String())
	p4HPBeforeR := pycompat.MustDecimal(p4.HP.String())
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+2700)
	_ = mermaidAdvanceTo(ar, fc, now+3000)

	var p2Loss, p4Loss, diff, tenPct apd.Decimal
	_ = ar.DecCtx.Sub(&p2Loss, p2HPBeforeR, p2.HP)
	_ = ar.DecCtx.Sub(&p4Loss, p4HPBeforeR, p4.HP)
	_ = ar.DecCtx.Sub(&diff, &p2Loss, &p4Loss)
	_ = ar.DecCtx.Mul(&tenPct, p2.MaxHP, pycompat.MustDecimal("0.1"))
	wantProc, _ := ar.Calc.Quantize(&tenPct)
	if diff.Cmp(wantProc) != 0 {
		t.Fatalf("expected marked target extra damage == 10%% MaxHP (%s), got extra=%s (p2Loss=%s, p4Loss=%s)", wantProc.String(), diff.String(), p2Loss.String(), p4Loss.String())
	}

	// Verify 0 HP loss (fully absorbed by shield) skips passive debuffs and 340103 true dmg proc.
	p4.RemoveBuffByTemplate(ar, 340102, now+3000)
	p4.RemoveBuffByTemplate(ar, 340104, now+3000)
	// Keep 340103 on p4 and give huge shield so E geyser deals 0 HPLoss.
	_ = p4.AddShield(ar, "999999", pycompat.MustDecimal("50000"), combatmath.ShieldAll, 10000, now+3000)
	_ = mermaidAdvanceTo(ar, fc, now+8500)
	p4HPBeforeShielded := p4.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p4.Position.X), DY: int16(p4.Position.Y),
	}), now+8500)
	_ = mermaidAdvanceTo(ar, fc, now+9400)
	if p4.HP.String() != p4HPBeforeShielded {
		t.Fatalf("expected shielded hit with 0 HPLoss not to trigger 340103 true dmg proc, HP %s -> %s", p4HPBeforeShielded, p4.HP.String())
	}
	if p4.HasBuff(340102, now+9400) || p4.HasBuff(340104, now+9400) {
		t.Fatalf("expected 0 HPLoss not to apply 340102/340104")
	}
	if !p4.HasBuff(340212, now+9400) {
		t.Fatalf("expected E geyser knockup 340212 to still apply when damage absorbed by shield")
	}
}

func TestMermaidSpaceWindupInterruptAndWavePierce(t *testing.T) {
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move p2 slightly off-axis within 156px wave radius and add p3 further behind to verify piercing.
	p2.Position = geometry.IntPoint{X: 540, Y: 700} // dist from y=612 is 88px (<= 156px)
	sEnemy, _ := ar.Catalog.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 700, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)
	ar.FlushPackets()

	// 1. Cast Space (slot 2): IsReady()==true, Speed==0, blocks C501 move & C503 E/R.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 700, DY: 612,
	}), now+20)
	if !p1.IsChannelingOrReady() || p1.Speed(ar, now+20) != 0 {
		t.Fatalf("expected IsReady() and Speed==0 during Space windup")
	}
	posBeforeMove := p1.Position
	ar.HandleInput(p1.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: uint16(p1.Position.X), Y: uint16(p1.Position.Y), Direction: 3, SceneID: ar.SceneID,
	}), now+100)
	if p1.Position != posBeforeMove || p1.Motion != nil {
		t.Fatalf("expected C501 move to be blocked during Space windup")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 540, DY: 612,
	}), now+120)
	if p1.CooldownEnd(1) != 0 {
		t.Fatalf("expected C503 E cast to be blocked during Space windup")
	}

	// 2. Stun (340212) interrupts windup, emits S1583 (340301), clears IsReady(), and prevents wave at +500ms.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 340212, SourceID: p2.ID, DurationMS: 200, HasDuration: true}, now+200)
	intrPkts := ar.FlushPackets()
	saw1583 := false
	for _, pkt := range intrPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 340301 {
				saw1583 = true
			}
		}
	}
	if !saw1583 || p1.IsChannelingOrReady() {
		t.Fatalf("expected stun to emit S1583 (340301) and clear IsReady(), saw1583=%v", saw1583)
	}
	p2HPBefore := p2.HP.String()
	_ = mermaidAdvanceTo(ar, fc, now+1000)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("expected cancelled Space windup not to launch wave")
	}

	// 3. Silence (114, mask 4 -> slot 2) without intermediate tick still interrupts at +500ms callback.
	_ = mermaidAdvanceTo(ar, fc, now+26000)
	tCast2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 700, DY: 612,
	}), tCast2)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 114, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, tCast2+100)
	ar.FlushPackets()
	// Jump directly to tCast2+500 (no intermediate Step).
	fc.Set(time.UnixMilli(tCast2 + 500))
	silencePkts := ar.Step(tCast2 + 500)
	sawSilence1583 := false
	for _, pkt := range silencePkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 340301 {
				sawSilence1583 = true
			}
		}
	}
	if !sawSilence1583 || p1.IsChannelingOrReady() || p2.HP.String() != p2HPBefore {
		t.Fatalf("expected silence on due tick to interrupt Space without firing wave")
	}

	// 4. Clean Space cast launches 340301 wave after 500ms, piercing both p2 (off-axis 88px) and p3 (700, 612).
	p1.RemoveBuffByTemplate(ar, 114, tCast2+500)
	_ = mermaidAdvanceTo(ar, fc, tCast2+26000)
	tCast3 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 700, DY: 612,
	}), tCast3)
	p2BeforeWave := p2.HP.String()
	p3BeforeWave := p3.HP.String()
	_ = mermaidAdvanceTo(ar, fc, tCast3+1600)
	if p2.HP.String() == p2BeforeWave || p3.HP.String() == p3BeforeWave {
		t.Fatalf("expected piercing wave to hit both p2 (off-axis 88px) and p3")
	}
	if !p2.HasBuff(340302, tCast3+1600) || !p3.HasBuff(340302, tCast3+1600) {
		t.Fatalf("expected 340302 knockup on both pierced targets")
	}
}

func TestMermaidRBurstShieldRefundAndOrderedAbsorb(t *testing.T) {
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add second enemy close to p2 (within 120px burst) -> R refund must be 3000ms ONCE, shield once.
	sEnemy, _ := ar.Catalog.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 540, DY: 612,
	}), now+20)
	if p1.CooldownEnd(10) != now+20+6000 {
		t.Fatalf("expected base 6000ms R CD, got %d", p1.CooldownEnd(10))
	}
	_ = mermaidAdvanceTo(ar, fc, now+400)
	if p1.CooldownEnd(10) != now+20+3000 {
		t.Fatalf("expected single 3000ms refund (want %d, got %d)", now+20+3000, p1.CooldownEnd(10))
	}
	if !p1.HasBuff(340403, now+400) || p1.ActiveShieldCeil(now+400) <= 0 {
		t.Fatalf("expected 340403 shield granted on R hit")
	}
	if p2.HP.Cmp(p2.MaxHP) >= 0 || p3.HP.Cmp(p3.MaxHP) >= 0 {
		t.Fatalf("expected R burst to damage both p2 and p3")
	}

	// Ordered contact check: p2 in front (x=540) and Zoro (10000077) with 351401 behind (x=640).
	// R orb (340401) must hit p2 and burst BEFORE reaching Zoro; Zoro must NOT absorb R orb prematurely.
	ar2, fc2, m1, front := setupMermaidArena(t, nil)
	t2 := fc2.Now().UnixMilli()
	front.Position = geometry.IntPoint{X: 540, Y: 612}
	sZoro, _ := ar2.Catalog.TankStats(10000077, 5, 0)
	zoro := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Zoro", TankID: 10000077, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 640, Y: 612},
		Stats: sZoro, Behavior: tanks.NewBehavior(10000077, ar2.Catalog),
	})
	ar2.AddActor(zoro, t2)
	zoro.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 351401, SourceID: zoro.ID, DurationMS: 2000, HasDuration: true}, t2)

	frontHPBefore := front.HP.String()
	ar2.HandleInput(m1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 640, DY: 612,
	}), t2+20)
	_ = mermaidAdvanceTo(ar2, fc2, t2+500)
	if front.HP.String() == frontHPBefore {
		t.Fatalf("expected R orb to hit front enemy before reaching Zoro 351401 behind")
	}

	// Space wave (340301) must also hit front enemy at x=540 before being absorbed by Zoro at x=640.
	frontHPBeforeWave := front.HP.String()
	ar2.HandleInput(m1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 640, DY: 612,
	}), t2+520)
	_ = mermaidAdvanceTo(ar2, fc2, t2+2000)
	if front.HP.String() == frontHPBeforeWave {
		t.Fatalf("expected Space wave to hit front enemy before reaching Zoro 351401 behind")
	}
}

func TestMermaidESurvivesDeathBorrowedModeAndShiftAll(t *testing.T) {
	// 1. E geyser survives caster death & clamps range to 600px, and ShiftAll shifts timers cleanly.
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 1044, Y: 612} // exactly 600px away from p1 (444, 612)

	// Aim beyond 600px (1200, 612) -> clamped to (1044, 612).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 1200, DY: 612,
	}), now)

	// Kill p1 at now+200 before geyser erupts at now+800.
	_ = mermaidAdvanceTo(ar, fc, now+200)
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue}, now+200)
	if p1.Alive {
		t.Fatalf("expected p1 to die")
	}

	// Pause/shift clock by +5000ms -> geyser must NOT erupt at old now+800, only at now+5800.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	p2HPBefore := p2.HP.String()
	_ = mermaidAdvanceTo(ar, fc, now+5700)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("expected geyser NOT to erupt before shifted deadline")
	}
	_ = mermaidAdvanceTo(ar, fc, now+5800)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(340212, now+5800) || !p2.HasBuff(340103, now+5800) {
		t.Fatalf("expected E geyser to survive caster death and hit clamped 600px target after ShiftAll")
	}

	// 2. Borrowed mode (Kakashi borrowing Mermaid E): SetBorrowedMode(true) suppresses passive 340103 proc & 340102/340103/340104.
	cat := ar.Catalog
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fc2 := clock.NewFake(time.UnixMilli(2_000_000))
	arB, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "mermaid-borrow", SceneID: 2, MapID: 101, Map: bm, Catalog: cat, Clock: fc2,
	})
	sMermaid, _ := cat.TankStats(10000065, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	beh := tanks.NewBehavior(10000065, cat)
	bb, ok := beh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("MermaidBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	kActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 2001, Name: "BorrowedMermaid", TankID: 10000065, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMermaid, Behavior: beh,
	})
	eActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 2002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	tB := fc2.Now().UnixMilli()
	arB.AddActor(kActor, tB)
	arB.AddActor(eActor, tB)
	// Pre-mark eActor with 340103 from kActor: borrowed mode must NOT proc 340103 true damage or apply 340102/340104.
	eActor.ApplyBuff(arB, arena.BuffSpec{TemplateID: 340103, SourceID: kActor.ID, DurationMS: 5000, HasDuration: true}, tB)
	arB.HandleInput(kActor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arB.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tB)
	_ = mermaidAdvanceTo(arB, fc2, tB+800)
	if !eActor.HasBuff(340212, tB+800) {
		t.Fatalf("expected borrowed E geyser to still apply 340212 knockup")
	}
	if eActor.HasBuff(340102, tB+800) || eActor.HasBuff(340104, tB+800) {
		t.Fatalf("borrowed Mermaid E must NOT apply passive debuffs 340102/340104")
	}
	// Verify no 10% MaxHP true damage proc occurred by comparing HP loss against pure 2.16*iEgAtk energy hit.
	var actualLoss apd.Decimal
	_ = arB.DecCtx.Sub(&actualLoss, eActor.MaxHP, eActor.HP)
	eDummy := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 2003, Name: "Dummy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 800, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	arB.AddActor(eDummy, tB+800)
	var rawEnergy apd.Decimal
	_ = arB.DecCtx.Mul(&rawEnergy, kActor.CombatStat(arB, "iEgAtk", tB), pycompat.MustDecimal("2.16"))
	outEnergy, _ := kActor.Damage(arB, eDummy, &rawEnergy, arena.DamageOptions{School: combatmath.SchoolEnergy}, tB+800)
	if actualLoss.Cmp(outEnergy.Result.HPLoss) != 0 {
		t.Fatalf("borrowed Mermaid E must deal energy damage only (want %s, got %s)", outEnergy.Result.HPLoss.String(), actualLoss.String())
	}
}
