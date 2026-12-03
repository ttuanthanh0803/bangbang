package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

type group1UntargetableBehavior struct {
	arena.BaseBehavior
}

func (b *group1UntargetableBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func (b *group1UntargetableBehavior) IsAreaTargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return false
}

type group1ReflectKillBehavior struct {
	arena.BaseBehavior
}

func (b *group1ReflectKillBehavior) OnDamage(a *arena.Arena, self, src *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if src != nil && src.Alive && out.Applied {
		_, _ = self.Damage(a, src, pycompat.DecimalFromInt(100000), arena.DamageOptions{School: "true"}, nowMS)
	}
}

func TestGroup1WukongEmpoweredSweepNoDoubleCrit(t *testing.T) {
	ar, fc, wk, enemy := setupWukongArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 27, ValueType: 2, Value: "1.0"}},
	})
	now := fc.Now().UnixMilli()
	enemy.Stats["iArmor"] = "0"
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(10000)
	enemy.Position = geometry.IntPoint{X: 490, Y: 612}

	power := wk.CombatStat(ar, "iAttack", now)
	wantDmg := new(apd.Decimal)
	_ = ar.DecCtx.Mul(wantDmg, power, pycompat.DecimalFromInt(2))

	// Cast E (slot 1) to gain 310111 empowered sweep, then cast slot 0.
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 460, DY: 612,
	}), now)
	advanceWukongTo(ar, fc, now+200)
	now2 := fc.Now().UnixMilli()
	if !wk.HasBuff(310111, now2) {
		t.Fatalf("expected Wukong to have empowered sweep buff 310111")
	}
	hpBefore := new(apd.Decimal).Set(enemy.HP)
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now2)
	advanceWukongTo(ar, fc, now2+60)

	dealt := new(apd.Decimal)
	_ = ar.DecCtx.Sub(dealt, hpBefore, enemy.HP)
	if dealt.Cmp(wantDmg) != 0 {
		t.Fatalf("expected Wukong 310121 damage=%s (2x power, no double crit), got %s", wantDmg.String(), dealt.String())
	}
}

func TestGroup1AssassinFlightSkipsUntargetable(t *testing.T) {
	ar, fc, as, enemy := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()
	enemy.Behavior = &group1UntargetableBehavior{}
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	hpBefore := enemy.HP

	ar.HandleInput(as.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 600, DY: 612,
	}), now)
	for i := 0; i < 20; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if enemy.HP.Cmp(hpBefore) != 0 {
		t.Fatalf("expected Assassin flight to skip untargetable enemy, hpBefore=%s hpAfter=%s", hpBefore.String(), enemy.HP.String())
	}
}

func TestGroup1FoxBlinkHitSkipsUntargetable(t *testing.T) {
	ar, fc, fox, enemy := setupFoxArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Behavior = &group1UntargetableBehavior{}
	enemy.Position = geometry.IntPoint{X: 480, Y: 612}
	hpBefore := enemy.HP

	ar.HandleInput(fox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	foxAdvanceTo(ar, fc, now+100)

	if enemy.HP.Cmp(hpBefore) != 0 || enemy.HasBuff(360302, fc.Now().UnixMilli()) {
		t.Fatalf("expected Fox blinkHit to skip untargetable enemy, hpBefore=%s hpAfter=%s hasBuff=%v",
			hpBefore.String(), enemy.HP.String(), enemy.HasBuff(360302, fc.Now().UnixMilli()))
	}
}

func TestGroup1GhostEHookSkipsUntargetableAndStasis(t *testing.T) {
	ar, fc, gh, enemy := setupGhostArena(t, nil)
	now := fc.Now().UnixMilli()

	// Case 1: Untargetable enemy.
	enemy.Behavior = &group1UntargetableBehavior{}
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	hpBefore := enemy.HP
	ar.HandleInput(gh.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 620, DY: 612,
	}), now)
	ghostAdvanceTo(ar, fc, now+600)
	if enemy.HP.Cmp(hpBefore) != 0 || enemy.Position.X != 520 {
		t.Fatalf("expected Ghost E hook to skip untargetable enemy, hp=%s pos=%+v", enemy.HP.String(), enemy.Position)
	}

	// Case 2: Enemy in 357402 stasis.
	cat := loadCatalogForTanks(t)
	enemy.Behavior = tanks.NewBehavior(10000019, cat)
	now2 := fc.Now().UnixMilli()
	gh.SetCooldown(1, 312201, 0)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: enemy.ID, DurationMS: 4000, HasDuration: true}, now2)
	ar.HandleInput(gh.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 620, DY: 612,
	}), now2)
	ghostAdvanceTo(ar, fc, now2+600)
	if enemy.HP.Cmp(hpBefore) != 0 || enemy.Position.X != 520 {
		t.Fatalf("expected Ghost E hook to skip stasis enemy, hp=%s pos=%+v", enemy.HP.String(), enemy.Position)
	}
}

