package battle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// SharedParticipant describes one human or bot participant in a completed shared match.
type SharedParticipant struct {
	ProfileID      int64
	OwnerProfileID int64 // Only used when Bot=true in a Ranked match to attribute per-owner bot ELO.
	AcctID         uint32
	Name           string
	Camp           int
	TankID         int
	Bot            bool
	Kills          int
	Deaths         int
	Assists        int
	Outcome        ranked.Outcome // Optional override; inferred from WinnerCamp/Camp when empty.
	SilverReward   int64
	GoldReward     int64
}

// SharedMatchRequest carries all outcomes and per-participant rewards for atomic match settlement.
type SharedMatchRequest struct {
	MatchUUID    string
	Ranked       bool
	Mode         string
	MapID        int
	WinnerCamp   int
	ElapsedSec   int
	EndedMS      int64
	Participants []SharedParticipant
}

// HumanRankResult summarizes the settled rank/currency result for one human profile.
type HumanRankResult struct {
	ProfileID     int64
	OldRating     int
	NewRating     int
	Delta         int
	Section       ranked.Section
	SilverBalance int64
	GoldBalance   int64
	Duplicate     bool
}

// SharedMatchOutcome returns idempotency status, per-account rank deltas for S1708, and per-human DB updates.
type SharedMatchOutcome struct {
	SeasonID     int32
	Duplicate    bool
	RankResults  map[uint32]modes.RankDeltaInfo
	HumanUpdates map[int64]HumanRankResult
}

// HistoryParticipantSummary stores per-participant stats inside match_history.summary JSONB.
type HistoryParticipantSummary struct {
	ProfileID int64          `json:"profile_id,omitempty"`
	AcctID    uint32         `json:"acct_id"`
	Name      string         `json:"name"`
	Camp      int            `json:"camp"`
	TankID    int            `json:"tank_id"`
	Bot       bool           `json:"bot"`
	Kills     int            `json:"kills"`
	Deaths    int            `json:"deaths"`
	Assists   int            `json:"assists"`
	Outcome   ranked.Outcome `json:"outcome"`
	OldRating int            `json:"old_rating,omitempty"`
	NewRating int            `json:"new_rating,omitempty"`
	Delta     int            `json:"delta,omitempty"`
	SectionID int            `json:"section_id,omitempty"`
}

// MatchHistorySummary matches the persisted match_history.summary JSONB payload.
type MatchHistorySummary struct {
	MatchUUID    string                      `json:"match_uuid"`
	SeasonID     int32                       `json:"season_id"`
	Ranked       bool                        `json:"ranked"`
	Mode         string                      `json:"mode"`
	MapID        int                         `json:"map_id"`
	WinnerCamp   int                         `json:"winner_camp"`
	ElapsedSec   int                         `json:"elapsed_sec"`
	EndedMS      int64                       `json:"ended_ms"`
	Participants []HistoryParticipantSummary `json:"participants"`
}

// RankBrief summarizes a profile's current seasonal ELO, tier, W/L/D counts, and active season bounds.
type RankBrief struct {
	SeasonID    int32          `json:"season_id"`
	StartsAt    int64          `json:"starts_at"`
	EndsAt      int64          `json:"ends_at"`
	Rating      int            `json:"rating"`
	Played      int            `json:"played"`
	Wins        int            `json:"wins"`
	Losses      int            `json:"losses"`
	Draws       int            `json:"draws"`
	Section     ranked.Section `json:"section"`
	SectionName string         `json:"section_name"`
	AIPolicy    string         `json:"ai_policy"`
}

// LeaderboardEntry represents one row on the ranked leaderboard, including dynamic Challenger promotion.
type LeaderboardEntry struct {
	Position    int            `json:"position"`
	EntryKey    string         `json:"entry_key"`
	ProfileID   int64          `json:"profile_id"`
	OwnerID     int64          `json:"owner_id"`
	IsBot       bool           `json:"is_bot"`
	ObjectID    int32          `json:"object_id"`
	Name        string         `json:"name"`
	Rating      int            `json:"rating"`
	Played      int            `json:"played"`
	Wins        int            `json:"wins"`
	Losses      int            `json:"losses"`
	Draws       int            `json:"draws"`
	Section     ranked.Section `json:"section"`
	SectionName string         `json:"section_name"`
	Challenger  bool           `json:"challenger"`
}

