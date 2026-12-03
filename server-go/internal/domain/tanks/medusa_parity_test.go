package tanks_test

import (
	"encoding/binary"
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

func encodeMedusaAimPayload(sceneID uint32, x, y int16) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return buf
}

func medusaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMedusaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "medusa-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1058, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMedusa, err := cat.TankStats(10000058, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000058): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Medusa", TankID: 10000058, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMedusa, Loadout: loadout, Behavior: tanks.NewBehavior(10000058, cat),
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

func TestMedusaBehaviorCapabilitiesCrystalCDRSpeedOverrideAndStealthGaze(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMedusaArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MedusaBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 2 {
		t.Fatalf("expected initial E charges == 2, got %+v", cs)
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("MedusaBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> charge skill inter-cast CD stays 3000ms, charge regen gets 20% CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+3000 {
		t.Fatalf("expected charge-skill slot 1 inter-cast CD (%d), got %d", now+3000, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 1 || cs.NextCharge.AtMS != now+6400 {
		t.Fatalf("expected 1 charge and NextCharge %d, got charges=%v next=%d", now+6400, cs.Charges, cs.NextCharge.AtMS)
	}

	// Stealth enemy, then cast slot 10 (R gaze) -> IsReady() == true, SpeedOverride (0, true), 20% CDR, hits stealthed enemy!
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+50)
	hpBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Medusa IsReady() == true during R gaze windup")
	}
	if so, ok := p1.Behavior.(interface {
		SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
	}); !ok {
		t.Fatalf("expected MedusaBehavior to implement SpeedOverride")
	} else if spd, ov := so.SpeedOverride(ar, p1, now+100); !ov || spd != 0 {
		t.Fatalf("expected SpeedOverride (0, true) during R windup, got (%v, %v)", spd, ov)
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+100+8000 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+100+8000, cdEnd)
	}
	_ = medusaAdvanceTo(ar, fc, now+700)
	if p2.HP.String() == hpBefore {
		t.Fatalf("expected Medusa R gaze to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

func TestMedusaResourceProviderCurseStacksAndDrainMPEvenWhenMaxMPZero(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "medusa-curse-rp",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1058, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMedusa, _ := cat.TankStats(10000058, 5, 0)
	sIchigo, _ := cat.TankStats(10000064, 5, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Medusa", TankID: 10000058, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMedusa, Behavior: tanks.NewBehavior(10000058, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Ichigo", TankID: 10000064, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sIchigo, Behavior: tanks.NewBehavior(10000064, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)

	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("MedusaBehavior must implement arena.ResourceProvider")
	}
	if p1.MP != 150 || p1.MaxMP != 150 {
		t.Fatalf("expected initial Medusa MP=150/150, got %d/%d", p1.MP, p1.MaxMP)
	}
	rp.AddResource(ar, p1, -60, now)
	if p1.MP != 90 {
		t.Fatalf("expected AddResource(-60) -> MP=90, got %d", p1.MP)
	}
	// DoraTravel must NOT suppress Medusa resource regen/gain (only NoelBoxID does, matching Python _resource).
	p1.DoraTravel = 999
	rp.AddResource(ar, p1, 10, now)
	if p1.MP != 100 {
		t.Fatalf("expected DoraTravel NOT to suppress AddResource, got MP=%d", p1.MP)
	}
	p1.DoraTravel = 0
	// NoelBoxID MUST suppress AddResource.
	p1.NoelBoxID = 888
	rp.AddResource(ar, p1, 10, now)
	if p1.MP != 100 {
		t.Fatalf("expected NoelBoxID to suppress AddResource, got MP=%d", p1.MP)
	}
	p1.NoelBoxID = 0

	// Periodic 3000ms regen restores +10 MP (even with buff 357402 active, since only NoelBoxID suppresses _resource).
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, now+2900)
	_ = medusaAdvanceTo(ar, fc, now+3020)
	if p1.MP != 110 {
		t.Fatalf("expected +10 MP regen at +3000ms -> 110, got %d", p1.MP)
	}
	_ = medusaAdvanceTo(ar, fc, now+3600)

	// Basic attack against Ichigo (whose MaxMP is 0 in TankActor, but implements ResourceProvider with MP=150):
	// drains 5 MP from Ichigo and grants +5 MP to Medusa; 5 hits petrify (333125) and keep 5 stacks of 333112.
	p1.MP = 100
	p2.MP = 100
	if p2.MaxMP != 0 {
		t.Fatalf("precondition: expected Ichigo MaxMP==0, got %d", p2.MaxMP)
	}
	tHit1 := fc.Now().UnixMilli() // now + 3600 (next regen is at now + 6000)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tHit1)
	_ = medusaAdvanceTo(ar, fc, tHit1+300)
	if p2.MP != 95 {
		t.Fatalf("expected 1st Medusa basic hit to drain 5 MP from Ichigo ResourceProvider (100 -> 95), got %d", p2.MP)
	}
	if p1.MP != 105 {
		t.Fatalf("expected 1st basic hit to grant +5 MP to Medusa (100 -> 105), got %d", p1.MP)
	}
	_ = medusaAdvanceTo(ar, fc, tHit1+1200)
	for hit := 2; hit <= 5; hit++ {
		tHit := fc.Now().UnixMilli()
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
			DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
		}), tHit)
		stepMS := int64(1200)
		if hit == 5 {
			// 333125 petrify only lasts 500ms; inspect right after projectile impact.
			stepMS = 200
		}
		_ = medusaAdvanceTo(ar, fc, tHit+stepMS)
	}
	tAfter5 := fc.Now().UnixMilli()
	if !p2.HasBuff(333125, tAfter5) {
		t.Fatalf("expected 5th curse hit to apply petrify buff 333125")
	}
	if inst, ok := p2.BuffByTemplate(333112, tAfter5); !ok || inst.Stacks != 5 {
		t.Fatalf("expected 333112 penetration debuff to remain at 5 stacks on 5th hit, got ok=%v inst=%+v", ok, inst)
	}
	// 6th hit after petrify expires restarts curse marks at 333121 while preserving 5 stacks of 333112.
	_ = medusaAdvanceTo(ar, fc, tAfter5+1100)
	t6 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), t6)
	_ = medusaAdvanceTo(ar, fc, t6+300)
	tAfter6 := fc.Now().UnixMilli()
	if !p2.HasBuff(333121, tAfter6) {
		t.Fatalf("expected 6th hit to restart mark sequence at 333121")
	}
	if inst, ok := p2.BuffByTemplate(333112, tAfter6); !ok || inst.Stacks != 5 {
		t.Fatalf("expected 333112 to stay at 5 stacks on 6th hit, got ok=%v inst=%+v", ok, inst)
	}
}

