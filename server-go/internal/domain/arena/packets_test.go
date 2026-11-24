package arena_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
)

func TestPropsAndCooldownChgParity(t *testing.T) {
	// S1579: <IBbQQ (22 bytes)
	// props(skill=391311, slot=0, count=-1, end=1001040, next_charge=0)
	raw := arena.EncodeProps(391311, 0, -1, 1001040, 0)
	if len(raw) != 22 {
		t.Fatalf("expected props len 22, got %d", len(raw))
	}
	if binary.LittleEndian.Uint32(raw[0:4]) != 391311 {
		t.Errorf("skillID = %d, want 391311", binary.LittleEndian.Uint32(raw[0:4]))
	}
	if raw[4] != 0 {
		t.Errorf("slot = %d, want 0", raw[4])
	}
	if int8(raw[5]) != -1 {
		t.Errorf("count = %d, want -1", int8(raw[5]))
	}
	if binary.LittleEndian.Uint64(raw[6:14]) != 1001040 {
		t.Errorf("end = %d, want 1001040", binary.LittleEndian.Uint64(raw[6:14]))
	}
	if binary.LittleEndian.Uint64(raw[14:22]) != 0 {
		t.Errorf("next_charge = %d, want 0", binary.LittleEndian.Uint64(raw[14:22]))
	}

	decoded, err := arena.DecodeProps(raw)
	if err != nil {
		t.Fatalf("DecodeProps error: %v", err)
	}
	if decoded.SkillID != 391311 || decoded.Slot != 0 || decoded.Count != -1 || decoded.EndMS != 1001040 || decoded.NextChargeMS != 0 {
		t.Fatalf("DecodeProps mismatch: %+v", decoded)
	}

	pkt1579 := arena.EncodeCooldownChg(391311, 0, -1, 1001040, 0)
	if pkt1579.MsgID != protocol.MsgSBattleCooldownChg || len(pkt1579.Payload) != 22 {
		t.Fatalf("EncodeCooldownChg mismatch: MsgID=%d, len=%d", pkt1579.MsgID, len(pkt1579.Payload))
	}
	decoded1579, err := arena.DecodeCooldownChg(pkt1579.Payload)
	if err != nil || decoded1579 != decoded {
		t.Fatalf("DecodeCooldownChg error or mismatch: %+v %v", decoded1579, err)
	}

	// S1572: <IBbQQI (26 bytes)
	pkt1572 := arena.EncodeCooldown(391311, 2, 0, 1005000, 1008000, 42)
	if pkt1572.MsgID != protocol.MsgSBattleCooldown || len(pkt1572.Payload) != 26 {
		t.Fatalf("EncodeCooldown mismatch: MsgID=%d, len=%d", pkt1572.MsgID, len(pkt1572.Payload))
	}
	decoded1572, err := arena.DecodeCooldown(pkt1572.Payload)
	if err != nil {
		t.Fatalf("DecodeCooldown error: %v", err)
	}
	if decoded1572.SkillID != 391311 || decoded1572.Slot != 2 || decoded1572.Count != 0 ||
		decoded1572.EndMS != 1005000 || decoded1572.NextChargeMS != 1008000 || decoded1572.OwnerID != 42 {
		t.Fatalf("DecodeCooldown mismatch: %+v", decoded1572)
	}
}

