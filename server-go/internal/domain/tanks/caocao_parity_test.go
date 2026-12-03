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

func caoCaoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupCaoCaoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "caocao-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1091, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sCao, err := cat.TankStats(10000091, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000091): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "CaoCao", TankID: 10000091, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCao, Loadout: loadout, Behavior: tanks.NewBehavior(10000091, cat),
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

func collectCaoCaoMoves(pkts []arena.Packet, ownerID uint32) []arena.MoveEvent {
	var moves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, m := range su.Moves {
			if m.Owner == ownerID {
				moves = append(moves, m)
			}
		}
	}
	return moves
}

func TestCaoCaoSlot0RejectPassiveAndEStealthParity(t *testing.T) {
	ar, fc, p1, p2 := setupCaoCaoArena(t, nil)
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(366101, now) || !p1.HasBuff(366102, now) {
		t.Fatalf("expected spawn buffs 366101/366102")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op: pkts=%d stealth=%v cd0=%d", len(rej), p1.HasBuff(358902, now+10), p1.CooldownEnd(0))
	}
	p1.RemoveBuffByTemplate(ar, 358902, now+10)

	// Passive triggers when taking >= 30% MaxHP damage; OnSkillDamage heals 3% MaxHP only when hp_loss > 0.
	p2.Damage(ar, p1, pycompat.MustDecimal("2500"), arena.DamageOptions{School: "true"}, now+20)
	if !p1.HasBuff(366103, now+20) || !p1.HasBuff(366104, now+20) {
		t.Fatalf("expected passive buffs 366103/366104 after >=30%% MaxHP loss")
	}
	hpBeforeSkill := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("50"), arena.DamageOptions{School: "true", SkillID: 999999}, now+30)
	if p1.HP.Cmp(pycompat.MustDecimal(hpBeforeSkill)) <= 0 {
		t.Fatalf("expected OnSkillDamage 3%% heal to increase HP above %s, got %s", hpBeforeSkill, p1.HP.String())
	}
	// Fully shielded skill hit (hp_loss == 0) must NOT heal.
	p1.AddBuffShield(ar, 999001, pycompat.MustDecimal("500"), p1, 3000, true, now+35)
	hpBeforeShielded := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("50"), arena.DamageOptions{School: "true", SkillID: 999999}, now+36)
	if p1.HP.String() != hpBeforeShielded {
		t.Fatalf("fully shielded skill hit must not heal: before=%s after=%s", hpBeforeShielded, p1.HP.String())
	}

	// ShiftAll shifts passiveReadyAt (15s CD from now+20 -> now+15020 + 5000 = now+20020).
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	p1.RemoveBuffByTemplate(ar, 366103, fc.Now().UnixMilli())
	p1.RemoveBuffByTemplate(ar, 366104, fc.Now().UnixMilli())
	p2.Damage(ar, p1, pycompat.MustDecimal("2500"), arena.DamageOptions{School: "true"}, fc.Now().UnixMilli()+10)
	if p1.HasBuff(366103, fc.Now().UnixMilli()+10) {
		t.Fatalf("passive must remain on shifted 15s cooldown after ShiftAll")
	}

	// E (slot 1) AoE uses IsAreaTargetable: must NOT hit stealthed (358902) enemy without true sight.
	curMS := fc.Now().UnixMilli() + 20
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, curMS)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), curMS+10)
	caoCaoAdvanceTo(ar, fc, curMS+700)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("E (366201) must NOT hit stealthed enemy without true sight: before=%s after=%s", p2HPBefore, p2.HP.String())
	}

	// Unstealthed enemy within 144px gets damaged, slowed (366202), and pulled once with Direction=8.
	curMS = fc.Now().UnixMilli() + 6100
	fc.Advance(6100 * time.Millisecond)
	p2.RemoveBuffByTemplate(ar, 358902, curMS)
	p2.Position = geometry.IntPoint{X: 780, Y: 612}
	p2HPBefore = p2.HP.String()
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), curMS)
	pkts := caoCaoAdvanceTo(ar, fc, curMS+700)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(366202, curMS+700) {
		t.Fatalf("expected E to hit and slow unstealthed enemy: hp=%s/%s slow=%v", p2HPBefore, p2.HP.String(), p2.HasBuff(366202, curMS+700))
	}
	moves := collectCaoCaoMoves(pkts, uint32(p2.ID))
	if len(moves) != 1 || moves[0].Kind != 1 || moves[0].Direction != 8 || moves[0].Speed != 300 || moves[0].X != 708 {
		t.Fatalf("expected single kind=1 Direction=8 pull MoveEvent to X=708, got %+v", moves)
	}
}

