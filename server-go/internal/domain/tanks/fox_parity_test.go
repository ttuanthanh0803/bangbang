package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

type foxWaterWallBehavior struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (b *foxWaterWallBehavior) WaterWallRects(_ int64) []geometry.Rect {
	return b.rects
}

func foxAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupFoxArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "fox-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1086, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sFox, err := cat.TankStats(10000086, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000086): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Fox", TankID: 10000086, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sFox, Loadout: loadout, Behavior: tanks.NewBehavior(10000086, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestFoxSlot0RejectEChargesSpaceBlinkFoxfireAndR(t *testing.T) {
	ar, fc, p1, p2 := setupFoxArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(360101, now) {
		t.Fatalf("expected spawn buff 360101")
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

	// Space (slot 2): 50ms blink ready (IsReady() == true), 4800ms charge regen CDR, stacks foxfire.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms Space blink")
	}
	cd := p1.CooldownPacket(ar, 2, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+4800) {
		t.Fatalf("unexpected Space cooldown: err=%v dec=%+v", err, dec)
	}
	foxAdvanceTo(ar, fc, now+100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p2.HasBuff(360302, now+100) {
		t.Fatalf("expected Space blink resolved and 360302 applied on p2")
	}

	// E (slot 1) fires 3 waves (360401) and R (slot 10) fires homing orb (360201) with 6400ms CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+120)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 520, DY: 612,
	}), now+130)
	if p1.CooldownEnd(10) != now+130+6400 {
		t.Fatalf("expected R CDR = %d, got %d", now+130+6400, p1.CooldownEnd(10))
	}
	foxAdvanceTo(ar, fc, now+600)
	if !p2.HasBuff(360202, now+600) {
		t.Fatalf("expected R orb to hit p2 and apply 360202")
	}
}

func TestFoxSpaceRepeatSlowMoveDirectionWaterWallAndFoxfireShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupFoxArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move p2 close enough so both Space start (444,612) and end (540,612) hit p2 (dist <= 168).
	p2.Position = geometry.IntPoint{X: 500, Y: 612}
	ar.FlushPackets()

	// Space (slot 2) toward (540, 612): start hit applies 360302, end hit (+50ms) triggers repeat 360311 slow.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 540, DY: 612,
	}), now+10)
	if !p2.HasBuff(360302, now+10) || p2.HasBuff(360311, now+10) {
		t.Fatalf("expected only 360302 on first Space hit")
	}
	pkts := foxAdvanceTo(ar, fc, now+60)
	if !p2.HasBuff(360311, now+60) {
		t.Fatalf("expected repeat 360311 slow on Space landing hit")
	}
	// Verify blink MoveEvent uses Direction == 8 (matching combat_protocol.move_event).
	foundBlinkMove := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, mv := range su.Moves {
					if mv.Owner == uint32(p1.ID) && mv.Kind == 5 {
						foundBlinkMove = true
						if mv.Direction != 8 || mv.Speed != 0 {
							t.Fatalf("expected Space blink MoveEvent Direction=8 Speed=0, got %+v", mv)
						}
					}
				}
			}
		}
	}
	if !foundBlinkMove {
		t.Fatalf("expected Space blink MoveEvent in scene update")
	}

	// Space interrupt when stunned during 50ms windup emits S1583 and restores speed.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+1600)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during second Space windup")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 300101, EffectType: 30, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, now+1620)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected stun to interrupt Space windup")
	}
	intPkts := ar.FlushPackets()
	foundS1583 := false
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			foundS1583 = true
		}
	}
	if !foundS1583 {
		t.Fatalf("expected S1583 interrupt packet on stunned Space windup")
	}
	foxAdvanceTo(ar, fc, now+2200)

	// Stack 5 foxfires: already at 2 stacks from Space start+end hits; cast E (3 waves hit p2 -> +3 stacks = 5).
	p1.HP = pycompat.MustDecimal("2000")
	p2.HP = cloneFoxDec(p2.MaxHP)
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now+2220)
	foxAdvanceTo(ar, fc, now+2400)
	if !p1.HasBuff(360106, now+2400) {
		t.Fatalf("expected 5-stack foxfire buff 360106 after 3 waves hit p2")
	}

	// ShiftAll (+5000ms) while foxfire is queued: verify foxfire still fires after pause/resume and heals Fox.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftNow := fc.Now().UnixMilli()
	hpBeforeFire := cloneFoxDec(p1.HP)
	p2HPBeforeFire := cloneFoxDec(p2.HP)
	foxAdvanceTo(ar, fc, shiftNow+2500)
	if p1.HP.Cmp(hpBeforeFire) <= 0 {
		t.Fatalf("expected foxfire hits on tank p2 to heal Fox after ShiftAll, before=%s after=%s", hpBeforeFire, p1.HP)
	}
	if p2.HP.Cmp(p2HPBeforeFire) >= 0 {
		t.Fatalf("expected foxfire missiles to damage p2 after ShiftAll")
	}

	// Water wall blocks Fox E waves (360401) before reaching enemy behind the wall.
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 99, Name: "Wall", Camp: 2,
		Position: geometry.IntPoint{X: 520, Y: 612},
		Stats:    p2.Stats,
		Behavior: &foxWaterWallBehavior{rects: []geometry.Rect{{Left: 560, Top: 500, Right: 590, Bottom: 720}}},
	})
	ar.AddActor(wallActor, shiftNow+2500)
	p2.Position = geometry.IntPoint{X: 680, Y: 612}
	p2HPBeforeWall := cloneFoxDec(p2.HP)
	foxAdvanceTo(ar, fc, shiftNow+8500)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 680, DY: 612,
	}), fc.Now().UnixMilli())
	foxAdvanceTo(ar, fc, fc.Now().UnixMilli()+900)
	if p2.HP.Cmp(p2HPBeforeWall) != 0 {
		t.Fatalf("expected water wall to block Fox E wave before hitting p2, before=%s after=%s", p2HPBeforeWall, p2.HP)
	}
}