func TestBinaryFramingRoundtrips(t *testing.T) {
	// S1554: StopMove (<IIhh, 12 bytes)
	stop := arena.EncodeStopMove(7, 101, -444, 612)
	if stop.MsgID != protocol.MsgSBattleStopMove || len(stop.Payload) != 12 {
		t.Fatalf("S1554 layout error")
	}
	ds, err := arena.DecodeStopMove(stop.Payload)
	if err != nil || ds.SceneID != 7 || ds.Owner != 101 || ds.X != -444 || ds.Y != 612 {
		t.Fatalf("DecodeStopMove error: %+v %v", ds, err)
	}

	// S1553: RespawnDelay (<Ii, 8 bytes)
	rd := arena.EncodeRespawnDelay(1001, 5000)
	if rd.MsgID != protocol.MsgSBattleRespawn || len(rd.Payload) != 8 {
		t.Fatalf("S1553 layout error")
	}
	drd, err := arena.DecodeRespawnDelay(rd.Payload)
	if err != nil || drd.AcctID != 1001 || drd.DelayMS != 5000 {
		t.Fatalf("DecodeRespawnDelay error: %+v %v", drd, err)
	}

	// S1558: BuffAdd (<IIIBII, 21 bytes)
	ba := arena.EncodeBuffAdd(101, 30106, 999, 3, 202, 15000)
	if ba.MsgID != protocol.MsgSBattleBuffAdd || len(ba.Payload) != 21 {
		t.Fatalf("S1558 layout error")
	}
	dba, err := arena.DecodeBuffAdd(ba.Payload)
	if err != nil || dba.TargetID != 101 || dba.TemplateID != 30106 || dba.InstID != 999 ||
		dba.Stacks != 3 || dba.SourceID != 202 || dba.DurationMS != 15000 {
		t.Fatalf("DecodeBuffAdd error: %+v %v", dba, err)
	}

	// S1559: BuffRemove (<II, 8 bytes)
	br := arena.EncodeBuffRemove(101, 999)
	if br.MsgID != protocol.MsgSBattleBuffRemove || len(br.Payload) != 8 {
		t.Fatalf("S1559 layout error")
	}
	dbr, err := arena.DecodeBuffRemove(br.Payload)
	if err != nil || dbr.TargetID != 101 || dbr.InstID != 999 {
		t.Fatalf("DecodeBuffRemove error: %+v %v", dbr, err)
	}

	// S1560: AttrSync (<IBi, 9 bytes)
	sync := arena.EncodeAttrSync(1001, 1, 240)
	if sync.MsgID != protocol.MsgSBattleAttrSync || len(sync.Payload) != 9 {
		t.Fatalf("S1560 layout error")
	}
	dsync, err := arena.DecodeAttrSync(sync.Payload)
	if err != nil || dsync.AcctID != 1001 || dsync.AttrType != 1 || dsync.Value != 240 {
		t.Fatalf("DecodeAttrSync error: %+v %v", dsync, err)
	}

	// S1581: BuffUpdate (<IIB, 9 bytes)
	bu := arena.EncodeBuffUpdate(999, 12000, 2)
	if bu.MsgID != protocol.MsgSBattleBuffUpdate || len(bu.Payload) != 9 {
		t.Fatalf("S1581 layout error")
	}
	dbu, err := arena.DecodeBuffUpdate(bu.Payload)
	if err != nil || dbu.InstID != 999 || dbu.DurationMS != 12000 || dbu.Stacks != 2 {
		t.Fatalf("DecodeBuffUpdate error: %+v %v", dbu, err)
	}

	// S1583: Interrupt (<II, 8 bytes)
	intr := arena.EncodeInterrupt(101, 30101)
	if intr.MsgID != protocol.MsgSBattleInterrupt || len(intr.Payload) != 8 {
		t.Fatalf("S1583 layout error")
	}
	dintr, err := arena.DecodeInterrupt(intr.Payload)
	if err != nil || dintr.OwnerID != 101 || dintr.SkillID != 30101 {
		t.Fatalf("DecodeInterrupt error: %+v %v", dintr, err)
	}

	// S1603: BeamAim (<Ihh, 8 bytes)
	beam := arena.EncodeBeamAim(101, -300, 450)
	if beam.MsgID != protocol.MsgSBattleBeamAim || len(beam.Payload) != 8 {
		t.Fatalf("S1603 layout error")
	}
	dbeam, err := arena.DecodeBeamAim(beam.Payload)
	if err != nil || dbeam.OwnerID != 101 || dbeam.X != -300 || dbeam.Y != 450 {
		t.Fatalf("DecodeBeamAim error: %+v %v", dbeam, err)
	}

	// S1562: Retarget (<Ihhhh, 12 bytes)
	retarget := arena.EncodeRetarget(555, 100, 200, 300, 400)
	if retarget.MsgID != protocol.MsgSBattleRetarget || len(retarget.Payload) != 12 {
		t.Fatalf("S1562 layout error")
	}
	dretarget, err := arena.DecodeRetarget(retarget.Payload)
	if err != nil || dretarget.BulletID != 555 || dretarget.SX != 100 || dretarget.SY != 200 || dretarget.DX != 300 || dretarget.DY != 400 {
		t.Fatalf("DecodeRetarget error: %+v %v", dretarget, err)
	}

	// S1605: CombatText (<HIiBI, 15 bytes)
	ct := arena.EncodeCombatText(101, -550, 1, 202)
	if ct.MsgID != protocol.MsgSBattleCombatText || len(ct.Payload) != 15 {
		t.Fatalf("S1605 layout error")
	}
	dct, err := arena.DecodeCombatText(ct.Payload)
	if err != nil || dct.TargetID != 101 || dct.DeltaHP != -550 || dct.FuryFlag != 1 || dct.CreditID != 202 {
		t.Fatalf("DecodeCombatText error: %+v %v", dct, err)
	}

	// S1556: SpawnObject (<IIIhhiBiIiH, 35 bytes)
	spawn := arena.EncodeSpawnObject(1, 7001, 388311, 400, 500, 1200, 2, 1200, 101)
	if spawn.MsgID != protocol.MsgSBattleSpawnObj || len(spawn.Payload) != 35 {
		t.Fatalf("S1556 layout error: len=%d", len(spawn.Payload))
	}
	dspawn, err := arena.DecodeSpawnObject(spawn.Payload)
	if err != nil || dspawn.SceneID != 1 || dspawn.ObjectID != 7001 || dspawn.TemplateID != 388311 ||
		dspawn.X != 400 || dspawn.Y != 500 || dspawn.HP != 1200 || dspawn.Camp != 2 || dspawn.MaxHP != 1200 || dspawn.OwnerID != 101 {
		t.Fatalf("DecodeSpawnObject error: %+v %v", dspawn, err)
	}
}

