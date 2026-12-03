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

func narutoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupNarutoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "naruto-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1044, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNaruto, err := cat.TankStats(10000044, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000044): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Naruto", TankID: 10000044, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNaruto, Loadout: loadout, Behavior: tanks.NewBehavior(10000044, cat),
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

type narutoTestWaterWallBehavior struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (b *narutoTestWaterWallBehavior) WaterWallRects(_ int64) []geometry.Rect {
	return b.rects
}

type narutoTestUntargetableBehavior struct {
	arena.BaseBehavior
}

func (b *narutoTestUntargetableBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func TestNarutoBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupNarutoArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("NarutoBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("NarutoBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (5000ms -> 4000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4000 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4000, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 500ms windup; Interrupt applies CDR'd 4000ms CD.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Naruto IsReady() == true during Space windup")
	}
	p1.Behavior.Interrupt(ar, p1, "stun", now+200)
	if got := p1.CooldownEnd(2); got != now+200+4000 {
		t.Fatalf("expected 20%% crystal CDR on interrupted slot 2 (%d), got %d", now+200+4000, got)
	}
	_ = narutoAdvanceTo(ar, fc, now+600)
}

func TestNarutoCleanseTargetObserver(t *testing.T) {
	ar, fc, p1, p2 := setupNarutoArena(t, nil)
	now := fc.Now().UnixMilli()

	obs, ok := p1.Behavior.(arena.CleanseTargetObserver)
	if !ok {
		t.Fatalf("NarutoBehavior must implement arena.CleanseTargetObserver")
	}

	// Apply slow mark 318212 to p2 and verify Cleanse removes it and notifies Naruto.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 318212, SourceID: p1.ID, DurationMS: 1500, HasDuration: true}, now)
	if !p2.HasBuff(318212, now) {
		t.Fatalf("expected p2 to have buff 318212")
	}
	p2.Cleanse(ar, now+100)
	if p2.HasBuff(318212, now+100) {
		t.Fatalf("expected p2 to have 318212 removed after Cleanse")
	}
	obs.OnTargetCleanse(ar, p1, p2, now+100)
}

func TestNarutoResourceProviderAndStasisParity(t *testing.T) {
	ar, fc, p1, _ := setupNarutoArena(t, nil)
	now := fc.Now().UnixMilli()

	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("NarutoBehavior must implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, -30, now)
	if p1.MP != 70 {
		t.Fatalf("AddResource(-30) MP = %d, want 70", p1.MP)
	}
	// DoraTravel must NOT suppress _resource (only NoelBoxID does, matching Python).
	p1.DoraTravel = 999
	rp.AddResource(ar, p1, -10, now)
	if p1.MP != 60 {
		t.Fatalf("DoraTravel must not suppress AddResource; MP = %d, want 60", p1.MP)
	}
	p1.DoraTravel = 0

	// NoelBoxID MUST suppress _resource.
	p1.NoelBoxID = 888
	rp.AddResource(ar, p1, 20, now)
	if p1.MP != 60 {
		t.Fatalf("NoelBoxID must suppress AddResource; MP = %d, want 60", p1.MP)
	}
	p1.NoelBoxID = 0

	// 3000ms chakra passive restores +10 MP.
	_ = narutoAdvanceTo(ar, fc, now+3000)
	if p1.MP != 70 {
		t.Fatalf("expected +10 chakra at +3000ms, got MP=%d", p1.MP)
	}
}

func TestNarutoE4HitTrueDamageShiftAllAndMPDrain(t *testing.T) {
	ar, fc, p1, p2 := setupNarutoArena(t, nil)
	// Replace p2 with a second Naruto (resource tank) at 600,612 so MP drain uses ResourceProvider.
	cat := loadCatalogForTanks(t)
	sNaruto, err := cat.TankStats(10000044, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	now := fc.Now().UnixMilli()
	p2Naruto := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyNaruto", TankID: 10000044, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sNaruto, Behavior: tanks.NewBehavior(10000044, cat),
	})
	ar.AddActor(p2Naruto, now)
	p2.Alive = false

	// Cast E (slot 1) -> costs 25 MP -> MP=75, applies 318201 & 318202, swaps slot 0 to 318211.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2Naruto.Position.X), DY: int16(p2Naruto.Position.Y),
	}), now)
	if p1.MP != 75 || !p1.HasBuff(318201, now) || !p1.HasBuff(318202, now) {
		t.Fatalf("E cast failed: MP=%d 318201=%v 318202=%v", p1.MP, p1.HasBuff(318201, now), p1.HasBuff(318202, now))
	}
	if pkt := p1.CooldownPacket(ar, 0, now); pkt.MsgID != protocol.MsgSBattleCooldown {
		t.Fatalf("expected CooldownPacket")
	}

	// Fire 3 enhanced basic attacks, pausing via ShiftAll in between to verify eHits deadline shift.
	for i := 0; i < 3; i++ {
		tNow := fc.Now().UnixMilli()
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID,
			SX:      int16(p1.Position.X), SY: int16(p1.Position.Y),
			DX: int16(p2Naruto.Position.X), DY: int16(p2Naruto.Position.Y),
		}), tNow)
		_ = narutoAdvanceTo(ar, fc, tNow+1000)
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1.Behavior); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields with active eHits failed: %v", err)
	}
	if !p2Naruto.HasBuff(318214, fc.Now().UnixMilli()) {
		t.Fatalf("expected 3rd enhanced E hit slow buff 318214 on target")
	}
	// Pause/ShiftAll by +5000ms: without ShiftDeadlines, eHits mark would expire!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)

	// Drain verification: 3 hits stole 3*5 = 15 MP from p2Naruto (100->85), plus p2Naruto's +10 chakra regen at +3000ms -> 95.
	if p2Naruto.MP != 95 {
		t.Fatalf("expected target MP drained to 95 (100 - 3*5 + 10 regen at 3s) after 3 hits, got %d", p2Naruto.MP)
	}

	// 4th enhanced hit -> triggers 10% maxHP true damage + knockup 318216, and removes 318201.
	tNow := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2Naruto.Position.X), DY: int16(p2Naruto.Position.Y),
	}), tNow)
	_ = narutoAdvanceTo(ar, fc, tNow+400)
	if !p2Naruto.HasBuff(318216, fc.Now().UnixMilli()) {
		t.Fatalf("expected 4th enhanced hit knockup 318216 (ShiftDeadlines must keep 3-hit stack across ShiftAll)")
	}
	if p1.HasBuff(318201, fc.Now().UnixMilli()) {
		t.Fatalf("expected 318201 removed after 4th enhanced shot")
	}
}