func TestCaoCaoSpaceHostageAllyCCImmunityInterruptAndCredit(t *testing.T) {
	ar, fc, p1, p2 := setupCaoCaoArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// R (slot 10) applies CDR: 10000 * 0.8 = 8000ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+10)
	if p1.CooldownEnd(10) != now+10+8000 {
		t.Fatalf("R slot 10 CDR end = %d, want %d", p1.CooldownEnd(10), now+10+8000)
	}
	// Clear R aura to observe Space->R activation cleanly later.
	p1.RemoveBuffByTemplate(ar, 366401, now+10)

	// Space (slot 2) interrupted during 10ms ready windup emits S1583 (366301) and clears ready.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during Space 10ms ready")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 366804, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, now+25)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected stun during 10ms ready to interrupt CaoCao Space")
	}
	sawInterrupt := false
	for _, pkt := range ar.FlushPackets() {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 366301 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet for 366301")
	}

	// Wait past stun & 24s Space CDR -> cast Space on p2 holding an ALLY-sourced nEffectType=54 buff (392311).
	curMS := now + 25000
	fc.Advance(25000 * time.Millisecond)
	ar.Step(curMS)
	p2Ally, err := ar.Catalog.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	allyE := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyAlly", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: p2Ally, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	p1Ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "CaoAlly", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 400, Y: 612},
		Stats: p2Ally, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(allyE, curMS)
	ar.AddActor(p1Ally, curMS)

	p2.Position = geometry.IntPoint{X: 560, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 392311, SourceID: allyE.ID, DurationMS: 5000, HasDuration: true}, curMS)
	if !p2.HasBuff(392311, curMS) {
		t.Fatalf("expected ally-applied 392311 CC-immunity buff on p2")
	}

	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 560, DY: 612,
	}), curMS+10)
	pkts := caoCaoAdvanceTo(ar, fc, curMS+200)
	if p2.HasBuff(392311, curMS+200) {
		t.Fatalf("expected hold() to strip ally-applied nEffectType=54 buff 392311")
	}
	if !p2.HasBuff(366801, curMS+200) || !p2.HasBuff(366803, curMS+200) || !p2.HasBuff(366804, curMS+200) || !p1.HasBuff(366806, curMS+200) {
		t.Fatalf("expected full hostage buffs (366801/366803/366804 on target, 366806 on CaoCao)")
	}
	dashMoves := collectCaoCaoMoves(pkts, uint32(p1.ID))
	if len(dashMoves) < 2 || dashMoves[0].Kind != 3 || dashMoves[0].Direction != 8 || dashMoves[1].Kind != 5 || dashMoves[1].Direction != 8 {
		t.Fatalf("expected dash MoveEvent (kind=3,dir=8) then stop (kind=5,dir=8), got %+v", dashMoves)
	}

	// RedirectDamage splits 50% onto hostage.
	p2HPBefore := p2.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("200"), arena.DamageOptions{School: "true"}, curMS+210)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected RedirectDamage to split damage onto hostage")
	}

	// ShiftAll shifts hostage duration (3000ms -> +4000ms) and CaoCaoHostageEnd.
	ar.ShiftAll(4000)
	fc.Advance(4000 * time.Millisecond)
	shiftedMS := fc.Now().UnixMilli()
	if !p2.HasBuff(366801, shiftedMS) || !p1.HasBuff(366806, shiftedMS) {
		t.Fatalf("expected hostage to remain active after ShiftAll")
	}

	// Enemy-ally killing the hostage attributes kill credit to CaoCao -> triggers CaoCao R aura!
	p1.RemoveBuffByTemplate(ar, 366401, shiftedMS)
	p1Ally.Damage(ar, p2, pycompat.MustDecimal("50000"), arena.DamageOptions{School: "true"}, shiftedMS+10)
	if p2.Alive {
		t.Fatalf("expected p2 to die")
	}
	if !p1.HasBuff(366401, shiftedMS+10) || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected hostage death credited to CaoCao to release hostage and trigger R aura 366401")
	}

	// Killing an enemy summon (IsSummon=true, IsNPC=false) must NOT trigger R aura.
	p1.RemoveBuffByTemplate(ar, 366401, shiftedMS+10)
	summon, err := ar.SpawnSummon(p2, arena.SummonConfig{
		TankID:   10000019,
		Name:     "Summon",
		Camp:     2,
		Position: geometry.IntPoint{X: 460, Y: 612},
	}, shiftedMS+20)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	p1.Damage(ar, summon, pycompat.MustDecimal("50000"), arena.DamageOptions{School: "true"}, shiftedMS+30)
	if p1.HasBuff(366401, shiftedMS+30) {
		t.Fatalf("killing non-tank summon must NOT trigger CaoCao R aura")
	}
}

