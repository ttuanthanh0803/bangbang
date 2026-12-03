package tanks_test

import (
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
)

var benchTankPool = []int{
	10000001, 10000019, 10000048, 10000052, 10000054,
	10000055, 10000056, 10000079, 10000100, 10000110,
}

func build4v4Arena(cat *gamedata.Catalog, bmTemplate *geometry.BattleMap, idx int) (*arena.Arena, *clock.FakeClock, error) {
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       fmt.Sprintf("bench-%d", idx),
		SceneID:       uint32(1000 + idx),
		MapID:         101,
		Map:           geometry.NewBattleMap(bmTemplate.Data),
		Catalog:       cat,
		Clock:         fc,
		KillTarget:    30,
		MaxDurationMS: 300_000,
	})
	if err != nil {
		return nil, nil, err
	}
	for slot := 0; slot < 8; slot++ {
		camp := 1
		if slot >= 4 {
			camp = 2
		}
		tankID := benchTankPool[(idx+slot)%len(benchTankPool)]
		stats, err := cat.TankStats(tankID, 5, 0)
		if err != nil {
			return nil, nil, err
		}
		pos := bmTemplate.Spawn(camp, slot%4, false)
		actor := arena.NewTankActor(arena.TankActorConfig{
			ID:           slot + 1,
			AcctID:       uint32(10000 + idx*8 + slot),
			Name:         fmt.Sprintf("P%d", slot+1),
			TankID:       tankID,
			TankLevel:    5,
			TankStrength: 0,
			Camp:         camp,
			Human:        slot == 0,
			Position:     pos,
			Stats:        stats,
			Behavior:     tanks.NewBehavior(tankID, cat),
		})
		ar.AddActor(actor, 1_000_000)
	}
	return ar, fc, nil
}

// TestBenchmark250Arenas4v4 simulates 250 concurrent 4v4 arenas (2,000 active actors) across 100 ticks
// (2 seconds of 20ms combat with periodic moves, basics, and skills) and checks p99 per-tick latency.
func TestBenchmark250Arenas4v4(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 250-arena 4v4 load test in -short mode")
	}
	cat := loadCatalogForTanks(t)
	bmTemplate, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}

	const (
		numArenas = 250
		numTicks  = 100
		stepMS    = int64(20)
	)

	arenas := make([]*arena.Arena, numArenas)
	clocks := make([]*clock.FakeClock, numArenas)
	for i := 0; i < numArenas; i++ {
		ar, fc, err := build4v4Arena(cat, bmTemplate, i)
		if err != nil {
			t.Fatalf("build4v4Arena(%d): %v", i, err)
		}
		arenas[i] = ar
		clocks[i] = fc
	}

	samples := make([]time.Duration, numArenas*numTicks)
	var wg sync.WaitGroup
	wg.Add(numArenas)
	wallStart := time.Now()

	for i := 0; i < numArenas; i++ {
		idx := i
		ar := arenas[idx]
		fc := clocks[idx]
		go func() {
			defer wg.Done()
			// Stagger initial tick phase across the 20ms frame window just like real room start times.
			time.Sleep(time.Duration(idx%20) * time.Millisecond)
			ticker := time.NewTicker(time.Duration(stepMS) * time.Millisecond)
			defer ticker.Stop()

			base := idx * numTicks
			for tick := 1; tick <= numTicks; tick++ {
				<-ticker.C
				nowMS := int64(1_000_000) + int64(tick)*stepMS
				fc.Set(time.UnixMilli(nowMS))
				t0 := time.Now()
				ar.Step(nowMS)
				// Inject realistic combat inputs across ticks.
				switch tick % 10 {
				case 1:
					aid := 1 + (tick/10)%4
					if ac, ok := ar.Actor(aid); ok {
						pos := ac.PositionAt(nowMS)
						ar.HandleInput(aid, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
							SceneID: ar.SceneID, X: uint16(pos.X), Y: uint16(pos.Y), Direction: 3,
						}), nowMS)
					}
				case 3:
					aid := 1 + (tick/10)%4
					if ac, ok := ar.Actor(aid); ok {
						pos := ac.PositionAt(nowMS)
						ar.HandleInput(aid, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
							SceneID: ar.SceneID, SX: int16(pos.X), SY: int16(pos.Y), DX: int16(pos.X) + 120, DY: int16(pos.Y),
						}), nowMS)
					}
				case 5:
					aid := 5 + (tick/10)%4
					if ac, ok := ar.Actor(aid); ok {
						pos := ac.PositionAt(nowMS)
						ar.HandleInput(aid, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
							SceneID: ar.SceneID, TargetID: uint32(1 + (tick/10)%4), Slot: 1, DX: int16(pos.X) - 120, DY: int16(pos.Y),
						}), nowMS)
					}
				}
				samples[base+tick-1] = time.Since(t0)
			}
		}()
	}

	wg.Wait()
	wallElapsed := time.Since(wallStart)

	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50 := samples[len(samples)*50/100]
	p95 := samples[len(samples)*95/100]
	p99 := samples[len(samples)*99/100]
	maxLat := samples[len(samples)-1]
	var totalCPU time.Duration
	for _, s := range samples {
		totalCPU += s
	}

	t.Logf("250 arenas (4v4, 2,000 actors), %d ticks @ 20ms: wall=%s sumTickCPU=%s p50=%s p95=%s p99=%s max=%s",
		numTicks, wallElapsed, totalCPU, p50, p95, p99, maxLat)

	if p99 >= 5*time.Millisecond {
		t.Fatalf("250-arena 4v4 p99 tick latency %s exceeded 5ms target", p99)
	}
}

func Benchmark250Arenas4v4Tick(b *testing.B) {
	cat, err := gamedata.Load("../../../../data")
	if err != nil {
		b.Fatalf("gamedata.Load: %v", err)
	}
	bmTemplate, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		b.Fatalf("LoadBattleMap(101): %v", err)
	}
	const numArenas = 250
	arenas := make([]*arena.Arena, numArenas)
	for i := 0; i < numArenas; i++ {
		ar, _, err := build4v4Arena(cat, bmTemplate, i)
		if err != nil {
			b.Fatalf("build4v4Arena(%d): %v", i, err)
		}
		arenas[i] = ar
	}

	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		nowMS := int64(1_000_020) + int64(iter)*20
		var wg sync.WaitGroup
		wg.Add(numArenas)
		for i := 0; i < numArenas; i++ {
			ar := arenas[i]
			go func() {
				defer wg.Done()
				ar.Step(nowMS)
			}()
		}
		wg.Wait()
	}
}
