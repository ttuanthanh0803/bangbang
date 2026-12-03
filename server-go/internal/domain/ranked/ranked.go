// Package ranked implements seasonal ELO rating, tier/section mapping, PRO V3 eligibility,
// and native S85 rank packet encoding ported from server/app/lobby/ranked_matches.py.
package ranked

import (
	"encoding/binary"
	"time"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/protocol"
)

const (
	// SeasonSeconds is the length of one ranked season (14 days).
	SeasonSeconds int64 = 14 * 86400
	// InitialRating is the starting and floor ELO rating.
	InitialRating = 1000
	// MaxRating is the maximum ELO rating supported by signed 16-bit client fields.
	MaxRating = 32767
	// WinDelta is the rating gain per ranked win.
	WinDelta = 150
	// LossDelta is the rating change per ranked loss.
	LossDelta = -15
	// DrawDelta is the rating change per ranked draw.
	DrawDelta = 0
	// KeepSeasons is the number of seasons retained on cleanup.
	KeepSeasons int32 = 2
	// HistoryLimit is the maximum match_history entries retained per profile.
	HistoryLimit = 20
	// ProMinSectionType marks Diamond ("Kim Cương I+") where Ranked selects elite PRO V3 AI.
	ProMinSectionType = 5
	// ChallengerMinRating is the minimum ELO required for "Thách Đấu" (Challenger) promotion.
	ChallengerMinRating = 1800
	// ChallengerMaxCount is the maximum number of humans promoted to "Thách Đấu" per season.
	ChallengerMaxCount = 10
)

// AnchorUnix is 2026-10-28 00:00:00 UTC+7 matching ranked_matches.ANCHOR.
var AnchorUnix = time.Date(2026, 10, 28, 0, 0, 0, 0, time.FixedZone("UTC+7", 7*3600)).Unix()

// Outcome represents one participant's match outcome.
type Outcome string

const (
	OutcomeWin  Outcome = "win"
	OutcomeLoss Outcome = "loss"
	OutcomeDraw Outcome = "draw"
)

// Section describes one native PvpSectionTemplate tier.
type Section struct {
	ID        int    `json:"id"`
	Threshold int    `json:"threshold"`
	Type      int    `json:"type"`
	Name      string `json:"name"`
}

// Sections defines the 17 ordered native ranked tiers matching ranked_matches.SECTIONS.
var Sections = []Section{
	{ID: 1, Threshold: 1000, Type: 1, Name: "Đồng I"},
	{ID: 2, Threshold: 1050, Type: 1, Name: "Đồng II"},
	{ID: 3, Threshold: 1100, Type: 1, Name: "Đồng III"},
	{ID: 4, Threshold: 1150, Type: 2, Name: "Bạc I"},
	{ID: 5, Threshold: 1200, Type: 2, Name: "Bạc II"},
	{ID: 6, Threshold: 1250, Type: 2, Name: "Bạc III"},
	{ID: 7, Threshold: 1300, Type: 3, Name: "Vàng I"},
	{ID: 8, Threshold: 1350, Type: 3, Name: "Vàng II"},
	{ID: 9, Threshold: 1400, Type: 3, Name: "Vàng III"},
	{ID: 10, Threshold: 1450, Type: 4, Name: "Bạch Kim I"},
	{ID: 11, Threshold: 1500, Type: 4, Name: "Bạch Kim II"},
	{ID: 12, Threshold: 1550, Type: 4, Name: "Bạch Kim III"},
	{ID: 13, Threshold: 1600, Type: 5, Name: "Kim Cương I"},
	{ID: 14, Threshold: 1650, Type: 5, Name: "Kim Cương II"},
	{ID: 15, Threshold: 1700, Type: 5, Name: "Kim Cương III"},
	{ID: 16, Threshold: 1750, Type: 5, Name: "Kim Cương IV"},
	{ID: 17, Threshold: 1800, Type: 6, Name: "Chỉ Huy"},
}

// SeasonNumber computes the active 1-based season ID at nowUnix.
func SeasonNumber(nowUnix int64) int32 {
	if nowUnix < AnchorUnix {
		return 1
	}
	return int32(1 + (nowUnix-AnchorUnix)/SeasonSeconds)
}

// SeasonBounds returns [startsAt, endsAt) Unix timestamps for seasonID.
func SeasonBounds(seasonID int32) (int64, int64) {
	if seasonID < 1 {
		seasonID = 1
	}
	start := AnchorUnix + int64(seasonID-1)*SeasonSeconds
	return start, start + SeasonSeconds
}

// SectionForRating maps an ELO rating to its matching native Section.
func SectionForRating(rating int) Section {
	if rating < InitialRating {
		rating = InitialRating
	}
	for i := len(Sections) - 1; i >= 0; i-- {
		if rating >= Sections[i].Threshold {
			return Sections[i]
		}
	}
	return Sections[0]
}

// NextRating computes the post-match rating clamped to [InitialRating, MaxRating].
func NextRating(before int, outcome Outcome) int {
	delta := DrawDelta
	switch outcome {
	case OutcomeWin:
		delta = WinDelta
	case OutcomeLoss:
		delta = LossDelta
	}
	after := before + delta
	if after < InitialRating {
		return InitialRating
	}
	if after > MaxRating {
		return MaxRating
	}
	return after
}

// BotSeedRating computes initial ranked bot seed rating (1 tier below human, floor 1000).
func BotSeedRating(humanRating int) int {
	current := SectionForRating(humanRating)
	if current.Type <= 1 {
		return InitialRating
	}
	var lower []Section
	var ownFirstID int
	for _, s := range Sections {
		if s.Type == current.Type-1 {
			lower = append(lower, s)
		}
		if s.Type == current.Type && ownFirstID == 0 {
			ownFirstID = s.ID
		}
	}
	if len(lower) == 0 {
		return InitialRating
	}
	offset := current.ID - ownFirstID
	if offset < 0 {
		offset = 0
	}
	if offset >= len(lower) {
		offset = len(lower) - 1
	}
	return lower[offset].Threshold
}

// AIPolicyForRating selects "elite_v1" (PRO V3) for Diamond+ ratings and "legacy" below Diamond.
func AIPolicyForRating(rating int) string {
	if SectionForRating(rating).Type >= ProMinSectionType {
		return "elite_v1"
	}
	return "legacy"
}

// EncodeRankUpdatePackets builds MsgSRankAttrUpdate (85) packets for elo (kind 6) and elo_section (kind 8).
func EncodeRankUpdatePackets(elo, eloSection int) []arena.Packet {
	makePkt := func(kind uint8, val int) arena.Packet {
		buf := make([]byte, 7)
		buf[0] = kind
		binary.LittleEndian.PutUint32(buf[1:5], uint32(val))
		binary.LittleEndian.PutUint16(buf[5:7], 0)
		return arena.Packet{MsgID: protocol.MsgSRankAttrUpdate, Payload: buf}
	}
	return []arena.Packet{
		makePkt(6, elo),
		makePkt(8, eloSection),
	}
}
