package arena_test

import (
	"math/rand"
	"path/filepath"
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

func newMapObjArena(t *testing.T, mapID int, startMS int64) (*arena.Arena, *gamedata.Catalog) {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	bm, err := geometry.LoadBattleMap(cat, mapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", mapID, err)
	}
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-map-objects",
		SceneID: 1,
		MapID:   mapID,
		Map:     bm,
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(startMS)),
		RNG:     rand.New(rand.NewSource(42)),
		IsPK:    true,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return ar, cat
}

func TestMapObjectsInstallAndBombOnly(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, _ := newMapObjArena(t, 1, nowMS)
	arena.InstallMapObjectsWithBombGuard(ar, func(def geometry.MapNPC) bool {
		return def.Template == 2002
	}, nowMS)

	count := 0
	for _, act := range ar.ActorsInOrder() {
		if act.IsMapObject {
			count++
			if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok && mb.TemplateID == 2002 {
				if !mb.PvEBombOnly || !mb.DamageImmune(ar, act, nil, arena.DamageOptions{}, nowMS) {
					t.Fatalf("expected template 2002 with bombGuard to be PvEBombOnly & DamageImmune")
				}
			}
		}
	}
	if count == 0 {
		t.Fatalf("expected map objects installed on map 1")
	}
}

func TestMapObjectsPickupsAndShield30101(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, cat := newMapObjArena(t, 101, nowMS)
	p1 := spawnGuildTank(t, ar, cat, 1, 1, geometry.IntPoint{X: 444, Y: 612}, nowMS)
	enemy := spawnGuildTank(t, ar, cat, 2, 2, geometry.IntPoint{X: 500, Y: 612}, nowMS)

	st := arena.NewMapObjectsState()
	xpGranted := 0
	st.OnGrantXP = func(_ *arena.Arena, tank *arena.TankActor, amount int, _ geometry.IntPoint, _ int64) bool {
		xpGranted += amount
		return true
	}

	// 412 heal: skipped at full HP, consumed when damaged
	st.Drops.Set(1, arena.MapDropItem{ID: 1, Template: 412, Pos: geometry.IntPoint{X: 444, Y: 612}})
	arena.TickMapObjects(ar, st, nowMS)
	if !st.Drops.Has(1) {
		t.Fatalf("412 must not be consumed at full HP")
	}
	p1.HP = pycompat.MustDecimal("1000")
	arena.TickMapObjects(ar, st, nowMS)
	if st.Drops.Has(1) || p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("412 must heal and be consumed when damaged")
	}

	// 413 shield 30101 (3 hits)
	st.Drops.Set(2, arena.MapDropItem{ID: 2, Template: 413, Pos: geometry.IntPoint{X: 444, Y: 612}})
	arena.TickMapObjects(ar, st, nowMS)
	if !p1.HasBuff(30101, nowMS) || p1.MapShieldHits != 3 {
		t.Fatalf("413 must grant buff 30101 with 3 shield hits, got hits=%d", p1.MapShieldHits)
	}
	for i := 0; i < 3; i++ {
		_, _ = enemy.Damage(ar, p1, pycompat.DecimalFromInt(100), arena.DamageOptions{
			School: combatmath.SchoolPhysical,
			Basic:  true,
		}, nowMS+int64(i))
	}
	if p1.HasBuff(30101, nowMS+2) || p1.MapShieldHits != 0 {
		t.Fatalf("expected buff 30101 removed after 3 basic hits, hits=%d", p1.MapShieldHits)
	}

	// 105 ammo + 414 + 417 + 418 + 30110
	st.Drops.Set(3, arena.MapDropItem{ID: 3, Template: 105, Pos: geometry.IntPoint{X: 444, Y: 612}})
	st.Drops.Set(4, arena.MapDropItem{ID: 4, Template: 414, Pos: geometry.IntPoint{X: 444, Y: 612}})
	st.Drops.Set(5, arena.MapDropItem{ID: 5, Template: 417, Pos: geometry.IntPoint{X: 444, Y: 612}})
	st.Drops.Set(6, arena.MapDropItem{ID: 6, Template: 418, Pos: geometry.IntPoint{X: 444, Y: 612}})
	st.Drops.Set(7, arena.MapDropItem{ID: 7, Template: 30110, Pos: geometry.IntPoint{X: 444, Y: 612}})
	arena.TickMapObjects(ar, st, nowMS+10)

	if p1.MapAmmoTemplate != 105 || p1.MapAmmoRemaining != 15 || !p1.HasBuff(30103, nowMS+10) {
		t.Fatalf("105 ammo pickup mismatch: tpl=%d rem=%d", p1.MapAmmoTemplate, p1.MapAmmoRemaining)
	}
	for _, buffID := range []int{30102, 30108, 30109, 30105, 30106} {
		if !p1.HasBuff(buffID, nowMS+10) {
			t.Fatalf("expected buff %d from pickup", buffID)
		}
	}
	if xpGranted != 150 {
		t.Fatalf("expected 150 XP from 30110, got %d", xpGranted)
	}

	// Verify 105 triple-shot actually fires 3 projectiles even when ar.IsPK == false (e.g. PvE).
	p1.BasicSkillID = 101001
	p1.Shoot(ar, geometry.Point{X: 644, Y: 612}, arena.ShootOptions{
		SkillTemplate: 101001,
		Basic:         true,
	}, nowMS+20)
	if p1.MapAmmoRemaining != 14 {
		t.Fatalf("expected MapAmmoRemaining=14 after triple-shot in non-PK arena, got %d", p1.MapAmmoRemaining)
	}

	// 106 burst-shot grants 30104 and replaces 30103
	st.Drops.Set(8, arena.MapDropItem{ID: 8, Template: 106, Pos: geometry.IntPoint{X: 444, Y: 612}})
	arena.TickMapObjects(ar, st, nowMS+30)
	if p1.MapAmmoTemplate != 106 || p1.MapAmmoRemaining != 15 || !p1.HasBuff(30104, nowMS+30) || p1.HasBuff(30103, nowMS+30) {
		t.Fatalf("106 ammo pickup mismatch: tpl=%d rem=%d has30104=%v has30103=%v", p1.MapAmmoTemplate, p1.MapAmmoRemaining, p1.HasBuff(30104, nowMS+30), p1.HasBuff(30103, nowMS+30))
	}
}

