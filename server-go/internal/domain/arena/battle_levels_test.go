package arena

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

type mockNezhaBehavior struct {
	BaseBehavior
	formMaxHP *apd.Decimal
}

func (m *mockNezhaBehavior) ScaleFormMaxHP(dc *pycompat.DecimalContext, factor *apd.Decimal) {
	if m.formMaxHP == nil || factor == nil {
		return
	}
	var next apd.Decimal
	if err := dc.Mul(&next, m.formMaxHP, factor); err == nil {
		m.formMaxHP = &next
	}
}

func TestBattleLevelsWirePackets(t *testing.T) {
	// Python: struct.pack('<IB', 1, 2).hex() == "0100000002"
	p1595 := EncodeBattleLevelUp(1, 2)
	want1595, _ := hex.DecodeString("0100000002")
	if p1595.MsgID != 1595 || p1595.ViewerID != 0 || !bytes.Equal(p1595.Payload, want1595) {
		t.Fatalf("S1595 mismatch: got msg=%d viewer=%d payload=%x, want %x", p1595.MsgID, p1595.ViewerID, p1595.Payload, want1595)
	}

	// Python: struct.pack('<HhhB', 0, 123, -45, 1).hex() == "00007b00d3ff01"
	p1585Kill := EncodeBattleExp(7, 0, 123, -45, true)
	want1585Kill, _ := hex.DecodeString("00007b00d3ff01")
	if p1585Kill.MsgID != 1585 || p1585Kill.ViewerID != 7 || !bytes.Equal(p1585Kill.Payload, want1585Kill) {
		t.Fatalf("S1585 kill mismatch: got msg=%d viewer=%d payload=%x, want %x", p1585Kill.MsgID, p1585Kill.ViewerID, p1585Kill.Payload, want1585Kill)
	}

	// Python: struct.pack('<HhhB', 85, 123, -45, 0).hex() == "55007b00d3ff00"
	p1585Exp := EncodeBattleExp(7, 85, 123, -45, false)
	want1585Exp, _ := hex.DecodeString("55007b00d3ff00")
	if p1585Exp.MsgID != 1585 || p1585Exp.ViewerID != 7 || !bytes.Equal(p1585Exp.Payload, want1585Exp) {
		t.Fatalf("S1585 exp mismatch: got msg=%d viewer=%d payload=%x, want %x", p1585Exp.MsgID, p1585Exp.ViewerID, p1585Exp.Payload, want1585Exp)
	}

	// Python: struct.pack('<IBi', 1001, 3, 2160).hex() == "e90300000370080000"
	p1560 := EncodeAttrSync(1001, 3, 2160)
	want1560, _ := hex.DecodeString("e90300000370080000")
	if p1560.MsgID != 1560 || !bytes.Equal(p1560.Payload, want1560) {
		t.Fatalf("S1560 mismatch: got %x, want %x", p1560.Payload, want1560)
	}
}

func TestBattleLevelsEnabled(t *testing.T) {
	for _, mapID := range []int{12, 14, 50, 169} {
		if !BattleLevelsEnabled(mapID, false) {
			t.Fatalf("expected BattleLevelsEnabled(%d, false) == true", mapID)
		}
		if BattleLevelsEnabled(mapID, true) {
			t.Fatalf("expected BattleLevelsEnabled(%d, true) == false", mapID)
		}
	}
	for _, mapID := range []int{0, 1, 101, 40002} {
		if BattleLevelsEnabled(mapID, false) {
			t.Fatalf("expected BattleLevelsEnabled(%d, false) == false", mapID)
		}
	}
}

