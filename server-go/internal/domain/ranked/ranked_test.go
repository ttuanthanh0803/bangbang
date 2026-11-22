package ranked_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/protocol"
)

func TestSectionsAndTierMapping(t *testing.T) {
	if len(ranked.Sections) != 17 {
		t.Fatalf("len(Sections) = %d, want 17", len(ranked.Sections))
	}
	cases := []struct {
		rating   int
		wantID   int
		wantType int
		wantName string
	}{
		{0, 1, 1, "Đồng I"},
		{999, 1, 1, "Đồng I"},
		{1000, 1, 1, "Đồng I"},
		{1049, 1, 1, "Đồng I"},
		{1050, 2, 1, "Đồng II"},
		{1150, 4, 2, "Bạc I"},
		{1300, 7, 3, "Vàng I"},
		{1450, 10, 4, "Bạch Kim I"},
		{1600, 13, 5, "Kim Cương I"},
		{1750, 16, 5, "Kim Cương IV"},
		{1800, 17, 6, "Chỉ Huy"},
		{32767, 17, 6, "Chỉ Huy"},
	}
	for _, tc := range cases {
		got := ranked.SectionForRating(tc.rating)
		if got.ID != tc.wantID || got.Type != tc.wantType || got.Name != tc.wantName {
			t.Errorf("SectionForRating(%d) = %+v, want ID=%d Type=%d Name=%q", tc.rating, got, tc.wantID, tc.wantType, tc.wantName)
		}
	}
}

func TestNextRating(t *testing.T) {
	if got := ranked.NextRating(1000, ranked.OutcomeWin); got != 1150 {
		t.Errorf("win from 1000 = %d, want 1150", got)
	}
	if got := ranked.NextRating(1000, ranked.OutcomeLoss); got != 1000 {
		t.Errorf("loss from 1000 (floor) = %d, want 1000", got)
	}
	if got := ranked.NextRating(1005, ranked.OutcomeLoss); got != 1000 {
		t.Errorf("loss from 1005 (clamped floor) = %d, want 1000", got)
	}
	if got := ranked.NextRating(1150, ranked.OutcomeLoss); got != 1135 {
		t.Errorf("loss from 1150 = %d, want 1135", got)
	}
	if got := ranked.NextRating(1420, ranked.OutcomeDraw); got != 1420 {
		t.Errorf("draw from 1420 = %d, want 1420", got)
	}
	if got := ranked.NextRating(32700, ranked.OutcomeWin); got != 32767 {
		t.Errorf("win near max = %d, want 32767", got)
	}
}

func TestBotSeedRatingAndAIPolicy(t *testing.T) {
	if got := ranked.BotSeedRating(1000); got != 1000 {
		t.Errorf("BotSeedRating(1000) = %d, want 1000", got)
	}
	if got := ranked.BotSeedRating(1200); got != 1050 {
		t.Errorf("BotSeedRating(1200 Bạc II) = %d, want 1050 (Đồng II)", got)
	}
	if got := ranked.BotSeedRating(1750); got != 1550 {
		t.Errorf("BotSeedRating(1750 Kim Cương IV) = %d, want 1550 (Bạch Kim III)", got)
	}
	if got := ranked.BotSeedRating(1800); got != 1600 {
		t.Errorf("BotSeedRating(1800 Chỉ Huy) = %d, want 1600 (Kim Cương I)", got)
	}

	if got := ranked.AIPolicyForRating(1599); got != "legacy" {
		t.Errorf("AIPolicyForRating(1599) = %q, want legacy", got)
	}
	if got := ranked.AIPolicyForRating(1600); got != "elite_v1" {
		t.Errorf("AIPolicyForRating(1600) = %q, want elite_v1", got)
	}
	if got := ranked.AIPolicyForRating(2200); got != "elite_v1" {
		t.Errorf("AIPolicyForRating(2200) = %q, want elite_v1", got)
	}
}

func TestSeasonMathUTCPlus7(t *testing.T) {
	tz := time.FixedZone("UTC+7", 7*3600)
	beforeAnchor := time.Date(2026, 10, 27, 23, 59, 59, 0, tz).Unix()
	if s := ranked.SeasonNumber(beforeAnchor); s != 1 {
		t.Errorf("before anchor season = %d, want 1", s)
	}
	atAnchor := time.Date(2026, 10, 28, 0, 0, 0, 0, tz).Unix()
	if s := ranked.SeasonNumber(atAnchor); s != 1 {
		t.Errorf("at anchor season = %d, want 1", s)
	}
	season2Start := atAnchor + ranked.SeasonSeconds
	if s := ranked.SeasonNumber(season2Start - 1); s != 1 {
		t.Errorf("end of season 1 = %d, want 1", s)
	}
	if s := ranked.SeasonNumber(season2Start); s != 2 {
		t.Errorf("start of season 2 = %d, want 2", s)
	}
	start, end := ranked.SeasonBounds(2)
	if start != season2Start || end != season2Start+ranked.SeasonSeconds {
		t.Errorf("SeasonBounds(2) = (%d, %d), want (%d, %d)", start, end, season2Start, season2Start+ranked.SeasonSeconds)
	}
}

func TestEncodeRankUpdatePackets(t *testing.T) {
	pkts := ranked.EncodeRankUpdatePackets(1450, 10)
	if len(pkts) != 2 {
		t.Fatalf("len(pkts) = %d, want 2", len(pkts))
	}
	want := []struct {
		kind uint8
		val  uint32
	}{
		{6, 1450},
		{8, 10},
	}
	for i, w := range want {
		if pkts[i].MsgID != protocol.MsgSRankAttrUpdate {
			t.Errorf("pkt[%d].MsgID = %d, want %d", i, pkts[i].MsgID, protocol.MsgSRankAttrUpdate)
		}
		if len(pkts[i].Payload) != 7 {
			t.Fatalf("pkt[%d].Payload len = %d, want 7", i, len(pkts[i].Payload))
		}
		if pkts[i].Payload[0] != w.kind {
			t.Errorf("pkt[%d] kind = %d, want %d", i, pkts[i].Payload[0], w.kind)
		}
		if got := binary.LittleEndian.Uint32(pkts[i].Payload[1:5]); got != w.val {
			t.Errorf("pkt[%d] val = %d, want %d", i, got, w.val)
		}
		if trail := binary.LittleEndian.Uint16(pkts[i].Payload[5:7]); trail != 0 {
			t.Errorf("pkt[%d] trail = %d, want 0", i, trail)
		}
	}
}