func TestCaoCaoAuraStealthFilterAndDeathRelease(t *testing.T) {
	ar, fc, p1, p2 := setupCaoCaoArena(t, nil)
	now := fc.Now().UnixMilli()

	// R aura must NOT hit stealthed enemy.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 6000, HasDuration: true}, now)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+10)
	caoCaoAdvanceTo(ar, fc, now+1200)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("R aura must NOT hit stealthed enemy: before=%s after=%s", p2HPBefore, p2.HP.String())
	}

	// Reveal p2 -> aura tick hits and heals CaoCao 2% MaxHP.
	p2.RemoveBuffByTemplate(ar, 358902, now+1200)
	p2.Damage(ar, p1, pycompat.MustDecimal("1000"), arena.DamageOptions{School: "true"}, now+1200)
	p1HPBefore := p1.HP.String()
	caoCaoAdvanceTo(ar, fc, now+1800)
	if p2.HP.String() == p2HPBefore || p1.HP.Cmp(pycompat.MustDecimal(p1HPBefore)) <= 0 {
		t.Fatalf("expected R aura to damage visible enemy and heal CaoCao: p1=%s->%s", p1HPBefore, p1.HP.String())
	}

	// Wait out aura, then Space hostage and kill CaoCao -> hostage released cleanly with 366901.
	caoCaoAdvanceTo(ar, fc, now+6000)
	curMS := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), curMS)
	caoCaoAdvanceTo(ar, fc, curMS+200)
	if !p2.HasBuff(366801, curMS+200) {
		t.Fatalf("expected p2 held as hostage")
	}
	p1.HP = pycompat.MustDecimal("100")
	p2.Damage(ar, p1, pycompat.MustDecimal("300"), arena.DamageOptions{School: "true"}, curMS+210)
	if p1.Alive || !p2.Alive || p2.HasBuff(366801, curMS+210) || !p2.HasBuff(366901, curMS+210) {
		t.Fatalf("expected CaoCao death to release hostage and grant 366901: p1Alive=%v p2Alive=%v 366801=%v 366901=%v",
			p1.Alive, p2.Alive, p2.HasBuff(366801, curMS+210), p2.HasBuff(366901, curMS+210))
	}
}
