package battle_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func decodeFrameMsg(frame []byte) (uint16, []byte) {
	return protocol.FrameMsgID(frame), frame[protocol.HeaderSize:]
}

func TestSharedMovementDoesNotEchoBackToMovingHuman(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	delivered := map[int64][][]byte{}
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
		Sink: func(pid int64, _ uint32, frames [][]byte) {
			mu.Lock()
			delivered[pid] = append(delivered[pid], frames...)
			mu.Unlock()
		},
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "move-no-echo",
		RoomID:       501001,
		SceneID:      501001,
		MapID:        19,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 1001, AcctID: 1001, ActorID: 1, Name: "P1", Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: 1002, AcctID: 1002, ActorID: 2, Name: "P2", Camp: 2, TankID: 10000001, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch: %v", err)
	}

	// Advance past 3s intro lock on Map 19.
	clk.Advance(3100 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
	})
	mu.Lock()
	delivered[1001] = nil
	delivered[1002] = nil
	mu.Unlock()

	var p1Start geometry.IntPoint
	sh.Arena.Do(func(a *arena.Arena) {
		act, _ := a.Actor(1)
		p1Start = act.Position
	})

	// Valid grid step from P1 -> must NOT echo MoveEvent or S1554 back to P1, MUST deliver to P2.
	sh.Arena.Do(func(a *arena.Arena) {
		pkts := a.HandleInput(1, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X:         uint16(p1Start.X),
			Y:         uint16(p1Start.Y),
			Direction: 3,
			SceneID:   sh.SceneID,
		}), clk.NowMillis())
		if len(pkts) == 0 {
			return
		}
		v1, _ := a.Actor(1)
		v2, _ := a.Actor(2)
		p1Frames := battle.EncodePackets(arena.ImmediatePositions(arena.TeamSpaceCooldowns(arena.ForViewer(pkts, v1), a, v1), a.SceneID))
		p2Frames := battle.EncodePackets(arena.ImmediatePositions(arena.TeamSpaceCooldowns(arena.ForViewer(pkts, v2), a, v2), a.SceneID))
		for _, f := range p1Frames {
			mid, body := decodeFrameMsg(f)
			if mid == protocol.MsgSBattleStopMove {
				t.Fatalf("moving human P1 must not receive S1554 for valid step")
			}
			if mid == protocol.MsgSBattleScene {
				sc, err := arena.DecodeSceneUpdate(body)
				if err == nil && len(sc.Moves) > 0 {
					t.Fatalf("moving human P1 must not receive own S1564 Moves echo: %+v", sc.Moves)
				}
			}
		}
		if !hasFrameMsgID(p2Frames, protocol.MsgSBattleScene) {
			t.Fatalf("other viewer P2 must receive S1564 move for P1")
		}
	})

	// Stop direction=8 -> also must NOT echo S1554 back to P1, MUST deliver S1554 to P2.
	sh.Arena.Do(func(a *arena.Arena) {
		act, _ := a.Actor(1)
		pkts := a.HandleInput(1, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X:         uint16(act.Position.X),
			Y:         uint16(act.Position.Y),
			Direction: 8,
			SceneID:   sh.SceneID,
		}), clk.NowMillis())
		v1, _ := a.Actor(1)
		v2, _ := a.Actor(2)
		p1Frames := battle.EncodePackets(arena.ImmediatePositions(arena.ForViewer(pkts, v1), a.SceneID))
		p2Frames := battle.EncodePackets(arena.ImmediatePositions(arena.ForViewer(pkts, v2), a.SceneID))
		if hasFrameMsgID(p1Frames, protocol.MsgSBattleStopMove) {
			t.Fatalf("moving human P1 must not receive S1554 for direction=8 stop")
		}
		if !hasFrameMsgID(p2Frames, protocol.MsgSBattleStopMove) {
			t.Fatalf("other viewer P2 must receive S1554 for P1 direction=8 stop")
		}
	})
}

