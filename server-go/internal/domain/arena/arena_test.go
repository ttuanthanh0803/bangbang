package arena_test

import (
	"context"
	"encoding/binary"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	testCatalogOnce sync.Once
	testCatalog     *gamedata.Catalog
	testCatalogErr  error
)

func loadTestCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	testCatalogOnce.Do(func() {
		testCatalog, testCatalogErr = gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	})
	if testCatalogErr != nil {
		t.Fatalf("gamedata.Load: %v", testCatalogErr)
	}
	return testCatalog
}

func loadMap101(t *testing.T, cat *gamedata.Catalog) *geometry.BattleMap {
	t.Helper()
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	return bm
}

func TestReflectionNoUnregisteredTimeFieldsOnTankActorAndBehaviors(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "refl-1",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:       1,
		AcctID:   100,
		TankID:   10000001,
		Camp:     1,
		Position: bm.Spawn(1, 0, false),
		Stats:    stats,
		Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(actor, fc.NowMillis())
	actor.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 468, Y: 612}, 180, 3, 0, fc.NowMillis())
	actor.ApplyBuff(ar, arena.BuffSpec{
		TemplateID:  30106,
		SourceID:    1,
		DurationMS:  2000,
		HasDuration: true,
	}, fc.NowMillis())
	if err := actor.AddShield(ar, "s1", pycompat.DecimalFromInt(200), combatmath.ShieldAll, 3000, fc.NowMillis()); err != nil {
		t.Fatalf("AddShield: %v", err)
	}

	if err := arena.ValidateNoUnregisteredTimeFields(actor); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(actor) failed: %v", err)
	}

	robo := &arena.RoboBehavior{
		TemplateID:     9001,
		HasMapRect:     true,
		MapRect:        geometry.Rect{Left: 500, Top: 500, Right: 560, Bottom: 560},
		ShotIntervalMS: 2250,
	}
	robo.NextShot.Set(fc.NowMillis() + 500)
	if err := arena.ValidateNoUnregisteredTimeFields(robo); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(robo) failed: %v", err)
	}
}

func TestPacketEncodersAndInputDecodersWireParity(t *testing.T) {
	// S1564 scene with 1 move, 1 fire, 1 hp, 1 blown bullet, 1 shield.
	scenePkt := arena.EncodeSceneUpdate(arena.SceneUpdate{
		Moves:        []arena.MoveEvent{{Owner: 1, X: 444, Y: 612, Speed: 180, Direction: 8, Kind: 5}},
		Fires:        []arena.FireEvent{{BulletID: (2 << 26) | 1, Owner: 1, SX: 444, SY: 612, DX: 600, DY: 612, Speed: 800, SkillTemplate: 1000001}},
		HP:           []arena.ValueEvent{{Owner: 2, Value: 950}},
		BlownBullets: []uint32{(2 << 26) | 1},
		Shields:      []arena.ValueEvent{{Owner: 2, Value: 100}},
	})
	if scenePkt.MsgID != protocol.MsgSBattleScene {
		t.Fatalf("expected 1564, got %d", scenePkt.MsgID)
	}
	// Expected byte len: 10*2 + 12 + 22 + 0 + 8 + 0 + 0 + 4 + 0 + 0 + 8 = 74 bytes.
	if len(scenePkt.Payload) != 74 {
		t.Fatalf("expected scene payload len 74, got %d", len(scenePkt.Payload))
	}
	// Check moves count = 1, move owner = 1.
	if binary.LittleEndian.Uint16(scenePkt.Payload[0:2]) != 1 || binary.LittleEndian.Uint32(scenePkt.Payload[2:6]) != 1 {
		t.Fatalf("unexpected move header in S1564")
	}

	stop := arena.EncodeStopMove(10, 1, 444, 612)
	if stop.MsgID != protocol.MsgSBattleStopMove || len(stop.Payload) != 12 {
		t.Fatalf("unexpected S1554: %+v", stop)
	}
	bAdd := arena.EncodeBuffAdd(2, 30106, 99, 1, 1, 2000)
	if bAdd.MsgID != protocol.MsgSBattleBuffAdd || len(bAdd.Payload) != 21 {
		t.Fatalf("unexpected S1558 len=%d", len(bAdd.Payload))
	}
	bRem := arena.EncodeBuffRemove(2, 99)
	if bRem.MsgID != protocol.MsgSBattleBuffRemove || len(bRem.Payload) != 8 {
		t.Fatalf("unexpected S1559 len=%d", len(bRem.Payload))
	}
	attr := arena.EncodeAttrSync(30000801, 1, 220)
	if attr.MsgID != protocol.MsgSBattleAttrSync || len(attr.Payload) != 9 {
		t.Fatalf("unexpected S1560 len=%d", len(attr.Payload))
	}
	cd := arena.EncodeCooldown(1000001, 0, -1, 1500, 0, 1)
	if cd.MsgID != protocol.MsgSBattleCooldown || len(cd.Payload) != 26 || int8(cd.Payload[5]) != -1 {
		t.Fatalf("unexpected S1572")
	}
	ct := arena.EncodeCombatText(2, -120, 1, 1)
	if ct.MsgID != protocol.MsgSBattleCombatText || len(ct.Payload) != 15 || binary.LittleEndian.Uint16(ct.Payload[0:2]) != 1 {
		t.Fatalf("unexpected S1605")
	}

	mv, err := arena.DecodeMoveInput(arena.EncodeMoveInput(arena.MoveInput{X: 444, Y: 612, Direction: 3, SceneID: 77}))
	if err != nil || mv.X != 444 || mv.Y != 612 || mv.Direction != 3 || mv.SceneID != 77 {
		t.Fatalf("DecodeMoveInput mismatch: %+v %v", mv, err)
	}
	atk, err := arena.DecodeAttackInput(arena.EncodeAttackInput(arena.AttackInput{SceneID: 77, SX: 444, SY: 612, DX: 780, DY: 612}))
	if err != nil || atk.DX != 780 {
		t.Fatalf("DecodeAttackInput mismatch: %+v %v", atk, err)
	}
	sk, err := arena.DecodeSkillInput(arena.EncodeSkillInput(arena.SkillInput{SceneID: 77, TargetID: 2, Slot: 1, DX: 500, DY: 600}))
	if err != nil || sk.Slot != 1 || sk.TargetID != 2 {
		t.Fatalf("DecodeSkillInput mismatch: %+v %v", sk, err)
	}
}

