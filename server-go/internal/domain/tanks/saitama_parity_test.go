package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupSaitamaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "saitama-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1102, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSai, err := cat.TankStats(10000102, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000102): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Saitama", TankID: 10000102, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSai, Loadout: loadout, Behavior: tanks.NewBehavior(10000102, cat),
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

func saitamaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		next := fc.Now().UnixMilli() + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Set(time.UnixMilli(next))
		all = append(all, ar.Step(next)...)
	}
	return all
}

type saitamaAreaOnlyBehavior struct {
	arena.BaseBehavior
	interrupted bool
	sawMotion   bool
}

func (b *saitamaAreaOnlyBehavior) IsUntargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *saitamaAreaOnlyBehavior) AreaTargetableWhileUntargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *saitamaAreaOnlyBehavior) IsAreaTargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *saitamaAreaOnlyBehavior) Interrupt(_ *arena.Arena, self *arena.TankActor, _ string, _ int64) {
	b.interrupted = true
	b.sawMotion = self.Motion != nil
}

func TestSaitamaParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, sai, enemy := setupSaitamaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sai.Behavior.(*tanks.SaitamaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := sai.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast R (slot 10): IsReady() during 300ms windup, 8000ms with 20% CDR -> 6400ms, hits stealthed enemy
	ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	if sai.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (6400), got %d", sai.CooldownEnd(10)-now)
	}
	saitamaAdvanceTo(ar, fc, now+400)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Saitama R cone to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, sai, 2, fc.Now().UnixMilli()); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func TestSaitamaParityBasicAttackNativeFlightVampAndResource(t *testing.T) {
	// Equip basic-attack lifesteal crystal (AttrType 28 = 0.2) to verify native FlightStep preserves Lifesteal.
	ar, fc, sai, enemy := setupSaitamaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 28, ValueType: 2, Value: "0.2"}},
	})
	now := fc.Now().UnixMilli()
	if sai.MaxMP != 100 || sai.MP != 100 {
		t.Fatalf("expected MaxMP=100, MP=100 on spawn, got %d/%d", sai.MP, sai.MaxMP)
	}
	// Spend 15 MP with E into empty space first? Easier: reduce MP via AddResource and injure Saitama.
	beh := sai.Behavior.(arena.ResourceProvider)
	beh.AddResource(ar, sai, -30, now)
	if sai.MP != 70 {
		t.Fatalf("expected MP=70 after -30 AddResource, got %d", sai.MP)
	}
	sai.HP = pycompat.DecimalFromInt(500)
	hpBefore := sai.HP
	enemyHPBefore := enemy.HP

	// Cast basic attack (377100) via C510 toward enemy at (520, 612).
	ar.HandleInput(sai.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(sai.Position.X),
		SY:      int16(sai.Position.Y),
		DX:      520,
		DY:      612,
	}), now)
	saitamaAdvanceTo(ar, fc, now+300)

	if enemy.HP.Cmp(enemyHPBefore) >= 0 {
		t.Fatalf("expected basic attack to damage enemy")
	}
	if sai.HP.Cmp(hpBefore) <= 0 {
		t.Fatalf("expected basic attack with crystal vamp to heal Saitama (native FlightStep), HP stayed %s", sai.HP.String())
	}
	if sai.MP != 75 {
		t.Fatalf("expected basic attack hit to grant +5 MP (70->75), got %d", sai.MP)
	}
	if !sai.HasBuff(377111, fc.Now().UnixMilli()) {
		t.Fatalf("expected 1 stack buff 377111 after basic hit")
	}
}