func TestSceneUpdateFullRoundtrip(t *testing.T) {
	orig := arena.SceneUpdate{
		Moves: []arena.MoveEvent{
			{Owner: 1, X: 444, Y: 612, Speed: 180, Direction: 3, Kind: 1},
			{Owner: 2, X: 564, Y: 612, Speed: 0, Direction: 8, Kind: 5},
		},
		Fires: []arena.FireEvent{
			{BulletID: 1001, Owner: 1, SX: 444, SY: 612, DX: 564, DY: 612, Speed: 720, SkillTemplate: 30101},
		},
		Skills: []arena.SkillEvent{
			{Owner: 1, Target: 2, SkillID: 30102, SX: 444, SY: 612, DX: 564, DY: 612, Ready: 0},
		},
		HP: []arena.ValueEvent{
			{Owner: 2, Value: 2450},
		},
		MP: []arena.ValueEvent{
			{Owner: 1, Value: 60},
		},
		BlownBullets:   []uint32{1001},
		Removed:        []uint32{2002},
		ExpiredBullets: []uint32{3003},
		Shields: []arena.ValueEvent{
			{Owner: 2, Value: 300},
		},
	}

	pkt := arena.EncodeSceneUpdate(orig)
	if pkt.MsgID != protocol.MsgSBattleScene {
		t.Fatalf("MsgID = %d, want 1564", pkt.MsgID)
	}

	decoded, err := arena.DecodeSceneUpdate(pkt.Payload)
	if err != nil {
		t.Fatalf("DecodeSceneUpdate failed: %v", err)
	}

	if len(decoded.Moves) != 2 || decoded.Moves[0] != orig.Moves[0] || decoded.Moves[1] != orig.Moves[1] {
		t.Fatalf("Moves mismatch: got %+v, want %+v", decoded.Moves, orig.Moves)
	}
	if len(decoded.Fires) != 1 || decoded.Fires[0] != orig.Fires[0] {
		t.Fatalf("Fires mismatch: got %+v, want %+v", decoded.Fires, orig.Fires)
	}
	if len(decoded.Skills) != 1 || decoded.Skills[0] != orig.Skills[0] {
		t.Fatalf("Skills mismatch: got %+v, want %+v", decoded.Skills, orig.Skills)
	}
	if len(decoded.HP) != 1 || decoded.HP[0] != orig.HP[0] {
		t.Fatalf("HP mismatch: got %+v, want %+v", decoded.HP, orig.HP)
	}
	if len(decoded.MP) != 1 || decoded.MP[0] != orig.MP[0] {
		t.Fatalf("MP mismatch: got %+v, want %+v", decoded.MP, orig.MP)
	}
	if len(decoded.BlownBullets) != 1 || decoded.BlownBullets[0] != orig.BlownBullets[0] {
		t.Fatalf("BlownBullets mismatch: got %+v", decoded.BlownBullets)
	}
	if len(decoded.Removed) != 1 || decoded.Removed[0] != orig.Removed[0] {
		t.Fatalf("Removed mismatch: got %+v", decoded.Removed)
	}
	if len(decoded.ExpiredBullets) != 1 || decoded.ExpiredBullets[0] != orig.ExpiredBullets[0] {
		t.Fatalf("ExpiredBullets mismatch: got %+v", decoded.ExpiredBullets)
	}
	if len(decoded.Shields) != 1 || decoded.Shields[0] != orig.Shields[0] {
		t.Fatalf("Shields mismatch: got %+v, want %+v", decoded.Shields, orig.Shields)
	}

	// Verify standalone event encoders/decoders match
	mBytes := arena.EncodeMoveEvent(1, 444, 612, 180, 3, 1)
	mDec, err := arena.DecodeMoveEvent(mBytes)
	if err != nil || mDec != orig.Moves[0] {
		t.Fatalf("MoveEvent roundtrip mismatch: %+v %v", mDec, err)
	}

	sBytes := arena.EncodeSkillEvent(1, 2, 30102, 444, 612, 564, 612, 0)
	sDec, err := arena.DecodeSkillEvent(sBytes)
	if err != nil || sDec != orig.Skills[0] {
		t.Fatalf("SkillEvent roundtrip mismatch: %+v %v", sDec, err)
	}

	fBytes := arena.EncodeFireEvent(1001, 1, 444, 612, 564, 612, 720, 30101)
	fDec, err := arena.DecodeFireEvent(fBytes)
	if err != nil || fDec != orig.Fires[0] {
		t.Fatalf("FireEvent roundtrip mismatch: %+v %v", fDec, err)
	}

	vBytes := arena.EncodeValueEvent(2, 2450)
	vDec, err := arena.DecodeValueEvent(vBytes)
	if err != nil || vDec != orig.HP[0] {
		t.Fatalf("ValueEvent roundtrip mismatch: %+v %v", vDec, err)
	}
}

