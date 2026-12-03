package arena_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newGuildTestArena(t *testing.T, mapID int, startMS int64) (*arena.Arena, *clock.FakeClock, *gamedata.Catalog) {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	bm, err := geometry.LoadBattleMap(cat, mapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", mapID, err)
	}
	fc := clock.NewFake(time.UnixMilli(startMS))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-guild",
		SceneID: 1,
		MapID:   mapID,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		IsPK:    true,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return ar, fc, cat
}

func spawnGuildTank(t *testing.T, ar *arena.Arena, cat *gamedata.Catalog, id, camp int, pos geometry.IntPoint, nowMS int64) *arena.TankActor {
	t.Helper()
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:       id,
		Name:     "Tank",
		TankID:   10000001,
		Camp:     camp,
		Human:    id == 1,
		Position: pos,
		Stats:    stats,
	})
	ar.AddActor(actor, nowMS)
	return actor
}

func TestGuildCombatPassivesAndEligibilityAndCommand(t *testing.T) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	build := arena.GuildBuild{
		Slots: map[string]arena.GuildSkillItem{
			"1": {Group: 2750, Level: 3, Skill: 511203},
			"5": {Skill: 500101},
			"6": {Skill: 502101},
			"7": {Skill: 503101},
			"8": {Skill: 508101},
		},
	}

	if got := arena.GuildCommand(build); got != 44003 {
		t.Fatalf("GuildCommand = %d, want 44003", got)
	}

	arena.ApplyGuildPassives(cat, pycompat.NewDecimalContext(), stats, build)
	// Python oracle: server/domain/battle/guild_combat.py::apply_passives
	if stats["iHp"] != "2441.25" {
		t.Fatalf("iHp = %q, want 2441.25", stats["iHp"])
	}
	if stats["iAttack"] != "249.90" {
		t.Fatalf("iAttack = %q, want 249.90", stats["iAttack"])
	}
	if stats["iCentesis"] != "40.0" {
		t.Fatalf("iCentesis = %q, want 40.0", stats["iCentesis"])
	}
	if stats["iFireInterv"] != "865" {
		t.Fatalf("iFireInterv = %q, want 865", stats["iFireInterv"])
	}

	// Eligibility parity
	if !arena.IsGuildEligible(1, false, true, 1, 0) {
		t.Fatalf("human player 1 must be eligible")
	}
	if !arena.IsGuildEligible(2, false, false, 2, 1) {
		t.Fatalf("opted-in bot 2 must be eligible")
	}
	if arena.IsGuildEligible(2, false, false, 2, 0) {
		t.Fatalf("non-opted bot 2 must not be eligible")
	}
	if arena.IsGuildEligible(2, true, false, 2, 1) {
		t.Fatalf("NPC must not be eligible")
	}

	ar, _, _ := newGuildTestArena(t, 101, 1_000_000)
	p1 := spawnGuildTank(t, ar, cat, 1, 1, geometry.IntPoint{X: 444, Y: 612}, 1_000_000)
	st := &arena.GuildActorState{Build: build, Eligible: true}
	arena.SpawnGuildPassives(ar, st, p1, 1_000_000)
	for _, tpl := range []int{500101, 502101, 503101, 508101} {
		if !p1.HasBuff(tpl, 1_000_000) {
			t.Fatalf("expected passive buff %d on spawn", tpl)
		}
	}
}

func TestGuildCombatWeakenFactor(t *testing.T) {
	ar, _, cat := newGuildTestArena(t, 101, 1_000_000)
	p1 := spawnGuildTank(t, ar, cat, 1, 1, geometry.IntPoint{X: 444, Y: 612}, 1_000_000)

	// 510811 reduces iAttack (attr 4) by -0.5; 510831 reduces iSpeed (attr 11) by -0.5.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510811, SourceID: 1}, 1_000_000)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510831, SourceID: 1}, 1_000_000)

	fAtk := arena.GuildWeakenFactor(ar, p1, map[int]bool{4: true}, 1_000_000)
	if fAtk.Cmp(pycompat.MustDecimal("0.5")) != 0 {
		t.Fatalf("weaken factor for attr 4 = %s, want 0.5", fAtk.String())
	}
	fBoth := arena.GuildWeakenFactor(ar, p1, map[int]bool{4: true, 11: true}, 1_000_000)
	if fBoth.Cmp(pycompat.MustDecimal("0.25")) != 0 {
		t.Fatalf("weaken factor for attr {4,11} = %s, want 0.25", fBoth.String())
	}
}