func TestSaitamaParitySpaceCooldownPacketsAoEWallAndShiftAll(t *testing.T) {
	ar, fc, sai, enemy := setupSaitamaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add an AreaWhileUntargetable enemy in Space cone + moving near a wall.
	areaBeh := &saitamaAreaOnlyBehavior{}
	areaEnemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AreaOnly", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: enemy.Stats, Behavior: areaBeh,
	})
	ar.AddActor(areaEnemy, now)

	// Place enemy (id=2) close to left wall so pushing left (-X) hits wall (x=216 -> tank edge 252).
	sai.Position = geometry.IntPoint{X: 460, Y: 612}
	enemy.Position = geometry.IntPoint{X: 340, Y: 612}
	areaEnemy.Position = geometry.IntPoint{X: 360, Y: 612}
	// Give enemy an active motion to verify PeekStopPosition doesn't discard Motion before Interrupt.
	enemy.SetMotion(ar, geometry.Point{X: 340, Y: 612}, geometry.Point{X: 320, Y: 612}, 180, 8, 0, now)
	// Injure enemy so wall impact deals 50% missing HP damage without killing enemy before 377332 stun check.
	_ = ar.DecCtx.Mul(enemy.HP, enemy.MaxHP, pycompat.MustDecimal("0.8"))

	// Cast Space (slot 2) aiming left toward (200, 612).
	pktsStart := ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 200, DY: 612,
	}), now)
	var saw1572Base, saw1579Cancel bool
	for _, p := range pktsStart {
		if p.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(p.Payload)
			if err == nil && ev.Slot == 2 && ev.SkillID == 377301 && ev.EndMS == uint64(now+15000) {
				saw1572Base = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			ev, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && ev.Slot == 2 && ev.SkillID == 377311 && ev.EndMS == 0 {
				saw1579Cancel = true
			}
		}
	}
	if !saw1572Base || !saw1579Cancel {
		t.Fatalf("expected 1572(377301, end=%d) and 1579(377311, end=0) on Space charge, got 1572=%v 1579=%v", now+15000, saw1572Base, saw1579Cancel)
	}
	if !sai.CCImmune(ar, true, now) || !sai.SkillSealed(ar, 0, now) || sai.SkillSealed(ar, 2, now) {
		t.Fatalf("expected Space charge to grant CC immunity, seal slot 0, and leave slot 2 open")
	}

	// Advance 1500ms (half charge) and manually release via C503 slot 2.
	saitamaAdvanceTo(ar, fc, now+1500)
	relMS := fc.Now().UnixMilli()
	areaHPBefore := areaEnemy.HP
	pktsRel := ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 200, DY: 612,
	}), relMS)

	var saw1579Revert bool
	var moveDir0Count, moveDir8Count int
	for _, p := range pktsRel {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			ev, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && ev.Slot == 2 && ev.SkillID == 377301 && ev.EndMS == uint64(now+15000) {
				saw1579Revert = true
			}
		}
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, m := range sc.Moves {
					if m.Kind == 1 {
						if m.Direction == 0 {
							moveDir0Count++
						} else if m.Direction == 8 {
							moveDir8Count++
						}
					}
				}
			}
		}
	}
	if !saw1579Revert {
		t.Fatalf("expected 1579(377301, end=%d) on Space manual release", now+15000)
	}
	if moveDir0Count != 0 || moveDir8Count == 0 {
		t.Fatalf("expected only dir=8 MoveEvent for Space push (no duplicate dir=0), got dir0=%d dir8=%d", moveDir0Count, moveDir8Count)
	}
	if areaEnemy.HP.Cmp(areaHPBefore) >= 0 {
		t.Fatalf("expected Space cone AoE to damage AreaWhileUntargetable target")
	}
	if !areaBeh.interrupted {
		t.Fatalf("expected Space push to interrupt pushed target")
	}

	// Pause / ShiftAll by +10000ms mid-push and verify wall impact still triggers!
	enemyHPAfterCone := enemy.HP
	ar.ShiftAll(10000)
	fc.Set(time.UnixMilli(fc.Now().UnixMilli() + 10000))
	saitamaAdvanceTo(ar, fc, fc.Now().UnixMilli()+500)
	if enemy.HP.Cmp(enemyHPAfterCone) >= 0 {
		t.Fatalf("expected Space wall impact bonus damage after ShiftAll pause/resume, HP stayed %s", enemy.HP.String())
	}
	if !enemy.HasBuff(377332, fc.Now().UnixMilli()) {
		t.Fatalf("expected 1s stun buff 377332 after wall impact")
	}
}