func TestSharedRespawnEmitsSelfDataOtherEnterAndUsesRespawnPoint(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "respawn-parity",
		RoomID:       502001,
		SceneID:      502001,
		MapID:        35,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 2001, AcctID: 2001, ActorID: 1, Name: "Hero1", Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: 2002, AcctID: 2002, ActorID: 2, Name: "Hero2", Camp: 2, TankID: 10000001, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch: %v", err)
	}

	// Step past 3s intro lock.
	clk.Advance(3100 * time.Millisecond)
	var deathPkts []arena.Packet
	sh.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		// Move p1 away from initial spawn so respawn position change is verifiable.
		p1.Position = geometry.IntPoint{X: 700, Y: 1800}
		_, err := p2.Damage(a, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{
			School: combatmath.SchoolTrue,
		}, clk.NowMillis())
		if err != nil {
			t.Fatalf("Damage: %v", err)
		}
		deathPkts = a.FlushPackets()
		if p1.Alive {
			t.Fatal("expected p1 to be dead")
		}
	})

	// Must emit S1553 with 5000ms delay for PK match.
	foundRespawnDelay := false
	for _, p := range deathPkts {
		if p.MsgID == protocol.MsgSBattleRespawn {
			ev, err := arena.DecodeRespawnDelay(p.Payload)
			if err == nil && ev.AcctID == 2001 && ev.DelayMS == 5000 {
				foundRespawnDelay = true
			}
		}
	}
	if !foundRespawnDelay {
		t.Fatalf("expected S1553 with 5000ms delay on PK death, got %+v", deathPkts)
	}

	// At +2500ms, p1 must still be dead (not 2000ms!).
	clk.Advance(2500 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
		p1, _ := a.Actor(1)
		if p1.Alive {
			t.Fatal("p1 must not respawn before 5000ms in PK")
		}
	})

	// At +5000ms total, p1 respawns at Map 35 respawn[1][0], receives S1550+S1572, and P2 receives S1552!
	clk.Advance(2600 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		pkts := a.Step(clk.NowMillis())
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		if !p1.Alive {
			t.Fatal("expected p1 to respawn after 5000ms")
		}
		wantSpawn := a.Map.Spawn(1, 0, true)
		if p1.Position != wantSpawn {
			t.Fatalf("p1 respawn pos = %+v, want %+v", p1.Position, wantSpawn)
		}
		if !p1.DamageImmune(a, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, clk.NowMillis()) {
			t.Fatal("expected 3s pk_safe_until damage immunity immediately after respawn")
		}
		if !p1.HasBuff(1, clk.NowMillis()) {
			t.Fatal("expected respawn protection buff 1 (protect_time.swf) immediately after respawn")
		}

		p1View := arena.TeamSpaceCooldowns(arena.ForViewer(pkts, p1), a, p1)
		p2View := arena.TeamSpaceCooldowns(arena.ForViewer(pkts, p2), a, p2)

		var p1SawSelf, p1SawOther, p1SawShield, p2SawOther, p2SawSelf, p2SawShield bool
		for _, p := range p1View {
			if p.MsgID == protocol.MsgSBattleSelfData {
				p1SawSelf = true
			}
			if p.MsgID == protocol.MsgSBattleOtherEnter {
				p1SawOther = true
			}
			if p.MsgID == protocol.MsgSBattleBuffAdd {
				if ev, err := arena.DecodeBuffAdd(p.Payload); err == nil && ev.TemplateID == 1 && ev.DurationMS == 3000 {
					p1SawShield = true
				}
			}
		}
		for _, p := range p2View {
			if p.MsgID == protocol.MsgSBattleOtherEnter {
				p2SawOther = true
			}
			if p.MsgID == protocol.MsgSBattleSelfData {
				p2SawSelf = true
			}
			if p.MsgID == protocol.MsgSBattleBuffAdd {
				if ev, err := arena.DecodeBuffAdd(p.Payload); err == nil && ev.TemplateID == 1 && ev.DurationMS == 3000 {
					p2SawShield = true
				}
			}
		}
		if !p1SawSelf || p1SawOther || !p1SawShield {
			t.Fatalf("P1 respawn view mismatch: sawSelf=%v sawOther=%v sawShield=%v", p1SawSelf, p1SawOther, p1SawShield)
		}
		if !p2SawOther || p2SawSelf || !p2SawShield {
			t.Fatalf("P2 respawn view mismatch: sawOther=%v sawSelf=%v sawShield=%v", p2SawOther, p2SawSelf, p2SawShield)
		}
	})
}