func TestGroup1ThorSpaceHammerAndFieldSkipUntargetableAndStealth(t *testing.T) {
	ar, fc, thor, enemy := setupThorArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Behavior = &group1UntargetableBehavior{}
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	hpBefore := enemy.HP

	// Space hammer (313301) passes over untargetable enemy without hitting.
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	stepThorArenaFor(ar, fc, 400, 20)
	if enemy.HP.Cmp(hpBefore) != 0 {
		t.Fatalf("expected Thor Space hammer to skip untargetable enemy, hpBefore=%s hpAfter=%s", hpBefore.String(), enemy.HP.String())
	}

	// Thunder field (313302) at target destination skips stealthed (358902) enemy.
	cat := loadCatalogForTanks(t)
	enemy.Behavior = tanks.NewBehavior(10000019, cat)
	now2 := fc.Now().UnixMilli()
	thor.SetCooldown(2, 313301, 0)
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now2)
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now2)
	stepThorArenaFor(ar, fc, 2500, 20)
	if enemy.HP.Cmp(hpBefore) != 0 {
		t.Fatalf("expected Thor thunder field to skip stealthed enemy, hpBefore=%s hpAfter=%s", hpBefore.String(), enemy.HP.String())
	}
}

func TestGroup1NarutoDashStopsBeforeRetreatIfKilledDuringAoE(t *testing.T) {
	ar, fc, naruto, enemy := setupNarutoArena(t, nil)
	now := fc.Now().UnixMilli()
	naruto.RespawnDelayMS = 10000
	enemy.Behavior = &group1ReflectKillBehavior{}
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}

	ar.HandleInput(naruto.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	narutoAdvanceTo(ar, fc, now+400)

	if naruto.Alive {
		t.Fatalf("expected Naruto to be killed by reflect during dash AoE")
	}
	if naruto.Motion != nil {
		t.Fatalf("expected dead Naruto not to get retreat motion, got %+v", naruto.Motion)
	}
	if naruto.HasBuff(318414, fc.Now().UnixMilli()) || naruto.MP != 75 {
		t.Fatalf("expected dead Naruto not to get post-AoE retreat buff/MP, has318414=%v mp=%d",
			naruto.HasBuff(318414, fc.Now().UnixMilli()), naruto.MP)
	}
}

func TestGroup1ZhugeStasisBlocksMPRegen(t *testing.T) {
	ar, fc, zg, enemy := setupZhugeArena(t, nil)
	now := fc.Now().UnixMilli()
	zg.MP = 50
	zg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: enemy.ID, DurationMS: 4000, HasDuration: true}, now)
	if !zg.InStasis(now) {
		t.Fatalf("expected Zhuge to be InStasis with 357402")
	}

	zhugeAdvanceTo(ar, fc, now+2500)
	if zg.MP != 50 {
		t.Fatalf("expected 357402 stasis to block Zhuge passive MP regen (stay 50), got MP=%d", zg.MP)
	}

	zg.RemoveBuffByTemplate(ar, 357402, fc.Now().UnixMilli())
	zhugeAdvanceTo(ar, fc, now+3500)
	if zg.MP <= 50 {
		t.Fatalf("expected Zhuge MP regen to resume after stasis removal, got MP=%d", zg.MP)
	}
}
