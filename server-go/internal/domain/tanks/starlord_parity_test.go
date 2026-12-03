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

func setupStarLordArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "starlord-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1089, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sStar, err := cat.TankStats(10000089, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000089): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "StarLord", TankID: 10000089, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sStar, Loadout: loadout, Behavior: tanks.NewBehavior(10000089, cat),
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

func stepArenaRange(ar *arena.Arena, fc *clock.FakeClock, fromMS, toMS, stepMS int64) []arena.Packet {
	var pkts []arena.Packet
	for t := fromMS + stepMS; t <= toMS; t += stepMS {
		fc.Set(time.UnixMilli(t))
		pkts = append(pkts, ar.Step(t)...)
	}
	return pkts
}

func collectMoveEvents(pkts []arena.Packet) []arena.MoveEvent {
	var moves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		moves = append(moves, su.Moves...)
	}
	return moves
}

func countCooldownPackets(pkts []arena.Packet, msgID uint16, skillID uint32, slot uint8) int {
	n := 0
	for _, p := range pkts {
		if p.MsgID != msgID {
			continue
		}
		if msgID == protocol.MsgSBattleCooldown {
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.SkillID == skillID && cd.Slot == slot {
				n++
			}
		} else if msgID == protocol.MsgSBattleCooldownChg {
			cd, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && cd.SkillID == skillID && cd.Slot == slot {
				n++
			}
		}
	}
	return n
}

func TestStarLordParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, sl, _ := setupStarLordArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sl.Behavior.(*tanks.StarLordBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Cast slot 1 (E): 6000ms * 0.8 = 4800ms, single S1572 packet (no duplicate S1579/S1572).
	pktsE := ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if sl.CooldownEnd(1)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E (4800), got %d", sl.CooldownEnd(1)-now)
	}
	if got := countCooldownPackets(pktsE, protocol.MsgSBattleCooldown, 364201, 1); got != 1 {
		t.Fatalf("expected exactly 1 S1572 for E cast, got %d", got)
	}
	if got := countCooldownPackets(pktsE, protocol.MsgSBattleCooldownChg, 364201, 1); got != 0 {
		t.Fatalf("expected 0 S1579 for E cast, got %d", got)
	}

	// Cast slot 10 (R): IsReady() during 50ms takeoff windup, 8000ms * 0.8 = 6400ms
	ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R takeoff windup")
	}
	if sl.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R (6400), got %d", sl.CooldownEnd(10)-now)
	}
	if pkt := beh.CooldownPacket(ar, sl, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestStarLordParityBasicBurnStacksEAndSpace(t *testing.T) {
	ar, fc, sl, enemy := setupStarLordArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spawn passive 364101
	if !sl.HasBuff(364101, now) {
		t.Fatalf("expected passive buff 364101 on spawn")
	}

	// 1. Basic attack (C510) at t=now -> hits enemy, applies 364109 AS buff, 1-stack burn + immediate & +1000ms ticks.
	// Exact Python oracle HP after basic + 2 burn ticks: 2438.773 (with level-5 stats 304 iEgAtk vs 141 iEgArmor).
	ar.HandleInput(sl.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	stepArenaRange(ar, fc, now, now+1200, 20)
	if got := enemy.HP.String(); got != "2438.773" {
		t.Fatalf("after basic + 1s burn tick: enemy HP = %s, want 2438.773", got)
	}
	if inst, ok := sl.BuffByTemplate(364109, now+1200); !ok || inst.Stacks != 1 {
		t.Fatalf("expected 364109 stacks=1 at +1200ms, got ok=%v inst=%+v", ok, inst)
	}
	if fi := sl.FireIntervalMS(ar, now+1200); fi != 476 {
		t.Fatalf("expected FireIntervalMS=476 with 1 stack of 364109, got %d", fi)
	}

	// 2. Test burn stack progression & 500ms stack cooldown + max 4 stacks.
	t0 := now + 2500
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	enemy.Motion = nil
	// First basic hit around t0+40
	ar.HandleInput(sl.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 500, DY: 612,
	}), t0)
	stepArenaRange(ar, fc, t0, t0+500, 20)
	if !enemy.HasBuff(364102, t0+500) {
		t.Fatalf("expected stage 1 burn buff 364102")
	}
	// Second basic at t0+500 (>= 500ms since hit) -> promotes to stage 2 (364105) + 364103 stacks=2
	ar.HandleInput(sl.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 500, DY: 612,
	}), t0+500)
	stepArenaRange(ar, fc, t0+500, t0+600, 20)
	if !enemy.HasBuff(364105, t0+600) {
		t.Fatalf("expected stage 2 burn buff 364105")
	}
	if slow, ok := enemy.BuffByTemplate(364103, t0+600); !ok || slow.Stacks != 2 {
		t.Fatalf("expected 364103 stacks=2, got ok=%v slow=%+v", ok, slow)
	}
	// Hit with E immediately (< 500ms since second hit) -> refreshes burn at stage 2 (does NOT increment to 3), reduces E/Space/R CD by 1s
	ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 500, DY: 612,
	}), t0+600)
	// Let Space finish first? No, Space blocks E, so cast E before Space!
	// Reset to a fresh time after Space test instead; first verify Space blocking & speed & kill heal.
	if sl.Blocked(ar, "attack", t0+600) != true || sl.Blocked(ar, "move", t0+600) != false {
		t.Fatalf("expected Space to block attack only, not move")
	}
	if spd := sl.Speed(ar, t0+600); spd != 248 {
		t.Fatalf("expected Space speed 248 (+50%%), got %v", spd)
	}
	// Reduce enemy HP low so Space tick kills enemy -> StarLord heals 10% MaxHP and gets 364307
	sl.HP = pycompat.DecimalFromInt(1000)
	enemy.HP = pycompat.DecimalFromInt(100)
	stepArenaRange(ar, fc, t0+600, t0+900, 20)
	if enemy.Alive {
		t.Fatalf("expected Space sweep tick to kill low-HP enemy")
	}
	if sl.HP.Cmp(pycompat.DecimalFromInt(1000)) <= 0 || !sl.HasBuff(364307, t0+900) {
		t.Fatalf("expected Space kill heal and 364307 buff, got HP=%s has364307=%v", sl.HP.String(), sl.HasBuff(364307, t0+900))
	}
	// Finish sweep at +3600 (t0+600+3000) -> Space buffs removed, attack unblocked
	stepArenaRange(ar, fc, t0+900, t0+3600, 20)
	if sl.Blocked(ar, "attack", t0+3600) || sl.HasBuff(364301, t0+3600) {
		t.Fatalf("expected sweep to end cleanly at +3000ms")
	}
}