func TestNarutoSpaceWaterWallAndUntargetableParity(t *testing.T) {
	ar, fc, p1, p2 := setupNarutoArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	now := fc.Now().UnixMilli()

	// Place untargetable enemy at (520, 612) in front of p2 at (680, 612).
	p2.Position = geometry.IntPoint{X: 680, Y: 612}
	untargetable := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Ghost", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: &narutoTestUntargetableBehavior{},
	})
	ar.AddActor(untargetable, now)

	// Cast Space toward (680, 612): 500ms windup, flies past untargetable ghost and hits p2!
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 680, DY: 612,
	}), now)
	_ = narutoAdvanceTo(ar, fc, now+1200)
	if !p2.HasBuff(318302, fc.Now().UnixMilli()) && p2.HP.Cmp(p2.MaxHP) == 0 {
		t.Fatalf("expected Space 318301 to ignore untargetable enemy and hit p2")
	}

	// Let the first vortex finish its 8 ticks (4000ms), then test WaterWall blocking 318301.
	_ = narutoAdvanceTo(ar, fc, fc.Now().UnixMilli()+4500)
	// Now place a water wall between Naruto (444, 612) and p2 (680, 612) and cast Space again.
	p1.SetCooldown(2, 318301, 0)
	p1.MP = 100
	hpBefore := p2.HP
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, Name: "WaterWall", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 560, Y: 700},
		Stats:    sEnemy,
		Behavior: &narutoTestWaterWallBehavior{rects: []geometry.Rect{{Left: 540, Top: 560, Right: 580, Bottom: 660}}},
	})
	ar.AddActor(wallActor, fc.Now().UnixMilli())

	t2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 680, DY: 612,
	}), t2)
	pkts := narutoAdvanceTo(ar, fc, t2+1500)
	if p2.HP.Cmp(hpBefore) != 0 {
		t.Fatalf("expected WaterWall to block 318301 vortex detonation; HP %s -> %s", hpBefore.String(), p2.HP.String())
	}
	expiredFound := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.ExpiredBullets) > 0 {
				expiredFound = true
			}
		}
	}
	if !expiredFound {
		t.Fatalf("expected ExpiredBullets when 318301 hits WaterWall")
	}
}