func TestPvPIntro3sFreezeAndInvulnerabilityShield(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "pvp-intro-shield",
		RoomID:       504001,
		SceneID:      504001,
		MapID:        19,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 4001, AcctID: 4001, ActorID: 1, Name: "P1", Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: 4002, AcctID: 4002, ActorID: 2, Name: "P2", Camp: 2, TankID: 10000001, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch(19): %v", err)
	}

	initFrames := sh.InitialSnapshotFor(4001)
	sawLock := map[uint32]int{}
	for _, f := range initFrames {
		mid, body := decodeFrameMsg(f)
		if mid == protocol.MsgSBattleBuffAdd {
			if ev, err := arena.DecodeBuffAdd(body); err == nil {
				sawLock[ev.TemplateID]++
			}
		}
	}
	for _, tmpl := range []uint32{50353, 336302, 4083, 1} {
		if sawLock[tmpl] != 2 {
			t.Fatalf("expected 2 S1558 buffs for template %d on entry, got %d", tmpl, sawLock[tmpl])
		}
	}

	sh.Arena.Do(func(a *arena.Arena) {
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		startPos := p1.Position
		if a.InputOpen(clk.NowMillis()) {
			t.Fatal("expected InputOpen=false during 3s intro")
		}
		if !p1.DamageImmune(a, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, clk.NowMillis()) {
			t.Fatal("expected P1 to be damage immune during 3s intro")
		}
		a.HandleInput(1, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X:         uint16(startPos.X),
			Y:         uint16(startPos.Y),
			Direction: 3,
			SceneID:   sh.SceneID,
		}), clk.NowMillis())
		if p1.Position != startPos || p1.Motion != nil {
			t.Fatalf("P1 must not move during 3s intro: pos=%+v motion=%+v", p1.Position, p1.Motion)
		}
	})

	clk.Advance(3050 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		pkts := a.Step(clk.NowMillis())
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		if !a.InputOpen(clk.NowMillis()) {
			t.Fatal("expected InputOpen=true after 3s intro")
		}
		if p1.DamageImmune(a, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, clk.NowMillis()) {
			t.Fatal("expected P1 damage immunity to expire after 3s intro")
		}
		removedCount := 0
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleBuffRemove {
				removedCount++
			}
		}
		if removedCount < 8 {
			t.Fatalf("expected >=8 S1559 buff removals after 3s intro, got %d", removedCount)
		}
	})
}