func TestBattleLevelsGrantMultiLevelAndNezhaForm(t *testing.T) {
	cat := loadArenaTestCatalog(t)
	a := mustNewArena(t, ArenaConfig{
		MapID:   12,
		Catalog: cat,
	})
	baseStats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	actor := NewTankActor(TankActorConfig{
		ID:        1,
		AcctID:    1001,
		TankID:    10000001,
		TankLevel: 1,
		Camp:      1,
		Human:     true,
		Position:  geometry.IntPoint{X: 120, Y: 240},
		Stats:     baseStats,
	})
	a.AddActor(actor, 0)

	// Grant 1000 EXP at level 1:
	// nExp(1..5) = 100 + 115 + 155 + 215 + 295 = 880 -> reaches level 6 with 120 EXP remaining.
	state := NewBattleLevelState()
	pkts := GrantBattleExp(a, actor, state, 1000, 1000, nil, true, nil)

	if state.Level != 6 || state.Exp != 120 {
		t.Fatalf("got level=%d exp=%d, want level=6 exp=120", state.Level, state.Exp)
	}
	// Python oracle:
	// lv6 iHp = 2325 * 1.469328 = 3416.187600
	// lv6 iAttack = 238 * 1.469328 = 349.700064
	if actor.Stats["iHp"] != "3416.187600" {
		t.Fatalf("actor.Stats[iHp] = %s, want 3416.187600", actor.Stats["iHp"])
	}
	if actor.Stats["iAttack"] != "349.700064" {
		t.Fatalf("actor.Stats[iAttack] = %s, want 349.700064", actor.Stats["iAttack"])
	}
	if actor.MaxHP.Cmp(pycompat.MustDecimal("3416.187600")) != 0 {
		t.Fatalf("actor.MaxHP = %s, want 3416.187600", pycompat.FormatString(actor.MaxHP))
	}

	// Verify packets: 5x (S1595 + private S1585(0)), then S1560, S1564, and final private S1585(120).
	if len(pkts) != 13 {
		t.Fatalf("expected 13 packets, got %d", len(pkts))
	}
	if pkts[0].MsgID != 1595 || pkts[1].MsgID != 1585 || pkts[1].ViewerID != 1 {
		t.Fatalf("unexpected first level-up pair: %+v, %+v", pkts[0], pkts[1])
	}
	if pkts[10].MsgID != 1560 {
		t.Fatalf("expected S1560 at index 10, got %d", pkts[10].MsgID)
	}
	attrEv, err := DecodeAttrSync(pkts[10].Payload)
	if err != nil || attrEv.AttrType != 3 || attrEv.Value != 3417 {
		t.Fatalf("decoded S1560 = %+v (err=%v), want attr=3 value=3417", attrEv, err)
	}
	if pkts[11].MsgID != 1564 {
		t.Fatalf("expected S1564 scene HP at index 11, got %d", pkts[11].MsgID)
	}
	if pkts[12].MsgID != 1585 || pkts[12].ViewerID != 1 {
		t.Fatalf("expected final private S1585 at index 12, got %+v", pkts[12])
	}

	// Nezha (10000082) form MaxHP scaling.
	nezhaStats, err := cat.TankStats(10000082, 1, 0)
	if err != nil {
		t.Fatalf("Nezha TankStats: %v", err)
	}
	nezhaBeh := &mockNezhaBehavior{formMaxHP: pycompat.MustDecimal("2000")}
	nezha := NewTankActor(TankActorConfig{
		ID:        2,
		AcctID:    1002,
		TankID:    10000082,
		TankLevel: 1,
		Camp:      1,
		Human:     false,
		Stats:     nezhaStats,
		Behavior:  nezhaBeh,
	})
	a.AddActor(nezha, 0)
	nezhaState := NewBattleLevelState()
	GrantBattleExp(a, nezha, nezhaState, 585, 1000, nil, false, nil)
	if nezhaState.Level != 5 {
		t.Fatalf("Nezha level = %d, want 5", nezhaState.Level)
	}
	// factor 1->5 is 1.360489 -> 2000 * 1.360489 = 2720.978000
	if nezhaBeh.formMaxHP.Cmp(pycompat.MustDecimal("2720.978")) != 0 {
		t.Fatalf("Nezha formMaxHP = %s, want 2720.978", pycompat.FormatString(nezhaBeh.formMaxHP))
	}

	// Level 20 cap clears leftover EXP and ignores further grants.
	GrantBattleExp(a, actor, state, 100000, 2000, nil, false, nil)
	if state.Level != 20 || state.Exp != 0 {
		t.Fatalf("expected cap at level 20 exp 0, got level=%d exp=%d", state.Level, state.Exp)
	}
	if extra := GrantBattleExp(a, actor, state, 500, 3000, nil, false, nil); len(extra) != 0 {
		t.Fatalf("expected no packets at max level, got %d", len(extra))
	}
}