func TestMapObjectsAirDropAndDeathHooks(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, cat := newMapObjArena(t, 1, nowMS)
	st := arena.NewMapObjectsState()
	st.RegisterDeadlines(ar.Deadlines)
	st.AirDropDueAt.Set(nowMS + 60000)

	ar.Deadlines.ShiftAll(5000)
	if st.AirDropDueAt.AtMS != nowMS+65000 {
		t.Fatalf("AirDropDueAt did not shift: got %d, want %d", st.AirDropDueAt.AtMS, nowMS+65000)
	}

	arena.AirDropTick(ar, st, nowMS+65000)
	if st.Drops.Len() != 1 {
		t.Fatalf("expected 1 air-drop spawned, got %d", st.Drops.Len())
	}
	pkts := ar.Step(nowMS + 65000)
	hasSpawn := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			hasSpawn = true
		}
	}
	if !hasSpawn {
		t.Fatalf("expected S1556 spawn packet for air-drop")
	}

	// Test HandleMapObjectDeath hooks (spider_nest + pve_ambush + object_destroyed)
	nestOpened := 0
	ambushed := false
	destroyed := false
	st.OnOpenNest = func(_ *arena.Arena, point int, _ int64) { nestOpened = point }
	st.OnPvEAmbush = func(_ *arena.Arena, _ int64) { ambushed = true }
	st.OnPvEObjectDestroyed = func(_ *arena.Arena, _ *arena.TankActor, _ int64) { destroyed = true }

	stats, _ := cat.TankStats(10000019, 1, 0)
	mb := arena.NewMapObjectBehavior(2001, geometry.Rect{Left: 400, Top: 600, Right: 440, Bottom: 640}, false)
	mb.SpiderNest = 7
	mb.PvEAmbush = true
	obj := arena.NewTankActor(arena.TankActorConfig{
		ID:          (3 << 26) | 99,
		TankID:      10000019,
		IsNPC:       true,
		IsMapObject: true,
		Position:    geometry.IntPoint{X: 420, Y: 620},
		Stats:       stats,
		Behavior:    mb,
	})
	arena.HandleMapObjectDeath(ar, st, obj, nil, nowMS+65000)
	if nestOpened != 7 || !ambushed || !destroyed {
		t.Fatalf("HandleMapObjectDeath hooks not called: nest=%d ambush=%v destroyed=%v", nestOpened, ambushed, destroyed)
	}
}

