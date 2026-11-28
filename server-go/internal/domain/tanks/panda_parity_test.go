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

func setupPandaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "panda-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1003, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPanda, err := cat.TankStats(10000003, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000003): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Panda", TankID: 10000003, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPanda, Loadout: loadout, Behavior: tanks.NewBehavior(10000003, cat),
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

func TestPandaParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := panda.Behavior.(*tanks.PandaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := panda.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast E (slot 1): IsReady() during windup, hits stealthed enemy
	ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	if pkt := beh.CooldownPacket(ar, panda, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
	mulanAdvanceTo(ar, fc, now+400)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Panda E AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

func TestPandaSpaceAuraReflectsEnergyDamageWithoutAttackerAP(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Activate Panda Space aura (slot 2 -> 301301) targeting enemy.
	ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+350)
	now = fc.Now().UnixMilli()

	enemyHPBefore := enemy.HP.String()
	// Direct energy Damage without AttackerAP (e.g. Gundam 3-hit passive proc) must not panic
	// and must default AttackerAP to the attacker's iAttack for Panda's reflect projectile.
	if _, err := enemy.Damage(ar, panda, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolEnergy,
		Basic:  true,
	}, now); err != nil {
		t.Fatalf("enemy.Damage: %v", err)
	}
	if len(ar.ActiveProjectiles()) == 0 {
		t.Fatalf("expected Panda Space aura to spawn reflect projectile")
	}
	mulanAdvanceTo(ar, fc, now+400)
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected Panda Space reflect projectile to damage enemy, HP stayed %s", enemyHPBefore)
	}
}