// MaintainSeasonsTx ensures the active season row exists and prunes seasons older than KeepSeasons.
// Parity with ranked_matches.maintain: a backwards system clock cannot erase a newer season.
func MaintainSeasonsTx(ctx context.Context, q *sqlcdb.Queries, nowUnix int64) (int32, int64, int64, error) {
	maxSeason, err := q.GetMaxRankSeasonID(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("get max rank season: %w", err)
	}
	current := ranked.SeasonNumber(nowUnix)
	if maxSeason > current {
		current = maxSeason
	}
	prev := current - 1
	if prev < 1 {
		prev = 1
	}
	for id := prev; id <= current; id++ {
		sAt, eAt := ranked.SeasonBounds(id)
		if err := q.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
			SeasonID: id,
			StartsAt: sAt,
			EndsAt:   eAt,
		}); err != nil {
			return 0, 0, 0, fmt.Errorf("insert rank season %d: %w", id, err)
		}
	}
	cutoff := current - (ranked.KeepSeasons - 1)
	if cutoff > 1 {
		if err := q.DeleteOldRankSeasons(ctx, cutoff); err != nil {
			return 0, 0, 0, fmt.Errorf("prune rank seasons < %d: %w", cutoff, err)
		}
	}
	startsAt, endsAt := ranked.SeasonBounds(current)
	return current, startsAt, endsAt, nil
}

