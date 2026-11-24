package bots

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/cockroachdb/apd/v3"
)

func newTestBotArena(t *testing.T, mapID int, startMS int64) (*arena.Arena, *clock.FakeClock, *gamedata.Catalog) {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(startMS))
	bm, err := geometry.LoadBattleMap(cat, mapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", mapID, err)
	}
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "bot-ai-test",
		SceneID: 99,
		MapID:   mapID,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(12345, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return ar, fc, cat
}

func spawnTestBot(
	t *testing.T,
	ar *arena.Arena,
	cat *gamedata.Catalog,
	id, camp, tankID int,
	pos geometry.IntPoint,
	guild *arena.GuildBuild,
	nowMS int64,
) *arena.TankActor {
	t.Helper()
	stats, err := cat.TankStats(tankID, 5, 0)
	if err != nil {
		stats = gamedata.Row{"iHp": "1000", "iMp": "100", "iSpeed": "240", "nFireRange": "480", "iAttack": "100", "iEgAtk": "100"}
	}
	var loadout *arena.LoadoutInfo
	if guild != nil {
		loadout = &arena.LoadoutInfo{ObjectID: id, BotLoadoutVersion: 1}
	}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:       id,
		AcctID:   uint32(1000 + id),
		Name:     "bot",
		TankID:   tankID,
		Camp:     camp,
		Position: pos,
		Stats:    stats,
		Loadout:  loadout,
		Guild:    guild,
		Behavior: tanks.NewBehavior(tankID, cat),
	})
	actor.HP = apd.New(1000, 0)
	actor.MaxHP = apd.New(1000, 0)
	actor.MP = 100
	actor.MaxMP = 100
	ar.AddActor(actor, nowMS)
	return actor
}

func TestGuildAIBusyAndDecide(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, _, cat := newTestBotArena(t, 101, nowMS)

	guildHeal := &arena.GuildBuild{
		Slots: map[string]arena.GuildSkillItem{
			"1": {Group: 1100, Level: 1, Skill: 510101},
		},
	}
	bot := spawnTestBot(t, ar, cat, 2, 1, 10000001, geometry.IntPoint{X: 444, Y: 612}, guildHeal, nowMS)
	ally := spawnTestBot(t, ar, cat, 6, 1, 10000019, geometry.IntPoint{X: 500, Y: 612}, nil, nowMS)
	enemy := spawnTestBot(t, ar, cat, 3, 2, 10000056, geometry.IntPoint{X: 600, Y: 612}, nil, nowMS)

	ctrl := NewController(ar, PolicyLegacy, nil)
	ar.SetTickHook(ctrl.Tick)
	brain := ctrl.ensureBrain(ar, bot, nowMS)

	// 1. GuildBusy checks ForcedUntil, DashID, DraculaRitualActive, and IsRecastSlot (Lu Bu 10000075 + 349204).
	bot.ForcedUntil.Set(nowMS + 500)
	if !GuildBusy(ar, bot, nowMS) {
		t.Fatal("expected GuildBusy=true when ForcedUntil is active")
	}
	bot.ForcedUntil.Clear()

	lubu := spawnTestBot(t, ar, cat, 4, 1, 10000075, geometry.IntPoint{X: 444, Y: 660}, nil, nowMS)
	lubu.ApplyBuff(ar, arena.BuffSpec{TemplateID: 349204, SourceID: lubu.ID, DurationMS: 1000, HasDuration: true}, nowMS)
	if !GuildBusy(ar, lubu, nowMS) {
		t.Fatal("expected GuildBusy=true for Lu Bu with active 349204 recast buff")
	}

	// 2. Group 1100 (Heal): ally at 85% HP -> should NOT cast.
	ally.HP = apd.New(850, 0)
	var obsAt arena.Deadline
	obsAt.Set(nowMS)
	seen := []ContactSample{{ID: enemy.ID, Pos: geometry.Point{X: 600, Y: 612}, HP: 1.0, ObservedAt: obsAt}}
	if GuildDecide(ar, bot, brain, seen, nowMS) {
		t.Fatal("expected GuildDecide(1100)=false when ally HP > 80%")
	}

	// Ally drops to 75% HP -> casts slot 4 via GuildDecide.
	ally.HP = apd.New(750, 0)
	if !GuildDecide(ar, bot, brain, seen, nowMS) {
		t.Fatal("expected GuildDecide(1100)=true when ally HP <= 80% within 192px")
	}
	if !bot.Guild.ReadyAt.Active || bot.Guild.ReadyAt.AtMS <= nowMS {
		t.Fatal("expected Guild ReadyAt cooldown to be set after GuildDecide cast")
	}

	// 3. Group 3100 (Execute): non-objective enemy <= 35% HP within 180px.
	guildExec := &arena.GuildBuild{
		Slots: map[string]arena.GuildSkillItem{
			"1": {Group: 3100, Level: 1, Skill: 510901},
		},
	}
	execBot := spawnTestBot(t, ar, cat, 5, 1, 10000001, geometry.IntPoint{X: 540, Y: 612}, guildExec, nowMS)
	execBrain := ctrl.ensureBrain(ar, execBot, nowMS)
	seenClose := []ContactSample{{ID: enemy.ID, Pos: geometry.Point{X: 600, Y: 612}, HP: 0.30, ObservedAt: obsAt}}
	if !GuildDecide(ar, execBot, execBrain, seenClose, nowMS) {
		t.Fatal("expected GuildDecide(3100)=true when enemy HP <= 0.35 within 180px")
	}

	// 4. Wired in Controller.Tick: reset ReadyAt, advance to NoticeAt, verify Tick invokes GuildDecide.
	bot.Guild.ReadyAt.Clear()
	for _, s := range []int{0, 1, 2, 10} {
		bot.SetCooldown(s, 0, nowMS+5000)
	}
	ally.HP = apd.New(600, 0)
	brain.Observations = seen
	brain.NoticeAt.Set(nowMS + 200)
	ctrl.Tick(ar, nowMS+200)
	if !bot.Guild.ReadyAt.Active || bot.Guild.ReadyAt.AtMS <= nowMS+200 {
		t.Fatal("expected Controller.Tick to invoke GuildDecide and set Guild.ReadyAt")
	}
}

