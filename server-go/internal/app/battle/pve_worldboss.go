package battle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/quest"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// AcquireProfileLock enforces ADR-0004's in-memory 1-match-per-profile lock.
func (m *Manager) AcquireProfileLock(profileID int64, matchID string) error {
	if profileID <= 0 {
		return errors.New("profile_id must be positive")
	}
	if matchID == "" {
		return errors.New("match_id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, active := m.profileActive[profileID]; active {
		return ErrAlreadyInMatch
	}
	m.profileActive[profileID] = matchID
	return nil
}

// ReleaseProfileLock releases the in-memory profile lock if held by matchID.
func (m *Manager) ReleaseProfileLock(profileID int64, matchID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.profileActive[profileID]; ok && (matchID == "" || cur == matchID) {
		delete(m.profileActive, profileID)
	}
}

func (m *Manager) cityUpdateFrame(profileID int64, prog modes.PvEProgress) []byte {
	var teamLevel int
	var teamOpen bool
	if m != nil && m.pool != nil && profileID > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, teamLevel, teamOpen, _ = economy.LoadProfileTeamPvEStatus(ctx, m.pool, m.catalog, m.clk, profileID)
		cancel()
	}
	id1304, b1304 := modes.CityUpdatePacketWithTeamPvE(prog, teamOpen, teamLevel)
	return protocol.EncodeFrame(id1304, b1304)
}

func (m *Manager) questSyncFrames(ctx context.Context, profileID int64) [][]byte {
	if m == nil || m.pool == nil || m.catalog == nil || profileID <= 0 {
		return nil
	}
	var out [][]byte
	if fr, err := quest.NotifyQuestChangedFrame(ctx, m.pool, m.catalog, m.clk, profileID); err == nil && len(fr) > 0 {
		out = append(out, fr)
	}
	if fr, err := quest.BuildNativeQuestListFrame(ctx, m.pool, m.catalog, m.clk, profileID); err == nil && len(fr) > 0 {
		out = append(out, fr)
	}
	return out
}

// PvEEntryRequest specifies parameters for entering a PvE match (ADR-0004 read-only check).
type PvEEntryRequest struct {
	MatchID        string
	ProfileID      int64
	RequestedMapID int
	StaminaCost    int
	EnforceUnlock  bool
}

// PvEEntrySession holds validated read-only entry metadata and the in-memory lock binding.
type PvEEntrySession struct {
	MatchID        string
	ProfileID      int64
	CanonicalMapID int
	Difficulty     int
	StaminaCost    int
	State          *modes.PvEState
}

// EnterPvEMatch performs ADR-0004 read-only stamina/unlock checks and acquires the 1-match/profile lock.
// No DB writes occur on entry; if the server crashes before settlement, stamina is 100% untouched.
func (m *Manager) EnterPvEMatch(ctx context.Context, req PvEEntryRequest) (*PvEEntrySession, error) {
	if m == nil || m.pool == nil {
		return nil, errors.New("battle manager with postgres pool is required")
	}
	canonical, diff, err := modes.ResolvePvERequest(req.RequestedMapID)
	if err != nil {
		return nil, err
	}
	cost := req.StaminaCost
	if cost < 0 {
		return nil, errors.New("stamina cost cannot be negative")
	}

	q := sqlcdb.New(m.pool)
	staminaRow, err := q.GetPvEStamina(ctx, req.ProfileID)
	st := modes.PvEStaminaState{Thew: 100, Tickets: 3}
	if err == nil {
		st = modes.PvEStaminaState{
			Thew:    int(staminaRow.Thew),
			ThewBuy: int(staminaRow.ThewBuy),
			ThewVIP: int(staminaRow.ThewVip),
			Tickets: int(staminaRow.Tickets),
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read pve stamina for profile %d: %w", req.ProfileID, err)
	}
	if err := modes.CheckPvEEntryStamina(st, cost); err != nil {
		return nil, err
	}

	if req.EnforceUnlock {
		prog, err := loadPvEProgress(ctx, q, req.ProfileID)
		if err != nil {
			return nil, err
		}
		if !modes.IsPvEMapUnlocked(prog, req.RequestedMapID) {
			return nil, fmt.Errorf("pve map %d is locked for profile %d", req.RequestedMapID, req.ProfileID)
		}
	}

	if err := m.AcquireProfileLock(req.ProfileID, req.MatchID); err != nil {
		return nil, err
	}
	return &PvEEntrySession{
		MatchID:        req.MatchID,
		ProfileID:      req.ProfileID,
		CanonicalMapID: canonical,
		Difficulty:     diff,
		StaminaCost:    cost,
		State:          modes.InstallPvE(canonical, m.clk.NowMillis()),
	}, nil
}

// PvESettleRequest specifies the outcome of a finished/left PvE match for atomic 1-tx settlement.
type PvESettleRequest struct {
	MatchID        string
	ProfileID      int64
	CanonicalMapID int
	Difficulty     int
	Won            bool
	Grade          int
	Kills          int
	Deaths         int
	StaminaCost    int
	Exp            int
	Reward         MatchReward
}

// PvESettleOutcome reports the atomic settlement result and post-commit balances.
type PvESettleOutcome struct {
	AlreadyCommitted bool
	ThewAfter        int
	TicketsAfter     int
	GoldAfter        int64
	SilverAfter      int64
	ClearsAfter      int
	Progress         modes.PvEProgress
	SyncFrames       [][]byte
	GoldenPoolFrame  []byte
}

// SettlePvEMatch atomically debits stamina, credits rewards + ledger, updates pve_progress,
// and delivers PvE reward items into inventory in a single Postgres transaction (idempotent by match_id),
// then releases the profile lock.
func (m *Manager) SettlePvEMatch(ctx context.Context, req PvESettleRequest) (PvESettleOutcome, error) {
	if m != nil {
		defer m.ReleaseProfileLock(req.ProfileID, req.MatchID)
	}
	if m == nil || m.pool == nil {
		return PvESettleOutcome{}, errors.New("battle manager with postgres pool is required")
	}
	nowMS := m.clk.NowMillis()
	return settlePvEMatchTx(ctx, m.pool, m.catalog, req, nowMS)
}

func settlePvEMatchTx(ctx context.Context, pool *pgxpool.Pool, cat *gamedata.Catalog, req PvESettleRequest, nowMS int64) (PvESettleOutcome, error) {
	if req.MatchID == "" || req.ProfileID <= 0 {
		return PvESettleOutcome{}, errors.New("match_id and positive profile_id are required")
	}
	if req.StaminaCost < 0 || req.Reward.Gold < 0 || req.Reward.Silver < 0 {
		return PvESettleOutcome{}, errors.New("negative stamina cost or reward is invalid")
	}

	var out PvESettleOutcome
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		winnerCamp := int16(2)
		if req.Won {
			winnerCamp = 1
		}
		_, err := q.InsertMatchCommitIfAbsent(txCtx, sqlcdb.InsertMatchCommitIfAbsentParams{
			MatchID:      req.MatchID,
			ProfileID:    req.ProfileID,
			Mode:         "pve",
			MapID:        int32(req.CanonicalMapID),
			WinnerCamp:   winnerCamp,
			Kills:        int32(req.Kills),
			Deaths:       int32(req.Deaths),
			Assists:      0,
			RewardGold:   req.Reward.Gold,
			RewardSilver: req.Reward.Silver,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				prof, getErr := q.GetProfileByID(txCtx, req.ProfileID)
				if getErr != nil {
					return fmt.Errorf("load profile on duplicate pve match %q: %w", req.MatchID, getErr)
				}
				st, stErr := q.GetPvEStamina(txCtx, req.ProfileID)
				if stErr != nil && !errors.Is(stErr, pgx.ErrNoRows) {
					return fmt.Errorf("load stamina on duplicate pve match %q: %w", req.MatchID, stErr)
				}
				out = PvESettleOutcome{
					AlreadyCommitted: true,
					ThewAfter:        int(st.Thew),
					TicketsAfter:     int(st.Tickets),
					GoldAfter:        prof.Gold,
					SilverAfter:      prof.Silver,
				}
				return nil
			}
			return fmt.Errorf("insert pve match_commit %q: %w", req.MatchID, err)
		}

		if _, err := q.EnsurePvEStamina(txCtx, sqlcdb.EnsurePvEStaminaParams{
			ProfileID: req.ProfileID,
			Thew:      100,
			Tickets:   3,
		}); err != nil {
			return fmt.Errorf("ensure pve_stamina: %w", err)
		}
		debited, err := q.DebitPvEStaminaAndTicket(txCtx, sqlcdb.DebitPvEStaminaAndTicketParams{
			ProfileID: req.ProfileID,
			Thew:      int32(req.StaminaCost),
			Tickets:   0,
		})
		if err != nil {
			return fmt.Errorf("debit pve stamina: %w", err)
		}

		if cat != nil {
			if pProf, pErr := q.GetProfileByID(txCtx, req.ProfileID); pErr == nil {
				if tier, hasVIP := vip.TierFor(pProf.VipExpiresAt, 0, pProf.VipPoints, nowMS/1000, cat.VIPTiers()); hasVIP {
					req.Reward.Silver = vip.ApplyPercentBonus(req.Reward.Silver, tier.AddCoin)
					req.Exp = int(vip.ApplyPercentBonus(int64(req.Exp), tier.AddExp))
				}
			}
		}
		updated, err := q.CreditProfileCurrencies(txCtx, sqlcdb.CreditProfileCurrenciesParams{
			ProfileID: req.ProfileID,
			Gold:      req.Reward.Gold,
			Silver:    req.Reward.Silver,
		})
		if err != nil {
			return fmt.Errorf("credit pve rewards: %w", err)
		}
		if err := recordRewardLedgers(txCtx, q, req.ProfileID, req.MatchID, "pve_reward", req.Reward, updated); err != nil {
			return err
		}
		var gpFrame []byte
		if gpProf, gpErr := q.GetProfileByID(txCtx, req.ProfileID); gpErr == nil {
			nextPool := vip.AddGoldenPool(gpProf.GoldenPool, req.Reward.Silver/2+20)
			if nextPool > gpProf.GoldenPool {
				if _, uErr := q.UpdateProfileGoldenPool(txCtx, sqlcdb.UpdateProfileGoldenPoolParams{
					ProfileID:  req.ProfileID,
					GoldenPool: nextPool,
				}); uErr == nil {
					gpFrame = protocol.EncodeCharAttrUint(protocol.CharAttrGoldenPool, uint32(nextPool))
				}
			}
		}

		prog, err := loadPvEProgressForUpdate(txCtx, q, req.ProfileID)
		if err != nil {
			return err
		}
		prog.LastRun = req.MatchID
		if req.Difficulty == 0 && req.Grade > 5 {
			req.Grade = 5
		}
		if req.Won {
			cur := prog.MapProgress(req.CanonicalMapID, req.Difficulty)
			cur.Clears++
			if req.Grade > cur.BestGrade {
				cur.BestGrade = req.Grade
			}
			if req.Difficulty != 0 {
				if prog.HardMaps == nil {
					prog.HardMaps = make(map[int]modes.PvEMapProgress)
				}
				prog.HardMaps[req.CanonicalMapID] = cur
			} else if req.CanonicalMapID == 201 {
				prog.Clears = cur.Clears
				prog.BestGrade = cur.BestGrade
				if !prog.SecondPetEarned {
					prog.SecondPetEarned = true
					prog.SecondPetPending = true
				}
			} else {
				if prog.Maps == nil {
					prog.Maps = make(map[int]modes.PvEMapProgress)
				}
				prog.Maps[req.CanonicalMapID] = cur
			}
			prog.PendingV3++
		}
		var syncFrames [][]byte
		if req.Won {
			var delivErr error
			syncFrames, delivErr = deliverPendingPvERewardsTx(txCtx, q, cat, req.ProfileID, &prog, nowMS)
			if delivErr != nil {
				return delivErr
			}
		}
		if req.Exp > 0 {
			prof, profErr := q.GetProfileByID(txCtx, req.ProfileID)
			if profErr != nil {
				return fmt.Errorf("load profile for exp: %w", profErr)
			}
			oldLevel := int(prof.Level)
			newLevel, newExp := applyProfileExp(cat, oldLevel, int(prof.Exp), req.Exp)
			if _, expErr := q.UpdateProfileLevelAndExp(txCtx, sqlcdb.UpdateProfileLevelAndExpParams{
				ProfileID: req.ProfileID,
				Level:     int16(newLevel),
				Exp:       int32(newExp),
			}); expErr != nil {
				return fmt.Errorf("update profile exp: %w", expErr)
			}
			syncFrames = append(syncFrames, protocol.EncodeNotifyCharExp(uint32(newExp), int32(req.Exp), 1))
			if newLevel > oldLevel {
				syncFrames = append(syncFrames, protocol.EncodeNotifyAddLevel(uint32(req.ProfileID), uint32(newLevel), 1))
			}
		}
		if err := savePvEProgress(txCtx, q, req.ProfileID, prog); err != nil {
			return err
		}

		out = PvESettleOutcome{
			ThewAfter:       int(debited.Thew),
			TicketsAfter:    int(debited.Tickets),
			GoldAfter:       updated.Gold,
			SilverAfter:     updated.Silver,
			ClearsAfter:     prog.MapProgress(req.CanonicalMapID, req.Difficulty).Clears,
			Progress:        prog,
			SyncFrames:      syncFrames,
			GoldenPoolFrame: gpFrame,
		}
		return nil
	})
	return out, err
}