func TestTurretMap1BushVisibilityAndFlightExtension(t *testing.T) {
	nowMS := int64(1_000_000)
	ar, cat := newMapObjArena(t, 1, nowMS)

	// Find a bush cell on Map 1
	var bushPt geometry.IntPoint
	foundBush := false
	wCells := ar.Map.Data.Width / 24
	for k, bid := range ar.Map.Data.Bushes {
		if bid == 0 {
			continue
		}
		var idx int
		for i := 0; i < len(k); i++ {
			idx = idx*10 + int(k[i]-'0')
		}
		col := idx % wCells
		row := idx / wCells
		bushPt = geometry.IntPoint{X: col*24 + 12, Y: row*24 + 12}
		foundBush = true
		break
	}
	if !foundBush {
		t.Skip("map 1 has no bushes in test data")
	}

	// Place camp 2 enemy inside bush, camp 1 turret 150px away outside bush
	enemy := spawnGuildTank(t, ar, cat, 2, 2, bushPt, nowMS)
	turretPos := geometry.IntPoint{X: bushPt.X + 150, Y: bushPt.Y}
	tb := arena.NewTurretBehavior(1, 301, 1500, 600, pycompat.DecimalFromInt(200))
	tStats, _ := cat.TankStats(10000019, 1, 0)
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID:          (3 << 26) | 1,
		TankID:      10000019,
		Camp:        1,
		IsNPC:       true,
		IsMapObject: true,
		IsMapTurret: true,
		Position:    turretPos,
		Stats:       tStats,
		Behavior:    tb,
	})
	ar.AddActor(turret, nowMS)

	tb.Update(ar, turret, nowMS)
	if len(ar.ActiveProjectiles()) != 0 {
		t.Fatalf("Map 1 turret must not fire at target hidden in bush without ally scout in same bush")
	}

	// Place camp 1 scout in same bush -> turret can now acquire and fire
	_ = spawnGuildTank(t, ar, cat, 1, 1, bushPt, nowMS)
	tb.Update(ar, turret, nowMS)
	projs := ar.ActiveProjectiles()
	if len(projs) != 1 {
		t.Fatalf("expected turret to fire 1 homing missile once scout shares bush, got %d", len(projs))
	}
	proj := projs[0]

	// HandleFlight extends Finish when target is present (even with stealth 26)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510501, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, nowMS+20)
	if tb.HandleFlight(ar, turret, proj, nowMS+20) {
		t.Fatalf("turret missile must continue chasing target with stealth 26")
	}
	if proj.Finish.AtMS != nowMS+500 {
		t.Fatalf("expected HandleFlight to extend Finish to %d, got %d", nowMS+500, proj.Finish.AtMS)
	}

	// HandleFlight expires missile when target enters stasis
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: enemy.ID, DurationMS: 3000, HasDuration: true}, nowMS+40)
	if !tb.HandleFlight(ar, turret, proj, nowMS+40) {
		t.Fatalf("turret missile must expire when target enters stasis")
	}
}