func TestFoxBorrowedModeGuildReduceAndDeathRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupFoxArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 520, Y: 612}

	// 1. Guild 3300 ENextChargeReducer advances Fox eNextCharge.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+10)
	foxAdvanceTo(ar, fc, now+200)
	cdBefore, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, now+200).Payload)
	if err != nil || cdBefore.Count != 2 {
		t.Fatalf("expected 2 E charges left, got %+v err=%v", cdBefore, err)
	}
	red, ok := p1.Behavior.(arena.ENextChargeReducer)
	if !ok {
		t.Fatalf("expected FoxBehavior to implement arena.ENextChargeReducer")
	}
	if !red.ReduceENextCharge(ar, p1, 10_000, now+200) {
		t.Fatalf("expected ReduceENextCharge to return true")
	}
	p1.Update(ar, now+200)
	cdAfter, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, now+200).Payload)
	if err != nil || cdAfter.Count != 3 || cdAfter.NextChargeMS != 0 {
		t.Fatalf("expected E charge refilled to 3 after Guild 3300 reduction, got %+v err=%v", cdAfter, err)
	}

	// 2. Borrowed mode (SetBorrowedMode(true)) suppresses stackFire & slot overwrite on host.
	donor := tanks.NewBehavior(10000086, loadCatalogForTanks(t))
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected FoxBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Host", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 650},
		Stats: p1.Stats, Behavior: donor,
	})
	ar.AddActor(host, now+200)
	host.SetCooldown(1, 330201, now+200)
	ar.FlushPackets()
	donor.Cast(ar, host, arena.CastRequest{
		Slot: 1, Start: host.Position, Dest: p2.Position,
	}, now+210)
	pkts := foxAdvanceTo(ar, fc, now+450)
	for tID := 360102; tID <= 360112; tID++ {
		if host.HasBuff(tID, now+450) {
			t.Fatalf("borrowed Fox E must not grant foxfire buff %d", tID)
		}
	}
	if cs, ok := host.Cooldowns.Get(1); ok && cs.Charges != nil {
		t.Fatalf("borrowed Fox E must not attach Fox Charges to host slot 1, got %+v", cs.Charges)
	}
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			if dc, err := arena.DecodeCooldown(pkt.Payload); err == nil && dc.OwnerID == uint32(host.ID) {
				t.Fatalf("borrowed Fox E must not emit Fox S1572 for host")
			}
		}
	}

	// 3. Death clears foxfire/ready and Respawn re-applies 360101.
	p1.RespawnDelayMS = 1000
	p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: "true"}, now+500)
	if p1.Alive {
		t.Fatalf("expected p1 dead after lethal damage")
	}
	foxAdvanceTo(ar, fc, now+1600)
	if !p1.Alive || !p1.HasBuff(360101, now+1600) {
		t.Fatalf("expected p1 respawned with passive buff 360101")
	}
}

func cloneFoxDec(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return pycompat.DecimalFromInt(0)
	}
	out := new(apd.Decimal)
	*out = *d
	return out
}