func applyProfileExp(cat *gamedata.Catalog, curLevel, curExp, addExp int) (int, int) {
	if curLevel < 1 {
		curLevel = 1
	}
	if addExp <= 0 {
		return curLevel, curExp
	}
	exp := curExp + addExp
	if cat == nil {
		return curLevel, exp
	}
	for {
		row, err := cat.TableRow("CharLevelTemplate_table.xml", map[string]string{"nLevel": strconv.Itoa(curLevel)})
		if err != nil {
			break
		}
		need, err := strconv.Atoi(row["iNeedExp"])
		if err != nil || need <= 0 || exp < need {
			break
		}
		exp -= need
		curLevel++
	}
	return curLevel, exp
}

// WorldBossEntryRequest specifies parameters for entering a World Boss match.
type WorldBossEntryRequest struct {
	MatchID    string
	ProfileID  int64
	TicketCost int
	NowMS      int64
}

// WorldBossEntrySession holds the active round snapshot and in-memory lock binding.
type WorldBossEntrySession struct {
	MatchID    string
	ProfileID  int64
	Round      modes.WorldBossRound
	TicketCost int
	ArenaState *modes.WorldBossArenaState
}

// PollOrAdvanceWorldBossRound advances or opens the global World Boss round atomically in Postgres.
func PollOrAdvanceWorldBossRound(ctx context.Context, pool *pgxpool.Pool, nowMS int64) (modes.WorldBossRound, error) {
	if pool == nil {
		return modes.WorldBossRound{}, errors.New("postgres pool is required")
	}
	var round modes.WorldBossRound
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		row, err := q.GetLatestWorldBossRoundForUpdate(txCtx)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("load latest world boss round: %w", err)
			}
			created, insErr := q.InsertWorldBossRound(txCtx, sqlcdb.InsertWorldBossRoundParams{
				StartMs: nowMS,
				EndMs:   nowMS + modes.WorldBossDurationMS,
				Hp:      modes.WorldBossMaxHPThousandth,
			})
			if insErr != nil {
				return fmt.Errorf("insert initial world boss round: %w", insErr)
			}
			round = wbRoundFromDB(created)
			return nil
		}
		round = wbRoundFromDB(row)
		if modes.ShouldCloseWorldBossRound(round, nowMS) {
			closed := modes.CloseWorldBossRound(round, nowMS)
			updated, closeErr := q.CloseWorldBossRound(txCtx, sqlcdb.CloseWorldBossRoundParams{
				ID:       round.ID,
				ClosedMs: pgtype.Int8{Int64: *closed.ClosedMS, Valid: true},
				NextMs:   pgtype.Int8{Int64: *closed.NextMS, Valid: true},
			})
			if closeErr != nil {
				return fmt.Errorf("close world boss round %d: %w", round.ID, closeErr)
			}
			round = wbRoundFromDB(updated)
		}
		if modes.ShouldStartNextWorldBossRound(&round, nowMS) {
			created, insErr := q.InsertWorldBossRound(txCtx, sqlcdb.InsertWorldBossRoundParams{
				StartMs: nowMS,
				EndMs:   nowMS + modes.WorldBossDurationMS,
				Hp:      modes.WorldBossMaxHPThousandth,
			})
			if insErr != nil {
				return fmt.Errorf("insert next world boss round: %w", insErr)
			}
			round = wbRoundFromDB(created)
		}
		return nil
	})
	return round, err
}

// EnterWorldBossMatch performs ADR-0004 read-only ticket check, ensures an active round,
// and acquires the 1-match/profile lock without debiting Postgres.
func (m *Manager) EnterWorldBossMatch(ctx context.Context, req WorldBossEntryRequest) (*WorldBossEntrySession, error) {
	if m == nil || m.pool == nil {
		return nil, errors.New("battle manager with postgres pool is required")
	}
	if req.TicketCost < 0 {
		return nil, errors.New("ticket cost cannot be negative")
	}
	nowMS := req.NowMS
	if nowMS <= 0 {
		nowMS = m.clk.NowMillis()
	}

	q := sqlcdb.New(m.pool)
	tickets := 3
	stRow, err := q.GetPvEStamina(ctx, req.ProfileID)
	if err == nil {
		tickets = int(stRow.Tickets)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read tickets for profile %d: %w", req.ProfileID, err)
	}
	if tickets < req.TicketCost {
		return nil, fmt.Errorf("insufficient world boss tickets: have %d, need %d", tickets, req.TicketCost)
	}

	round, err := PollOrAdvanceWorldBossRound(ctx, m.pool, nowMS)
	if err != nil {
		return nil, err
	}
	if !round.IsActive() {
		return nil, errors.New("world boss round is in intermission")
	}

	if err := m.AcquireProfileLock(req.ProfileID, req.MatchID); err != nil {
		return nil, err
	}
	remaining := round.EndMS - nowMS
	if remaining < 0 {
		remaining = 0
	}
	return &WorldBossEntrySession{
		MatchID:    req.MatchID,
		ProfileID:  req.ProfileID,
		Round:      round,
		TicketCost: req.TicketCost,
		ArenaState: modes.InstallWorldBossArena(round.ID, remaining, nowMS),
	}, nil
}