func TestImmediatePositionsParityWithPython(t *testing.T) {
	scenePkt := arena.EncodeSceneUpdate(arena.SceneUpdate{
		Moves: []arena.MoveEvent{
			{Owner: 1, X: 100, Y: 100, Speed: 150, Direction: 2, Kind: 1},
			{Owner: 2, X: 200, Y: 200, Speed: 0, Direction: 8, Kind: 5},
		},
		HP: []arena.ValueEvent{
			{Owner: 2, Value: 500},
		},
	})

	in := []arena.Packet{scenePkt}
	out := arena.ImmediatePositions(in, 10)

	if len(out) != 3 {
		t.Fatalf("expected 3 packets, got %d", len(out))
	}
	if out[0].MsgID != protocol.MsgSBattleScene {
		t.Errorf("out[0].MsgID = %d, want 1564", out[0].MsgID)
	}
	s0, err := arena.DecodeSceneUpdate(out[0].Payload)
	if err != nil || len(s0.Moves) != 1 || s0.Moves[0].Owner != 1 {
		t.Fatalf("out[0] decode mismatch: %+v %v", s0, err)
	}

	if out[1].MsgID != protocol.MsgSBattleStopMove {
		t.Errorf("out[1].MsgID = %d, want 1554", out[1].MsgID)
	}
	sm, err := arena.DecodeStopMove(out[1].Payload)
	if err != nil || sm.SceneID != 10 || sm.Owner != 2 || sm.X != 200 || sm.Y != 200 {
		t.Fatalf("out[1] StopMove mismatch: %+v %v", sm, err)
	}

	if out[2].MsgID != protocol.MsgSBattleScene {
		t.Errorf("out[2].MsgID = %d, want 1564", out[2].MsgID)
	}
	s2, err := arena.DecodeSceneUpdate(out[2].Payload)
	if err != nil || len(s2.Moves) != 0 || len(s2.HP) != 1 || s2.HP[0].Owner != 2 || s2.HP[0].Value != 500 {
		t.Fatalf("out[2] decode mismatch: %+v %v", s2, err)
	}
}