func TestStarWarMap35SnapshotRepairBoxesPortalsAndAirDrops(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "starwar-map35",
		RoomID:       503001,
		SceneID:      503001,
		MapID:        35,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 3001, AcctID: 3001, ActorID: 1, Name: "Star1", Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: 3002, AcctID: 3002, ActorID: 2, Name: "Star2", Camp: 2, TankID: 10000001, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch(35): %v", err)
	}

	// 1. Entry snapshot must include S1556 (repair boxes, bricks, turrets, robos), S1589 (portals), and S1558 (3s intro locks).
	initFrames := sh.InitialSnapshotFor(3001)
	s1556Count := 0
	hasRepairBox := false
	hasPortalSnapshot := false
	hasIntroLock := false
	for _, f := range initFrames {
		mid, body := decodeFrameMsg(f)
		switch mid {
		case protocol.MsgSBattleSpawnObj:
			s1556Count++
			if ev, err := arena.DecodeSpawnObject(body); err == nil {
				if ev.TemplateID == 1007 || ev.TemplateID == 1014 || ev.TemplateID == 1015 {
					hasRepairBox = true
				}
			}
		case 1589:
			hasPortalSnapshot = true
			if count := binary.LittleEndian.Uint16(body[0:2]); count != 4 {
				t.Fatalf("Map 35 S1589 portal count = %d, want 4", count)
			}
		case protocol.MsgSBattleBuffAdd:
			if ev, err := arena.DecodeBuffAdd(body); err == nil && ev.TemplateID == 50353 {
				hasIntroLock = true
			}
		}
	}
	if s1556Count < 44 || !hasRepairBox {
		t.Fatalf("expected >=44 S1556 objects including repair boxes on Map 35, got count=%d hasRepairBox=%v", s1556Count, hasRepairBox)
	}
	if !hasPortalSnapshot || !hasIntroLock {
		t.Fatalf("expected S1589 portals (%v) and S1558 intro locks (%v) in Map 35 snapshot", hasPortalSnapshot, hasIntroLock)
	}

	// 2. After 3000ms intro ends, portal 1 (318, 1314) teleports P1 to portal 2 (318, 765) + emits S1554 and S1589.
	clk.Advance(3050 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		p1, _ := a.Actor(1)
		p1.Position = geometry.IntPoint{X: 318, Y: 1314}
		p1.Motion = nil
		pkts := a.Step(clk.NowMillis())

		if p1.Position.X != 318 || p1.Position.Y != 765 {
			t.Fatalf("expected Portal 1->2 teleport to (318,765), got %+v", p1.Position)
		}
		if !p1.HasBuff(modes.MapBonusBuffs[0], clk.NowMillis()) {
			t.Fatalf("expected MapBonusBuffs applied after intro")
		}
		sawStop := false
		sawPortalUpdate := false
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleStopMove {
				sawStop = true
			}
			if p.MsgID == 1589 {
				sawPortalUpdate = true
			}
		}
		if !sawStop || !sawPortalUpdate {
			t.Fatalf("expected S1554 (%v) and S1589 (%v) on portal teleport", sawStop, sawPortalUpdate)
		}
	})

	// 3. Repair box heals damaged P1 when within range.
	sh.Arena.Do(func(a *arena.Arena) {
		p1, _ := a.Actor(1)
		var box *arena.TankActor
		for _, act := range a.ActorsInOrder() {
			if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok && mb.RepairBox && (act.Camp == 0 || act.Camp == 1) {
				box = act
				break
			}
		}
		if box == nil {
			t.Fatal("expected repair box on Map 35")
		}
		p1.HP = pycompat.DecimalFromInt(100)
		p1.Position = geometry.IntPoint{X: box.Position.X + 72, Y: box.Position.Y}
		p1.Motion = nil
		clk.Advance(60 * time.Millisecond)
		a.Step(clk.NowMillis())
		if !p1.HasBuff(10, clk.NowMillis()) || !box.HasBuff(40001, clk.NowMillis()) {
			t.Fatalf("expected repair box to start repair buffs (10 on tank, 40001 on box)")
		}
		clk.Advance(1050 * time.Millisecond)
		a.Step(clk.NowMillis())
		if p1.HP.Cmp(pycompat.DecimalFromInt(100)) <= 0 {
			t.Fatalf("expected repair box tick to heal p1 HP, still %s", p1.HP.String())
		}
	})

	// 4. Air drop spawns at +60000ms.
	clk.Advance(60000 * time.Millisecond)
	sh.Arena.Do(func(a *arena.Arena) {
		pkts := a.Step(clk.NowMillis())
		sawAirDrop := false
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleSpawnObj {
				sawAirDrop = true
			}
		}
		if !sawAirDrop || len(sh.PKRuntime.Drops) == 0 {
			t.Fatalf("expected Map 35 air drop S1556 after 60s, saw=%v drops=%d", sawAirDrop, len(sh.PKRuntime.Drops))
		}
	})
}