func TestGuildCombatActiveSkillsAndStealthAndExtraShots(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, _, cat := newGuildTestArena(t, 101, nowMS)
	p1 := spawnGuildTank(t, ar, cat, 1, 1, geometry.IntPoint{X: 444, Y: 612}, nowMS)
	ally := spawnGuildTank(t, ar, cat, 2, 1, geometry.IntPoint{X: 500, Y: 612}, nowMS)
	enemy := spawnGuildTank(t, ar, cat, 3, 2, geometry.IntPoint{X: 540, Y: 612}, nowMS)

	// 1. Group 1100: Heal ally 15% MaxHP + buff 510110
	ally.HP = pycompat.MustDecimal("1000")
	st := &arena.GuildActorState{
		Eligible: true,
		Build:    arena.GuildBuild{Slots: map[string]arena.GuildSkillItem{"1": {Group: 1100, Level: 1, Skill: 510101}}},
	}
	ar.RegisterDeadline(&st.ReadyAt)
	if !arena.CastGuildSkill(ar, st, p1, geometry.IntPoint{}, 0, nowMS) {
		t.Fatalf("group 1100 cast failed")
	}
	if !ally.HasBuff(510110, nowMS) || ally.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("group 1100 did not heal and buff ally: hp=%s", ally.HP.String())
	}

	// Verify ShiftAll moves ReadyAt
	beforeReady := st.ReadyAt.AtMS
	ar.Deadlines.ShiftAll(5000)
	if st.ReadyAt.AtMS != beforeReady+5000 {
		t.Fatalf("ReadyAt did not shift on ShiftAll: got %d, want %d", st.ReadyAt.AtMS, beforeReady+5000)
	}

	// 2. Group 2750: Stasis + early cancel after 1000ms emits S1579 for player 1
	st2750 := &arena.GuildActorState{
		Eligible: true,
		Build:    arena.GuildBuild{Slots: map[string]arena.GuildSkillItem{"1": {Group: 2750, Level: 1, Skill: 511201}}},
	}
	ar.RegisterDeadline(&st2750.ReadyAt)
	if !arena.CastGuildSkill(ar, st2750, p1, geometry.IntPoint{}, 0, nowMS) {
		t.Fatalf("group 2750 cast failed")
	}
	if !p1.HasBuff(511201, nowMS) || !p1.HasBuff(511202, nowMS) {
		t.Fatalf("group 2750 did not apply stasis buffs")
	}
	slotSkill, slotEnd, ok := arena.GuildSlotInfo(st2750, p1, nowMS)
	if !ok || slotSkill != 511210 || slotEnd != nowMS+1000 {
		t.Fatalf("GuildSlotInfo during 2750 = (%d, %d, %v), want (511210, %d, true)", slotSkill, slotEnd, ok, nowMS+1000)
	}
	if arena.CastGuildSkill(ar, st2750, p1, geometry.IntPoint{}, 0, nowMS+500) {
		t.Fatalf("group 2750 must not cancel before 1000ms")
	}
	if !arena.CastGuildSkill(ar, st2750, p1, geometry.IntPoint{}, 0, nowMS+1000) {
		t.Fatalf("group 2750 cancel at 1000ms failed")
	}
	if p1.HasBuff(511201, nowMS+1000) {
		t.Fatalf("group 2750 cancel did not remove 511201")
	}
	pkts := ar.Step(nowMS + 1000)
	has1579 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			has1579 = true
		}
	}
	if !has1579 {
		t.Fatalf("expected S1579 on group 2750 cancel for player 1")
	}

	// 3. Group 2900 stealth + BreakGuildStealth
	st2900 := &arena.GuildActorState{
		Eligible: true,
		Build:    arena.GuildBuild{Slots: map[string]arena.GuildSkillItem{"1": {Group: 2900, Level: 1, Skill: 510501}}},
	}
	if !arena.CastGuildSkill(ar, st2900, p1, geometry.IntPoint{}, 0, nowMS+1100) {
		t.Fatalf("group 2900 cast failed")
	}
	if !p1.HasBuff(510501, nowMS+1100) || !p1.HasBuff(510510, nowMS+1100) {
		t.Fatalf("group 2900 did not apply stealth buffs")
	}
	arena.BreakGuildStealth(ar, p1, nowMS+1200)
	if p1.HasBuff(510501, nowMS+1200) || p1.HasBuff(510510, nowMS+1200) {
		t.Fatalf("BreakGuildStealth did not remove stealth buffs")
	}

	// 4. Group 2000 bleed (5 periodic true-damage ticks)
	enemyBeforeHP := enemy.HP.String()
	st2000 := &arena.GuildActorState{
		Eligible: true,
		Build:    arena.GuildBuild{Slots: map[string]arena.GuildSkillItem{"1": {Group: 2000, Level: 1, Skill: 510601}}},
	}
	if !arena.CastGuildSkill(ar, st2000, p1, geometry.IntPoint{}, enemy.ID, nowMS+1300) {
		t.Fatalf("group 2000 cast failed")
	}
	ar.Step(nowMS + 2300)
	if enemy.HP.String() == enemyBeforeHP {
		t.Fatalf("expected group 2000 bleed tick to reduce enemy HP")
	}

	// 5. Group 3300 reduces E cooldown by 10000ms clamped at nowMS
	p1.Cooldowns.Set(1, &arena.CooldownSlot{Slot: 1})
	cd1, _ := p1.Cooldowns.Get(1)
	cd1.End.Set(nowMS + 25000)
	st3300 := &arena.GuildActorState{
		Eligible: true,
		Build:    arena.GuildBuild{Slots: map[string]arena.GuildSkillItem{"1": {Group: 3300, Level: 1, Skill: 511301}}},
	}
	if !arena.CastGuildSkill(ar, st3300, p1, geometry.IntPoint{}, 0, nowMS+2400) {
		t.Fatalf("group 3300 cast failed")
	}
	if cd1.End.AtMS != nowMS+15000 {
		t.Fatalf("group 3300 did not reduce E cooldown by 10000ms: got %d, want %d", cd1.End.AtMS, nowMS+15000)
	}

	// 6. EnhanceGuildExtraShots: 510401 (mode 105 split) spawns 2 extra projectiles immediately
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510401, SourceID: 1, DurationMS: 6000, HasDuration: true}, nowMS+2500)
	baseProj := p1.Shoot(ar, geometry.Point{X: 700, Y: 612}, arena.ShootOptions{
		SkillTemplate: p1.BasicSkillID,
		Basic:         true,
		Raw:           pycompat.DecimalFromInt(100),
		SkipMapAmmo:   true,
	}, nowMS+2500)
	beforeProjs := len(ar.ActiveProjectiles())
	arena.EnhanceGuildExtraShots(ar, st, p1, baseProj, arena.ShootOptions{Basic: true}, nowMS+2500)
	afterProjs := len(ar.ActiveProjectiles())
	if afterProjs-beforeProjs != 2 {
		t.Fatalf("expected 2 extra split projectiles from 510401, got %d", afterProjs-beforeProjs)
	}
}

