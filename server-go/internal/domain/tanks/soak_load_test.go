package tanks_test

import (
	"context"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
)

// TestSoakNoGoroutineLeak starts and finishes multiple 4v4 Arena goroutines under -race,
// verifying that every Arena terminates cleanly and runtime.NumGoroutine() returns to baseline.
func TestSoakNoGoroutineLeak(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bmTemplate, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}

	// Allow any background runtime goroutines to settle before capturing baseline.
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	const (
		rounds          = 4
		arenasPerRound  = 10
		ticksBeforeStop = 3
	)

	for r := 0; r < rounds; r++ {
		ctx, cancel := context.WithCancel(context.Background())
		arenas := make([]*arena.Arena, arenasPerRound)
		stops := make([]func(), arenasPerRound)

		for i := 0; i < arenasPerRound; i++ {
			ar, _, err := build4v4Arena(cat, bmTemplate, r*arenasPerRound+i)
			if err != nil {
				cancel()
				t.Fatalf("build4v4Arena: %v", err)
			}
			arenas[i] = ar
			stops[i] = ar.Start(ctx)
		}

		// Submit a few inputs to exercise the arena goroutine select loop.
		for i, ar := range arenas {
			ar.SubmitInput(arena.InputCommand{
				ActorID: 1,
				MsgID:   protocol.MsgCBattleMove,
				Payload: arena.EncodeMoveInput(arena.MoveInput{
					SceneID: ar.SceneID, X: 200, Y: 200, Direction: 2,
				}),
			})
			if i%2 == 0 {
				ar.ForceFinish(1, false)
			}
		}

		time.Sleep(time.Duration(ticksBeforeStop) * 20 * time.Millisecond)
		for i, stop := range stops {
			if i%2 != 0 {
				stop()
			}
		}

		for i, ar := range arenas {
			select {
			case <-ar.Done():
			case <-time.After(2 * time.Second):
				cancel()
				t.Fatalf("round %d arena %d did not finish within 2s", r, i)
			}
			if !ar.Finished() {
				cancel()
				t.Fatalf("round %d arena %d Finished() == false after Done()", r, i)
			}
			if _, ok := ar.Result(); !ok {
				cancel()
				t.Fatalf("round %d arena %d Result() missing after Done()", r, i)
			}
		}
		cancel()
	}

	// Wait briefly for goroutines to exit completely.
	deadline := time.Now().Add(1 * time.Second)
	var after int
	for time.Now().Before(deadline) {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= baseline+2 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("goroutine leak detected: baseline=%d after=%d (tolerance=+2)", baseline, after)
}

// TestLoad2000CCU4v4Profile verifies 250 concurrent 4v4 arenas (2,000 active actors)
// stay well under the <5ms p99 tick latency target.
func TestLoad2000CCU4v4Profile(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 2000 CCU 4v4 load profile in -short mode")
	}
	cat := loadCatalogForTanks(t)
	bmTemplate, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}

	const (
		numArenas = 250
		numTicks  = 50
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

	for i := 0; i < numArenas; i++ {
		idx := i
		ar := arenas[idx]
		fc := clocks[idx]
		go func() {
			defer wg.Done()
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
				if tick%5 == 0 {
					aid := 1 + (tick/5)%4
					if ac, ok := ar.Actor(aid); ok {
						pos := ac.PositionAt(nowMS)
						ar.HandleInput(aid, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
							SceneID: ar.SceneID, SX: int16(pos.X), SY: int16(pos.Y), DX: int16(pos.X) + 100, DY: int16(pos.Y),
						}), nowMS)
					}
				}
				samples[base+tick-1] = time.Since(t0)
			}
		}()
	}

	wg.Wait()

	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50 := samples[len(samples)*50/100]
	p95 := samples[len(samples)*95/100]
	p99 := samples[len(samples)*99/100]
	maxLat := samples[len(samples)-1]

	t.Logf("2000 CCU (250x4v4): p50=%s p95=%s p99=%s max=%s", p50, p95, p99, maxLat)
	if p99 >= 5*time.Millisecond {
		t.Fatalf("2000 CCU p99 tick latency %s exceeded 5ms target", p99)
	}
}