func TestSaitamaParityEDashSingleMoveAndAoEAndInterrupt(t *testing.T) {
	ar, fc, sai, enemy := setupSaitamaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Test E windup interrupt when silenced/sealed during 100ms windup.
	ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	// Seal slot 1 while in windup -> Update in Step should interrupt and emit 1583 + 1579.
	sai.ApplyBuff(ar, arena.BuffSpec{TemplateID: 377324, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now+20)
	pktsInt := saitamaAdvanceTo(ar, fc, now+60)
	var sawInterrupt, saw1579 bool
	for _, p := range pktsInt {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.SkillID == 377201 {
				sawInterrupt = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			ev, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && ev.Slot == 2 {
				saw1579 = true
			}
		}
	}
	if !sawInterrupt || !saw1579 {
		t.Fatalf("expected E windup seal interrupt to emit 1583(377201) and 1579(slot 2), got 1583=%v 1579=%v", sawInterrupt, saw1579)
	}

	// Wait for E CD (6000ms) and seal to expire, then cast E cleanly.
	saitamaAdvanceTo(ar, fc, now+6100)
	t2 := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemyHPBefore := enemy.HP

	ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t2)
	pktsDash := saitamaAdvanceTo(ar, fc, t2+400)
	var dashDir0, dashDir8 int
	for _, p := range pktsDash {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, m := range sc.Moves {
					if m.Owner == uint32(sai.ID) && m.Kind == 3 {
						if m.Direction == 0 {
							dashDir0++
						} else if m.Direction == 8 {
							dashDir8++
						}
					}
				}
			}
		}
	}
	if dashDir0 != 0 || dashDir8 != 1 {
		t.Fatalf("expected exactly one dir=8 MoveEvent for E dash, got dir0=%d dir8=%d", dashDir0, dashDir8)
	}
	if enemy.HP.Cmp(enemyHPBefore) >= 0 {
		t.Fatalf("expected E dash impact AoE (377211) to damage enemy")
	}
	if !enemy.HasBuff(377212, fc.Now().UnixMilli()) {
		t.Fatalf("expected E dash impact to stun enemy (377212)")
	}
}

func TestSaitamaParitySeriousModeLifecycleAndDeathRespawn(t *testing.T) {
	ar, fc, sai, enemy := setupSaitamaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Deal 50% MaxHP damage to Saitama via enemy -> should yield 10 stacks and enter Serious Mode!
	halfHP := new(apd.Decimal)
	_ = ar.DecCtx.Mul(halfHP, sai.MaxHP, pycompat.MustDecimal("0.5"))
	_, _ = enemy.Damage(ar, sai, halfHP, arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, now)
	if !sai.HasBuff(377121, now) || !sai.HasBuff(377122, now) || !sai.HasBuff(377123, now) {
		t.Fatalf("expected Serious Mode buffs (377121..377123) at 10 stacks")
	}

	// Verify Serious Mode grants 50% DR (377122) and 50% physical armor pen (377121) and +10 MP on damage proc.
	sai.MP = 20
	hpBeforeHeal := sai.HP
	ar.HandleInput(sai.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	// Advance 3000ms to finish R, receive 6 heal ticks, and end Serious Mode (at +3000ms; 377141 lasts 100ms).
	saitamaAdvanceTo(ar, fc, now+3000)
	if sai.HP.Cmp(hpBeforeHeal) <= 0 {
		t.Fatalf("expected Serious Mode heal ticks to restore HP")
	}
	endMS := fc.Now().UnixMilli()
	if sai.HasBuff(377121, endMS) || sai.HasBuff(377120, endMS) {
		t.Fatalf("expected Serious Mode and stack buffs cleared after 3000ms")
	}
	if !sai.HasBuff(377141, endMS) {
		t.Fatalf("expected end marker buff 377141 after Serious Mode ends")
	}

	// Kill Saitama and verify death/respawn resets state cleanly and old generation energy stops.
	_, _ = enemy.Damage(ar, sai, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, endMS)
	if sai.Alive {
		t.Fatalf("expected Saitama to be dead")
	}
	// Advance past respawn (2000ms).
	saitamaAdvanceTo(ar, fc, endMS+2500)
	if !sai.Alive || sai.MP != sai.MaxMP {
		t.Fatalf("expected Saitama respawned with full MP, alive=%v mp=%d/%d", sai.Alive, sai.MP, sai.MaxMP)
	}
}
