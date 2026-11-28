// Package battle manages live Arena match lifecycles, Sixcube battle packet encoding,
// and idempotent post-match Postgres commits with double-entry ledger records (ADR-0004).
package battle

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// PvPCoinItemID is ItemTool.PVP_COIN_ID (8000005, COIN_TYPE.COIN_TOKEN) displayed as lblCoin in ResultPvp4TankExpProxy.
const PvPCoinItemID uint32 = 8000005

// MatchReward holds currency, EXP, PvP coin, and item deltas granted to a player profile on match completion.
type MatchReward struct {
	Gold    int64
	Silver  int64
	CharExp int
	TankExp int
	PvPCoin int
	Items   []protocol.AwardEntry
}

// CommitRequest contains the validated match completion payload for idempotent Postgres persistence.
type CommitRequest struct {
	MatchID    string
	ProfileID  int64
	Mode       string
	MapID      int
	WinnerCamp int
	Kills      int
	Deaths     int
	Assists    int
	Reward     MatchReward
}

// CommitOutcome reports whether match_id was already committed and resulting currency balances.
type CommitOutcome struct {
	AlreadyCommitted bool
	GoldAfter        int64
	SilverAfter      int64
}

// CommitMatchResult atomically commits match_id, credits currencies, and inserts ledger entries
// in a single Postgres transaction. Re-submitting the same match_id is idempotent.
func CommitMatchResult(ctx context.Context, pool *pgxpool.Pool, req CommitRequest) (CommitOutcome, error) {
	if pool == nil {
		return CommitOutcome{}, errors.New("postgres pool is required")
	}
	if req.MatchID == "" {
		return CommitOutcome{}, errors.New("match_id is required")
	}
	if req.ProfileID <= 0 {
		return CommitOutcome{}, errors.New("profile_id must be positive")
	}
	if req.Reward.Gold < 0 || req.Reward.Silver < 0 {
		return CommitOutcome{}, errors.New("match rewards cannot be negative")
	}

	var outcome CommitOutcome
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		_, err := q.InsertMatchCommitIfAbsent(txCtx, sqlcdb.InsertMatchCommitIfAbsentParams{
			MatchID:      req.MatchID,
			ProfileID:    req.ProfileID,
			Mode:         req.Mode,
			MapID:        int32(req.MapID),
			WinnerCamp:   int16(req.WinnerCamp),
			Kills:        int32(req.Kills),
			Deaths:       int32(req.Deaths),
			Assists:      int32(req.Assists),
			RewardGold:   req.Reward.Gold,
			RewardSilver: req.Reward.Silver,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				prof, getErr := q.GetProfileByID(txCtx, req.ProfileID)
				if getErr != nil {
					return fmt.Errorf("load profile after duplicate match_id %q: %w", req.MatchID, getErr)
				}
				outcome = CommitOutcome{
					AlreadyCommitted: true,
					GoldAfter:        prof.Gold,
					SilverAfter:      prof.Silver,
				}
				return nil
			}
			return fmt.Errorf("insert match_commit %q: %w", req.MatchID, err)
		}

		updated, err := q.CreditProfileCurrencies(txCtx, sqlcdb.CreditProfileCurrenciesParams{
			ProfileID: req.ProfileID,
			Gold:      req.Reward.Gold,
			Silver:    req.Reward.Silver,
		})
		if err != nil {
			return fmt.Errorf("credit profile %d currencies: %w", req.ProfileID, err)
		}

		if req.Reward.Gold > 0 {
			if _, err := q.InsertLedgerEntry(txCtx, sqlcdb.InsertLedgerEntryParams{
				ProfileID:    req.ProfileID,
				Currency:     "gold",
				Delta:        req.Reward.Gold,
				BalanceAfter: updated.Gold,
				Reason:       "match_reward",
				RefID:        "match:" + req.MatchID + ":gold",
			}); err != nil {
				return fmt.Errorf("insert gold ledger for %q: %w", req.MatchID, err)
			}
		}
		if req.Reward.Silver > 0 {
			if _, err := q.InsertLedgerEntry(txCtx, sqlcdb.InsertLedgerEntryParams{
				ProfileID:    req.ProfileID,
				Currency:     "silver",
				Delta:        req.Reward.Silver,
				BalanceAfter: updated.Silver,
				Reason:       "match_reward",
				RefID:        "match:" + req.MatchID + ":silver",
			}); err != nil {
				return fmt.Errorf("insert silver ledger for %q: %w", req.MatchID, err)
			}
		}

		outcome = CommitOutcome{
			AlreadyCommitted: false,
			GoldAfter:        updated.Gold,
			SilverAfter:      updated.Silver,
		}
		return nil
	})
	if err != nil {
		return CommitOutcome{}, err
	}
	return outcome, nil
}