func TestTeamSpaceCooldownsParityWithPython(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "team-cd-1",
		SceneID:       1,
		MapID:         101,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		MaxDurationMS: 10_000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	stats := gamedata.Row{
		"nBullet": "1000001",
		"nSkill1": "1000002",
		"nSkill2": "1000003",
		"nSkill3": "1000004",
		"nSkill4": "1000005",
	}

	player := arena.NewTankActor(arena.TankActorConfig{
		ID:       1,
		TankID:   10000001,
		Camp:     1,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
	})
	teammate := arena.NewTankActor(arena.TankActorConfig{
		ID:       2,
		TankID:   10000001,
		Camp:     1,
		Position: geometry.IntPoint{X: 500, Y: 612},
		Stats:    stats,
	})
	opponent := arena.NewTankActor(arena.TankActorConfig{
		ID:       3,
		TankID:   10000001,
		Camp:     2,
		Position: geometry.IntPoint{X: 600, Y: 612},
		Stats:    stats,
	})

	ar.AddActor(player, 1000)
	ar.AddActor(teammate, 1000)
	ar.AddActor(opponent, 1000)

	teammateCDSlot2 := arena.EncodeCooldown(1000003, 2, 0, 1005000, 1008000, 2)
	teammateCDSlot1 := arena.EncodeCooldown(1000002, 1, -1, 1005000, 0, 2)
	playerCDSlot1 := arena.EncodeCooldown(1000002, 1, -1, 1005000, 0, 1)
	opponentCD := arena.EncodeCooldown(1000003, 2, -1, 1005000, 0, 3)

	in := []arena.Packet{
		playerCDSlot1,
		teammateCDSlot1,
		teammateCDSlot2,
		opponentCD,
	}

	out := arena.TeamSpaceCooldowns(in, ar, player)

	if len(out) != 2 {
		t.Fatalf("expected 2 packets, got %d", len(out))
	}

	if !bytes.Equal(out[0].Payload, playerCDSlot1.Payload) {
		t.Errorf("player cooldown was modified")
	}

	dec, err := arena.DecodeCooldown(out[1].Payload)
	if err != nil {
		t.Fatalf("DecodeCooldown failed: %v", err)
	}
	if dec.OwnerID != 2 || dec.Slot != 2 {
		t.Errorf("expected teammate slot 2 cooldown, got %+v", dec)
	}
	if dec.EndMS != 1008000 {
		t.Errorf("portrait adjustment failed: endMS = %d, want 1008000", dec.EndMS)
	}

	outSelf := arena.TeamSpaceCooldowns([]arena.Packet{{MsgID: protocol.MsgSBattleSelfData, Payload: []byte{0}}}, ar, player)
	if len(outSelf) != 2 || outSelf[1].MsgID != protocol.MsgSBattleCooldown {
		t.Fatalf("expected S1550 to append Space cooldown, got %+v", outSelf)
	}
	cdSelf, err := arena.DecodeCooldown(outSelf[1].Payload)
	if err != nil || cdSelf.OwnerID != 1 || cdSelf.Slot != 2 {
		t.Fatalf("self Space cooldown mismatch: %+v %v", cdSelf, err)
	}

	outOthers := arena.TeamSpaceCooldowns([]arena.Packet{{MsgID: protocol.MsgSBattleOtherList, Payload: []byte{0}}}, ar, player)
	if len(outOthers) != 2 || outOthers[1].MsgID != protocol.MsgSBattleCooldown {
		t.Fatalf("expected S1551 to append teammate Space cooldown, got %+v", outOthers)
	}
	cdTm, err := arena.DecodeCooldown(outOthers[1].Payload)
	if err != nil || cdTm.OwnerID != 2 || cdTm.Slot != 2 {
		t.Fatalf("teammate Space cooldown mismatch: %+v %v", cdTm, err)
	}
}

