package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func encodeChuDuAim(sceneID uint32, x, y int16) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return buf
}

func chuDuAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupChuDuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "chudu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1112, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sChu, err := cat.TankStats(10000112, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000112): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ChuDu", TankID: 10000112, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sChu, Loadout: loadout, Behavior: tanks.NewBehavior(10000112, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestChuDuSlot0RejectEBurnOrbsSpaceAndRChannel(t *testing.T) {
	ar, fc, p1, p2 := setupChuDuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(388101, now) || !p1.HasBuff(388141, now) {
		t.Fatalf("expected spawn buffs 388101 and 388141")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1) casts fire orb, burns p2 (388113), and sets 6400ms charge regen CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now+20)
	cd := p1.CooldownPacket(ar, 1, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected E cooldown: err=%v dec=%+v", err, dec)
	}
	chuDuAdvanceTo(ar, fc, now+600)
	if !p2.HasBuff(388113, now+600) {
		t.Fatalf("expected E blast to burn p2 with 388113")
	}

	// R (slot 10) ready 300ms (IsReady() == true) -> channel beam + cost -> manual recast ends channel with 4800ms CDR.
	rAt := now + 620
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), rAt)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during R 300ms ready")
	}
	chuDuAdvanceTo(ar, fc, rAt+1350)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(388401, rAt+1350) {
		t.Fatalf("expected R channel active at +1350ms")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), rAt+1360)
	if p1.HasBuff(388401, rAt+1360) || p1.CooldownEnd(10) != rAt+1360+4800 {
		t.Fatalf("expected manual R cancel with 4800ms CDR; cd=%d", p1.CooldownEnd(10))
	}
}

func TestChuDuRChannelExternalSilenceInterruptAimAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupChuDuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add a second enemy south of p1 to verify C514 aim steering.
	cat := loadCatalogForTanks(t)
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemySouth", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 444, Y: 760},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p3, now)

	// Cast R aimed east toward p2.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+20)
	chuDuAdvanceTo(ar, fc, now+340) // past 300ms ready

	if !p1.IsChannelingOrReady() {
		t.Fatalf("expected IsChannelingOrReady() == true during R channel")
	}
	if ch, ok := p1.Behavior.(interface{ IsChanneling() bool }); !ok || !ch.IsChanneling() {
		t.Fatalf("expected ChuDuBehavior.IsChanneling() == true during R channel")
	}

	// ShiftAll (+5000ms) during R channel must shift pending beam/cost timers and channel buffs without drift.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()
	p3HPBefore := p3.HP.String()

	// Steer R cone south toward p3 via C514 MsgCBattleAim, then advance past next beam tick.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAim, encodeChuDuAim(ar.SceneID, 444, 760), shiftedNow)
	chuDuAdvanceTo(ar, fc, shiftedNow+400)
	if p3.HP.String() == p3HPBefore {
		t.Fatalf("expected C514 aim steer to hit EnemySouth, HP remained %s", p3HPBefore)
	}

	// External silence (50349, nEffectType=35) must bypass ChuDu's R CCImmune (silenceChuChannel) and interrupt R!
	curNow := fc.Now().UnixMilli()
	_, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 50349, SourceID: p2.ID}, curNow)
	if !applied {
		t.Fatalf("expected external silence 50349 to bypass R CCImmune")
	}
	chuDuAdvanceTo(ar, fc, curNow+20)
	if p1.HasBuff(388401, curNow+20) || p1.IsChannelingOrReady() {
		t.Fatalf("expected external silence to end R channel; hasBuff=%v channeling=%v",
			p1.HasBuff(388401, curNow+20), p1.IsChannelingOrReady())
	}
	if p1.CooldownEnd(10) != curNow+20+6000 {
		t.Fatalf("expected 6000ms R cooldown on silence interrupt, got %d vs %d", p1.CooldownEnd(10), curNow+20+6000)
	}
}

