package modes_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newWorldBossTestArena(t *testing.T, nowMS int64) (*arena.Arena, *modes.WorldBossArenaState, *arena.TankActor) {
	t.Helper()
	bmap := &geometry.MapData{
		ID:     modes.WorldBossMapID,
		Width:  1272,
		Height: 888,
		Bounds: geometry.Rect{Left: 24, Top: 24, Right: 1248, Bottom: 864},
		Spawns: map[int][]geometry.IntPoint{1: {{X: 636, Y: 756}}},
	}
	bm := geometry.NewBattleMap(bmap)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "wb-npc-test",
		SceneID: 1001,
		Mode:    "world_boss",
		MapID:   modes.WorldBossMapID,
		Map:     bm,
		Clock:   clock.NewFake(time.UnixMilli(nowMS)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	player := arena.NewTankActor(arena.TankActorConfig{
		ID:        1,
		Name:      "Player1",
		TankID:    10000001,
		TankLevel: 1,
		Camp:      1,
		Position:  geometry.IntPoint{X: 636, Y: 400},
		Stats: map[string]string{
			"iHp":      "10000",
			"iSpeed":   "200",
			"iArmor":   "100",
			"iEgArmor": "100",
		},
		Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(player, nowMS)

	wbState := modes.InstallWorldBossArena(1, modes.WorldBossDurationMS, nowMS)
	modes.AttachWorldBossArena(ar, wbState, modes.ParseWorldBossMapData(nil), player, modes.WorldBossMaxHPThousandth, nowMS)
	return ar, wbState, player
}

func TestWorldBossNpcImmunitiesBasicAndPhases(t *testing.T) {
	t.Parallel()
	nowMS := int64(1000)
	ar, wbState, player := newWorldBossTestArena(t, nowMS)
	mapData := modes.ParseWorldBossMapData(nil)

	boss := modes.SpawnWorldBossNpc(ar, wbState, mapData, 1, false, modes.WorldBossMaxHPThousandth, nowMS)
	if boss == nil {
		t.Fatalf("expected main boss to spawn")
	}
	beh, ok := boss.Behavior.(*modes.WorldBossNpcBehavior)
	if !ok || !beh.IsMain {
		t.Fatalf("expected main WorldBossNpcBehavior")
	}
	if !beh.CCImmune(ar, boss, false, nowMS) {
		t.Fatalf("main boss must be CC immune")
	}
	if !beh.HealBlocked(ar, boss, nowMS) {
		t.Fatalf("main boss must block healing")
	}

	// Verify healing is blocked on main boss even after taking damage.
	_, _ = player.Damage(ar, boss, pycompat.DecimalFromInt(5000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, nowMS)
	hpAfterHit := boss.HP.String()
	_, _ = boss.RestoreHP(ar, pycompat.DecimalFromInt(2000), boss, nowMS)
	if boss.HP.String() != hpAfterHit {
		t.Fatalf("main boss HP changed after RestoreHP: got %s, want %s", boss.HP.String(), hpAfterHit)
	}
	if wbState.Damage != 5_000_000 {
		t.Fatalf("expected 5_000_000 thousandths damage recorded, got %d", wbState.Damage)
	}

	// Verify 5-phase rotation: Quake -> Laser -> Summon -> Hole -> Weak.
	for step := 0; step < 5; step++ {
		due := wbState.Boss.CycleAt.AtMS
		ar.Step(due)
	}
	if !wbState.Boss.IsWeak(wbState.Boss.WeakUntil.AtMS - 100) {
		t.Fatalf("expected boss to enter Weak phase after 5 cycles")
	}
	armor := boss.CombatStat(ar, "iArmor", wbState.Boss.WeakUntil.AtMS-100)
	if armor.Sign() != 0 {
		t.Fatalf("expected 0 armor during Weak phase, got %s", armor.String())
	}

	// Verify summoned minions (spawned at phase 2) expire cleanly after 30s.
	var summonedMinion *arena.TankActor
	for _, a := range ar.ActorsInOrder() {
		if b2, ok2 := a.Behavior.(*modes.WorldBossNpcBehavior); ok2 && b2.Summoned {
			summonedMinion = a
			break
		}
	}
	if summonedMinion == nil {
		t.Fatalf("expected summoned minion from phase 2")
	}
	sBeh := summonedMinion.Behavior.(*modes.WorldBossNpcBehavior)
	ar.Step(sBeh.LifeEndAt.AtMS)
	if summonedMinion.Alive {
		t.Fatalf("expected summoned minion to expire at LifeEndAt")
	}
}

func TestWorldBossEnergyBeamAndShiftDeadlines(t *testing.T) {
	t.Parallel()
	nowMS := int64(5000)
	ar, wbState, player := newWorldBossTestArena(t, nowMS)
	mapData := modes.ParseWorldBossMapData(nil)
	boss := modes.SpawnWorldBossNpc(ar, wbState, mapData, 1, false, modes.WorldBossMaxHPThousandth, nowMS)

	// Collect 8 energy stacks and cast 1020099 beam on slot 1.
	for i := 0; i < 8; i++ {
		wbState.CollectEnergy(nowMS)
	}
	bossPos := boss.PositionAt(nowMS)
	if !player.Behavior.Cast(ar, player, arena.CastRequest{
		Slot: 1,
		Dest: geometry.IntPoint{X: int(bossPos.X), Y: int(bossPos.Y)},
	}, nowMS) {
		t.Fatalf("expected 8-stack energy beam cast to succeed")
	}
	if !wbState.BeamActive {
		t.Fatalf("expected BeamActive == true after cast")
	}

	// Add a dynamic drop & spawn, then ShiftAll(+10_000ms) and verify deadlines shift safely.
	wbState.OnMinionDeath(9001, 33, geometry.IntPoint{X: 200, Y: 200}, false, nowMS)
	dropBefore := wbState.Drops[0].EndAt.AtMS
	spawnBefore := wbState.Spawns[len(wbState.Spawns)-1].SpawnDueAt.AtMS

	ar.ShiftAll(10_000)
	if wbState.Drops[0].EndAt.AtMS != dropBefore+10_000 {
		t.Fatalf("drop EndAt not shifted: got %d, want %d", wbState.Drops[0].EndAt.AtMS, dropBefore+10_000)
	}
	if wbState.Spawns[len(wbState.Spawns)-1].SpawnDueAt.AtMS != spawnBefore+10_000 {
		t.Fatalf("spawn DueAt not shifted: got %d, want %d", wbState.Spawns[len(wbState.Spawns)-1].SpawnDueAt.AtMS, spawnBefore+10_000)
	}

	// Advance past first beam pulse (+200ms after shifted start = nowMS+10200).
	beforeDmg := wbState.Damage
	ar.Step(nowMS + 10_200)
	if wbState.Damage <= beforeDmg {
		t.Fatalf("expected beam pulse to damage boss, before=%d after=%d", beforeDmg, wbState.Damage)
	}
}

func TestWorldBossMetaAndBuyThewPythonOracle(t *testing.T) {
	t.Parallel()
	if err := modes.ValidateWorldBossMetaRequest([]byte{1}); err != nil {
		t.Fatalf("ValidateWorldBossMetaRequest([1]): %v", err)
	}
	if err := modes.ValidateWorldBossMetaRequest([]byte{1, 0}); err == nil {
		t.Fatalf("expected error on extra bytes in C60002")
	}

	r := modes.NewWorldBossRound(42, 1000)
	msgID, body, err := modes.EncodeWorldBossMetadataPacket(r, 2000, "none", 0)
	if err != nil {
		t.Fatalf("EncodeWorldBossMetadataPacket: %v", err)
	}
	if msgID != modes.WorldBossMetaReply {
		t.Fatalf("msgID = %d, want 60003", msgID)
	}
	n := int(binary.LittleEndian.Uint16(body[0:2]))
	if n != len(body)-2 {
		t.Fatalf("length prefix %d != body-2 %d", n, len(body)-2)
	}
	var parsed modes.WorldBossMetadata
	if err := json.Unmarshal(body[2:], &parsed); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if parsed.RoundID != 42 || parsed.State != 2 || parsed.HP != modes.WorldBossMaxHP || parsed.ReopensAtMS != nil || parsed.Rewards.ItemCount != 8 {
		t.Fatalf("unexpected metadata: %+v", parsed)
	}

	// C78 payload: <HIi (1, 1, 1) -> hex "01000100000001000000"
	c78Hex, _ := hex.DecodeString("01000100000001000000")
	if err := modes.ParseBuyThewPayload(c78Hex); err != nil {
		t.Fatalf("ParseBuyThewPayload valid: %v", err)
	}
	if err := modes.ParseBuyThewPayload([]byte{1, 0, 2, 0, 0, 0, 1, 0, 0, 0}); err == nil {
		t.Fatalf("expected error for wrong coinType")
	}

	// S1027 oracle: struct.pack('<iii', 200, 1, 0) = "c80000000100000000000000"
	frame1027 := modes.EncodeNotifyThew(200, 1, 0)
	wantBody, _ := hex.DecodeString("c80000000100000000000000")
	if !bytes.Equal(frame1027[8:], wantBody) {
		t.Fatalf("S1027 body = %x, want %x", frame1027[8:], wantBody)
	}
}