func TestGuildCombatSlot4HandleInputWiring(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, _, cat := newGuildTestArena(t, 101, nowMS)
	baseStats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	guild := &arena.GuildBuild{
		Slots: map[string]arena.GuildSkillItem{
			"1": {Group: 1100, Level: 1, Skill: 510101},
			"2": {Skill: 500101},
		},
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID:       1,
		AcctID:   1001,
		TankID:   10000001,
		Camp:     1,
		Human:    true,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    baseStats.Clone(),
		Guild:    guild,
		Loadout:  &arena.LoadoutInfo{Human: true},
	})
	ar.AddActor(p1, nowMS)
	if p1.Guild == nil || !p1.Guild.Eligible {
		t.Fatal("expected p1.Guild to be wired and eligible")
	}
	if !p1.HasBuff(500101, nowMS) {
		t.Fatal("expected AddActor to spawn guild passive buff 500101")
	}

	// Send raw C503 (MsgCBattleSkill) on slot 4 to trigger CastGuildSkill via HandleInput.
	payload := arena.EncodeSkillInput(arena.SkillInput{SceneID: ar.SceneID, Slot: 4, TargetID: 0, DX: 500, DY: 612})
	pkts := ar.HandleInput(1, protocol.MsgCBattleSkill, payload, nowMS+100)
	if len(pkts) == 0 {
		t.Fatal("expected HandleInput slot=4 to emit guild skill packets")
	}
	if !p1.HasBuff(510110, nowMS+100) {
		t.Fatal("expected guild active buff 510110 after slot=4 HandleInput")
	}
}