type channelAimStubBehavior struct {
	arena.BaseBehavior
	channeling bool
	aimed      bool
	lastDest   geometry.IntPoint
}

func (b *channelAimStubBehavior) IsChanneling() bool {
	return b.channeling
}

func (b *channelAimStubBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAim && b.channeling && len(payload) == 8 {
		b.aimed = true
		b.lastDest = geometry.IntPoint{
			X: int(int16(binary.LittleEndian.Uint16(payload[4:6]))),
			Y: int(int16(binary.LittleEndian.Uint16(payload[6:8]))),
		}
		return true
	}
	return false
}

func TestChannelAimSteeringGeneralAndExcluded(t *testing.T) {
	nowMS := int64(2_000_000)
	ar, _, cat := newTestBotArena(t, 19, nowMS)
	ctrl := NewController(ar, PolicyLegacy, nil)

	// General tank (Core 10000031) should receive MsgCBattleAim steering while channeling.
	stubCore := &channelAimStubBehavior{channeling: true}
	coreBot := spawnTestBot(t, ar, cat, 10, 1, 10000031, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	coreBot.Behavior = stubCore

	// Excluded AI06 tank (10000045) should NOT receive general channel aim steering.
	stubAI06 := &channelAimStubBehavior{channeling: true}
	ai06Bot := spawnTestBot(t, ar, cat, 11, 1, 10000045, geometry.IntPoint{X: 1200, Y: 1050}, nil, nowMS)
	ai06Bot.Behavior = stubAI06

	// Excluded TimeHunter (10000109) should return early without aiming or casting.
	stubTH := &channelAimStubBehavior{channeling: true}
	thBot := spawnTestBot(t, ar, cat, 12, 1, 10000109, geometry.IntPoint{X: 1200, Y: 1100}, nil, nowMS)
	thBot.Behavior = stubTH

	enemy := spawnTestBot(t, ar, cat, 20, 2, 10000056, geometry.IntPoint{X: 1450, Y: 1000}, nil, nowMS)
	var obsAt arena.Deadline
	obsAt.Set(nowMS)
	seen := []ContactSample{{ID: enemy.ID, Pos: geometry.Point{X: 1450, Y: 1000}, HP: 1.0, ObservedAt: obsAt}}
	target := seen[0]
	dest := geometry.Point{X: 1450, Y: 1000}

	ctrl.executeNativeCombat(ar, coreBot, ctrl.ensureBrain(ar, coreBot, nowMS), nil, target, seen, dest, false, false, false, nowMS)
	if !stubCore.aimed || stubCore.lastDest.X != 1450 || stubCore.lastDest.Y != 1000 {
		t.Fatalf("expected Core channel aim steering to (1450,1000), got aimed=%v dest=%+v", stubCore.aimed, stubCore.lastDest)
	}

	ctrl.executeNativeCombat(ar, ai06Bot, ctrl.ensureBrain(ar, ai06Bot, nowMS), nil, target, seen, dest, false, false, false, nowMS)
	if stubAI06.aimed {
		t.Fatal("expected ProfileAI06 to be excluded from general channel aim steering")
	}

	ctrl.executeNativeCombat(ar, thBot, ctrl.ensureBrain(ar, thBot, nowMS), nil, target, seen, dest, false, false, false, nowMS)
	if stubTH.aimed {
		t.Fatal("expected TimeHunter (10000109) to skip general channel aim steering")
	}
}

func TestProfileAI01To20HelpersAndChoices(t *testing.T) {
	nowMS := int64(3_000_000)
	ar, _, cat := newTestBotArena(t, 19, nowMS)
	ctrl := NewController(ar, PolicyLegacy, nil)

	enemy := spawnTestBot(t, ar, cat, 50, 2, 10000056, geometry.IntPoint{X: 1450, Y: 1000}, nil, nowMS)
	var obsAt arena.Deadline
	obsAt.Set(nowMS)
	seen := []ContactSample{{ID: enemy.ID, Pos: geometry.Point{X: 1450, Y: 1000}, HP: 0.4, ObservedAt: obsAt}}
	target := seen[0]
	dest := target.Pos

	// AI01 healer (10000029) SupportChoices
	b01 := spawnTestBot(t, ar, cat, 51, 1, 10000029, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	ally := spawnTestBot(t, ar, cat, 52, 1, 10000001, geometry.IntPoint{X: 1250, Y: 1000}, nil, nowMS)
	ally.HP = apd.New(300, 0)
	sup01 := SupportChoices(ar, b01, []*arena.TankActor{ally}, seen, nowMS, ctrl.ensureBrain(ar, b01, nowMS), false)
	if len(sup01) == 0 || sup01[0].Slot != 2 {
		t.Fatalf("expected AI01 healer urgent group heal slot 2, got %+v", sup01)
	}

	// AI03 (10000039) AIObserveContact + CombatChoices
	b03 := spawnTestBot(t, ar, cat, 53, 1, 10000039, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 313132, SourceID: b03.ID, DurationMS: 2000, HasDuration: true}, nowMS)
	var s03 ContactSample
	s03.ID = enemy.ID
	s03.Pos = dest
	s03.HP = 0.4
	AIObserveContact(ar, b03, enemy, &s03, nowMS)
	if s03.Marks != 2 {
		t.Fatalf("expected AI03 AIObserveContact marks=2 for buff 313132, got %d", s03.Marks)
	}
	ch03 := CombatChoices(ar, b03, ctrl.ensureBrain(ar, b03, nowMS), nil, s03, seen, dest, false, false, nowMS)
	if len(ch03) == 0 || ch03[0].Slot != 10 {
		t.Fatalf("expected AI03 slot 10 priority with 2 marks, got %+v", ch03)
	}

	// AI10 (10000038) CanRecover false during soul 312101
	b10 := spawnTestBot(t, ar, cat, 54, 1, 10000038, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	b10.ApplyBuff(ar, arena.BuffSpec{TemplateID: 312101, SourceID: b10.ID, DurationMS: 2000, HasDuration: true}, nowMS)
	if CanRecover(ar, b10, nowMS) {
		t.Fatal("expected CanRecover=false for Ghost Rider in soul (312101)")
	}

	// AI14 (10000033) StructureChoicesWithContext + AIAdjustGoal
	b14 := spawnTestBot(t, ar, cat, 55, 1, 10000033, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	br14 := ctrl.ensureBrain(ar, b14, nowMS)
	st14 := StructureChoicesWithContext(ar, b14, br14, target, seen, dest, nowMS)
	if len(st14) == 0 || st14[0].Slot != 2 {
		t.Fatalf("expected AI14 Pea Shooter StructureChoices slot 2, got %+v", st14)
	}
	b14.HP = apd.New(700, 0)
	AIAdjustGoal(ar, b14, br14, nil, nowMS, false)
	if !br14.HasGoal {
		t.Fatal("expected AI14 Pea Shooter AIAdjustGoal to set stationary goal when injured and no enemies seen")
	}

	// AI18 (10000084) SupportChoices & CombatChoices (moving target -> slot 1 wind lift first)
	b18 := spawnTestBot(t, ar, cat, 56, 1, 10000084, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	movingTarget := target
	movingTarget.HP = 0.8
	ch18 := CombatChoices(ar, b18, ctrl.ensureBrain(ar, b18, nowMS), nil, movingTarget, seen, dest, false, false, nowMS)
	if len(ch18) == 0 || ch18[0].Slot != 1 {
		t.Fatalf("expected AI18 Zhuge slot 1 wind lift against unlifted target, got %+v", ch18)
	}

	// AI20 (10000113) CombatChoices
	b20 := spawnTestBot(t, ar, cat, 57, 1, 10000113, geometry.IntPoint{X: 1200, Y: 1000}, nil, nowMS)
	ch20 := CombatChoices(ar, b20, ctrl.ensureBrain(ar, b20, nowMS), nil, target, seen, dest, false, false, nowMS)
	if len(ch20) == 0 || ch20[0].Slot != 1 {
		t.Fatalf("expected AI20 TimeGoddess slot 1 sleep cast, got %+v", ch20)
	}
}