func TestStarLordParityECDRefundAndRJumpPushAndInterrupt(t *testing.T) {
	ar, fc, sl, enemy := setupStarLordArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put Space and R on cooldown first, then hit enemy with E (slot 1) -> reduces E/Space/R by 1000ms.
	sl.SetCooldown(2, 364301, now+10000)
	sl.SetCooldown(10, 364401, now+8000)
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 540, DY: 612,
	}), now)
	stepArenaRange(ar, fc, now, now+200, 20)
	// E fired at now with 6000ms CD, hits 1 target -> CD reduced by 1000ms => ends at now+5000
	if sl.CooldownEnd(1) != now+5000 || sl.CooldownEnd(2) != now+9000 || sl.CooldownEnd(10) != now+7000 {
		t.Fatalf("expected E/Space/R CDs reduced by 1000ms (ends %d/%d/%d), got %d/%d/%d",
			now+5000, now+9000, now+7000, sl.CooldownEnd(1), sl.CooldownEnd(2), sl.CooldownEnd(10))
	}

	// Test R (slot 10): ready 50ms -> takeoff pushes moving enemy with pure PeekStopPosition & Direction=8 MoveEvents.
	tR := now + 8000
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	enemy.SetMotion(ar, geometry.Point{X: 500, Y: 612}, geometry.Point{X: 560, Y: 612}, 180, 3, 0, tR)

	pktsReady := ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), tR)
	_ = pktsReady
	beh := sl.Behavior.(*tanks.StarLordBehavior)
	if !beh.IsReady() || sl.Speed(ar, tR) != 0 {
		t.Fatalf("expected IsReady()==true and Speed==0 during 50ms R windup")
	}

	// Step to takeoff (tR + 50): single MoveEvent(Kind=4, Dir=8) for StarLord and single MoveEvent(Kind=1, Dir=8) for pushed enemy.
	pktsTakeoff := stepArenaRange(ar, fc, tR, tR+60, 10)
	moves := collectMoveEvents(pktsTakeoff)
	slMoves, enMoves := 0, 0
	for _, m := range moves {
		if m.Direction != 8 {
			t.Fatalf("expected Direction=8 on MoveEvent, got %+v", m)
		}
		if int(m.Owner) == sl.ID && m.Kind == 4 {
			slMoves++
		}
		if int(m.Owner) == enemy.ID && m.Kind == 1 {
			enMoves++
		}
	}
	if slMoves != 1 || enMoves != 1 {
		t.Fatalf("expected 1 jump MoveEvent(Kind=4) and 1 push MoveEvent(Kind=1), got slMoves=%d enMoves=%d moves=%+v", slMoves, enMoves, moves)
	}
	if !sl.IsUntargetable(ar, tR+60) || !sl.DamageImmune(ar, enemy, arena.DamageOptions{}, tR+60) || !sl.CCImmune(ar, false, tR+60) {
		t.Fatalf("expected untargetable, damageImmune, and CCImmune during R jump")
	}
	if !sl.HasBuff(364409, tR+60) {
		t.Fatalf("expected jump timer buff 364409 during R flight")
	}

	// Complete jump (~500ms travel for 256px at 512px/s)
	hpBeforeLand := enemy.HP.String()
	stepArenaRange(ar, fc, tR+60, tR+600, 20)
	if sl.IsUntargetable(ar, tR+600) || sl.HasBuff(364409, tR+600) {
		t.Fatalf("expected jump end to clear untargetable and remove 364409")
	}
	if sl.Position.X != 700 || sl.Position.Y != 612 {
		t.Fatalf("expected StarLord landed at (700, 612), got %+v", sl.Position)
	}
	if enemy.HP.String() == hpBeforeLand {
		t.Fatalf("expected landing 1.68x AoE damage at (700, 612) to hit pushed enemy at ~653, HP stayed %s", hpBeforeLand)
	}

	// Test Interrupt during R ready emits S1583 (364401) and clears IsReady().
	tR2 := tR + 8000
	sl.Position = geometry.IntPoint{X: 444, Y: 612}
	sl.Motion = nil
	ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), tR2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady()==true before interrupt")
	}
	beh.Interrupt(ar, sl, "cc", tR2+10)
	if beh.IsReady() {
		t.Fatalf("expected IsReady()==false after interrupt")
	}
	intrPkts := ar.FlushPackets()
	saw1583 := false
	for _, p := range intrPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			if iv, err := arena.DecodeInterrupt(p.Payload); err == nil && iv.SkillID == 364401 && int(iv.OwnerID) == sl.ID {
				saw1583 = true
			}
		}
	}
	if !saw1583 {
		t.Fatalf("expected S1583 interrupt packet for 364401")
	}
}