// WorldBossSettleRequest specifies the outcome of a World Boss run for atomic 1-tx settlement.
type WorldBossSettleRequest struct {
	MatchID           string
	RoundID           int64
	ProfileID         int64
	UUID              string
	Name              string
	DamageThousandths int64
	TicketCost        int
	NowMS             int64
	Reward            MatchReward
}

// WorldBossSettleOutcome reports the atomic World Boss settlement result.
type WorldBossSettleOutcome struct {
	AlreadyCommitted bool
	RoundHP          int64
	RoundClosed      bool
	TicketsAfter     int
	GoldAfter        int64
	SilverAfter      int64
	TotalDamage      int64
	IsKiller         bool
}

// SettleWorldBossMatch atomically debits ticket, applies boss HP damage, records contribution,
// and credits rewards + ledger in one Postgres transaction, then releases the profile lock.
func (m *Manager) SettleWorldBossMatch(ctx context.Context, req WorldBossSettleRequest) (WorldBossSettleOutcome, error) {
	if m != nil {
		defer m.ReleaseProfileLock(req.ProfileID, req.MatchID)
	}
	if m == nil || m.pool == nil {
		return WorldBossSettleOutcome{}, errors.New("battle manager with postgres pool is required")
	}
	return settleWorldBossMatchTx(ctx, m.pool, req)
}

func settleWorldBossMatchTx(ctx context.Context, pool *pgxpool.Pool, req WorldBossSettleRequest) (WorldBossSettleOutcome, error) {
	if req.MatchID == "" || req.ProfileID <= 0 || req.RoundID <= 0 {
		return WorldBossSettleOutcome{}, errors.New("match_id, round_id, and positive profile_id are required")
	}
	if req.DamageThousandths < 0 || req.TicketCost < 0 || req.Reward.Gold < 0 || req.Reward.Silver < 0 {
		return WorldBossSettleOutcome{}, errors.New("negative damage, ticket cost, or reward is invalid")
	}

	var out WorldBossSettleOutcome
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		_, err := q.InsertMatchCommitIfAbsent(txCtx, sqlcdb.InsertMatchCommitIfAbsentParams{
			MatchID:      req.MatchID,
			ProfileID:    req.ProfileID,
			Mode:         "world_boss",
			MapID:        modes.WorldBossMapID,
			WinnerCamp:   1,
			Kills:        0,
			Deaths:       0,
			Assists:      0,
			RewardGold:   req.Reward.Gold,
			RewardSilver: req.Reward.Silver,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				prof, getErr := q.GetProfileByID(txCtx, req.ProfileID)
				if getErr != nil {
					return fmt.Errorf("load profile on duplicate wb match %q: %w", req.MatchID, getErr)
				}
				out = WorldBossSettleOutcome{
					AlreadyCommitted: true,
					GoldAfter:        prof.Gold,
					SilverAfter:      prof.Silver,
				}
				return nil
			}
			return fmt.Errorf("insert wb match_commit %q: %w", req.MatchID, err)
		}

		if _, err := q.EnsurePvEStamina(txCtx, sqlcdb.EnsurePvEStaminaParams{
			ProfileID: req.ProfileID,
			Thew:      100,
			Tickets:   3,
		}); err != nil {
			return fmt.Errorf("ensure pve_stamina for wb: %w", err)
		}
		debited, err := q.DebitPvEStaminaAndTicket(txCtx, sqlcdb.DebitPvEStaminaAndTicketParams{
			ProfileID: req.ProfileID,
			Thew:      0,
			Tickets:   int32(req.TicketCost),
		})
		if err != nil {
			return fmt.Errorf("debit wb ticket: %w", err)
		}

		roundRow, err := q.GetWorldBossRoundByIDForUpdate(txCtx, req.RoundID)
		if err != nil {
			return fmt.Errorf("lock world boss round %d: %w", req.RoundID, err)
		}
		round := wbRoundFromDB(roundRow)
		if req.NowMS > 0 && modes.ShouldCloseWorldBossRound(round, req.NowMS) {
			closed := modes.CloseWorldBossRound(round, req.NowMS)
			closedRow, closeErr := q.CloseWorldBossRound(txCtx, sqlcdb.CloseWorldBossRoundParams{
				ID:       round.ID,
				ClosedMs: pgtype.Int8{Int64: *closed.ClosedMS, Valid: true},
				NextMs:   pgtype.Int8{Int64: *closed.NextMS, Valid: true},
			})
			if closeErr != nil {
				return fmt.Errorf("close expired world boss round %d: %w", round.ID, closeErr)
			}
			round = wbRoundFromDB(closedRow)
		}
		appliedDmg := int64(0)
		isKiller := false
		if round.IsActive() && req.DamageThousandths > 0 && round.HP > 0 {
			appliedDmg = req.DamageThousandths
			if appliedDmg >= round.HP {
				appliedDmg = round.HP
				isKiller = true
			}
			newHP := round.HP - appliedDmg
			updatedRound, hpErr := q.UpdateWorldBossRoundHP(txCtx, sqlcdb.UpdateWorldBossRoundHPParams{
				ID: round.ID,
				Hp: newHP,
			})
			if hpErr != nil {
				return fmt.Errorf("update world boss round %d hp: %w", round.ID, hpErr)
			}
			round = wbRoundFromDB(updatedRound)
		}
		if modes.ShouldCloseWorldBossRound(round, req.NowMS) {
			closed := modes.CloseWorldBossRound(round, req.NowMS)
			closedRow, closeErr := q.CloseWorldBossRound(txCtx, sqlcdb.CloseWorldBossRoundParams{
				ID:       round.ID,
				ClosedMs: pgtype.Int8{Int64: *closed.ClosedMS, Valid: true},
				NextMs:   pgtype.Int8{Int64: *closed.NextMS, Valid: true},
			})
			if closeErr != nil {
				return fmt.Errorf("close world boss round %d: %w", round.ID, closeErr)
			}
			round = wbRoundFromDB(closedRow)
		}

		var totalDamage int64
		if appliedDmg > 0 {
			contrib, err := q.UpsertWorldBossContribution(txCtx, sqlcdb.UpsertWorldBossContributionParams{
				RoundID:    round.ID,
				ProfileID:  req.ProfileID,
				Uuid:       req.UUID,
				Name:       req.Name,
				Damage:     appliedDmg,
				AttainedMs: req.NowMS,
			})
			if err != nil {
				return fmt.Errorf("upsert world boss contribution: %w", err)
			}
			totalDamage = contrib.Damage
		}

		updated, err := q.CreditProfileCurrencies(txCtx, sqlcdb.CreditProfileCurrenciesParams{
			ProfileID: req.ProfileID,
			Gold:      req.Reward.Gold,
			Silver:    req.Reward.Silver,
		})
		if err != nil {
			return fmt.Errorf("credit wb rewards: %w", err)
		}
		if err := recordRewardLedgers(txCtx, q, req.ProfileID, req.MatchID, "world_boss_reward", req.Reward, updated); err != nil {
			return err
		}
		if gpProf, gpErr := q.GetProfileByID(txCtx, req.ProfileID); gpErr == nil {
			nextPool := vip.AddGoldenPool(gpProf.GoldenPool, req.Reward.Silver/2+20)
			if nextPool > gpProf.GoldenPool {
				_, _ = q.UpdateProfileGoldenPool(txCtx, sqlcdb.UpdateProfileGoldenPoolParams{
					ProfileID:  req.ProfileID,
					GoldenPool: nextPool,
				})
			}
		}

		out = WorldBossSettleOutcome{
			RoundHP:      round.HP,
			RoundClosed:  !round.IsActive(),
			TicketsAfter: int(debited.Tickets),
			GoldAfter:    updated.Gold,
			SilverAfter:  updated.Silver,
			TotalDamage:  totalDamage,
			IsKiller:     isKiller,
		}
		return nil
	})
	return out, err
}

func recordRewardLedgers(
	ctx context.Context,
	q *sqlcdb.Queries,
	profileID int64,
	matchID string,
	reason string,
	reward MatchReward,
	updated sqlcdb.CreditProfileCurrenciesRow,
) error {
	if reward.Gold > 0 {
		if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    profileID,
			Currency:     "gold",
			Delta:        reward.Gold,
			BalanceAfter: updated.Gold,
			Reason:       reason,
			RefID:        "match:" + matchID + ":gold",
		}); err != nil {
			return fmt.Errorf("insert gold ledger for %q: %w", matchID, err)
		}
	}
	if reward.Silver > 0 {
		if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    profileID,
			Currency:     "silver",
			Delta:        reward.Silver,
			BalanceAfter: updated.Silver,
			Reason:       reason,
			RefID:        "match:" + matchID + ":silver",
		}); err != nil {
			return fmt.Errorf("insert silver ledger for %q: %w", matchID, err)
		}
	}
	return nil
}

func wbRoundFromDB(r sqlcdb.WorldBossRound) modes.WorldBossRound {
	out := modes.WorldBossRound{
		ID:       r.ID,
		StartMS:  r.StartMs,
		EndMS:    r.EndMs,
		HP:       r.Hp,
		Revision: r.Revision,
	}
	if r.ClosedMs.Valid {
		v := r.ClosedMs.Int64
		out.ClosedMS = &v
	}
	if r.NextMs.Valid {
		v := r.NextMs.Int64
		out.NextMS = &v
	}
	return out
}