func TestMedusaEBounceChainRefundAndBorrowedModeIsolation(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "medusa-e-bounce",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1058, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMedusa, _ := cat.TankStats(10000058, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	sKakashi, _ := cat.TankStats(10000055, 5, 0)

	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Medusa", TankID: 10000058, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sMedusa, Behavior: tanks.NewBehavior(10000058, cat),
	})
	e1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "E1", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 460, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "E2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	kaka := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 700, Y: 612},
		Stats: sKakashi, Behavior: tanks.NewBehavior(10000055, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(e1, now)
	ar.AddActor(e2, now)
	ar.AddActor(kaka, now)

	hp1Before, hp2Before, hp3Before := e1.HP.String(), e2.HP.String(), kaka.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(e1.ID), DX: int16(e1.Position.X), DY: int16(e1.Position.Y),
	}), now)

	// ShiftAll mid-flight pauses/resumes E projectile & charge deadline without drift.
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)

	_ = medusaAdvanceTo(ar, fc, fc.Now().UnixMilli()+1500)
	if e1.HP.String() == hp1Before || e2.HP.String() == hp2Before || kaka.HP.String() == hp3Before {
		t.Fatalf("expected E to bounce across all 3 enemies, HP before=(%s,%s,%s) after=(%s,%s,%s)",
			hp1Before, hp2Before, hp3Before, e1.HP.String(), e2.HP.String(), kaka.HP.String())
	}
	// 3 hits => 3 * 800ms = 2400ms reduction off 8000ms charge regen (now + 2000 shift + 5600 = now + 7600).
	cs1, _ := p1.Cooldowns.Get(1)
	wantNext := now + 2000 + 8000 - 3*800
	if !cs1.NextCharge.Active || cs1.NextCharge.AtMS != wantNext {
		t.Fatalf("expected E NextCharge=%d after 3 hits + 2000ms ShiftAll, got %+v", wantNext, cs1.NextCharge)
	}
	_ = medusaAdvanceTo(ar, fc, wantNext+20)
	cs1, _ = p1.Cooldowns.Get(1)
	if cs1.Charges.Available != 2 || cs1.NextCharge.Active {
		t.Fatalf("expected E charges regenerated to 2, got avail=%d next=%+v", cs1.Charges.Available, cs1.NextCharge)
	}

	// Borrowed-mode isolation (SetBorrowedMode(true) per borrowed_e_rules.py: 58: ('_curse',)):
	// verify MedusaBehavior in borrowed mode skips _curse (333112/333121 and +5 MP steal),
	// while still dealing E damage, bouncing 333211, and draining 10 MP from targets.
	donorBeh := tanks.NewBehavior(10000058, cat)
	bb, ok := donorBeh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("MedusaBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	borrowedCaster := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "BorrowedMedusa", TankID: 10000058, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 700, Y: 612},
		Stats: sMedusa, Behavior: donorBeh,
	})
	_ = medusaAdvanceTo(ar, fc, now+8100)
	ar.AddActor(borrowedCaster, fc.Now().UnixMilli())
	p1.Position = geometry.IntPoint{X: 600, Y: 612}
	p1.MP = 100
	borrowedCaster.MP = 100
	p1HPBefore := p1.HP.String()
	ar.HandleInput(borrowedCaster.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p1.ID), DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), fc.Now().UnixMilli())
	_ = medusaAdvanceTo(ar, fc, fc.Now().UnixMilli()+600)
	tCheck := fc.Now().UnixMilli()
	if p1.HP.String() == p1HPBefore {
		t.Fatalf("expected borrowed-mode Medusa E to damage target, HP stayed %s", p1HPBefore)
	}
	if p1.HasBuff(333112, tCheck) || p1.HasBuff(333121, tCheck) {
		t.Fatalf("borrowed-mode Medusa E must NOT apply _curse (333112/333121) onto target")
	}
	if p1.MP != 90 {
		t.Fatalf("expected borrowed-mode E to still drain 10 MP from target (100 -> 90), got %d", p1.MP)
	}
	if borrowedCaster.MP != 100 {
		t.Fatalf("borrowed-mode Medusa E must NOT steal +5 MP via _curse, caster MP=%d (want 100)", borrowedCaster.MP)
	}
}