// SettleSharedMatch atomically commits ranked ELO, profile rewards, ledger entries, and match history
// for all human participants of a match inside a single Postgres transaction locked in ascending profile_id order.
func SettleSharedMatch(ctx context.Context, pool *pgxpool.Pool, req SharedMatchRequest) (SharedMatchOutcome, error) {
	if pool == nil {
		return SharedMatchOutcome{}, errors.New("settle shared match: nil pool")
	}
	if req.MatchUUID == "" {
		return SharedMatchOutcome{}, errors.New("settle shared match: match_uuid is required")
	}
	if req.EndedMS <= 0 {
		req.EndedMS = time.Now().UnixMilli()
	}
	nowUnix := req.EndedMS / 1000

	humans := make([]SharedParticipant, 0, len(req.Participants))
	bots := make([]SharedParticipant, 0, len(req.Participants))
	for _, p := range req.Participants {
		if p.Bot || p.ProfileID <= 0 {
			bots = append(bots, p)
			continue
		}
		humans = append(humans, p)
	}
	// Canonical ascending lock/update order prevents deadlocks under concurrent shared matches.
	sort.SliceStable(humans, func(i, j int) bool {
		return humans[i].ProfileID < humans[j].ProfileID
	})
	sort.SliceStable(bots, func(i, j int) bool {
		if bots[i].OwnerProfileID != bots[j].OwnerProfileID {
			return bots[i].OwnerProfileID < bots[j].OwnerProfileID
		}
		return bots[i].AcctID < bots[j].AcctID
	})

	out := SharedMatchOutcome{
		RankResults:  make(map[uint32]modes.RankDeltaInfo, len(req.Participants)),
		HumanUpdates: make(map[int64]HumanRankResult, len(humans)),
	}

	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		seasonID, _, _, err := MaintainSeasonsTx(ctx, q, nowUnix)
		if err != nil {
			return err
		}
		out.SeasonID = seasonID

		freshHumans := make([]SharedParticipant, 0, len(humans))
		freshSummaries := make(map[int64]HistoryParticipantSummary, len(humans))
		dupCount := 0

		for _, h := range humans {
			outcome := resolveParticipantOutcome(h.Outcome, req.WinnerCamp, h.Camp)

			_, err := q.InsertMatchHistoryIfAbsent(ctx, sqlcdb.InsertMatchHistoryIfAbsentParams{
				ProfileID: h.ProfileID,
				MatchUuid: req.MatchUUID,
				SeasonID:  seasonID,
				EndedMs:   req.EndedMS,
				Ranked:    req.Ranked,
				Summary:   []byte("{}"),
			})
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					return fmt.Errorf("insert match_history for profile %d: %w", h.ProfileID, err)
				}
				dupCount++
				prof, pErr := q.GetProfileByID(ctx, h.ProfileID)
				if pErr != nil {
					return fmt.Errorf("load duplicate profile %d: %w", h.ProfileID, pErr)
				}
				res := HumanRankResult{
					ProfileID:     h.ProfileID,
					SilverBalance: prof.Silver,
					GoldBalance:   prof.Gold,
					Duplicate:     true,
				}
				if existingMH, mhErr := q.GetMatchHistoryEntry(ctx, sqlcdb.GetMatchHistoryEntryParams{
					ProfileID: h.ProfileID,
					MatchUuid: req.MatchUUID,
				}); mhErr == nil {
					var parsed MatchHistorySummary
					if json.Unmarshal(existingMH.Summary, &parsed) == nil {
						for _, part := range parsed.Participants {
							if parsed.Ranked && part.NewRating > 0 {
								sec := ranked.SectionForRating(part.NewRating)
								if _, exists := out.RankResults[part.AcctID]; !exists {
									out.RankResults[part.AcctID] = modes.RankDeltaInfo{
										Old:     int16(part.OldRating),
										New:     int16(part.NewRating),
										Section: uint8(sec.ID),
									}
								}
							}
							if part.ProfileID == h.ProfileID {
								sec := ranked.SectionForRating(part.NewRating)
								res.OldRating = part.OldRating
								res.NewRating = part.NewRating
								res.Delta = part.Delta
								res.Section = sec
							}
						}
					}
				}
				out.HumanUpdates[h.ProfileID] = res
				continue
			}

			var silverBal, goldBal int64
			if h.SilverReward != 0 || h.GoldReward != 0 {
				bal, cErr := q.CreditProfileCurrencies(ctx, sqlcdb.CreditProfileCurrenciesParams{
					ProfileID: h.ProfileID,
					Gold:      h.GoldReward,
					Silver:    h.SilverReward,
				})
				if cErr != nil {
					return fmt.Errorf("credit currencies profile %d: %w", h.ProfileID, cErr)
				}
				silverBal = bal.Silver
				goldBal = bal.Gold
				reason := "match_reward"
				if req.Ranked {
					reason = "ranked_match"
				}
				if h.SilverReward != 0 {
					if _, lErr := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
						ProfileID:    h.ProfileID,
						Currency:     "silver",
						Delta:        h.SilverReward,
						BalanceAfter: silverBal,
						Reason:       reason,
						RefID:        fmt.Sprintf("match:%s:p:%d:silver", req.MatchUUID, h.ProfileID),
					}); lErr != nil {
						return fmt.Errorf("insert silver ledger profile %d: %w", h.ProfileID, lErr)
					}
				}
				if h.GoldReward != 0 {
					if _, lErr := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
						ProfileID:    h.ProfileID,
						Currency:     "gold",
						Delta:        h.GoldReward,
						BalanceAfter: goldBal,
						Reason:       reason,
						RefID:        fmt.Sprintf("match:%s:p:%d:gold", req.MatchUUID, h.ProfileID),
					}); lErr != nil {
						return fmt.Errorf("insert gold ledger profile %d: %w", h.ProfileID, lErr)
					}
				}
			} else {
				prof, pErr := q.GetProfileByID(ctx, h.ProfileID)
				if pErr != nil {
					return fmt.Errorf("load profile %d: %w", h.ProfileID, pErr)
				}
				silverBal = prof.Silver
				goldBal = prof.Gold
			}

			var oldRating, newRating int
			var sec ranked.Section
			if req.Ranked {
				entryKey := fmt.Sprintf("human:%d", h.ProfileID)
				initData, _ := json.Marshal(map[string]any{
					"name":    h.Name,
					"tank_id": h.TankID,
				})
				if err := q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
					SeasonID:  seasonID,
					EntryKey:  entryKey,
					ProfileID: h.ProfileID,
					OwnerID:   0,
					IsBot:     false,
					ObjectID:  int32(h.TankID),
					Rating:    ranked.InitialRating,
					UpdatedMs: req.EndedMS,
					Data:      initData,
				}); err != nil {
					return fmt.Errorf("ensure rank entry %s: %w", entryKey, err)
				}
				entry, err := q.GetRankEntryForUpdate(ctx, sqlcdb.GetRankEntryForUpdateParams{
					SeasonID: seasonID,
					EntryKey: entryKey,
				})
				if err != nil {
					return fmt.Errorf("get rank entry %s: %w", entryKey, err)
				}
				oldRating = int(entry.Rating)
				newRating = ranked.NextRating(oldRating, outcome)
				sec = ranked.SectionForRating(newRating)
				wInc, lInc, dInc := outcomeCounters(outcome)
				updatedData, _ := json.Marshal(map[string]any{
					"name":         h.Name,
					"tank_id":      h.TankID,
					"section_id":   sec.ID,
					"section_name": sec.Name,
				})
				if err := q.UpdateRankEntry(ctx, sqlcdb.UpdateRankEntryParams{
					SeasonID:  seasonID,
					EntryKey:  entryKey,
					Rating:    int32(newRating),
					Wins:      wInc,
					Losses:    lInc,
					Draws:     dInc,
					UpdatedMs: req.EndedMS,
					Data:      updatedData,
				}); err != nil {
					return fmt.Errorf("update rank entry %s: %w", entryKey, err)
				}
				out.RankResults[h.AcctID] = modes.RankDeltaInfo{
					Old:     int16(oldRating),
					New:     int16(newRating),
					Section: uint8(sec.ID),
				}
			}

			out.HumanUpdates[h.ProfileID] = HumanRankResult{
				ProfileID:     h.ProfileID,
				OldRating:     oldRating,
				NewRating:     newRating,
				Delta:         newRating - oldRating,
				Section:       sec,
				SilverBalance: silverBal,
				GoldBalance:   goldBal,
			}
			freshHumans = append(freshHumans, h)
			freshSummaries[h.ProfileID] = HistoryParticipantSummary{
				ProfileID: h.ProfileID,
				AcctID:    h.AcctID,
				Name:      h.Name,
				Camp:      h.Camp,
				TankID:    h.TankID,
				Bot:       false,
				Kills:     h.Kills,
				Deaths:    h.Deaths,
				Assists:   h.Assists,
				Outcome:   outcome,
				OldRating: oldRating,
				NewRating: newRating,
				Delta:     newRating - oldRating,
				SectionID: sec.ID,
			}
		}

		// Update per-owner ranked bot entries when bots are present and not all humans were duplicates.
		botSummaries := make([]HistoryParticipantSummary, 0, len(bots))
		for _, b := range bots {
			outcome := resolveParticipantOutcome(b.Outcome, req.WinnerCamp, b.Camp)
			var oldR, newR int
			var sec ranked.Section
			if req.Ranked && b.OwnerProfileID > 0 && len(freshHumans) > 0 {
				seed := ranked.InitialRating
				if ownerRes, ok := out.HumanUpdates[b.OwnerProfileID]; ok && ownerRes.OldRating > 0 {
					seed = ranked.BotSeedRating(ownerRes.OldRating)
				}
				entryKey := fmt.Sprintf("bot:%d:%d", b.OwnerProfileID, b.AcctID)
				botData, _ := json.Marshal(map[string]any{
					"name":    b.Name,
					"tank_id": b.TankID,
				})
				if err := q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
					SeasonID:  seasonID,
					EntryKey:  entryKey,
					ProfileID: 0,
					OwnerID:   b.OwnerProfileID,
					IsBot:     true,
					ObjectID:  int32(b.TankID),
					Rating:    int32(seed),
					UpdatedMs: req.EndedMS,
					Data:      botData,
				}); err != nil {
					return fmt.Errorf("ensure bot rank entry %s: %w", entryKey, err)
				}
				entry, err := q.GetRankEntryForUpdate(ctx, sqlcdb.GetRankEntryForUpdateParams{
					SeasonID: seasonID,
					EntryKey: entryKey,
				})
				if err != nil {
					return fmt.Errorf("get bot rank entry %s: %w", entryKey, err)
				}
				oldR = int(entry.Rating)
				newR = ranked.NextRating(oldR, outcome)
				sec = ranked.SectionForRating(newR)
				wInc, lInc, dInc := outcomeCounters(outcome)
				updatedBotData, _ := json.Marshal(map[string]any{
					"name":         b.Name,
					"tank_id":      b.TankID,
					"section_id":   sec.ID,
					"section_name": sec.Name,
				})
				if err := q.UpdateRankEntry(ctx, sqlcdb.UpdateRankEntryParams{
					SeasonID:  seasonID,
					EntryKey:  entryKey,
					Rating:    int32(newR),
					Wins:      wInc,
					Losses:    lInc,
					Draws:     dInc,
					UpdatedMs: req.EndedMS,
					Data:      updatedBotData,
				}); err != nil {
					return fmt.Errorf("update bot rank entry %s: %w", entryKey, err)
				}
				out.RankResults[b.AcctID] = modes.RankDeltaInfo{
					Old:     int16(oldR),
					New:     int16(newR),
					Section: uint8(sec.ID),
				}
			}
			botSummaries = append(botSummaries, HistoryParticipantSummary{
				AcctID:    b.AcctID,
				Name:      b.Name,
				Camp:      b.Camp,
				TankID:    b.TankID,
				Bot:       true,
				Kills:     b.Kills,
				Deaths:    b.Deaths,
				Assists:   b.Assists,
				Outcome:   outcome,
				OldRating: oldR,
				NewRating: newR,
				Delta:     newR - oldR,
				SectionID: sec.ID,
			})
		}

		if len(humans) > 0 && dupCount == len(humans) {
			out.Duplicate = true
			return nil
		}

		allParts := make([]HistoryParticipantSummary, 0, len(freshSummaries)+len(botSummaries))
		for _, h := range humans {
			if s, ok := freshSummaries[h.ProfileID]; ok {
				allParts = append(allParts, s)
			}
		}
		allParts = append(allParts, botSummaries...)
		summaryBytes, err := json.Marshal(MatchHistorySummary{
			MatchUUID:    req.MatchUUID,
			SeasonID:     seasonID,
			Ranked:       req.Ranked,
			Mode:         req.Mode,
			MapID:        req.MapID,
			WinnerCamp:   req.WinnerCamp,
			ElapsedSec:   req.ElapsedSec,
			EndedMS:      req.EndedMS,
			Participants: allParts,
		})
		if err != nil {
			return fmt.Errorf("marshal match history summary: %w", err)
		}

		for _, h := range freshHumans {
			if err := q.UpdateMatchHistorySummary(ctx, sqlcdb.UpdateMatchHistorySummaryParams{
				ProfileID: h.ProfileID,
				MatchUuid: req.MatchUUID,
				Summary:   summaryBytes,
			}); err != nil {
				return fmt.Errorf("update match_history summary for profile %d: %w", h.ProfileID, err)
			}
			if err := q.PruneOldMatchHistory(ctx, sqlcdb.PruneOldMatchHistoryParams{
				ProfileID: h.ProfileID,
				Limit:     ranked.HistoryLimit,
			}); err != nil {
				return fmt.Errorf("prune match_history for profile %d: %w", h.ProfileID, err)
			}
		}
		return nil
	})
	if err != nil {
		return SharedMatchOutcome{}, err
	}
	return out, nil
}