func loadPvEProgress(ctx context.Context, q *sqlcdb.Queries, profileID int64) (modes.PvEProgress, error) {
	return decodePvEProgressRow(q.GetPvEProgress(ctx, profileID))
}

func loadPvEProgressForUpdate(ctx context.Context, q *sqlcdb.Queries, profileID int64) (modes.PvEProgress, error) {
	return decodePvEProgressRow(q.GetPvEProgressForUpdate(ctx, profileID))
}

func decodePvEProgressRow(row sqlcdb.PveProgress, err error) (modes.PvEProgress, error) {
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return modes.PvEProgress{
				Maps:     make(map[int]modes.PvEMapProgress),
				HardMaps: make(map[int]modes.PvEMapProgress),
			}, nil
		}
		return modes.PvEProgress{}, fmt.Errorf("get pve_progress: %w", err)
	}
	prog := modes.PvEProgress{
		Clears:           int(row.Clears),
		BestGrade:        int(row.BestGrade),
		SecondPetEarned:  row.SecondPetEarned,
		SecondPetPending: row.SecondPetPending,
		PendingV3:        int(row.PendingV3),
		LastRun:          row.LastRun,
		Maps:             decodeMapProgressJSON(row.MapsJson),
		HardMaps:         decodeMapProgressJSON(row.HardMapsJson),
	}
	return prog, nil
}

func savePvEProgress(ctx context.Context, q *sqlcdb.Queries, profileID int64, prog modes.PvEProgress) error {
	mapsRaw, err := encodeMapProgressJSON(prog.Maps)
	if err != nil {
		return err
	}
	hardRaw, err := encodeMapProgressJSON(prog.HardMaps)
	if err != nil {
		return err
	}
	_, err = q.UpsertPvEProgress(ctx, sqlcdb.UpsertPvEProgressParams{
		ProfileID:        profileID,
		Clears:           int32(prog.Clears),
		BestGrade:        int16(prog.BestGrade),
		SecondPetEarned:  prog.SecondPetEarned,
		SecondPetPending: prog.SecondPetPending,
		PendingV3:        int32(prog.PendingV3),
		MapsJson:         mapsRaw,
		HardMapsJson:     hardRaw,
		LastRun:          prog.LastRun,
	})
	return err
}

func decodeMapProgressJSON(raw []byte) map[int]modes.PvEMapProgress {
	out := make(map[int]modes.PvEMapProgress)
	if len(raw) == 0 {
		return out
	}
	var strMap map[string]modes.PvEMapProgress
	if err := json.Unmarshal(raw, &strMap); err != nil {
		return out
	}
	for k, v := range strMap {
		if id, err := strconv.Atoi(k); err == nil {
			out[id] = v
		}
	}
	return out
}

func encodeMapProgressJSON(m map[int]modes.PvEMapProgress) ([]byte, error) {
	strMap := make(map[string]modes.PvEMapProgress, len(m))
	for k, v := range m {
		strMap[strconv.Itoa(k)] = v
	}
	return json.Marshal(strMap)
}

// WorldBossMatchRequest specifies parameters for launching a live World Boss Arena match.
type WorldBossMatchRequest struct {
	MatchID        string
	SceneID        uint32
	ProfileID      int64
	UUID           string
	PlayerName     string
	PlayerTankID   int
	PlayerLevel    int
	PlayerStrength int
	PlayerTankExt  int
	TicketCost     int
	TickInterval   time.Duration
	PlayerBehavior arena.TankBehavior
	PlayerLoadout  *arena.LoadoutInfo
	PlayerGuild    *arena.GuildBuild
	PlayerBooster  *economy.BoosterAttrs
	SkipDBCommit   bool
}

// StartWorldBossMatch enters a World Boss match, builds a live Map 40002 Arena with WorldBossNpc,
// wires damage/drop/spawn/beam hooks, and settles atomically on finish.
func (m *Manager) StartWorldBossMatch(ctx context.Context, req WorldBossMatchRequest) (*SoloMatchHandle, *WorldBossEntrySession, error) {
	if m == nil || m.catalog == nil {
		return nil, nil, errors.New("battle manager with catalog is required")
	}
	if req.MatchID == "" {
		return nil, nil, errors.New("match_id is required")
	}
	if req.ProfileID <= 0 {
		return nil, nil, errors.New("profile_id must be positive")
	}

	nowMS := m.clk.NowMillis()
	var entry *WorldBossEntrySession
	if m.pool != nil {
		var err error
		entry, err = m.EnterWorldBossMatch(ctx, WorldBossEntryRequest{
			MatchID:    req.MatchID,
			ProfileID:  req.ProfileID,
			TicketCost: req.TicketCost,
			NowMS:      nowMS,
		})
		if err != nil {
			return nil, nil, err
		}
	} else {
		if err := m.AcquireProfileLock(req.ProfileID, req.MatchID); err != nil {
			return nil, nil, err
		}
		round := modes.NewWorldBossRound(1, nowMS)
		entry = &WorldBossEntrySession{
			MatchID:    req.MatchID,
			ProfileID:  req.ProfileID,
			Round:      round,
			TicketCost: req.TicketCost,
			ArenaState: modes.InstallWorldBossArena(round.ID, modes.WorldBossDurationMS, nowMS),
		}
	}

	bmap, err := geometry.LoadBattleMap(m.catalog, modes.WorldBossMapID)
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("load world boss map 40002: %w", err)
	}
	tankID := req.PlayerTankID
	if tankID == 0 {
		tankID = 10000001
	}
	lvl := req.PlayerLevel
	if lvl <= 0 {
		lvl = 1
	}
	playerStats, err := m.catalog.TankStats(tankID, lvl, req.PlayerStrength)
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("load player tank stats %d: %w", tankID, err)
	}
	playerStats, _ = m.applyActiveBoosterStats(ctx, req.ProfileID, playerStats, req.PlayerBooster)
	sceneID := req.SceneID
	if sceneID == 0 {
		sceneID = m.nextScene.Add(1)
	}

	handle := &SoloMatchHandle{
		MatchID:    req.MatchID,
		SceneID:    sceneID,
		ProfileID:  req.ProfileID,
		commitDone: make(chan struct{}),
	}
	managed := &managedMatch{
		handle:  handle,
		mapID:   modes.WorldBossMapID,
		actorID: 1,
		skinFighters: map[int]arena.SkinFighter{
			1: {TankID: tankID, TankExt: req.PlayerTankExt},
		},
		connected: true,
	}

	var player *arena.TankActor
	var ar *arena.Arena
	ar, err = arena.NewArena(arena.ArenaConfig{
		MatchID:       req.MatchID,
		SceneID:       sceneID,
		Mode:          "world_boss",
		MapID:         modes.WorldBossMapID,
		Map:           bmap,
		Catalog:       m.catalog,
		Clock:         m.clk,
		KillTarget:    999999,
		MaxDurationMS: entry.ArenaState.End.AtMS - nowMS,
		TickInterval:  req.TickInterval,
		OnPanic: func(matchID string, recovered any, stack []byte) {
			slog.Error("world boss arena panicked",
				slog.String("match_id", matchID),
				slog.Any("error", recovered),
				slog.String("stack", string(stack)),
			)
		},
		OnPackets: func(sid uint32, pkts []arena.Packet) {
			if m.sink != nil && len(pkts) > 0 {
				m.mu.RLock()
				connected := managed.connected && !managed.left
				m.mu.RUnlock()
				if connected {
					pkts = arena.ForViewer(pkts, player)
					pkts = arena.PresentPackets(pkts, managed.skinFighters, ar, player)
					if len(pkts) > 0 {
						m.sink(req.ProfileID, sid, EncodePackets(pkts))
					}
				}
			}
		},
		OnFinish: func(res arena.MatchResult) {
			defer close(handle.commitDone)
			if !req.SkipDBCommit && m.pool != nil {
				_, _ = m.SettleWorldBossMatch(context.Background(), WorldBossSettleRequest{
					MatchID:           req.MatchID,
					RoundID:           entry.Round.ID,
					ProfileID:         req.ProfileID,
					UUID:              req.UUID,
					Name:              req.PlayerName,
					DamageThousandths: entry.ArenaState.Damage,
					TicketCost:        req.TicketCost,
					NowMS:             m.clk.NowMillis(),
				})
			} else {
				m.ReleaseProfileLock(req.ProfileID, req.MatchID)
			}
			m.mu.Lock()
			delete(m.matches, req.MatchID)
			m.mu.Unlock()
		},
	})
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("create world boss arena: %w", err)
	}

	playerPos := geometry.IntPoint{X: 636, Y: 756}
	if pts := bmap.Data.Spawns[1]; len(pts) > 0 {
		playerPos = pts[0]
	}
	beh := req.PlayerBehavior
	if beh == nil {
		beh = tanks.NewBehavior(tankID, m.catalog)
	}
	player = arena.NewTankActor(arena.TankActorConfig{
		ID:             1,
		AcctID:         uint32(req.ProfileID),
		Name:           req.PlayerName,
		TankID:         tankID,
		TankLevel:      lvl,
		TankStrength:   req.PlayerStrength,
		Camp:           1,
		Human:          true,
		Position:       playerPos,
		RespawnDelayMS: m.vipRespawnDelayMS(ctx, req.ProfileID, 5000),
		Stats:          playerStats,
		Behavior:       beh,
		Loadout:        req.PlayerLoadout,
		Guild:          req.PlayerGuild,
	})
	ar.AddActor(player, nowMS)
	arena.InstallMapObjects(ar, nowMS)

	wbMapData := modes.ParseWorldBossMapData(m.catalog)
	modes.AttachWorldBossArena(ar, entry.ArenaState, wbMapData, player, entry.Round.HP, nowMS)
	pk := modes.NewPKState(ar, nowMS)
	managed.pk = pk

	m.mu.Lock()
	m.matches[req.MatchID] = managed
	m.mu.Unlock()

	handle.Arena = ar
	handle.stop = ar.Start(ctx)
	return handle, entry, nil
}