func TestArenaShiftAllShiftsEventsMotionBuffsShields(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(10_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "shift-1",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:       1,
		TankID:   10000001,
		Camp:     1,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
	})
	ar.AddActor(actor, 10_000)

	fired := false
	ar.Queue(11_000, func(*arena.Arena, int64) { fired = true })
	actor.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 468, Y: 612}, 24, 3, 0, 10_000)
	_, ok := actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30106, SourceID: 1, DurationMS: 1000, HasDuration: true}, 10_000)
	if !ok {
		t.Fatalf("expected buff apply success")
	}
	if err := actor.AddShield(ar, "sh", pycompat.DecimalFromInt(150), combatmath.ShieldAll, 1000, 10_000); err != nil {
		t.Fatalf("AddShield: %v", err)
	}

	// Pause/shift +5000ms.
	ar.ShiftAll(5_000)

	// Old timestamps (11_500ms) must NOT trigger queued callback or expire buff/shield.
	ar.Step(11_500)
	if fired {
		t.Fatalf("event fired prematurely before shifted timestamp")
	}
	if !actor.HasBuff(30106, 15_500) || actor.ActiveShieldCeil(15_500) != 150 {
		t.Fatalf("expected buff and shield still active at shifted 15500ms")
	}

	// At 16_000ms, queued event fires and buff expires cleanly.
	ar.Step(16_000)
	if !fired {
		t.Fatalf("expected shifted event to fire at 16000ms")
	}
	if actor.HasBuff(30106, 16_000) {
		t.Fatalf("expected buff to expire at 16000ms")
	}
}