func TestBattleLevelsRewardDeath(t *testing.T) {
	cat := loadArenaTestCatalog(t)
	a := mustNewArena(t, ArenaConfig{
		MapID:   12,
		Catalog: cat,
	})
	states := map[int]*BattleLevelState{}
	getState := func(act *TankActor) *BattleLevelState {
		if s, ok := states[act.ID]; ok {
			return s
		}
		s := NewBattleLevelState()
		states[act.ID] = s
		return s
	}

	p1Stats, _ := cat.TankStats(10000001, 1, 0)
	p1 := NewTankActor(TankActorConfig{
		ID: 1, AcctID: 1001, TankID: 10000001, TankLevel: 1, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 100, Y: 100}, Stats: p1Stats,
	})
	p2 := NewTankActor(TankActorConfig{
		ID: 3, AcctID: 1003, TankID: 10000001, TankLevel: 1, Camp: 1, Human: false,
		Position: geometry.IntPoint{X: 150, Y: 100}, Stats: p1Stats.Clone(),
	})
	p3 := NewTankActor(TankActorConfig{
		ID: 4, AcctID: 1004, TankID: 10000001, TankLevel: 1, Camp: 1, Human: false,
		Position: geometry.IntPoint{X: 200, Y: 100}, Stats: p1Stats.Clone(),
	})
	enemy := NewTankActor(TankActorConfig{
		ID: 2, AcctID: 1002, TankID: 10000001, TankLevel: 1, Camp: 2, Human: false,
		Position: geometry.IntPoint{X: 250, Y: 100}, Stats: p1Stats.Clone(),
	})
	a.AddActor(p1, 0)
	a.AddActor(p2, 0)
	a.AddActor(p3, 0)
	a.AddActor(enemy, 0)

	// 1. Player/bot kill awards 50 XP to killer.
	enemy.HasDamageCredit = true
	enemy.DamageCreditID = p1.ID
	enemy.DamageCreditGen = p1.Generation
	pkts := RewardBattleLevelDeath(a, enemy, 1000, getState, nil, 0)
	if len(pkts) == 0 || getState(p1).Exp != 50 {
		t.Fatalf("expected 50 XP for player kill, got exp=%d pkts=%d", getState(p1).Exp, len(pkts))
	}

	// 2. Map object kill (NpcTemplate 402: nCampBattleExp=200, nSingleBattleExp=100, nCampBattleRadius=1000).
	// 3 alive camp-1 actors in radius -> 200 / 3 = 66 rem 2 -> IDs 1 (+67), 3 (+67), 4 (+66), plus killer ID 1 (+100).
	mapObj := NewTankActor(TankActorConfig{
		ID: 9001, TankID: 402, Camp: 2, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 200, Y: 100},
		Stats:    gamedata.Row{"iHp": "500"},
	})
	mapObj.HasDamageCredit = true
	mapObj.DamageCreditID = p1.ID
	mapObj.DamageCreditGen = p1.Generation
	a.AddActor(mapObj, 0)

	RewardBattleLevelDeath(a, mapObj, 2000, getState, nil, 402)
	// p1 had 50, +67 -> 117 (lv2, rem 17), +100 -> 117 (lv3, rem 2)!
	if getState(p1).Level != 3 || getState(p1).Exp != 2 {
		t.Fatalf("p1 after mapObj = (lv=%d, exp=%d), want (lv=3, exp=2)", getState(p1).Level, getState(p1).Exp)
	}
	if getState(p2).Level != 1 || getState(p2).Exp != 67 {
		t.Fatalf("p2 after mapObj = (lv=%d, exp=%d), want (lv=1, exp=67)", getState(p2).Level, getState(p2).Exp)
	}
	if getState(p3).Level != 1 || getState(p3).Exp != 66 {
		t.Fatalf("p3 after mapObj = (lv=%d, exp=%d), want (lv=1, exp=66)", getState(p3).Level, getState(p3).Exp)
	}

	// 3. Base robot kill (AINpcTemplate 2431: nCampBattleExp=300, nSingleBattleExp=50, nCampBattleRadius=600).
	baseBot := NewTankActor(TankActorConfig{
		ID: 9002, TankID: 2431, Camp: 2, IsNPC: true, IsBase: true,
		Position: geometry.IntPoint{X: 200, Y: 100},
		Stats:    gamedata.Row{"iHp": "500"},
	})
	baseBot.HasDamageCredit = true
	baseBot.DamageCreditID = p2.ID
	baseBot.DamageCreditGen = p2.Generation
	a.AddActor(baseBot, 0)

	RewardBattleLevelDeath(a, baseBot, 3000, getState, nil, 2431)
	// p2 had 67, +100 camp -> 167 (lv2, rem 67), +50 single -> 117 (lv3, rem 2).
	if getState(p2).Level != 3 || getState(p2).Exp != 2 {
		t.Fatalf("p2 after baseBot = (lv=%d, exp=%d), want (lv=3, exp=2)", getState(p2).Level, getState(p2).Exp)
	}
}