// PvEMatchRequest configures a live solo PvE Arena match.
type PvEMatchRequest struct {
	MatchID         string
	SceneID         uint32
	ProfileID       int64
	UUID            string
	PlayerName      string
	RequestedMapID  int
	PlayerTankID    int
	PlayerTankExt   int
	PlayerLevel     int
	PlayerStrength  int
	PlayerBehavior  arena.TankBehavior
	PlayerLoadout   *arena.LoadoutInfo
	PlayerGuild     *arena.GuildBuild
	PlayerBooster   *economy.BoosterAttrs
	TickInterval    time.Duration
	SkipDBCommit    bool
	SkipUnlockCheck bool
}

func (m *Manager) applyActiveBoosterStats(ctx context.Context, profileID int64, stats gamedata.Row, override *economy.BoosterAttrs) (gamedata.Row, economy.BoosterAttrs) {
	if stats == nil {
		return nil, economy.BoosterAttrs{}
	}
	var attrs economy.BoosterAttrs
	if override != nil {
		attrs = *override
	} else if m != nil && m.pool != nil {
		brief, err := economy.GetActiveBoosterBrief(ctx, sqlcdb.New(m.pool), m.catalog, profileID)
		if err != nil || brief.TemplateID == 0 {
			return stats, economy.BoosterAttrs{}
		}
		attrs = brief.Attrs
	} else {
		return stats, economy.BoosterAttrs{}
	}
	if attrs.HP == 0 && attrs.Attack == 0 && attrs.Armor == 0 && attrs.Penetration == 0 {
		return stats, attrs
	}
	return economy.ApplyBoosterFlatRow(nil, stats.Clone(), attrs), attrs
}

func buildPvEScoringProfile(cat *gamedata.Catalog, canonical, diff, requestedMapID, helperPower int) modes.PvEScoringProfile {
	recPower := 489
	if prof, err := modes.ProfileForRoom(cat, canonical, diff, requestedMapID, nil); err == nil && prof != nil && prof.RecommendedPower > 0 {
		recPower = prof.RecommendedPower
	}
	targetSec := 360
	if cat != nil {
		reqID := requestedMapID
		if reqID <= 0 {
			reqID = canonical
		}
		if row, err := cat.TableRow("MapTemplate_table.xml", map[string]string{"nMapId": strconv.Itoa(reqID)}); err == nil {
			if passTime, convErr := strconv.Atoi(row["nPassTime"]); convErr == nil && passTime > 0 {
				targetSec = passTime
				if targetSec < 180 {
					targetSec = 180
				} else if targetSec > 360 {
					targetSec = 360
				}
			}
		}
	}
	return modes.PvEScoringProfile{
		MapID:            canonical,
		RequestedMapID:   requestedMapID,
		Difficulty:       diff,
		HelperPower:      helperPower,
		RecommendedPower: recPower,
		TargetSeconds:    targetSec,
	}
}

// StartPvEMatch creates, starts, and registers a live solo PvE Arena match (Chapters 1-9),
// wires full PvE chapter mechanics and grading hooks, and settles atomically on finish.
func (m *Manager) StartPvEMatch(ctx context.Context, req PvEMatchRequest) (*SoloMatchHandle, *PvEEntrySession, error) {
	if m == nil || m.catalog == nil {
		return nil, nil, errors.New("battle manager with catalog is required")
	}
	if req.MatchID == "" {
		return nil, nil, errors.New("match_id is required")
	}
	if req.ProfileID <= 0 {
		return nil, nil, errors.New("profile_id must be positive")
	}
	canonical, diff, err := modes.ResolvePvERequest(req.RequestedMapID)
	if err != nil {
		return nil, nil, err
	}
	nowMS := m.clk.NowMillis()
	var entry *PvEEntrySession
	if m.pool != nil {
		entry, err = m.EnterPvEMatch(ctx, PvEEntryRequest{
			MatchID:        req.MatchID,
			ProfileID:      req.ProfileID,
			RequestedMapID: req.RequestedMapID,
			EnforceUnlock:  !req.SkipUnlockCheck,
		})
		if err != nil {
			return nil, nil, err
		}
	} else {
		if err := m.AcquireProfileLock(req.ProfileID, req.MatchID); err != nil {
			return nil, nil, err
		}
		entry = &PvEEntrySession{
			MatchID:        req.MatchID,
			ProfileID:      req.ProfileID,
			CanonicalMapID: canonical,
			Difficulty:     diff,
			StaminaCost:    10,
			State:          modes.InstallPvE(canonical, nowMS),
		}
	}

	bmap, err := geometry.LoadBattleMap(m.catalog, canonical)
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("load pve map %d: %w", canonical, err)
	}
	tankID := req.PlayerTankID
	if tankID == 0 {
		tankID = 10000001
	}
	lvl := req.PlayerLevel
	if lvl <= 0 {
		lvl = 1
	}
	playerStats, err := m.catalog.TankStats(tankID, lvl, req.PlayerStrength)
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("load player tank stats %d: %w", tankID, err)
	}
	playerStats, boosterAttrs := m.applyActiveBoosterStats(ctx, req.ProfileID, playerStats, req.PlayerBooster)
	scoringProfile := buildPvEScoringProfile(m.catalog, canonical, diff, req.RequestedMapID, boosterAttrs.Score)
	sceneID := req.SceneID
	if sceneID == 0 {
		sceneID = m.nextScene.Add(1)
	}

	handle := &SoloMatchHandle{
		MatchID:    req.MatchID,
		SceneID:    sceneID,
		ProfileID:  req.ProfileID,
		commitDone: make(chan struct{}),
	}
	managed := &managedMatch{
		handle:  handle,
		mapID:   canonical,
		actorID: 1,
		skinFighters: map[int]arena.SkinFighter{
			1: {TankID: tankID, TankExt: req.PlayerTankExt},
		},
		connected: true,
	}

	startingLives := entry.State.Lives
	if tier, hasVIP := m.activeVIPTier(ctx, req.ProfileID); hasVIP {
		startingLives = vip.PvEStartingLives(startingLives, tier, true)
		entry.State.Lives = startingLives
	}

	var player *arena.TankActor
	var ar *arena.Arena
	ar, err = arena.NewArena(arena.ArenaConfig{
		MatchID:       req.MatchID,
		SceneID:       sceneID,
		Mode:          "pve",
		MapID:         canonical,
		Map:           bmap,
		Catalog:       m.catalog,
		Clock:         m.clk,
		KillTarget:    999999,
		MaxDurationMS: entry.State.End.AtMS - nowMS,
		TickInterval:  req.TickInterval,
		OnPanic: func(matchID string, recovered any, stack []byte) {
			slog.Error("pve arena panicked",
				slog.String("match_id", matchID),
				slog.Any("error", recovered),
				slog.String("stack", string(stack)),
			)
		},
		OnPackets: func(sid uint32, pkts []arena.Packet) {
			if m.sink != nil && len(pkts) > 0 {
				m.mu.RLock()
				connected := managed.connected && !managed.left
				m.mu.RUnlock()
				if connected {
					pkts = arena.ForViewer(pkts, player)
					pkts = arena.PresentPackets(pkts, managed.skinFighters, ar, player)
					if len(pkts) > 0 {
						m.sink(req.ProfileID, sid, EncodePackets(pkts))
					}
				}
			}
		},
		OnFinish: func(res arena.MatchResult) {
			defer close(handle.commitDone)
			won := res.WinnerCamp == 1 && !res.Abandoned
			elapsedSec := int((m.clk.NowMillis() - entry.State.Begin.AtMS) / 1000)
			if elapsedSec < 0 {
				elapsedSec = 0
			}
			metrics := modes.EvaluatePvEMetrics(scoringProfile, modes.PvEMetricsInput{
				Won:            won,
				Damage:         entry.State.Damage,
				DamageTotal:    entry.State.DamageTotal,
				Deaths:         max(0, startingLives-entry.State.Lives),
				ElapsedSeconds: elapsedSec,
			})
			grades := modes.CapPvEGradesForDifficulty(metrics.Grades, diff)
			stars := 0
			if won {
				if (diff == 0 && grades[0] >= 5) || grades[0] >= 6 {
					stars = 3
				} else if grades[0] >= 4 {
					stars = 2
				} else {
					stars = 1
				}
			}
			reward := modes.CalculatePvESettlement(canonical, won, stars, true, false)
			var settleOut PvESettleOutcome
			var settledOK bool
			var newRecordFrame []byte
			if !req.SkipDBCommit && m.pool != nil {
				if out, sErr := m.SettlePvEMatch(context.Background(), PvESettleRequest{
					MatchID:        req.MatchID,
					ProfileID:      req.ProfileID,
					CanonicalMapID: canonical,
					Difficulty:     diff,
					Won:            won,
					Grade:          grades[0],
					StaminaCost:    entry.StaminaCost,
					Exp:            reward.Exp,
					Reward: MatchReward{
						Gold:   int64(reward.Gold),
						Silver: int64(reward.Silver),
					},
				}); sErr == nil {
					settleOut = out
					settledOK = true
					if won {
						_ = quest.RecordEvent(context.Background(), m.pool, m.catalog, m.clk, req.ProfileID, quest.Event{Kind: quest.CheckPvEWinCount, Delta: 1})
						recCtx, recCancel := context.WithTimeout(context.Background(), 5*time.Second)
						charUUID := ""
						if profRow, pErr := sqlcdb.New(m.pool).GetProfileByID(recCtx, req.ProfileID); pErr == nil {
							charUUID = profRow.CharUuid
						}
						if rec, isNew, rErr := RecordPvEClear(recCtx, m.pool, uint32(req.RequestedMapID), elapsedSec, m.clk.Now().Unix(), []PvERecordPlayer{{
							AcctID:   uint32(req.ProfileID),
							CharUUID: charUUID,
							Name:     req.PlayerName,
						}}); rErr == nil && isNew {
							newRecordFrame = EncodeNotifyPvERecord(rec, PvERecordNotifyNew)
						}
						recCancel()
					}
				}
			} else {
				m.ReleaseProfileLock(req.ProfileID, req.MatchID)
			}
			m.mu.RLock()
			connected := managed.connected && !managed.left
			m.mu.RUnlock()
			if connected && m.sink != nil {
				winnerCamp := uint8(2)
				if won {
					winnerCamp = 1
				}
				id1708, b1708 := modes.EncodePvESettlementPacketWithLives(
					sceneID, uint32(canonical), uint32(elapsedSec),
					winnerCamp, 1, int16(entry.State.Lives),
					uint32(req.ProfileID), uint32(tankID), uint8(lvl),
					entry.State.Stats, won, grades, req.MatchID,
				)
				pkts := []arena.Packet{
					{MsgID: protocol.MsgSLeaveBattle, Payload: protocol.EncodeLeaveBattlePayload(sceneID, uint32(req.ProfileID), 1)},
					{MsgID: id1708, Payload: b1708},
				}
				if won {
					id1104, b1104 := modes.EncodePvERewardPacket(true, true, reward.SecondPet)
					pkts = append(pkts, arena.Packet{MsgID: id1104, Payload: b1104})
				}
				frames := EncodePackets(pkts)
				if settledOK {
					frames = append(frames, settleOut.SyncFrames...)
					if len(settleOut.GoldenPoolFrame) > 0 {
						frames = append(frames, settleOut.GoldenPoolFrame)
					}
					frames = append(frames, m.cityUpdateFrame(req.ProfileID, settleOut.Progress))
					if len(newRecordFrame) > 0 {
						frames = append(frames, newRecordFrame)
					}
					qCtx, qCancel := context.WithTimeout(context.Background(), 5*time.Second)
					frames = append(frames, m.questSyncFrames(qCtx, req.ProfileID)...)
					qCancel()
				}
				m.sink(req.ProfileID, sceneID, frames)
			}
			m.mu.Lock()
			delete(m.matches, req.MatchID)
			m.mu.Unlock()
		},
	})
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("create pve arena: %w", err)
	}

	playerPos := geometry.IntPoint{X: 200, Y: 200}
	if pts := bmap.Data.Spawns[1]; len(pts) > 0 {
		playerPos = pts[0]
	}
	beh := req.PlayerBehavior
	if beh == nil {
		beh = tanks.NewBehavior(tankID, m.catalog)
	}
	player = arena.NewTankActor(arena.TankActorConfig{
		ID:             1,
		AcctID:         uint32(req.ProfileID),
		Name:           req.PlayerName,
		TankID:         tankID,
		TankLevel:      lvl,
		TankStrength:   req.PlayerStrength,
		Camp:           1,
		Human:          true,
		Position:       playerPos,
		RespawnDelayMS: m.vipRespawnDelayMS(ctx, req.ProfileID, 5000),
		Stats:          playerStats,
		Behavior:       beh,
		Loadout:        req.PlayerLoadout,
		Guild:          req.PlayerGuild,
	})
	ar.AddActor(player, nowMS)
	ctrl, err := modes.AttachPvEArena(ar, entry.State, req.RequestedMapID, player, nil, nowMS)
	if err != nil {
		m.ReleaseProfileLock(req.ProfileID, req.MatchID)
		return nil, nil, fmt.Errorf("attach pve arena: %w", err)
	}
	if ctrl.Ch1To5 != nil {
		arena.InstallMapObjectsWithBombGuard(ar, ctrl.Ch1To5.BombGuard(ar), nowMS)
	} else {
		arena.InstallMapObjects(ar, nowMS)
	}
	pk := modes.NewPKState(ar, nowMS)
	pk.PvE = entry.State
	if entry.State.Begin.Active {
		pk.Begin.Set(entry.State.Begin.AtMS)
	}
	if entry.State.End.Active {
		pk.End.Set(entry.State.End.AtMS)
		if entry.State.Begin.Active {
			pk.DurationMS = entry.State.End.AtMS - entry.State.Begin.AtMS
		}
	}
	managed.pk = pk

	m.mu.Lock()
	m.matches[req.MatchID] = managed
	m.mu.Unlock()

	handle.Arena = ar
	handle.stop = ar.Start(ctx)
	return handle, entry, nil
}