// GetRankBrief loads or initializes a profile's current seasonal RankBrief.
func GetRankBrief(ctx context.Context, pool *pgxpool.Pool, profileID int64, nowUnix int64) (RankBrief, error) {
	if pool == nil {
		return RankBrief{}, errors.New("get rank brief: nil pool")
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	var brief RankBrief
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		seasonID, startsAt, endsAt, err := MaintainSeasonsTx(ctx, q, nowUnix)
		if err != nil {
			return err
		}
		entryKey := fmt.Sprintf("human:%d", profileID)
		entry, err := q.GetRankEntry(ctx, sqlcdb.GetRankEntryParams{
			SeasonID: seasonID,
			EntryKey: entryKey,
		})
		rating := ranked.InitialRating
		var played, wins, losses, draws int
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("get rank entry %s: %w", entryKey, err)
			}
		} else {
			rating = int(entry.Rating)
			played = int(entry.Played)
			wins = int(entry.Wins)
			losses = int(entry.Losses)
			draws = int(entry.Draws)
		}
		sec := ranked.SectionForRating(rating)
		brief = RankBrief{
			SeasonID:    seasonID,
			StartsAt:    startsAt,
			EndsAt:      endsAt,
			Rating:      rating,
			Played:      played,
			Wins:        wins,
			Losses:      losses,
			Draws:       draws,
			Section:     sec,
			SectionName: sec.Name,
			AIPolicy:    ranked.AIPolicyForRating(rating),
		}
		return nil
	})
	return brief, err
}