func TestArena1v1CombatMovementAttackShieldDeathRespawn(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:    "combat-1",
		SceneID:    55,
		MapID:      101,
		Map:        bm,
		Catalog:    cat,
		Clock:      fc,
		KillTarget: 2,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, Name: "P1", TankID: 10000001, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 102, Name: "P2", TankID: 10000001, Camp: 2,
		Position: geometry.IntPoint{X: 540, Y: 612}, Stats: stats, RespawnDelayMS: 1000,
	})
	ar.AddActor(p1, 1_000)
	ar.AddActor(p2, 1_000)

	// Move p1 right by 24px via C501.
	pkts := ar.HandleInput(1, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 444, Y: 612, Direction: 3, SceneID: 55,
	}), 1_000)
	if len(pkts) == 0 {
		t.Fatalf("expected move scene packet")
	}
	// Advance 200ms -> p1 arrives at (468, 612).
	ar.Step(1_200)
	pos1 := p1.PositionAt(1_200)
	if math.Round(pos1.X) != 468 || math.Round(pos1.Y) != 612 {
		t.Fatalf("expected p1 at (468,612), got %+v", pos1)
	}

	// Give p2 a 50 shield, then shoot C510 from p1 toward p2 at 1_200ms.
	_ = p2.AddShield(ar, "shield-test", pycompat.DecimalFromInt(50), combatmath.ShieldAll, 5000, 1_200)
	firePkts := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: 55, SX: 468, SY: 612, DX: 540, DY: 612,
	}), 1_200)
	if len(firePkts) == 0 {
		t.Fatalf("expected fire packet from C510")
	}

	// Step forward in 20ms increments up to +1000ms until projectile hits p2.
	hpBefore := p2.HP.String()
	var sawCombatText bool
	for now := int64(1_220); now <= 2_200; now += 20 {
		for _, p := range ar.Step(now) {
			if p.MsgID == protocol.MsgSBattleCombatText {
				sawCombatText = true
			}
		}
	}
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected p2 to take damage from shot (before=%s, after=%s)", hpBefore, p2.HP.String())
	}
	if p2.ActiveShieldCeil(2_200) != 0 {
		t.Fatalf("expected shield to be broken by shot, remaining=%d", p2.ActiveShieldCeil(2_200))
	}
	if !sawCombatText {
		t.Fatalf("expected MsgSBattleCombatText (1605) on HP reduction")
	}

	// Snapshot check.
	snap := ar.Snapshot(2_200)
	if len(snap.Actors) != 2 || snap.Actors[0].ObjectID != 1 || snap.Actors[1].ObjectID != 2 {
		t.Fatalf("unexpected snapshot actors: %+v", snap)
	}

	// Deal lethal true damage and verify death + kill credit + respawn after 1000ms.
	out, err := p1.Damage(ar, p2, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, 2_220)
	if err != nil || !out.Killed {
		t.Fatalf("expected lethal hit, out=%+v err=%v", out, err)
	}
	if p2.Alive || p1.Kills != 1 || p2.Deaths != 1 {
		t.Fatalf("unexpected kill/death state: alive=%v kills=%d deaths=%d", p2.Alive, p1.Kills, p2.Deaths)
	}
	ar.Step(3_220)
	if !p2.Alive || p2.HP.Cmp(p2.MaxHP) != 0 {
		t.Fatalf("expected p2 to respawn full HP at 3220ms, alive=%v hp=%s", p2.Alive, p2.HP.String())
	}
}

type waterWallStub struct {
	arena.BaseBehavior
	rect geometry.Rect
	end  arena.Deadline
}

func (w *waterWallStub) WaterWallRects(nowMS int64) []geometry.Rect {
	if w.end.Active && w.end.AtMS > nowMS {
		return []geometry.Rect{w.rect}
	}
	return nil
}

type absorberStub struct {
	arena.BaseBehavior
	absorbed int
}

func (ab *absorberStub) AbsorbProjectile(_ *arena.Arena, _ *arena.TankActor, _ *arena.FlightProjectile, _, _ geometry.Point, _, _ int64) bool {
	ab.absorbed++
	return true
}

type stasisStub struct {
	arena.BaseBehavior
	until arena.Deadline
}

func (s *stasisStub) InStasis(nowMS int64) bool {
	return s.until.Active && s.until.AtMS > nowMS
}