// SoloSceneForProfile returns the active solo match scene ID for profileID, if any.
func (m *Manager) SoloSceneForProfile(profileID int64) (uint32, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	matchID := m.profileActive[profileID]
	if matchID == "" {
		return 0, false
	}
	solo := m.matches[matchID]
	if solo == nil || solo.handle == nil {
		return 0, false
	}
	return solo.handle.SceneID, true
}

// SoloInitialSnapshotFor builds the initial battle-entry snapshot frames for an active solo match.
func (m *Manager) SoloInitialSnapshotFor(profileID int64, sceneID uint32) ([][]byte, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	matchID := m.profileActive[profileID]
	solo := m.matches[matchID]
	m.mu.RUnlock()
	if solo == nil || solo.handle == nil || solo.handle.SceneID != sceneID || solo.handle.Arena == nil {
		return nil, false
	}
	var frames [][]byte
	var ok bool
	solo.handle.Arena.Do(func(a *arena.Arena) {
		viewer, found := a.Actor(solo.actorID)
		if !found || viewer == nil {
			return
		}
		pkts := modes.BuildEntrySnapshot(a, solo.pk, viewer, a.Clock.NowMillis(), solo.handle.MatchID, false, nil)
		pkts = arena.ForViewer(pkts, viewer)
		pkts = arena.PresentPackets(pkts, solo.skinFighters, a, viewer)
		pkts = append(pkts, arena.EncodeSceneUpdate(arena.SceneUpdate{}))
		frames = EncodePackets(pkts)
		ok = len(frames) > 0
	})
	return frames, ok
}

