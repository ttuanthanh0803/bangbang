package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestGroup2CaoCaoPassiveResetsDamageOnTrigger(t *testing.T) {
	ar, fc, cao, enemy := setupCaoCaoArena(t, nil)
	now := fc.Now().UnixMilli()
	cao.MaxHP = pycompat.DecimalFromInt(1000)
	cao.HP = pycompat.DecimalFromInt(1000)

	// Deal 650 (0.65 * MaxHP) in a single hit -> triggers passive and starts 15s ICD.
	_, _ = enemy.Damage(ar, cao, pycompat.DecimalFromInt(650), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if !cao.HasBuff(366103, now) {
		t.Fatalf("expected CaoCao passive 366103 to trigger on 650 (>= 300) damage")
	}

	// Advance past 15s passive CD + 3s buff duration and heal back up.
	caoCaoAdvanceTo(ar, fc, now+16000)
	now2 := fc.Now().UnixMilli()
	cao.HP = pycompat.DecimalFromInt(1000)
	if cao.HasBuff(366103, now2) {
		t.Fatalf("expected previous passive buff 366103 to have expired by +16000ms")
	}

	// Small 10 damage hit must NOT re-trigger passive (excess 350 was reset to 0, not carried over).
	_, _ = enemy.Damage(ar, cao, pycompat.DecimalFromInt(10), arena.DamageOptions{School: combatmath.SchoolTrue}, now2)
	if cao.HasBuff(366103, now2) {
		t.Fatalf("expected passiveDamage reset to 0 on trigger (no carry-over re-trigger on 10 damage)")
	}
}

func TestGroup2ChuDuBurnLasts3000msWith3Ticks(t *testing.T) {
	ar, fc, chudu, enemy := setupChuDuArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}

	ar.HandleInput(chudu.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	// Advance until E fire orb applies burn.
	var hitMS int64
	for step := 0; step < 40; step++ {
		chuDuAdvanceTo(ar, fc, fc.Now().UnixMilli()+20)
		cur := fc.Now().UnixMilli()
		if enemy.HasBuff(388113, cur) {
			hitMS = cur
			break
		}
	}
	if hitMS == 0 {
		t.Fatalf("expected ChuDu E orb to apply 388113 burn")
	}
	inst, ok := enemy.BuffByTemplate(388113, hitMS)
	if !ok || inst.End.AtMS != inst.Started.AtMS+3000 {
		t.Fatalf("expected burn 388113 duration=3000ms (End=%d), got ok=%v inst=%+v", inst.Started.AtMS+3000, ok, inst)
	}
	hitAt := inst.Started.AtMS

	// Verify 3 missing-HP DoT ticks occur at +1000, +2000, +3000.
	hpAfterHit := new(apd.Decimal).Set(enemy.HP)
	chuDuAdvanceTo(ar, fc, hitAt+1000)
	hpAfterTick1 := new(apd.Decimal).Set(enemy.HP)
	chuDuAdvanceTo(ar, fc, hitAt+2000)
	hpAfterTick2 := new(apd.Decimal).Set(enemy.HP)
	chuDuAdvanceTo(ar, fc, hitAt+3000)
	hpAfterTick3 := new(apd.Decimal).Set(enemy.HP)

	if hpAfterTick1.Cmp(hpAfterHit) >= 0 || hpAfterTick2.Cmp(hpAfterTick1) >= 0 || hpAfterTick3.Cmp(hpAfterTick2) >= 0 {
		t.Fatalf("expected HP to drop on all 3 burn ticks (+1s/+2s/+3s): hit=%s t1=%s t2=%s t3=%s",
			hpAfterHit.String(), hpAfterTick1.String(), hpAfterTick2.String(), hpAfterTick3.String())
	}
}

func TestGroup2GilgameshESlowStacksUpTo5(t *testing.T) {
	ar, fc, gil, enemy := setupGilgameshArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.MaxHP = pycompat.DecimalFromInt(50000)
	enemy.HP = pycompat.DecimalFromInt(50000)
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}

	ar.HandleInput(gil.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	// 6 ticks occur at +300..+1800ms -> 362203 must reach iStackCount cap of 5.
	gilgameshAdvanceTo(ar, fc, now+1900)
	inst, ok := enemy.BuffByTemplate(362203, now+1900)
	if !ok || inst.Stacks != 5 {
		t.Fatalf("expected Gilgamesh E slow 362203 to stack to 5, got ok=%v inst=%+v", ok, inst)
	}
}

func TestGroup2TimeGoddessEBlockedByStaticWall(t *testing.T) {
	ar, fc, tg, enemy := setupTimeGoddessArena(t, nil)
	var wall geometry.Rect
	found := false
	for _, w := range ar.Map.Walls {
		if w.Right-w.Left <= 200 && w.Left > 200 && w.Right < float64(ar.Map.Width-200) {
			p1 := geometry.Point{X: w.Left - 80, Y: (w.Top + w.Bottom) / 2}
			p2 := geometry.Point{X: w.Right + 80, Y: (w.Top + w.Bottom) / 2}
			if _, hit := ar.Map.WallContact(p1, p2, 0, nil, false); hit {
				wall = w
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no suitable wall found on map 101")
	}
	cy := int((wall.Top + wall.Bottom) / 2)
	tg.Position = geometry.IntPoint{X: int(wall.Left) - 80, Y: cy}
	enemy.Position = geometry.IntPoint{X: int(wall.Right) + 80, Y: cy}
	hpBefore := new(apd.Decimal).Set(enemy.HP)

	// Slot 1 E (389201) must be blocked by the static wall.
	now := fc.Now().UnixMilli()
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.Cmp(hpBefore) != 0 || enemy.HasBuff(389202, now) {
		t.Fatalf("expected TimeGoddess E (389201) to be blocked by wall, hpBefore=%s hpAfter=%s hasSleep=%v",
			hpBefore.String(), enemy.HP.String(), enemy.HasBuff(389202, now))
	}

	// Slot 0 basic (389100) still pierces static walls and damages the enemy.
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected TimeGoddess basic attack (389100) to pierce wall and damage enemy, hpBefore=%s hpAfter=%s",
			hpBefore.String(), enemy.HP.String())
	}
}