func TestNarutoRasenganPacketsUntargetableAndSummonFilter(t *testing.T) {
	ar, fc, p1, p2 := setupNarutoArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	now := fc.Now().UnixMilli()

	// Place untargetable ghost at (510, 612) and real enemy p2 at (620, 612).
	p2.Position = geometry.IntPoint{X: 620, Y: 612}
	ghost := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, AcctID: 1006, Name: "Ghost", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 510, Y: 612},
		Stats: sEnemy, Behavior: &narutoTestUntargetableBehavior{},
	})
	ar.AddActor(ghost, now)

	// Cast R (slot 10) toward p2 at (620, 612): must pass through ghost and collide with p2.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 620, DY: 612,
	}), now)
	// Advance 20ms and verify ShiftAll during active dash works cleanly.
	_ = narutoAdvanceTo(ar, fc, now+40)
	if err := arena.ValidateNoUnregisteredTimeFields(p1.Behavior); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields during dash failed: %v", err)
	}
	ar.ShiftAll(1000)
	fc.Advance(1000 * time.Millisecond)

	pkts := narutoAdvanceTo(ar, fc, fc.Now().UnixMilli()+600)
	if !p2.HasBuff(318413, fc.Now().UnixMilli()) {
		t.Fatalf("expected Rasengan to pass untargetable ghost and root p2 (318413)")
	}
	if !p1.HasBuff(318414, fc.Now().UnixMilli()) || !p1.HasBuff(318415, fc.Now().UnixMilli()) {
		t.Fatalf("expected Rasengan impact buffs 318414/318415 on Naruto")
	}

	// Verify no duplicate StopMove for Naruto (owner==p1.ID) on impact and no duplicate MoveEvent on retreat (Kind=4).
	p1StopCount := 0
	kind4Moves := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleStopMove && len(pkt.Payload) >= 8 {
			owner := uint32(pkt.Payload[4]) | uint32(pkt.Payload[5])<<8 | uint32(pkt.Payload[6])<<16 | uint32(pkt.Payload[7])<<24
			if owner == uint32(p1.ID) {
				p1StopCount++
			}
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(p1.ID) && m.Kind == 4 {
						kind4Moves++
					}
				}
			}
		}
	}
	if p1StopCount != 1 {
		t.Fatalf("expected exactly 1 StopMove for Naruto on Rasengan impact, got %d", p1StopCount)
	}
	if kind4Moves != 1 {
		t.Fatalf("expected exactly 1 MoveEvent(Kind=4) on Rasengan retreat, got %d", kind4Moves)
	}

	// Summon exclusion test: killing an enemy summon (IsSummon=true, IsNPC=false, NPCTemplateID=20017) must NOT trigger Nine-Tails (318111).
	summon := arena.NewTankActor(arena.TankActorConfig{
		ID: 7, AcctID: 1007, Name: "Gourd", TankID: 10000037, TankLevel: 5,
		Camp: 2, IsSummon: true, NPCTemplateID: 20017, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000037, cat),
	})
	ar.AddActor(summon, fc.Now().UnixMilli())
	p1.RemoveBuffByTemplate(ar, 318111, fc.Now().UnixMilli())
	mpBeforeKill := p1.MP
	summon.CommitHP(ar, pycompat.DecimalFromInt(0), p1, false, fc.Now().UnixMilli())
	p1.Behavior.OnTargetDeath(ar, p1, summon, fc.Now().UnixMilli())
	if p1.HasBuff(318111, fc.Now().UnixMilli()) || p1.MP != mpBeforeKill {
		t.Fatalf("killing a summon must not trigger Nine-Tails (318111=%v, MP=%d vs %d)", p1.HasBuff(318111, fc.Now().UnixMilli()), p1.MP, mpBeforeKill)
	}

	// Killing real enemy tank p2 triggers Nine-Tails (+50 MP, 318111..318117).
	p1.MP = 40
	p2.CommitHP(ar, pycompat.DecimalFromInt(0), p1, false, fc.Now().UnixMilli())
	if !p1.HasBuff(318111, fc.Now().UnixMilli()) || p1.MP != 90 {
		t.Fatalf("killing enemy tank should trigger Nine-Tails: 318111=%v MP=%d (want 90)", p1.HasBuff(318111, fc.Now().UnixMilli()), p1.MP)
	}
}