// GetLeaderboard returns the active season leaderboard visible to viewerProfileID,
// promoting the top 10 human players with rating >= ChallengerMinRating (1800) to "Thách Đấu".
func GetLeaderboard(ctx context.Context, pool *pgxpool.Pool, viewerProfileID int64, nowUnix int64) ([]LeaderboardEntry, error) {
	if pool == nil {
		return nil, errors.New("get leaderboard: nil pool")
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	var entries []LeaderboardEntry
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		seasonID, _, _, err := MaintainSeasonsTx(ctx, q, nowUnix)
		if err != nil {
			return err
		}
		rows, err := q.ListRankEntriesForOwner(ctx, sqlcdb.ListRankEntriesForOwnerParams{
			SeasonID: seasonID,
			OwnerID:  viewerProfileID,
		})
		if err != nil {
			return fmt.Errorf("list rank entries: %w", err)
		}
		entries = make([]LeaderboardEntry, 0, len(rows))
		challengers := 0
		for i, r := range rows {
			rating := int(r.Rating)
			sec := ranked.SectionForRating(rating)
			secName := sec.Name
			isChallenger := false
			if !r.IsBot && rating >= ranked.ChallengerMinRating && challengers < ranked.ChallengerMaxCount {
				challengers++
				isChallenger = true
				secName = "Thách Đấu"
			}
			var meta struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(r.Data, &meta)
			entries = append(entries, LeaderboardEntry{
				Position:    i + 1,
				EntryKey:    r.EntryKey,
				ProfileID:   r.ProfileID,
				OwnerID:     r.OwnerID,
				IsBot:       r.IsBot,
				ObjectID:    r.ObjectID,
				Name:        meta.Name,
				Rating:      rating,
				Played:      int(r.Played),
				Wins:        int(r.Wins),
				Losses:      int(r.Losses),
				Draws:       int(r.Draws),
				Section:     sec,
				SectionName: secName,
				Challenger:  isChallenger,
			})
		}
		return nil
	})
	return entries, err
}

func resolveParticipantOutcome(explicit ranked.Outcome, winnerCamp, actorCamp int) ranked.Outcome {
	if explicit == ranked.OutcomeWin || explicit == ranked.OutcomeLoss || explicit == ranked.OutcomeDraw {
		return explicit
	}
	if winnerCamp == 0 {
		return ranked.OutcomeDraw
	}
	if actorCamp == winnerCamp {
		return ranked.OutcomeWin
	}
	return ranked.OutcomeLoss
}

func outcomeCounters(o ranked.Outcome) (wins, losses, draws int32) {
	switch o {
	case ranked.OutcomeWin:
		return 1, 0, 0
	case ranked.OutcomeLoss:
		return 0, 1, 0
	default:
		return 0, 0, 1
	}
}