func TestChuDuSpaceLockBasicUnlockOrbKnockbackDetonationAndBurnContagion(t *testing.T) {
	ar, fc, p1, p2 := setupChuDuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move p2 adjacent to p1 (within 120px) so E self-knockback triggers and burn spreads to p3.
	cat := loadCatalogForTanks(t)
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyNear", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 644, Y: 612}, // 80px from p2, >168px from E blast
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p3, now)

	// Space is sealed by 388141 on spawn.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+10)
	if p1.CooldownEnd(2) != 0 {
		t.Fatalf("expected Space to be sealed by 388141 before basic hit")
	}

	// Basic attack (slot 0) toward p2 unlocks Space on hit.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 564, DY: 612,
	}), now+20)
	chuDuAdvanceTo(ar, fc, now+300)
	if p1.HasBuff(388141, now+300) {
		t.Fatalf("expected basic bullet hit to remove 388141 Space seal")
	}

	// Cast E close to p1 (within 168px) to verify single Direction=8 MoveEvent on self-knockback + orb spawn.
	ar.FlushPackets()
	eAt := now + 320
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), eAt)
	pkts := chuDuAdvanceTo(ar, fc, eAt+720)
	var selfKnockMoves []arena.MoveEvent
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, mv := range su.Moves {
					if mv.Owner == uint32(p1.ID) && mv.Kind == 1 {
						selfKnockMoves = append(selfKnockMoves, mv)
					}
				}
			}
		}
	}
	if len(selfKnockMoves) != 1 || selfKnockMoves[0].Direction != 8 {
		t.Fatalf("expected exactly 1 self-knockback MoveEvent with Direction=8, got %+v", selfKnockMoves)
	}

	// Wait 1000ms for burn contagion from p2 -> p3 (within 120px).
	chuDuAdvanceTo(ar, fc, eAt+1800)
	if !p3.HasBuff(388113, eAt+1800) {
		t.Fatalf("expected burn to spread from p2 to nearby p3 at +1000ms")
	}

	// Now cast Space (slot 2); Space detonation should immediately explode the nearby orb and reduce E charge timer by 25%.
	cdBeforeOrb := p1.CooldownPacket(ar, 1, eAt+1800)
	decBefore, _ := arena.DecodeCooldown(cdBeforeOrb.Payload)
	spAt := eAt + 1820
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), spAt)
	chuDuAdvanceTo(ar, fc, spAt+1250) // 100ms ready + 100ms warning + 1000ms impact
	if !p2.HasBuff(388322, spAt+1250) {
		t.Fatalf("expected Space explosion to stun p2 with 388322")
	}
	cdAfterOrb := p1.CooldownPacket(ar, 1, spAt+1250)
	decAfter, _ := arena.DecodeCooldown(cdAfterOrb.Payload)
	if decAfter.NextChargeMS >= decBefore.NextChargeMS {
		t.Fatalf("expected orb detonation to reduce E next charge timer: before=%d after=%d", decBefore.NextChargeMS, decAfter.NextChargeMS)
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.NextCharge.AtMS != int64(decAfter.NextChargeMS) {
		t.Fatalf("expected Cooldowns[1].NextCharge synced with eNextCharge (%d vs %d)", cs.NextCharge.AtMS, decAfter.NextChargeMS)
	}
}