func TestSoloMatchStreamingForViewerAndMapObjects(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var streamedFrames [][]byte
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
		Sink: func(pid int64, sceneID uint32, frames [][]byte) {
			mu.Lock()
			streamedFrames = append(streamedFrames, frames...)
			mu.Unlock()
		},
	})
	defer mgr.Close()

	handle, err := mgr.StartSoloMatch(ctx, battle.SoloMatchRequest{
		MatchID:       "solo-forviewer-map35",
		SceneID:       601001,
		MapID:         35,
		ProfileID:     4001,
		PlayerName:    "SoloHero",
		PlayerTankID:  10000001,
		PlayerLevel:   5,
		BotTankID:     10000019,
		BotLevel:      5,
		KillTarget:    1,
		MaxDurationMS: 60000,
		TickInterval:  10 * time.Millisecond,
		SkipDBCommit:  true,
	})
	if err != nil {
		t.Fatalf("StartSoloMatch: %v", err)
	}

	// 1. Verify MapObjects were installed on Map 35 for Solo match!
	var hasRepairBox bool
	handle.Arena.Do(func(a *arena.Arena) {
		for _, act := range a.ActorsInOrder() {
			if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok && mb.RepairBox {
				hasRepairBox = true
				break
			}
		}
	})
	if !hasRepairBox {
		t.Fatal("expected MapObjects (repair boxes) to be installed in solo match on Map 35")
	}

	// 2. Emit a private packet intended for Bot (ViewerID = 2).
	// On streaming sink, player 4001 (ActorID = 1) must NOT receive it via ForViewer!
	handle.Arena.Do(func(a *arena.Arena) {
		a.EmitPacket(arena.Packet{
			MsgID:    protocol.MsgSBattleBuffUpdate,
			Payload:  []byte{1, 2, 3, 4},
			ViewerID: 2, // Only for bot
		})
	})

	clk.Advance(20 * time.Millisecond)
	handle.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
	})

	mu.Lock()
	frames := streamedFrames
	mu.Unlock()

	for _, f := range frames {
		mid := protocol.FrameMsgID(f)
		if mid == protocol.MsgSBattleBuffUpdate && bytes.Equal(f[protocol.HeaderSize:], []byte{1, 2, 3, 4}) {
			t.Fatal("streaming sink received private packet intended for Bot (ViewerID 2)")
		}
	}
}

