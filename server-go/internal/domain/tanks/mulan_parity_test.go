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

func mulanAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMulanArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "mulan-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1099, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMulan, err := cat.TankStats(10000099, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000099): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Mulan", TankID: 10000099, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMulan, Loadout: loadout, Behavior: tanks.NewBehavior(10000099, cat),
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

func TestMulanBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMulanArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MulanBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("MulanBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 10 (R) -> 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+4800, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during charge, 20% crystal CDR (20000ms -> 16000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Mulan IsReady() == true during Space charge")
	}
	if cdEnd := p1.CooldownEnd(2); cdEnd != now+100+16000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now+100+16000, cdEnd)
	}
	_ = mulanAdvanceTo(ar, fc, now+600)
}

func mulanCollectMoveEvents(pkts []arena.Packet, owner uint32) []arena.MoveEvent {
	var moves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, mv := range su.Moves {
			if mv.Owner == owner {
				moves = append(moves, mv)
			}
		}
	}
	return moves
}

func TestMulanEThreeSwingCarryDashAndPassiveMark(t *testing.T) {
	ar, fc, p1, p2 := setupMulanArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.MaxHP = pycompat.DecimalFromInt(5000)
	p2.HP = pycompat.DecimalFromInt(5000)

	// Cast E (slot 1) toward (804, 612) -> 360px dash at 240px/s (1500ms).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 804, DY: 612,
	}), now)

	m1Moves := mulanCollectMoveEvents(pkts, uint32(p1.ID))
	if len(m1Moves) != 1 || m1Moves[0].Kind != 3 || m1Moves[0].Direction != 8 || m1Moves[0].Speed != 240 || m1Moves[0].X != 804 || m1Moves[0].Y != 612 {
		t.Fatalf("expected single Mulan E dash MoveEvent (dir=8, kind=3, speed=240, dest=(804,612)), got %+v", m1Moves)
	}
	if !p1.Blocked(ar, "attack", now) || !p1.CCImmune(ar, true, now) {
		t.Fatalf("expected Mulan blocked & CCImmune during E dash")
	}
	if !p1.HasBuff(374203, now) || !p1.HasBuff(374207, now) {
		t.Fatalf("expected E buffs 374203 & 374207 active")
	}

	// Advance through swing 0 (dash contact), swing 1 (+650ms), swing 2 (+1300ms), and end (+1500ms).
	pkts = mulanAdvanceTo(ar, fc, now+600)
	if !p2.HasBuff(374111, now+600) {
		t.Fatalf("expected 1st passive mark 374111 after E swing 0")
	}
	p2Moves := mulanCollectMoveEvents(pkts, uint32(p2.ID))
	if len(p2Moves) != 1 || p2Moves[0].Kind != 1 || p2Moves[0].Direction != 8 || p2Moves[0].Speed != 240 {
		t.Fatalf("expected single knockback/pull MoveEvent (dir=8, kind=1, speed=240), got %+v", p2Moves)
	}

	_ = mulanAdvanceTo(ar, fc, now+700)
	if !p2.HasBuff(374112, now+700) {
		t.Fatalf("expected 2nd passive mark 374112 after E swing 1 (+650ms)")
	}

	_ = mulanAdvanceTo(ar, fc, now+1320)
	if !p2.HasBuff(374113, now+1320) || !p2.HasBuff(374233, now+1320) {
		t.Fatalf("expected 3rd passive mark 374113 and E3 slow 374233 after E swing 2 (+1300ms)")
	}

	_ = mulanAdvanceTo(ar, fc, now+1520)
	if p1.Blocked(ar, "attack", now+1520) || p1.HasBuff(374207, now+1520) || p1.HasBuff(374211, now+1520) {
		t.Fatalf("expected E dash and E buffs cleared at +1500ms")
	}

	// Hit twice with slot 0 basic attacks to trigger 4th mark -> 5th hit passive proc.
	curMS := now + 1520
	for i := 0; i < 2; i++ {
		pos1 := p1.PositionAt(curMS)
		pos2 := p2.PositionAt(curMS)
		dx, dy := int16(pycompat.Round(pos2.X)), int16(pycompat.Round(pos2.Y))
		sx, sy := int16(pycompat.Round(pos1.X)), int16(pycompat.Round(pos1.Y))
		if dx == sx && dy == sy {
			dx += 40
		}
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID,
			SX:      sx,
			SY:      sy,
			DX:      dx,
			DY:      dy,
		}), curMS)
		if i == 0 {
			curMS += 1000
		} else {
			curMS += 100
		}
		_ = mulanAdvanceTo(ar, fc, curMS)
	}
	if !p2.HasBuff(374122, curMS) || !p2.HasBuff(374123, curMS) || !p2.HasBuff(374124, curMS) {
		t.Fatalf("expected 5th hit silence 374122 and slows 374123/374124 on enemy")
	}
	if !p1.HasBuff(374125, curMS) || !p1.HasBuff(374126, curMS) {
		t.Fatalf("expected 5th hit passive proc to grant Mulan 374125/374126")
	}
	if !p1.CCImmune(ar, true, curMS) {
		t.Fatalf("expected Mulan CCImmune while 374125 active")
	}
}

func TestMulanSpaceChargeManualRecastAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupMulanArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 700, Y: 612} // dist = 256px (outside uncharged 120px, inside 50% charged 300px)

	// Start Space charge toward (800, 612).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 800, DY: 612,
	}), now)
	_ = ar.FlushPackets()

	if p1.Speed(ar, now) != 0 || !p1.CCImmune(ar, true, now) {
		t.Fatalf("expected Mulan speed=0 and CCImmune during Space charge")
	}
	if !p1.SkillSealed(ar, 1, now) || p1.SkillSealed(ar, 2, now) {
		t.Fatalf("expected slot 1 sealed and slot 2 unsealed during Space charge")
	}
	cp := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	pkt := cp.CooldownPacket(ar, p1, 2, now)
	cd, err := arena.DecodeCooldown(pkt.Payload)
	if err != nil || cd.SkillID != 374321 || cd.EndMS != 0 {
		t.Fatalf("expected slot 2 CooldownPacket to show 374321 end=0 during charge, got %+v err=%v", cd, err)
	}

	// ShiftAll(+5000ms) during charge, then advance 1500ms (50% charge) and manually recast slot 2.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()
	_ = mulanAdvanceTo(ar, fc, shiftedNow+1500)
	recastMS := fc.Now().UnixMilli()
	hpBefore := p2.HP

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 800, DY: 612,
	}), recastMS)

	if r := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected IsReady() == false after Space recast")
	}
	if p2.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected Space 50%% charge (length 300px) to damage enemy at 256px")
	}
	p2Moves := mulanCollectMoveEvents(pkts, uint32(p2.ID))
	if len(p2Moves) != 1 || p2Moves[0].Kind != 1 || p2Moves[0].Direction != 8 || p2Moves[0].Speed != 360 {
		t.Fatalf("expected single Space knockback MoveEvent (dir=8, kind=1, speed=360), got %+v", p2Moves)
	}
}

func TestMulanRSwordFieldRecastPriorityAndTwoStageThrust(t *testing.T) {
	ar, fc, p1, p2 := setupMulanArena(t, nil)
	now := fc.Now().UnixMilli()
	sEnemy3, err := ar.Catalog.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyLowHP", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy3, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)
	p2.MaxHP = pycompat.DecimalFromInt(5000)
	p2.HP = pycompat.DecimalFromInt(2500)
	p3.MaxHP = pycompat.DecimalFromInt(5000)
	p3.HP = pycompat.DecimalFromInt(1500)

	// Cast R1 at (530, 612).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 530, DY: 612,
	}), now)
	_ = ar.FlushPackets()

	// Advance +500ms for sword land -> marks both p2 & p3 and opens 2s R2 recast window.
	_ = mulanAdvanceTo(ar, fc, now+500)
	landMS := now + 500
	if !p2.HasBuff(374405, landMS) || !p3.HasBuff(374405, landMS) || !p1.HasBuff(374406, landMS) {
		t.Fatalf("expected 374405 on both enemies and 374406 on Mulan after R1 land")
	}
	cp := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if cd, err := arena.DecodeCooldown(cp.CooldownPacket(ar, p1, 10, landMS).Payload); err != nil || cd.SkillID != 374411 || cd.EndMS != 0 {
		t.Fatalf("expected R2 CooldownPacket 374411 end=0, got %+v err=%v", cd, err)
	}

	// Recast R2: should target p3 (lowest HP) and perform two-stage thrust (+168px).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), landMS)

	m1Moves := mulanCollectMoveEvents(pkts, uint32(p1.ID))
	if len(m1Moves) != 1 || m1Moves[0].Kind != 3 || m1Moves[0].Direction != 8 || m1Moves[0].Speed != 720 || m1Moves[0].X != 540 {
		t.Fatalf("expected single R2 dash MoveEvent to lowest-HP enemy p3 (540,612), got %+v", m1Moves)
	}
	if p1.HasBuff(374406, landMS) {
		t.Fatalf("expected 374406 removed on R2 cast")
	}

	// Step through R2 primary dash + secondary 168px thrust.
	pkts = mulanAdvanceTo(ar, fc, landMS+500)
	if p1.Position.X < 680 {
		t.Fatalf("expected R2 two-stage thrust to carry Mulan past 540+140, got X=%d", p1.Position.X)
	}
	if !p3.HasBuff(374434, landMS+500) || !p2.HasBuff(374434, landMS+500) {
		t.Fatalf("expected R2 dash to apply 374434 to enemies along path")
	}
	p3Moves := mulanCollectMoveEvents(pkts, uint32(p3.ID))
	for _, mv := range p3Moves {
		if mv.Direction != 8 || mv.Kind != 1 || mv.Speed != 600 {
			t.Fatalf("unexpected R2 knockback MoveEvent for p3: %+v", mv)
		}
	}

	// Advance to end of sword field (+4500ms from cast) and check 374422 stacks & field cleanup.
	pkts = mulanAdvanceTo(ar, fc, now+4500)
	removedCount := 0
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				removedCount += len(su.Removed)
			}
		}
	}
	if removedCount == 0 {
		t.Fatalf("expected sword field object 374402 removed at field end")
	}
}

func TestMulanDeathInterruptCleanup(t *testing.T) {
	ar, fc, p1, p2 := setupMulanArena(t, nil)
	now := fc.Now().UnixMilli()

	// Start Space charge.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 800, DY: 612,
	}), now)
	_ = ar.FlushPackets()

	// Lethal true damage kills Mulan mid-charge.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolTrue, IgnoreReductions: true, BypassShield: true,
	}, now+100)
	_ = ar.FlushPackets()

	if p1.Alive {
		t.Fatalf("expected Mulan dead")
	}
	if r := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected IsReady() == false after death Interrupt")
	}
	hpBefore := p2.HP
	_ = mulanAdvanceTo(ar, fc, now+3500)
	if p2.HP.Cmp(hpBefore) != 0 {
		t.Fatalf("expected cancelled Space auto-release not to damage enemy after death")
	}
}