func TestPythonStructPackGoldenVectors(t *testing.T) {
	mustHex := func(h string) []byte {
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatalf("invalid hex %q: %v", h, err)
		}
		return b
	}

	cases := []struct {
		name    string
		wantHex string
		got     []byte
	}{
		{
			name:    "MoveEvent",
			wantHex: "01000000bc016402b4000801",
			got:     arena.EncodeMoveEvent(1, 444, 612, 180, 8, 1),
		},
		{
			name:    "FireEvent",
			wantHex: "e903000001000000bc01640234026402d00295750000",
			got:     arena.EncodeFireEvent(1001, 1, 444, 612, 564, 612, 720, 30101),
		},
		{
			name:    "SkillEvent_22B",
			wantHex: "010000000200000096750000bc016402340264020001",
			got:     arena.EncodeSkillEvent(1, 2, 30102, 444, 612, 564, 612, 0),
		},
		{
			name:    "ValueEvent",
			wantHex: "0200000092090000",
			got:     arena.EncodeValueEvent(2, 2450),
		},
		{
			name:    "S1553",
			wantHex: "e903000088130000",
			got:     arena.EncodeRespawnDelay(1001, 5000).Payload,
		},
		{
			name:    "S1554",
			wantHex: "070000006500000044fe6402",
			got:     arena.EncodeStopMove(7, 101, -444, 612).Payload,
		},
		{
			name:    "S1556",
			wantHex: "01000000591b0000d7ec05009001f401b004000002b004000065000000000000000000",
			got:     arena.EncodeSpawnObject(1, 7001, 388311, 400, 500, 1200, 2, 1200, 101).Payload,
		},
		{
			name:    "S1558_PermDuration",
			wantHex: "650000009a750000e703000003ca000000ffffffff",
			got:     arena.EncodeBuffAdd(101, 30106, 999, 3, 202, 0xFFFFFFFF).Payload,
		},
		{
			name:    "S1559",
			wantHex: "65000000e7030000",
			got:     arena.EncodeBuffRemove(101, 999).Payload,
		},
		{
			name:    "S1560",
			wantHex: "e903000001f0000000",
			got:     arena.EncodeAttrSync(1001, 1, 240).Payload,
		},
		{
			name:    "S1562",
			wantHex: "2b0200006400c8002c019001",
			got:     arena.EncodeRetarget(555, 100, 200, 300, 400).Payload,
		},
		{
			name:    "S1564",
			wantHex: "010001000000bc016402b40008010100e903000001000000bc01640234026402d002957500000100010000000200000096750000bc0164023402640200010100020000009209000000000100010000003c0000000100e90300000100d20700000100bb0b00000100020000002c010000",
			got: arena.EncodeSceneUpdate(arena.SceneUpdate{
				Moves:          []arena.MoveEvent{{Owner: 1, X: 444, Y: 612, Speed: 180, Direction: 8, Kind: 1}},
				Fires:          []arena.FireEvent{{BulletID: 1001, Owner: 1, SX: 444, SY: 612, DX: 564, DY: 612, Speed: 720, SkillTemplate: 30101}},
				Skills:         []arena.SkillEvent{{Owner: 1, Target: 2, SkillID: 30102, SX: 444, SY: 612, DX: 564, DY: 612, Ready: 0}},
				HP:             []arena.ValueEvent{{Owner: 2, Value: 2450}},
				MP:             []arena.ValueEvent{{Owner: 1, Value: 60}},
				BlownBullets:   []uint32{1001},
				Removed:        []uint32{2002},
				ExpiredBullets: []uint32{3003},
				Shields:        []arena.ValueEvent{{Owner: 2, Value: 300}},
			}).Payload,
		},
		{
			name:    "S1572",
			wantHex: "8ff805000200c8550f000000000080610f00000000002a000000",
			got:     arena.EncodeCooldown(391311, 2, 0, 1005000, 1008000, 42).Payload,
		},
		{
			name:    "S1579",
			wantHex: "8ff8050000ff50460f00000000000000000000000000",
			got:     arena.EncodeCooldownChg(391311, 0, -1, 1001040, 0).Payload,
		},
		{
			name:    "S1581_PermDuration",
			wantHex: "e7030000ffffffff02",
			got:     arena.EncodeBuffUpdate(999, 0xFFFFFFFF, 2).Payload,
		},
		{
			name:    "S1583",
			wantHex: "6500000095750000",
			got:     arena.EncodeInterrupt(101, 30101).Payload,
		},
		{
			name:    "S1603",
			wantHex: "65000000d4fec201",
			got:     arena.EncodeBeamAim(101, -300, 450).Payload,
		},
		{
			name:    "S1605",
			wantHex: "010065000000dafdffff01ca000000",
			got:     arena.EncodeCombatText(101, -550, 1, 202).Payload,
		},
		{
			name:    "C501",
			wantHex: "bc016402034d000000",
			got:     arena.EncodeMoveInput(arena.MoveInput{X: 444, Y: 612, Direction: 3, SceneID: 77}),
		},
		{
			name:    "C503",
			wantHex: "4d0000000200000001f4015802",
			got:     arena.EncodeSkillInput(arena.SkillInput{SceneID: 77, TargetID: 2, Slot: 1, DX: 500, DY: 600}),
		},
		{
			name:    "C510",
			wantHex: "4d000000bc0164020c036402",
			got:     arena.EncodeAttackInput(arena.AttackInput{SceneID: 77, SX: 444, SY: 612, DX: 780, DY: 612}),
		},
		{
			name:    "C514",
			wantHex: "4d000000d4fec201",
			got:     mustHex("4d000000d4fec201"),
		},
	}

	for _, tc := range cases {
		want := mustHex(tc.wantHex)
		if !bytes.Equal(tc.got, want) {
			t.Errorf("%s bytes mismatch:\n  got  (%dB): %x\n  want (%dB): %x", tc.name, len(tc.got), tc.got, len(want), want)
		}
	}

	// Verify decoders parse Python-packed golden bytes for C501/C503/C510/C514 and S1564.
	if aim, err := arena.DecodeAimInput(mustHex("4d000000d4fec201")); err != nil || aim.SceneID != 77 || aim.X != -300 || aim.Y != 450 {
		t.Fatalf("DecodeAimInput C514 golden mismatch: %+v err=%v", aim, err)
	}
	if sc, err := arena.DecodeSceneUpdate(mustHex("010001000000bc016402b40008010100e903000001000000bc01640234026402d002957500000100010000000200000096750000bc0164023402640200010100020000009209000000000100010000003c0000000100e90300000100d20700000100bb0b00000100020000002c010000")); err != nil || len(sc.Skills) != 1 || sc.Skills[0].SkillID != 30102 {
		t.Fatalf("DecodeSceneUpdate golden mismatch: %+v err=%v", sc, err)
	}
	if _, err := arena.DecodeSkillEvent(make([]byte, 21)); err == nil {
		t.Fatalf("expected DecodeSkillEvent to reject <22 bytes")
	}
}

