package battle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/domain/modes"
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
}

// SettlePvEMatch atomically debits stamina, credits rewards + ledger, and updates pve_progress
// in a single Postgres transaction (idempotent by match_id), then releases the profile lock.
func (m *Manager) SettlePvEMatch(ctx context.Context, req PvESettleRequest) (PvESettleOutcome, error) {
	if m != nil {
		defer m.ReleaseProfileLock(req.ProfileID, req.MatchID)
	}
	if m == nil || m.pool == nil {
		return PvESettleOutcome{}, errors.New("battle manager with postgres pool is required")
	}
	return settlePvEMatchTx(ctx, m.pool, req)
}

func settlePvEMatchTx(ctx context.Context, pool *pgxpool.Pool, req PvESettleRequest) (PvESettleOutcome, error) {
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

		prog, err := loadPvEProgress(txCtx, q, req.ProfileID)
		if err != nil {
			return err
		}
		prog.LastRun = req.MatchID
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
		if err := savePvEProgress(txCtx, q, req.ProfileID, prog); err != nil {
			return err
		}

		out = PvESettleOutcome{
			ThewAfter:    int(debited.Thew),
			TicketsAfter: int(debited.Tickets),
			GoldAfter:    updated.Gold,
			SilverAfter:  updated.Silver,
			ClearsAfter:  prog.MapProgress(req.CanonicalMapID, req.Difficulty).Clears,
		}
		return nil
	})
	return out, err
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
		appliedDmg := int64(0)
		if round.IsActive() && req.DamageThousandths > 0 && round.HP > 0 {
			appliedDmg = req.DamageThousandths
			if appliedDmg > round.HP {
				appliedDmg = round.HP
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

		out = WorldBossSettleOutcome{
			RoundHP:      round.HP,
			RoundClosed:  !round.IsActive(),
			TicketsAfter: int(debited.Tickets),
			GoldAfter:    updated.Gold,
			SilverAfter:  updated.Silver,
			TotalDamage:  contrib.Damage,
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
	row, err := q.GetPvEProgress(ctx, profileID)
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