func TestMedusaSpaceChannelAimDecaySilenceDeathAndRespawn(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "medusa-space-lifecycle",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1058, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMedusa, _ := cat.TankStats(10000058, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Medusa", TankID: 10000058, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMedusa, Behavior: tanks.NewBehavior(10000058, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)

	// Cast Space (slot 2) toward p2.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.IsChannelingOrReady() {
		t.Fatalf("expected Medusa IsChannelingOrReady() == true during Space channel")
	}
	if ch, ok := p1.Behavior.(interface{ IsChanneling() bool }); !ok || !ch.IsChanneling() {
		t.Fatalf("expected MedusaBehavior.IsChanneling() == true during Space channel")
	}
	// Space shield 333301 grants energy damage immunity while physical damage still hurts.
	hpStart := p2.HP.String()
	p1HPBefore := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolEnergy}, now+100)
	if p1.HP.String() != p1HPBefore {
		t.Fatalf("expected Space 333301 to immunize energy damage, HP %s -> %s", p1HPBefore, p1.HP.String())
	}
	// Basic attack (slot 0) and Space (slot 2) are sealed by 333304.
	if !p1.SkillSealed(ar, 0, now+100) || !p1.SkillSealed(ar, 2, now+100) {
		t.Fatalf("expected Space 333304 to seal slots 0 and 2")
	}
	// Steer via MsgCBattleAim (514) toward p2 moved south, then advance past +500ms tick.
	p2.Position = geometry.IntPoint{X: 444, Y: 720}
	ar.HandleInput(p1.ID, protocol.MsgCBattleAim, encodeMedusaAimPayload(ar.SceneID, 444, 720), now+200)
	_ = medusaAdvanceTo(ar, fc, now+800)
	if p2.HP.String() == hpStart {
		t.Fatalf("expected steered Space volley at +500ms to hit moved enemy")
	}
	// All 3 snakes in the steered volley hit p2 at 108px range: -25 MP (channel) + 3*5 MP (3 curses) = 140 MP.
	if p1.MP != 140 {
		t.Fatalf("expected Space tick (-25 MP) + 3 snake hits (+15 MP) -> 140, got %d", p1.MP)
	}
	if !p2.HasBuff(333123, fc.Now().UnixMilli()) {
		t.Fatalf("expected 3 Space snake hits to apply 3 curse stacks (333123)")
	}

	// External silence (318302) interrupts Space channel in Update and sets slot 2 CD (15000ms).
	tSil := fc.Now().UnixMilli()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 318302, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, tSil)
	_ = medusaAdvanceTo(ar, fc, tSil+20)
	if p1.IsChannelingOrReady() {
		t.Fatalf("expected external silence to end Medusa Space channel")
	}
	if cd2 := p1.CooldownEnd(2); cd2 < tSil+15000 {
		t.Fatalf("expected slot 2 cooldown >= %d after endChannel, got %d", tSil+15000, cd2)
	}

	// Cast R gaze (slot 10), then kill Medusa during windup -> S1583 interrupt emitted, IsReady clears, respawn resets MP & passives.
	_ = medusaAdvanceTo(ar, fc, tSil+1100)
	tR := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tR)
	if !p1.IsChannelingOrReady() {
		t.Fatalf("expected IsChannelingOrReady() == true during R windup")
	}
	_ = ar.FlushPackets()
	p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolPhysical}, tR+50)
	pkts := ar.FlushPackets()
	if p1.Alive || p1.IsChannelingOrReady() {
		t.Fatalf("expected dead Medusa with IsChannelingOrReady()==false, alive=%v ready=%v", p1.Alive, p1.IsChannelingOrReady())
	}
	sawInterrupt := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 333401 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet for 333401 on death during R windup")
	}
	// Advance past respawn delay (2000ms) -> Generation increments, MP=150, passives 333101/333102 re-applied.
	genBefore := p1.Generation
	_ = medusaAdvanceTo(ar, fc, tR+2200)
	tResp := fc.Now().UnixMilli()
	if !p1.Alive || p1.Generation != genBefore+1 || p1.MP != 150 {
		t.Fatalf("expected Medusa respawned with gen=%d MP=150, got alive=%v gen=%d MP=%d", genBefore+1, p1.Alive, p1.Generation, p1.MP)
	}
	if !p1.HasBuff(333101, tResp) || !p1.HasBuff(333102, tResp) {
		t.Fatalf("expected passives 333101 and 333102 re-applied on respawn")
	}
}