func TestCapabilitiesAndRoboNPCRectCollision(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "cap-1", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: clock.NewFake(time.UnixMilli(0)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)

	// 1. Stasis blocks damage.
	stBeh := &stasisStub{}
	stBeh.until.Set(500)
	p1 := arena.NewTankActor(arena.TankActorConfig{ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats})
	p2 := arena.NewTankActor(arena.TankActorConfig{ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 540, Y: 612}, Stats: stats, Behavior: stBeh})
	ar.AddActor(p1, 0)
	ar.AddActor(p2, 0)
	out, err := p1.Damage(ar, p2, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, 100)
	if err != nil || out.Applied {
		t.Fatalf("expected stasis to prevent damage, got %+v err=%v", out, err)
	}

	// 2. Water wall blocks projectiles before reaching target.
	ww := &waterWallStub{rect: geometry.Rect{Left: 480, Top: 560, Right: 510, Bottom: 660}}
	ww.end.Set(5000)
	p3 := arena.NewTankActor(arena.TankActorConfig{ID: 3, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 300, Y: 300}, Stats: stats, Behavior: ww})
	ar.AddActor(p3, 100)
	stBeh.until.Clear()
	proj := p1.Shoot(ar, geometry.Point{X: 540, Y: 612}, arena.ShootOptions{Basic: true}, 600)
	if proj == nil {
		t.Fatalf("expected projectile")
	}
	for ts := int64(620); ts <= 1000; ts += 20 {
		ar.Step(ts)
	}
	if p2.HP.Cmp(p2.MaxHP) != 0 {
		t.Fatalf("expected water wall to block shot before hitting p2, p2.HP=%s", p2.HP.String())
	}

	// 3. ProjectileAbsorber intercepts projectile.
	ww.end.Clear()
	absBeh := &absorberStub{}
	p4 := arena.NewTankActor(arena.TankActorConfig{ID: 4, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 700, Y: 700}, Stats: stats, Behavior: absBeh})
	ar.AddActor(p4, 1000)
	p1.Shoot(ar, geometry.Point{X: 540, Y: 612}, arena.ShootOptions{Basic: true}, 1000)
	ar.Step(1020)
	if absBeh.absorbed != 1 || p2.HP.Cmp(p2.MaxHP) != 0 {
		t.Fatalf("expected absorber to intercept shot, absorbed=%d hp=%s", absBeh.absorbed, p2.HP.String())
	}

	// 4. RoboBehavior MapActorRect blocks bullet and triggers Removed on death.
	ar.RemoveActor(4)
	roboBeh := &arena.RoboBehavior{
		TemplateID: 9001,
		HasMapRect: true,
		MapRect:    geometry.Rect{Left: 480, Top: 590, Right: 510, Bottom: 634},
	}
	robo := arena.NewTankActor(arena.TankActorConfig{ID: 5, TankID: 10000019, Camp: 2, IsNPC: true, Position: geometry.IntPoint{X: 495, Y: 612}, Stats: stats, Behavior: roboBeh})
	ar.AddActor(robo, 1100)
	p1.Shoot(ar, geometry.Point{X: 540, Y: 612}, arena.ShootOptions{Basic: true}, 1100)
	for ts := int64(1120); ts <= 1400; ts += 20 {
		ar.Step(ts)
	}
	if robo.HP.Cmp(robo.MaxHP) >= 0 {
		t.Fatalf("expected Robo rect to take bullet hit")
	}
}

type panickingBehavior struct {
	arena.BaseBehavior
}

func (*panickingBehavior) Cast(*arena.Arena, *arena.TankActor, arena.CastRequest, int64) bool {
	panic("simulated tank script panic")
}

func TestTwentyConcurrentArenasRaceAndPanicIsolation(t *testing.T) {
	cat := loadTestCatalog(t)
	bmTemplate := loadMap101(t, cat)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	const numArenas = 20
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var panicCount atomic.Int32
	var healthyFinished atomic.Int32
	var wg sync.WaitGroup
	wg.Add(numArenas)

	for i := 0; i < numArenas; i++ {
		idx := i
		bm := geometry.NewBattleMap(bmTemplate.Data)
		var p1Beh arena.TankBehavior = &arena.BaseBehavior{}
		if idx == 0 {
			p1Beh = &panickingBehavior{}
		}
		ar, err := arena.NewArena(arena.ArenaConfig{
			MatchID:       "race-" + string(rune('a'+idx)),
			SceneID:       uint32(100 + idx),
			MapID:         101,
			Map:           bm,
			Catalog:       cat,
			Clock:         clock.NewReal(),
			TickInterval:  5 * time.Millisecond,
			KillTarget:    1,
			MaxDurationMS: 120,
			OnPanic: func(matchID string, recovered any, _ []byte) {
				panicCount.Add(1)
			},
			OnFinish: func(res arena.MatchResult) {
				if !res.Panicked {
					healthyFinished.Add(1)
				}
			},
		})
		if err != nil {
			t.Fatalf("NewArena %d: %v", idx, err)
		}
		p1 := arena.NewTankActor(arena.TankActorConfig{
			ID: 1, AcctID: uint32(1000 + idx), Camp: 1, TankID: 10000001,
			Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: p1Beh,
		})
		p2 := arena.NewTankActor(arena.TankActorConfig{
			ID: 2, AcctID: uint32(2000 + idx), Camp: 2, TankID: 10000001,
			Position: geometry.IntPoint{X: 540, Y: 612}, Stats: stats,
		})
		nowMS := ar.Clock.NowMillis()
		ar.AddActor(p1, nowMS)
		ar.AddActor(p2, nowMS)

		ar.Start(ctx)
		go func(id int, a *arena.Arena) {
			defer wg.Done()
			if id == 0 {
				a.SubmitInput(arena.InputCommand{
					ActorID: 1,
					MsgID:   protocol.MsgCBattleSkill,
					Payload: arena.EncodeSkillInput(arena.SkillInput{SceneID: a.SceneID, Slot: 1, DX: 500, DY: 612}),
				})
			} else {
				a.SubmitInput(arena.InputCommand{
					ActorID: 1,
					MsgID:   protocol.MsgCBattleMove,
					Payload: arena.EncodeMoveInput(arena.MoveInput{X: 444, Y: 612, Direction: 3, SceneID: a.SceneID}),
				})
				a.SubmitInput(arena.InputCommand{
					ActorID: 1,
					MsgID:   protocol.MsgCBattleAttack,
					Payload: arena.EncodeAttackInput(arena.AttackInput{SceneID: a.SceneID, SX: 444, SY: 612, DX: 540, DY: 612}),
				})
			}
			<-a.Done()
		}(idx, ar)
	}

	wg.Wait()
	if panicCount.Load() != 1 {
		t.Fatalf("expected exactly 1 isolated panic, got %d", panicCount.Load())
	}
	if healthyFinished.Load() != numArenas-1 {
		t.Fatalf("expected %d healthy arenas to finish, got %d", numArenas-1, healthyFinished.Load())
	}
}