// SyncWorldBoss polls/advances the current World Boss round and builds S1951, S1952, and optional S60003 frames.
func SyncWorldBoss(
	ctx context.Context,
	pool *pgxpool.Pool,
	profileID int64,
	nowMS int64,
	transition bool,
	includeMetadata bool,
) ([][]byte, modes.WorldBossRound, error) {
	if pool == nil {
		return nil, modes.WorldBossRound{}, errors.New("postgres pool is required")
	}
	round, err := PollOrAdvanceWorldBossRound(ctx, pool, nowMS)
	if err != nil {
		return nil, modes.WorldBossRound{}, err
	}
	q := sqlcdb.New(pool)
	rows, err := q.ListWorldBossContributions(ctx, round.ID)
	if err != nil {
		return nil, round, fmt.Errorf("list world boss contributions: %w", err)
	}
	contribs := make([]modes.WorldBossContribution, 0, len(rows))
	rewardStatus := "none"
	for _, r := range rows {
		contribs = append(contribs, modes.WorldBossContribution{
			RoundID:         r.RoundID,
			ProfileID:       r.ProfileID,
			UUID:            r.Uuid,
			Name:            r.Name,
			Damage:          r.Damage,
			AttainedMS:      r.AttainedMs,
			RewardDelivered: r.RewardDelivered,
		})
		if r.ProfileID == profileID && !round.IsActive() && r.Damage > 0 {
			if r.RewardDelivered {
				rewardStatus = "delivered"
			} else {
				rewardStatus = "pending"
			}
		}
	}

	var frames [][]byte
	if transition && round.IsActive() {
		id1, b1 := modes.WorldBossStatePacket(true)
		frames = append(frames, protocol.EncodeFrame(id1, b1))
	}
	id2, b2 := modes.WorldBossBoardPacket(round, contribs, profileID)
	frames = append(frames, protocol.EncodeFrame(id2, b2))
	if transition && !round.IsActive() {
		id1, b1 := modes.WorldBossStatePacket(false)
		frames = append(frames, protocol.EncodeFrame(id1, b1))
	}

	if includeMetadata {
		var pendingRounds int
		err := pool.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM world_boss_contributions c
			JOIN world_boss_rounds r ON r.id = c.round_id
			WHERE c.profile_id = $1 AND c.damage > 0 AND c.reward_delivered = FALSE AND r.closed_ms IS NOT NULL
		`, profileID).Scan(&pendingRounds)
		if err != nil {
			return nil, round, fmt.Errorf("count pending world boss rewards: %w", err)
		}
		metaID, metaBody, metaErr := modes.EncodeWorldBossMetadataPacket(round, nowMS, rewardStatus, pendingRounds)
		if metaErr != nil {
			return nil, round, metaErr
		}
		frames = append(frames, protocol.EncodeFrame(metaID, metaBody))
	}

	return frames, round, nil
}

// DeliverWorldBossRewards atomically delivers pending closed-round REWARD_V3 material packs
// into container 3, marking each delivered round via MarkWorldBossRewardDelivered.
func DeliverWorldBossRewards(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	nowMS int64,
) ([][]byte, error) {
	if pool == nil || profileID <= 0 {
		return nil, nil
	}
	if _, err := PollOrAdvanceWorldBossRound(ctx, pool, nowMS); err != nil {
		return nil, err
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("begin world boss deliver tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	q := sqlcdb.New(tx)

	rowsQ, err := tx.Query(ctx, `
		SELECT c.round_id
		FROM world_boss_contributions c
		JOIN world_boss_rounds r ON r.id = c.round_id
		WHERE c.profile_id = $1 AND c.damage > 0 AND c.reward_delivered = FALSE AND r.closed_ms IS NOT NULL
		ORDER BY c.round_id ASC
		FOR UPDATE OF c
	`, profileID)
	if err != nil {
		return nil, err
	}
	var rows []int64
	for rowsQ.Next() {
		var rid int64
		if scanErr := rowsQ.Scan(&rid); scanErr != nil {
			rowsQ.Close()
			return nil, scanErr
		}
		rows = append(rows, rid)
	}
	rowsQ.Close()
	if err := rowsQ.Err(); err != nil {
		return nil, err
	}

	var frames [][]byte
	if len(rows) > 0 {
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("list inventory items: %w", err)
		}
		cont3 := make([]sqlcdb.InventoryItem, 0)
		for _, it := range items {
			if it.Container == 3 {
				cont3 = append(cont3, it)
			}
		}

		rewardCounts := make(map[int]int)
		var rewardOrder []int
		for _, tpl := range modes.PvERewardV3Items {
			if rewardCounts[tpl] == 0 {
				rewardOrder = append(rewardOrder, tpl)
			}
			rewardCounts[tpl]++
		}
		sort.Ints(rewardOrder)

		delivered := 0
		nowSec := int32(nowMS / 1000)
		for _, roundID := range rows {
			trial := make([]sqlcdb.InventoryItem, len(cont3))
			copy(trial, cont3)
			ok := true
			for _, tpl := range rewardOrder {
				if !grantContainer3Item(&trial, cat, profileID, tpl, rewardCounts[tpl], nowSec) {
					ok = false
					break
				}
			}
			if !ok {
				break
			}
			cont3 = trial
			if _, err := q.MarkWorldBossRewardDelivered(ctx, sqlcdb.MarkWorldBossRewardDeliveredParams{
				RoundID:   roundID,
				ProfileID: profileID,
			}); err != nil {
				return nil, fmt.Errorf("mark world boss reward delivered: %w", err)
			}
			delivered++
		}

		if delivered > 0 {
			existingByUUID := make(map[string]sqlcdb.InventoryItem)
			for _, it := range items {
				if it.Container == 3 {
					existingByUUID[it.Uuid] = it
				}
			}
			for _, it := range cont3 {
				if prev, exists := existingByUUID[it.Uuid]; exists {
					if prev.Count != it.Count || prev.ExtFlag != it.ExtFlag {
						if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
							ProfileID: profileID,
							Container: 3,
							Uuid:      it.Uuid,
							Count:     it.Count,
							ExtFlag:   it.ExtFlag,
						}); err != nil {
							return nil, err
						}
					}
				} else {
					if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
						ProfileID:  profileID,
						Container:  3,
						Uuid:       it.Uuid,
						TemplateID: it.TemplateID,
						LifeTime:   it.LifeTime,
						ExtFlag:    it.ExtFlag,
						Count:      it.Count,
						Level:      it.Level,
						UpLevel:    it.UpLevel,
						Exp:        it.Exp,
						Rank:       it.Rank,
						UpCost:     it.UpCost,
						RankCost:   it.RankCost,
						CreateTime: it.CreateTime,
						SlotNo:     it.SlotNo,
					}); err != nil {
						return nil, err
					}
				}
			}
			wire := make([]protocol.InventoryItem, 0, len(cont3))
			for _, it := range cont3 {
				wire = append(wire, protocol.InventoryItem{
					UUID:       it.Uuid,
					TemplateID: uint32(it.TemplateID),
					LifeTime:   uint32(it.LifeTime),
					ExtFlag:    uint32(it.ExtFlag),
					Count:      it.Count,
					Level:      uint8(it.Level),
					UpLevel:    uint8(it.UpLevel),
					Exp:        it.Exp,
					Rank:       uint8(it.Rank),
					UpCost:     it.UpCost,
					RankCost:   it.RankCost,
					CreateTime: uint32(it.CreateTime),
					SlotNo:     it.SlotNo,
				})
			}
			frames = append(frames, protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(3, wire, 1)))
			frames = append(frames, protocol.EncodeTip(0, fmt.Sprintf("Đã nhận %d bộ nguyên liệu Boss Thế Giới vào túi.", delivered)))
		}
		if delivered < len(rows) {
			frames = append(frames, protocol.EncodeTip(0, "Túi nguyên liệu đầy. Thưởng Boss Thế Giới đã lưu; dọn túi rồi đăng nhập lại để nhận."))
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit world boss deliver tx: %w", err)
	}
	committed = true
	return frames, nil
}

// DeliverPendingPvERewards flushes any pending PvE material/pet rewards into inventory on login.
func DeliverPendingPvERewards(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	nowMS int64,
) ([][]byte, error) {
	if pool == nil || profileID <= 0 {
		return nil, nil
	}
	var frames [][]byte
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		prog, err := loadPvEProgressForUpdate(txCtx, q, profileID)
		if err != nil {
			return err
		}
		if prog.PendingV3 <= 0 && !prog.SecondPetPending {
			return nil
		}
		frames, err = deliverPendingPvERewardsTx(txCtx, q, cat, profileID, &prog, nowMS)
		if err != nil {
			return err
		}
		return savePvEProgress(txCtx, q, profileID, prog)
	})
	return frames, err
}

func deliverPendingPvERewardsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	prog *modes.PvEProgress,
	nowMS int64,
) ([][]byte, error) {
	if prog == nil || (prog.PendingV3 <= 0 && !prog.SecondPetPending) {
		return nil, nil
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("list inventory items for pve reward: %w", err)
	}
	var cont3, cont5 []sqlcdb.InventoryItem
	orig3 := make(map[string]sqlcdb.InventoryItem)
	orig5 := make(map[string]sqlcdb.InventoryItem)
	for _, it := range items {
		switch it.Container {
		case 3:
			cont3 = append(cont3, it)
			orig3[it.Uuid] = it
		case 5:
			cont5 = append(cont5, it)
			orig5[it.Uuid] = it
		}
	}

	trial3 := make([]sqlcdb.InventoryItem, len(cont3))
	copy(trial3, cont3)
	trial5 := make([]sqlcdb.InventoryItem, len(cont5))
	copy(trial5, cont5)

	nowSec := int32(nowMS / 1000)
	if prog.PendingV3 > 0 {
		var dropPct int
		if cat != nil {
			if pProf, pErr := q.GetProfileByID(ctx, profileID); pErr == nil {
				if tier, hasVIP := vip.TierFor(pProf.VipExpiresAt, 0, pProf.VipPoints, nowMS/1000, cat.VIPTiers()); hasVIP {
					dropPct = tier.AddPveDrop
				}
			}
		}
		rewardCounts := make(map[int]int)
		var rewardOrder []int
		for _, tpl := range modes.PvERewardV3Items {
			if rewardCounts[tpl] == 0 {
				rewardOrder = append(rewardOrder, tpl)
			}
			rewardCounts[tpl]++
		}
		sort.Ints(rewardOrder)
		for _, tpl := range rewardOrder {
			qty := int(vip.ApplyPercentBonus(int64(rewardCounts[tpl]*prog.PendingV3), dropPct))
			if !grantContainerItem(&trial3, 3, cat, profileID, tpl, qty, 0, nowSec) {
				return [][]byte{protocol.EncodeTip(0, "Túi nguyên liệu/trợ thủ đầy. Thưởng PvE đã lưu; dọn túi rồi đăng nhập lại để nhận.")}, nil
			}
		}
	}
	if prog.SecondPetPending {
		if !grantContainerItem(&trial5, 5, cat, profileID, modes.PvERewardSecondPetID, 1, 1, nowSec) {
			return [][]byte{protocol.EncodeTip(0, "Túi nguyên liệu/trợ thủ đầy. Thưởng PvE đã lưu; dọn túi rồi đăng nhập lại để nhận.")}, nil
		}
	}

	var frames [][]byte
	if prog.PendingV3 > 0 {
		if err := persistContainerItems(ctx, q, profileID, 3, orig3, trial3); err != nil {
			return nil, err
		}
		frames = append(frames, protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(3, toWireInventory(trial3), 1)))
	}
	if prog.SecondPetPending {
		if err := persistContainerItems(ctx, q, profileID, 5, orig5, trial5); err != nil {
			return nil, err
		}
		frames = append(frames, protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(5, toWireInventory(trial5), 1)))
	}
	prog.PendingV3 = 0
	prog.SecondPetPending = false
	return frames, nil
}

func persistContainerItems(ctx context.Context, q *sqlcdb.Queries, profileID int64, container int32, orig map[string]sqlcdb.InventoryItem, next []sqlcdb.InventoryItem) error {
	for _, it := range next {
		if prev, exists := orig[it.Uuid]; exists {
			if prev.Count != it.Count || prev.ExtFlag != it.ExtFlag {
				if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
					ProfileID: profileID,
					Container: container,
					Uuid:      it.Uuid,
					Count:     it.Count,
					ExtFlag:   it.ExtFlag,
				}); err != nil {
					return err
				}
			}
		} else {
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  profileID,
				Container:  container,
				Uuid:       it.Uuid,
				TemplateID: it.TemplateID,
				LifeTime:   it.LifeTime,
				ExtFlag:    it.ExtFlag,
				Count:      it.Count,
				Level:      it.Level,
				UpLevel:    it.UpLevel,
				Exp:        it.Exp,
				Rank:       it.Rank,
				UpCost:     it.UpCost,
				RankCost:   it.RankCost,
				CreateTime: it.CreateTime,
				SlotNo:     it.SlotNo,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func toWireInventory(items []sqlcdb.InventoryItem) []protocol.InventoryItem {
	wire := make([]protocol.InventoryItem, 0, len(items))
	for _, it := range items {
		wire = append(wire, protocol.InventoryItem{
			UUID:       it.Uuid,
			TemplateID: uint32(it.TemplateID),
			LifeTime:   uint32(it.LifeTime),
			ExtFlag:    uint32(it.ExtFlag),
			Count:      it.Count,
			Level:      uint8(it.Level),
			UpLevel:    uint8(it.UpLevel),
			Exp:        it.Exp,
			Rank:       uint8(it.Rank),
			UpCost:     it.UpCost,
			RankCost:   it.RankCost,
			CreateTime: uint32(it.CreateTime),
			SlotNo:     it.SlotNo,
		})
	}
	return wire
}

func grantContainer3Item(items *[]sqlcdb.InventoryItem, cat *gamedata.Catalog, profileID int64, tpl, count int, nowSec int32) bool {
	return grantContainerItem(items, 3, cat, profileID, tpl, count, 0, nowSec)
}

func grantContainerItem(items *[]sqlcdb.InventoryItem, container int32, cat *gamedata.Catalog, profileID int64, tpl, count int, level int16, nowSec int32) bool {
	maxStack := int32(999)
	if cat != nil {
		if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(tpl)}); err == nil && row != nil {
			if n, err := strconv.Atoi(row["iMaxCount"]); err == nil && n > 0 {
				maxStack = int32(n)
			}
		}
	}
	rem := int32(count)
	for i := range *items {
		if (*items)[i].TemplateID == int32(tpl) && (*items)[i].Count < maxStack {
			add := maxStack - (*items)[i].Count
			if add > rem {
				add = rem
			}
			(*items)[i].Count += add
			rem -= add
			if rem == 0 {
				return true
			}
		}
	}
	usedSlots := make(map[int16]bool, len(*items))
	for _, it := range *items {
		usedSlots[it.SlotNo] = true
	}
	for rem > 0 {
		slot := int16(-1)
		for s := int16(0); s < 50; s++ {
			if !usedSlots[s] {
				slot = s
				break
			}
		}
		if slot < 0 {
			return false
		}
		usedSlots[slot] = true
		add := maxStack
		if add > rem {
			add = rem
		}
		var b [16]byte
		_, _ = rand.Read(b[:])
		*items = append(*items, sqlcdb.InventoryItem{
			ProfileID:  profileID,
			Container:  container,
			Uuid:       hex.EncodeToString(b[:]),
			TemplateID: int32(tpl),
			Count:      add,
			Level:      level,
			CreateTime: nowSec,
			SlotNo:     slot,
		})
		rem -= add
	}
	return true
}

// BuyPvEStamina atomically debits 1 Xu (Gold) and credits +100 thew / +1 thew_buy for C78.
func BuyPvEStamina(
	ctx context.Context,
	pool *pgxpool.Pool,
	profileID int64,
	payload []byte,
	restricted bool,
) [][]byte {
	if restricted {
		return [][]byte{protocol.EncodeTip(uint32(modes.MsgCBuyThew), modes.ErrBuyThewInRestrictedState.Error())}
	}
	if err := modes.ParseBuyThewPayload(payload); err != nil {
		return [][]byte{protocol.EncodeTip(uint32(modes.MsgCBuyThew), err.Error())}
	}
	if pool == nil {
		return [][]byte{protocol.EncodeTip(uint32(modes.MsgCBuyThew), "Dữ liệu thể lực chưa hợp lệ; chưa trừ xu.")}
	}

	var frames [][]byte
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		prof, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return errors.New("Dữ liệu xu chưa hợp lệ; chưa trừ xu.")
		}
		if prof.Gold < modes.PvEStaminaPrice {
			return modes.ErrInsufficientXuForThew
		}
		if _, err := q.EnsurePvEStamina(txCtx, sqlcdb.EnsurePvEStaminaParams{
			ProfileID: profileID,
			Thew:      100,
			Tickets:   3,
		}); err != nil {
			return errors.New("Dữ liệu thể lực chưa hợp lệ; chưa trừ xu.")
		}
		st, err := q.GetPvEStaminaForUpdate(txCtx, profileID)
		if err != nil {
			return errors.New("Dữ liệu thể lực chưa hợp lệ; chưa trừ xu.")
		}
		if st.Thew > modes.PvEStaminaMaxThew-modes.PvEStaminaGain || st.ThewBuy >= modes.PvEStaminaMaxThew {
			return modes.ErrThewNearNativeLimit
		}
		updatedProf, err := q.CreditProfileCurrencies(txCtx, sqlcdb.CreditProfileCurrenciesParams{
			ProfileID: profileID,
			Gold:      -modes.PvEStaminaPrice,
		})
		if err != nil {
			return err
		}
		updatedSt, err := q.CreditPvEStamina(txCtx, sqlcdb.CreditPvEStaminaParams{
			ProfileID: profileID,
			Thew:      modes.PvEStaminaGain,
			ThewBuy:   1,
		})
		if err != nil {
			return err
		}
		thewVIP := updatedSt.ThewVip
		now := time.Now()
		today := vip.DateKey(now)
		newPts := vip.AddPoints(prof.VipPoints, modes.PvEStaminaPrice)
		ptsToday := vip.AddPoints(prof.VipPointsToday, modes.PvEStaminaPrice)
		if prof.VipPointsDate != today {
			ptsToday = int32(modes.PvEStaminaPrice)
		}
		if _, err := q.UpdateProfileVIP(txCtx, sqlcdb.UpdateProfileVIPParams{
			ProfileID:         profileID,
			VipLevel:          prof.VipLevel,
			VipExpiresAt:      prof.VipExpiresAt,
			SuperVipExpiresAt: 0,
			VipPoints:         newPts,
			VipPointsToday:    ptsToday,
			VipPointsDate:     today,
			VipDecayDate:      prof.VipDecayDate,
		}); err != nil {
			return err
		}
		currencies := [6]int32{
			clampInt32(updatedProf.Gold),
			clampInt32(updatedProf.Silver),
			clampInt32(prof.Voucher),
			clampInt32(prof.Honor),
			clampInt32(prof.Crystal),
			clampInt32(prof.PresentPoint),
		}
		frames = [][]byte{
			protocol.EncodeCurrencyUpdate(currencies),
			modes.EncodeNotifyThew(updatedSt.Thew, updatedSt.ThewBuy, thewVIP),
		}
		return nil
	})
	if err != nil {
		return [][]byte{protocol.EncodeTip(uint32(modes.MsgCBuyThew), err.Error())}
	}
	return frames
}

func clampInt32(v int64) int32 {
	if v > 0x7fffffff {
		return 0x7fffffff
	}
	if v < -0x80000000 {
		return -0x80000000
	}
	return int32(v)
}

func (m *Manager) activeVIPTier(ctx context.Context, profileID int64) (gamedata.VIPTier, bool) {
	if m == nil || m.pool == nil || m.catalog == nil || profileID <= 0 {
		return gamedata.VIPTier{}, false
	}
	prof, err := sqlcdb.New(m.pool).GetProfileByID(ctx, profileID)
	if err != nil {
		return gamedata.VIPTier{}, false
	}
	nowUnix := time.Now().Unix()
	if m.clk != nil {
		nowUnix = m.clk.Now().Unix()
	}
	return vip.TierFor(prof.VipExpiresAt, 0, prof.VipPoints, nowUnix, m.catalog.VIPTiers())
}

func (m *Manager) vipRespawnDelayMS(ctx context.Context, profileID int64, baseMS int64) int64 {
	tier, ok := m.activeVIPTier(ctx, profileID)
	return vip.RespawnDelayMS(baseMS, tier, ok)
}