func TestChuDuKillRewardRespawnResourceProviderAndBorrowedMode(t *testing.T) {
	ar, fc, p1, p2 := setupChuDuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put E and Space on cooldown, spend MP, and verify ResourceProvider.
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("ChuDuBehavior must implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, -40, now+10)
	if p1.MP != 60 {
		t.Fatalf("expected MP=60 after -40 AddResource, got %d", p1.MP)
	}

	// Spend 1 E charge to start 8000ms recharge, then kill p2 via basic attack.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now+20)
	p2.HP = pycompat.MustDecimal("1")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 564, DY: 612,
	}), now+30)
	chuDuAdvanceTo(ar, fc, now+400)
	if p2.Alive {
		t.Fatalf("expected p2 to die from basic attack")
	}
	if !p1.HasBuff(388121, now+400) || p1.MP != 75 {
		t.Fatalf("expected kill reward (+15 MP -> 75, buff 388121); mp=%d has388121=%v", p1.MP, p1.HasBuff(388121, now+400))
	}

	// Borrowed mode: ChuDuBehavior with SetBorrowedMode(true) must NOT apply passive burn (388113) or kill reward.
	cat := loadCatalogForTanks(t)
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Enemy4", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p4, now+400)
	borrowedBeh := tanks.NewBehavior(10000112, cat)
	bb, ok := borrowedBeh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("ChuDuBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	borrowedActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "BorrowedHost", TankID: 10000112, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: p1.Stats, Behavior: borrowedBeh,
	})
	ar.AddActor(borrowedActor, now+400)
	if !borrowedBeh.Cast(ar, borrowedActor, arena.CastRequest{
		Slot:  1,
		Start: geometry.IntPoint{X: 444, Y: 612},
		Dest:  geometry.IntPoint{X: 564, Y: 612},
	}, now+410) {
		t.Fatalf("expected borrowed E cast to succeed")
	}
	chuDuAdvanceTo(ar, fc, now+950)
	if p4.HasBuff(388113, now+950) {
		t.Fatalf("borrowed ChuDu E must NOT apply passive burn 388113")
	}

	// Verify p1 death & respawn restores MP=100 and spawn buffs.
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p4, false, now+960)
	if p1.Alive {
		t.Fatalf("expected p1 dead after 0 HP commit")
	}
	chuDuAdvanceTo(ar, fc, now+3100)
	if !p1.Alive || p1.MP != p1.MaxMP || !p1.HasBuff(388101, now+3100) || !p1.HasBuff(388141, now+3100) {
		t.Fatalf("expected p1 respawn with full MP and spawn buffs; alive=%v mp=%d/%d", p1.Alive, p1.MP, p1.MaxMP)
	}
}

func TestChuDuSpaceSkipsNonTankObjects(t *testing.T) {
	ar, fc, p1, p2 := setupChuDuArena(t, nil)
	now := fc.Now().UnixMilli()
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// Unlock Space (remove 388141 seal).
	p1.RemoveBuffByTemplate(ar, 388141, now)

	// Place non-tank objects far from p2 (> 200px) so Space pillar on p2 won't splash them.
	nonTanks := []*arena.TankActor{
		arena.NewTankActor(arena.TankActorConfig{
			ID: 10, Name: "Turret", TankID: 10000019, TankLevel: 5, Camp: 2,
			IsNPC: true, IsMapObject: true, IsMapTurret: true,
			Position: geometry.IntPoint{X: 900, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
		}),
		arena.NewTankActor(arena.TankActorConfig{
			ID: 11, Name: "Summon", TankID: 10000019, TankLevel: 5, Camp: 2,
			IsSummon: true, OwnerID: 2,
			Position: geometry.IntPoint{X: 950, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
		}),
		arena.NewTankActor(arena.TankActorConfig{
			ID: 12, Name: "MapObj", TankID: 10000019, TankLevel: 5, Camp: 2,
			IsMapObject: true, NPCTemplateID: 9901,
			Position: geometry.IntPoint{X: 1000, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
		}),
	}
	for _, nt := range nonTanks {
		ar.AddActor(nt, now)
	}

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	chuDuAdvanceTo(ar, fc, now+1300)

	if !p2.HasBuff(388322, now+1300) {
		t.Fatalf("expected enemy tank p2 to be hit/stunned by Space (388322)")
	}
	for _, nt := range nonTanks {
		if nt.HasBuff(388301, now+200) || nt.HasBuff(388322, now+1300) || nt.HP.Cmp(nt.MaxHP) != 0 {
			t.Fatalf("expected non-tank %s to be ignored by ChuDu Space, hp=%s/%s has301=%v has322=%v",
				nt.Name, nt.HP.String(), nt.MaxHP.String(), nt.HasBuff(388301, now+200), nt.HasBuff(388322, now+1300))
		}
	}
}