func TestDeathModeRoundTransitionCleansUpMinionTurretsAndMapObjects(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "death-round-cleanup",
		RoomID:       505001,
		SceneID:      505001,
		MapID:        40,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 5001, AcctID: 5001, ActorID: 1, Name: "MinionP1", Camp: 1, TankID: 10000060, TankLevel: 5},
			{ProfileID: 5002, AcctID: 5002, ActorID: 2, Name: "ThuyTinhP2", Camp: 2, TankID: 10000079, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch(40): %v", err)
	}

	// 1. Advance past 3s intro lock, plus 75s inside safe zone so total match time across 3 rounds will exceed 150s.
	clk.Advance(3100 * time.Millisecond)
	if !sh.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		p1.Position = modes.DeathCenter(40)
		p2.Position = modes.DeathCenter(40)
		clk.Advance(75000 * time.Millisecond)
		a.Step(clk.NowMillis())
		p1.Position = p1.Spawn
		p2.Position = p2.Spawn
	}) {
		t.Fatal("Arena.Do(intro) returned false")
	}

	// 2. Round 1: Minion places 2 turrets (slot 1) + W device (slot 2); ThuyTinh places water wall (slot 1);
	// destroy a destructible brick and spawn a ground drop, then end Round 1 while turrets/device are still alive.
	var turretIDs []uint32
	var deviceID uint32
	var trapID uint32
	var destroyedBrickID int
	var dropID uint32
	if !sh.Arena.Do(func(a *arena.Arena) {
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)

		// Place 2 Minion turrets near p1.
		for _, dx := range []int{72, -72} {
			dest := geometry.IntPoint{X: p1.Position.X + dx, Y: p1.Position.Y}
			if !a.Map.CanWalkTo(geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}) {
				dest = p1.Position
			}
			a.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: sh.SceneID,
				Slot:    1,
				DX:      int16(dest.X),
				DY:      int16(dest.Y),
			}), clk.NowMillis())
			clk.Advance(1100 * time.Millisecond)
			a.Step(clk.NowMillis())
		}

		// Place Minion W device (slot 2 -> spawns 20007 at +1000ms).
		a.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: sh.SceneID,
			Slot:    2,
			DX:      int16(p1.Position.X),
			DY:      int16(p1.Position.Y),
		}), clk.NowMillis())
		clk.Advance(1050 * time.Millisecond)
		pkts := a.Step(clk.NowMillis())
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleSpawnObj {
				if ev, err := arena.DecodeSpawnObject(p.Payload); err == nil && ev.TemplateID == 20007 {
					deviceID = ev.ObjectID
				}
			}
		}

		// Place ThuyTinh water wall (slot 1) with non-zero direction and also add a persistent dynamic map object.
		a.HandleInput(2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: sh.SceneID,
			Slot:    1,
			DX:      int16(p2.Position.X - 120),
			DY:      int16(p2.Position.Y),
		}), clk.NowMillis())
		trapID = a.AddObject(303301, p2.Camp, p2.ID, p2.Position)

		// Destroy a destructible brick and trigger a pickup drop.
		for _, act := range a.ActorsInOrder() {
			if act.IsMapObject && act.Alive && !act.IsBase && !act.IsMapTurret {
				if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok && !mb.RepairBox {
					destroyedBrickID = act.ID
					_, _ = p1.Damage(a, act, pycompat.DecimalFromInt(999999), arena.DamageOptions{
						School: combatmath.SchoolTrue,
					}, clk.NowMillis())
					break
				}
			}
		}
		if len(sh.PKRuntime.Drops) == 0 && len(a.MapObjects.Drops.Keys()) == 0 {
			dropID = a.NewObjectID(arena.ObjectTypeMapObject)
			sh.PKRuntime.Drops[dropID] = modes.DropItem{ID: dropID, Template: 412, Pos: p1.Position}
			sh.PKRuntime.DropOrder = append(sh.PKRuntime.DropOrder, dropID)
		} else if len(sh.PKRuntime.DropOrder) > 0 {
			dropID = sh.PKRuntime.DropOrder[0]
		} else {
			dropID = a.MapObjects.Drops.Keys()[0]
		}

		for _, act := range a.ActorsInOrder() {
			if act.IsSummon && act.Alive {
				turretIDs = append(turretIDs, uint32(act.ID))
			}
		}
		if len(turretIDs) < 2 {
			t.Fatalf("expected 2 Minion turrets in Round 1, got %d", len(turretIDs))
		}
		if deviceID == 0 {
			t.Fatal("expected Minion W device (20007) in Round 1")
		}
		if len(a.WaterWallRects(clk.NowMillis())) == 0 {
			t.Fatal("expected ThuyTinh water walls in Round 1")
		}

		// Put a Map 40 portal on cooldown.
		if sh.PKRuntime.Portals != nil && len(sh.PKRuntime.Portals.PortalOrder) > 0 {
			p := sh.PKRuntime.Portals.Portals[sh.PKRuntime.Portals.PortalOrder[0]]
			p.State = 2
			p.ReadyAt.Set(clk.NowMillis() + 10000)
		}

		// Kill P2 to end Round 1 (first hit triggers ThuyTinh's 2s ice stasis passive; second hit after 2050ms finishes P2).
		p2.CommitHP(a, pycompat.DecimalFromInt(0), p1, false, clk.NowMillis())
		clk.Advance(2050 * time.Millisecond)
		a.Step(clk.NowMillis())
		p2.CommitHP(a, pycompat.DecimalFromInt(0), p1, false, clk.NowMillis())
		a.Step(clk.NowMillis())
		if sh.PKRuntime.Death.RoundPhase != "result" || sh.PKRuntime.Death.Scores[1] != 1 {
			t.Fatalf("expected Round 1 result phase with camp 1 score=1, got phase=%s scores=%v",
				sh.PKRuntime.Death.RoundPhase, sh.PKRuntime.Death.Scores)
		}
	}) {
		t.Fatal("Arena.Do(round1) returned false")
	}

	// 3. Advance 5050ms to start Round 2 -> verify full cleanup & reset.
	clk.Advance(5050 * time.Millisecond)
	if !sh.Arena.Do(func(a *arena.Arena) {
		pkts := a.Step(clk.NowMillis())
		if sh.PKRuntime.Death.RoundNumber != 2 || sh.PKRuntime.Death.RoundPhase != "playing" {
			t.Fatalf("expected Round 2 playing, got round=%d phase=%s",
				sh.PKRuntime.Death.RoundNumber, sh.PKRuntime.Death.RoundPhase)
		}

		// No summons or leftover water walls or drops.
		for _, act := range a.ActorsInOrder() {
			if act.IsSummon {
				t.Fatalf("unexpected summon actor %d (%s) left over in Round 2", act.ID, act.Name)
			}
		}
		if len(a.WaterWallRects(clk.NowMillis())) != 0 {
			t.Fatalf("expected 0 water wall rects in Round 2, got %d", len(a.WaterWallRects(clk.NowMillis())))
		}
		if len(sh.PKRuntime.Drops) != 0 || a.MapObjects.Drops.Len() != 0 {
			t.Fatalf("expected all drops cleared in Round 2, got rt=%d mapObj=%d",
				len(sh.PKRuntime.Drops), a.MapObjects.Drops.Len())
		}
		if destroyedBrickID != 0 {
			brick, ok := a.Actor(destroyedBrickID)
			if !ok || !brick.Alive {
				t.Fatalf("expected destroyed brick %d to be restored alive in Round 2", destroyedBrickID)
			}
		}
		if sh.PKRuntime.Portals != nil && len(sh.PKRuntime.Portals.PortalOrder) > 0 {
			p := sh.PKRuntime.Portals.Portals[sh.PKRuntime.Portals.PortalOrder[0]]
			if p.State != 1 {
				t.Fatalf("expected portal state reset to 1 in Round 2, got %d", p.State)
			}
		}

		// Verify SceneUpdate.Removed included Minion turrets, device 20007, and dropID, and S1734 Round 2 was emitted.
		removedSet := make(map[uint32]bool)
		sawRound2 := false
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleScene {
				if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
					for _, id := range sc.Removed {
						removedSet[id] = true
					}
				}
			}
			if p.MsgID == 1734 && len(p.Payload) >= 8 {
				if rn := binary.LittleEndian.Uint32(p.Payload[4:8]); rn == 2 {
					sawRound2 = true
				}
			}
		}
		for _, tid := range turretIDs {
			if !removedSet[tid] {
				t.Fatalf("expected Minion turret %d in SceneUpdate.Removed on Round 2 start", tid)
			}
		}
		if !removedSet[deviceID] {
			t.Fatalf("expected Minion device %d in SceneUpdate.Removed on Round 2 start", deviceID)
		}
		if !removedSet[trapID] {
			t.Fatalf("expected dynamic object %d in SceneUpdate.Removed on Round 2 start", trapID)
		}
		if dropID != 0 && !removedSet[dropID] {
			t.Fatalf("expected drop %d in SceneUpdate.Removed on Round 2 start", dropID)
		}
		if !sawRound2 {
			t.Fatal("expected S1734 round 2 packet on Round 2 start")
		}

		// Minion's kit/cooldowns/charges/MP must be completely reset in Round 2: placing 2 turrets must succeed immediately.
		p1, _ := a.Actor(1)
		p2, _ := a.Actor(2)
		p1.PKSafeUntil.Clear()
		p2.PKSafeUntil.Clear()
		if p1.MP != 100 {
			t.Fatalf("expected Minion MP reset to 100 in Round 2, got %d", p1.MP)
		}
		for _, dx := range []int{72, -72} {
			dest := geometry.IntPoint{X: p1.Position.X + dx, Y: p1.Position.Y}
			if !a.Map.CanWalkTo(geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}) {
				dest = p1.Position
			}
			a.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: sh.SceneID,
				Slot:    1,
				DX:      int16(dest.X),
				DY:      int16(dest.Y),
			}), clk.NowMillis())
			clk.Advance(1100 * time.Millisecond)
			a.Step(clk.NowMillis())
		}
		r2Turrets := 0
		for _, act := range a.ActorsInOrder() {
			if act.IsSummon && act.Alive {
				r2Turrets++
			}
		}
		if r2Turrets != 2 {
			t.Fatalf("expected Minion to be able to place 2 fresh turrets in Round 2, got %d", r2Turrets)
		}

		// Advance 80s inside safe zone (total match elapsed > 160s > 150s), place turrets again, and kill P1 so Camp 2 wins Round 2.
		p1.Position = modes.DeathCenter(40)
		p2.Position = modes.DeathCenter(40)
		clk.Advance(80000 * time.Millisecond)
		a.Step(clk.NowMillis())
		if a.Finished() {
			t.Fatal("Death mode match must not prematurely finish at >150s total when Round 2 is still in progress")
		}
		p1.Position = p1.Spawn
		p2.Position = p2.Spawn
		// Place a fresh turret in Round 2 right before Round 2 ends so Round 3 cleanup is exercised on live turrets.
		a.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: sh.SceneID,
			Slot:    1,
			DX:      int16(p1.Position.X),
			DY:      int16(p1.Position.Y),
		}), clk.NowMillis())
		p1.CommitHP(a, pycompat.DecimalFromInt(0), p2, false, clk.NowMillis())
		a.Step(clk.NowMillis())
		if sh.PKRuntime.Death.RoundPhase != "result" || sh.PKRuntime.Death.Scores[2] != 1 {
			t.Fatalf("expected Round 2 result phase with scores=[0,1,1], got phase=%s scores=%v",
				sh.PKRuntime.Death.RoundPhase, sh.PKRuntime.Death.Scores)
		}
	}) {
		t.Fatal("Arena.Do(round2) returned false")
	}

	// 4. Advance 5050ms to start Round 3 -> verify Round 2 turrets are cleaned up too!
	clk.Advance(5050 * time.Millisecond)
	if !sh.Arena.Do(func(a *arena.Arena) {
		a.Step(clk.NowMillis())
		if a.Finished() {
			t.Fatal("Round 3 must remain active and not prematurely end")
		}
		if sh.PKRuntime.Death.RoundNumber != 3 || sh.PKRuntime.Death.RoundPhase != "playing" {
			t.Fatalf("expected Round 3 playing, got round=%d phase=%s",
				sh.PKRuntime.Death.RoundNumber, sh.PKRuntime.Death.RoundPhase)
		}
		for _, act := range a.ActorsInOrder() {
			if act.IsSummon {
				t.Fatalf("unexpected summon actor %d left over in Round 3", act.ID)
			}
		}
	}) {
		t.Fatal("Arena.Do(round3) returned false")
	}
}
