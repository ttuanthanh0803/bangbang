package battle_test

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func loadCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func seedTestProfile(t *testing.T, ctx context.Context, q *sqlcdb.Queries, username string) sqlcdb.Profile {
	t.Helper()
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     username,
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	prof, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID: pid,
		Username:  username,
		CharUuid:  "uuid-" + username,
		Name:      username,
		Level:     1,
		Sex:       1,
		Avatar:    2801001,
		Gold:      100,
		Silver:    500,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	return prof
}

func TestCommitMatchResultIdempotentOnRealPostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	q := sqlcdb.New(pool)
	prof := seedTestProfile(t, ctx, q, "hero1")

	req := battle.CommitRequest{
		MatchID:    "solo-match-001",
		ProfileID:  prof.ProfileID,
		Mode:       "solo",
		MapID:      101,
		WinnerCamp: 1,
		Kills:      3,
		Deaths:     0,
		Assists:    1,
		Reward:     battle.MatchReward{Gold: 25, Silver: 150},
	}

	first, err := battle.CommitMatchResult(ctx, pool, req)
	if err != nil {
		t.Fatalf("first CommitMatchResult: %v", err)
	}
	if first.AlreadyCommitted || first.GoldAfter != 125 || first.SilverAfter != 650 {
		t.Fatalf("unexpected first commit outcome: %+v", first)
	}

	// Sequential duplicate must be idempotent.
	second, err := battle.CommitMatchResult(ctx, pool, req)
	if err != nil {
		t.Fatalf("second CommitMatchResult: %v", err)
	}
	if !second.AlreadyCommitted || second.GoldAfter != 125 || second.SilverAfter != 650 {
		t.Fatalf("expected AlreadyCommitted without double credit, got %+v", second)
	}

	// Concurrent duplicates for another match_id: exactly 1 commits, 4 see AlreadyCommitted.
	const workers = 5
	var committedCount atomic.Int32
	var dupCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	req2 := req
	req2.MatchID = "solo-match-002"
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			out, err := battle.CommitMatchResult(ctx, pool, req2)
			if err != nil {
				t.Errorf("concurrent CommitMatchResult: %v", err)
				return
			}
			if out.AlreadyCommitted {
				dupCount.Add(1)
			} else {
				committedCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if committedCount.Load() != 1 || dupCount.Load() != workers-1 {
		t.Fatalf("expected 1 fresh + %d duplicate commits, got fresh=%d dup=%d", workers-1, committedCount.Load(), dupCount.Load())
	}

	updated, err := q.GetProfileByID(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if updated.Gold != 150 || updated.Silver != 800 {
		t.Fatalf("expected Gold=150 Silver=800 after two distinct matches, got Gold=%d Silver=%d", updated.Gold, updated.Silver)
	}

	mc, err := q.GetMatchCommit(ctx, "solo-match-002")
	if err != nil {
		t.Fatalf("GetMatchCommit: %v", err)
	}
	if mc.Kills != 3 || mc.RewardGold != 25 || mc.RewardSilver != 150 {
		t.Fatalf("unexpected match_commit row: %+v", mc)
	}

	ledger, err := q.ListLedgerByProfile(ctx, sqlcdb.ListLedgerByProfileParams{
		ProfileID: prof.ProfileID,
		Limit:     20,
	})
	if err != nil {
		t.Fatalf("ListLedgerByProfile: %v", err)
	}
	if len(ledger) != 4 {
		t.Fatalf("expected exactly 4 ledger rows (2 matches * 2 currencies), got %d", len(ledger))
	}
}

type onePunchBehavior struct {
	arena.BaseBehavior
}

func (*onePunchBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot != 1 {
		return false
	}
	for _, other := range a.ActorsInOrder() {
		if other.Camp != self.Camp && other.Alive {
			_, _ = self.Damage(a, other, pycompat.DecimalFromInt(100000), arena.DamageOptions{
				School: combatmath.SchoolTrue,
			}, nowMS)
		}
	}
	return true
}

func TestManagerSoloMatchLifecycleEndToEnd(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalog(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	q := sqlcdb.New(pool)
	prof := seedTestProfile(t, ctx, q, "solohero")

	var mu sync.Mutex
	var receivedFrames int
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Pool:    pool,
		Clock:   clock.NewReal(),
		Sink: func(profileID int64, sceneID uint32, frames [][]byte) {
			mu.Lock()
			receivedFrames += len(frames)
			mu.Unlock()
		},
	})
	defer mgr.Close()

	handle, err := mgr.StartSoloMatch(ctx, battle.SoloMatchRequest{
		MatchID:        "e2e-solo-1",
		MapID:          101,
		ProfileID:      prof.ProfileID,
		PlayerName:     prof.Name,
		PlayerTankID:   10000001,
		PlayerLevel:    1,
		BotTankID:      10000001,
		BotLevel:       1,
		KillTarget:     1,
		MaxDurationMS:  5000,
		TickInterval:   5 * time.Millisecond,
		PlayerBehavior: &onePunchBehavior{},
	})
	if err != nil {
		t.Fatalf("StartSoloMatch: %v", err)
	}
	if mgr.ActiveCount() != 1 {
		t.Fatalf("expected 1 active match, got %d", mgr.ActiveCount())
	}

	ok := mgr.SubmitInput("e2e-solo-1", 1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: handle.SceneID,
		Slot:    1,
		DX:      780,
		DY:      804,
	}))
	if !ok {
		t.Fatalf("expected SubmitInput to enqueue skill packet")
	}

	<-handle.Done()

	out, err := handle.CommitResult()
	if err != nil {
		t.Fatalf("CommitResult error: %v", err)
	}
	if out.AlreadyCommitted || out.GoldAfter != 110 || out.SilverAfter != 620 {
		t.Fatalf("expected win reward +10G/+120S -> 110G/620S, got %+v", out)
	}
	mu.Lock()
	frames := receivedFrames
	mu.Unlock()
	if frames == 0 {
		t.Fatalf("expected encoded Sixcube frames emitted from solo match")
	}
	if mgr.ActiveCount() != 0 {
		t.Fatalf("expected 0 active matches after finish, got %d", mgr.ActiveCount())
	}
}