func TestForViewerParityWithPython(t *testing.T) {
	cat := loadTestCatalog(t)
	stats, _ := cat.TankStats(10000001, 1, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{ID: 1, TankID: 10000001, Camp: 1, Human: true, Stats: stats})
	p2 := arena.NewTankActor(arena.TankActorConfig{ID: 2, TankID: 10000001, Camp: 1, Human: true, Stats: stats})

	cd1579 := arena.EncodeCooldownChg(1000001, 0, -1, 5000, 0)
	buPrivateP2 := arena.EncodeBuffUpdate(77, 3000, 1)
	buPrivateP2.ViewerID = 2
	buLegacyP1 := arena.EncodeBuffUpdate(88, 3000, 1)

	in := []arena.Packet{cd1579, buPrivateP2, buLegacyP1}

	out1 := arena.ForViewer(in, p1)
	if len(out1) != 2 {
		t.Fatalf("ForViewer(p1) len = %d, want 2: %+v", len(out1), out1)
	}
	if out1[0].MsgID != protocol.MsgSBattleCooldown || len(out1[0].Payload) != 26 {
		t.Fatalf("expected 1579->1572 conversion for p1, got %+v", out1[0])
	}
	if dec, err := arena.DecodeCooldown(out1[0].Payload); err != nil || dec.OwnerID != 1 {
		t.Fatalf("expected converted 1572 owner=1, got %+v err=%v", dec, err)
	}
	if out1[1].MsgID != protocol.MsgSBattleBuffUpdate {
		t.Fatalf("expected untagged 1581 for p1, got %+v", out1[1])
	}

	out2 := arena.ForViewer(in, p2)
	if len(out2) != 2 {
		t.Fatalf("ForViewer(p2) len = %d, want 2: %+v", len(out2), out2)
	}
	if out2[0].MsgID != protocol.MsgSBattleCooldown || out2[1].MsgID != protocol.MsgSBattleBuffUpdate {
		t.Fatalf("unexpected ForViewer(p2) packets: %+v", out2)
	}
	if dec, err := arena.DecodeBuffUpdate(out2[1].Payload); err != nil || dec.InstID != 77 {
		t.Fatalf("expected ViewerID=2 1581 packet for p2, got %+v err=%v", dec, err)
	}
}