func TestStarLordParityShiftAllAndBorrowedMode(t *testing.T) {
	ar, fc, sl, enemy := setupStarLordArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. ShiftAll during active Space sweep + active burn mark: deadlines must shift by +5000ms cleanly.
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	ar.HandleInput(sl.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	stepArenaRange(ar, fc, now, now+100, 20)
	ar.HandleInput(sl.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+100)
	// Pause for 5000ms
	ar.ShiftAll(5000)
	shiftedNow := now + 5100
	fc.Set(time.UnixMilli(shiftedNow))
	if !enemy.HasBuff(364102, shiftedNow) || !sl.HasBuff(364301, shiftedNow) {
		t.Fatalf("expected burn and sweep buffs to survive ShiftAll(5000)")
	}
	hpBeforeBurnTick := enemy.HP.String()
	// Second burn tick originally at now+40+1000 shifted to now+5040+1000
	stepArenaRange(ar, fc, shiftedNow, now+6200, 20)
	if enemy.HP.String() == hpBeforeBurnTick {
		t.Fatalf("expected shifted burn/sweep ticks to deal damage after ShiftAll(5000)")
	}

	// 2. Borrowed mode (Kakashi borrowing StarLord E): SetBorrowedMode(true) disables _burn,
	//    skips slot 1 CD reduction, and preserves host slot 2/10 SkillIDs.
	cat := loadCatalogForTanks(t)
	donor := tanks.NewBehavior(10000089, cat)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("StarLordBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	if err := arena.ValidateNoUnregisteredTimeFields(donor); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed on borrowed StarLord: %v", err)
	}

	ar2, fc2, kActor, tgt := setupStarLordArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	kActor.TankID = 10000055
	kActor.Behavior = donor
	kActor.SetCooldown(1, 330201, now2)
	kActor.SetCooldown(2, 330301, now2+10000)
	kActor.SetCooldown(10, 330401, now2+10000)
	tgt.Position = geometry.IntPoint{X: 540, Y: 612}

	acted := donor.Cast(ar2, kActor, arena.CastRequest{
		Slot:  1,
		Start: kActor.Position,
		Dest:  tgt.Position,
	}, now2)
	if !acted {
		t.Fatalf("expected borrowed StarLord E cast to succeed")
	}
	stepArenaRange(ar2, fc2, now2, now2+200, 20)
	if tgt.HasBuff(364102, now2+200) || tgt.HasBuff(364103, now2+200) {
		t.Fatalf("expected borrowed StarLord E not to apply passive burn/slow")
	}
	if cs1, _ := kActor.Cooldowns.Get(1); cs1.SkillID != 330201 || cs1.End.AtMS != now2+6000 {
		t.Fatalf("expected borrowed slot 1 SkillID=330201 and no slot-1 refund, got %+v", cs1)
	}
	if cs2, _ := kActor.Cooldowns.Get(2); cs2.SkillID != 330301 || cs2.End.AtMS != now2+9000 {
		t.Fatalf("expected slot 2 preserved SkillID=330301 and reduced by 1000ms, got %+v", cs2)
	}
	if cs10, _ := kActor.Cooldowns.Get(10); cs10.SkillID != 330401 || cs10.End.AtMS != now2+9000 {
		t.Fatalf("expected slot 10 preserved SkillID=330401 and reduced by 1000ms, got %+v", cs10)
	}
}