func TestArenaDeadlineClampingAndTieDrawLogic(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(10_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "clamp-1",
		SceneID:       1,
		MapID:         101,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		MaxDurationMS: 1_000, // ends at 11_000ms
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats})
	p2 := arena.NewTankActor(arena.TankActorConfig{ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 540, Y: 612}, Stats: stats})
	ar.AddActor(p1, 10_000)
	ar.AddActor(p2, 10_000)

	eventPastDeadlineRan := false
	ar.Queue(11_050, func(*arena.Arena, int64) {
		eventPastDeadlineRan = true
	})

	// Advance clock beyond max duration to 11_200ms.
	ar.Step(11_200)

	if !ar.Finished() {
		t.Fatalf("expected arena to be finished at deadline")
	}
	if eventPastDeadlineRan {
		t.Fatalf("event scheduled past matchEndDeadline must not execute")
	}
	res, ok := ar.Result()
	if !ok {
		t.Fatalf("expected result")
	}
	if res.WinnerCamp != 0 {
		t.Fatalf("expected 0-0 kills to result in tie (winnerCamp=0), got %d", res.WinnerCamp)
	}
	if res.DurationMS != 1_000 {
		t.Fatalf("expected DurationMS capped at 1000ms, got %d", res.DurationMS)
	}
}

func TestArenaFinishFreezesActorsAndClearsPending(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(0))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "freeze-1",
		SceneID:       1,
		MapID:         101,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		MaxDurationMS: 5_000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats})
	ar.AddActor(actor, 0)

	// Set motion from 444 to 468 over 200ms (speed 120).
	actor.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 468, Y: 612}, 120, 3, 0, 0)
	fc.Set(time.UnixMilli(100))
	ar.Step(100)
	posAt100 := actor.PositionAt(100)

	// End match at 100ms.
	ar.ForceFinish(1, false)

	if !ar.Finished() {
		t.Fatalf("expected arena to be finished")
	}
	if actor.Motion != nil {
		t.Fatalf("expected actor.Motion to be nil after finishMatch")
	}
	// At 500ms, PositionAt must remain frozen at posAt100.
	posLater := actor.PositionAt(500)
	if posLater.X != posAt100.X || posLater.Y != posAt100.Y {
		t.Fatalf("expected actor position to remain frozen at finish time, got %+v vs %+v", posLater, posAt100)
	}
	// SubmitInput must reject when finished.
	if ar.SubmitInput(arena.InputCommand{ActorID: 1, MsgID: protocol.MsgCBattleMove}) {
		t.Fatalf("expected SubmitInput to return false when arena is finished")
	}
}

func TestDeadlineRegistryDeduplication(t *testing.T) {
	reg := arena.NewDeadlineRegistry()
	var d arena.Deadline
	d.Set(1000)

	// Register same pointer 3 times.
	reg.Register(&d, &d, &d)

	// Shift by 500ms -> should only shift once to 1500ms.
	reg.ShiftAll(500)
	if d.AtMS != 1500 {
		t.Fatalf("expected deadline shifted exactly once to 1500ms, got %d", d.AtMS)
	}
}
