package economy_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestGuildParityComprehensive(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	pLeader := seedProfileForEconomy(t, ctx, pool, "guild_master", 10000, 500000, 0)
	pMember := seedProfileForEconomy(t, ctx, pool, "guild_recruit", 10000, 500000, 0)
	online := map[int64]bool{pLeader.ProfileID: true, pMember.ProfileID: true}

	// 1. Tạo bang khi chưa có thẻ tạo bang (2600007)
	wCreate := protocol.NewWriter(32)
	wCreate.WritePString("MyGuild")
	wCreate.WritePString("MySquad")
	res := economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wCreate.Bytes(), false, online)
	if res.ErrorMsg != "Bạn chưa có thẻ cần thiết. Hãy mua thẻ trước." {
		t.Fatalf("expected card missing error, got: %q", res.ErrorMsg)
	}

	// 2. Mua thẻ với coin sai (coin = 1 thay vì 2)
	badBuy := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardCreateID, 1, economy.GuildCardPrice, 1)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCBuyCosmetic, badBuy, false, online)
	if res.ErrorMsg != "Thẻ Guild chỉ bán bằng bạc." {
		t.Fatalf("expected silver only error, got: %q", res.ErrorMsg)
	}

	// 3. Mua thẻ tạo bang hợp lệ bằng bạc
	buyCard := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardCreateID, 2, economy.GuildCardPrice, 1)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCBuyCosmetic, buyCard, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("buy card failed: %s", res.ErrorMsg)
	}

	// 4. Kiểm tra tên không hợp lệ: tên trống, quá 12 bytes, chứa ký tự điều khiển (< 32)
	wEmpty := protocol.NewWriter(32)
	wEmpty.WritePString("   ")
	wEmpty.WritePString("ValidTeam")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wEmpty.Bytes(), false, online)
	if res.ErrorMsg != "Tên không được trống, tối đa 12 byte UTF-8 và không chứa ký tự điều khiển." {
		t.Fatalf("expected empty name error, got: %q", res.ErrorMsg)
	}

	wTooLong := protocol.NewWriter(32)
	wTooLong.WritePString("TênQuáMườiHaiByte")
	wTooLong.WritePString("ValidTeam")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wTooLong.Bytes(), false, online)
	if res.ErrorMsg != "Tên không được trống, tối đa 12 byte UTF-8 và không chứa ký tự điều khiển." {
		t.Fatalf("expected too long name error, got: %q", res.ErrorMsg)
	}

	wControlChar := protocol.NewWriter(32)
	wControlChar.WritePString("Ctrl\x01Name")
	wControlChar.WritePString("ValidTeam")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wControlChar.Bytes(), false, online)
	if res.ErrorMsg != "Tên không được trống, tối đa 12 byte UTF-8 và không chứa ký tự điều khiển." {
		t.Fatalf("expected control char error, got: %q", res.ErrorMsg)
	}

	// 5. Tạo bang hợp lệ
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wCreate.Bytes(), false, online)
	if res.ErrorMsg != "" || res.GuildID == 0 {
		t.Fatalf("create guild failed: %s", res.ErrorMsg)
	}
	gid := res.GuildID

	// Thử tạo bang lần 2 khi đã ở trong bang
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wCreate.Bytes(), false, online)
	if res.ErrorMsg != "Bạn đã ở trong một Guild." {
		t.Fatalf("expected already in guild error, got: %q", res.ErrorMsg)
	}

	// 6. User khác nộp đơn xin vào bang (C656)
	wApply := protocol.NewWriter(16)
	wApply.WriteU32(uint32(gid))
	wApply.WritePString("")
	wApply.WriteU8(0)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildApply, wApply.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("apply failed: %s", res.ErrorMsg)
	}

	// 7. Duyệt đơn:
	// a) Thử duyệt với tên rỗng -> "Đơn xin vào Guild không còn tồn tại."
	wAcceptEmpty := protocol.NewWriter(16)
	wAcceptEmpty.WritePString("")
	wAcceptEmpty.WriteU32(1)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildAcceptApply, wAcceptEmpty.Bytes(), false, online)
	if res.ErrorMsg != "Đơn xin vào Guild không còn tồn tại." {
		t.Fatalf("expected empty name accept error, got: %q", res.ErrorMsg)
	}

	// b) Duyệt đơn hợp lệ
	teams, err := sqlcdb.New(pool).ListGuildTeamsByGuild(ctx, gid)
	if err != nil || len(teams) == 0 {
		t.Fatalf("ListGuildTeamsByGuild: %v", err)
	}
	tid := teams[0].ID

	wAccept := protocol.NewWriter(24)
	wAccept.WritePString(pMember.Name)
	wAccept.WriteU32(uint32(tid))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildAcceptApply, wAccept.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("accept apply failed: %s", res.ErrorMsg)
	}

	// 8. Chức vụ (MsgCGuildSetPost):
	// a) Thành viên thường thử set post -> không có quyền
	wPostVice := protocol.NewWriter(24)
	wPostVice.WritePString(pMember.Name)
	wPostVice.WriteI32(9) // Phó bang
	wPostVice.WriteU32(uint32(tid))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildSetPost, wPostVice.Bytes(), false, online)
	if res.ErrorMsg != "Bạn không có quyền thay chức vụ này." && res.ErrorMsg != "Bạn không có quyền thực hiện thao tác này." {
		t.Fatalf("expected permission error, got: %q", res.ErrorMsg)
	}

	// b) Chủ bang đặt pMember làm Phó bang (post = 9)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildSetPost, wPostVice.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("set vice failed: %s", res.ErrorMsg)
	}
	gCheck, _ := sqlcdb.New(pool).GetGuildByID(ctx, gid)
	if gCheck.ViceProfileID != pMember.ProfileID {
		t.Fatalf("expected vice = %d, got %d", pMember.ProfileID, gCheck.ViceProfileID)
	}

	// c) Chủ bang thử tự đặt mình làm phó bang -> "Không thể đặt chủ hội làm phó hội."
	wPostSelfVice := protocol.NewWriter(24)
	wPostSelfVice.WritePString(pLeader.Name)
	wPostSelfVice.WriteI32(9)
	wPostSelfVice.WriteU32(uint32(tid))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildSetPost, wPostSelfVice.Bytes(), false, online)
	if res.ErrorMsg != "Không thể đặt chủ hội làm phó hội." {
		t.Fatalf("expected cannot demote leader error, got: %q", res.ErrorMsg)
	}

	// d) Giáng chức xuống thành viên (post = 0)
	wPostDemote := protocol.NewWriter(24)
	wPostDemote.WritePString(pMember.Name)
	wPostDemote.WriteI32(0)
	wPostDemote.WriteU32(uint32(tid))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildSetPost, wPostDemote.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("demote failed: %s", res.ErrorMsg)
	}
	gCheck, _ = sqlcdb.New(pool).GetGuildByID(ctx, gid)
	if gCheck.ViceProfileID != 0 {
		t.Fatalf("expected vice = 0, got %d", gCheck.ViceProfileID)
	}

	// 9. Đóng góp cống hiến (Donation)
	// a) Đóng góp bạc 10 count = 1000 bạc = 100 điểm
	donateSilver := encodeGuildBuyPayload(8, economy.GuildGoodsBase+economy.GuildDonationItem, 2, 100, 10)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCBuyCosmetic, donateSilver, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("donate silver failed: %s", res.ErrorMsg)
	}
	mCheck, _ := sqlcdb.New(pool).GetGuildMemberByProfile(ctx, pMember.ProfileID)
	if mCheck.Merit != 100 || mCheck.AllMerit != 100 {
		t.Fatalf("expected merit 100, got merit=%d all_merit=%d", mCheck.Merit, mCheck.AllMerit)
	}
	gCheck, _ = sqlcdb.New(pool).GetGuildByID(ctx, gid)
	if gCheck.Coin != 1000+30 { // 1000 ban đầu + 10 * 3
		t.Fatalf("expected guild coin 1030, got %d", gCheck.Coin)
	}

	// b) Đóng góp vượt giới hạn daily donation cash (cap = 10,000 points = count 1001)
	donateTooMuchCash := encodeGuildBuyPayload(8, economy.GuildGoodsBase+economy.GuildDonationItem, 1, 1, 1001)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCBuyCosmetic, donateTooMuchCash, false, online)
	if res.ErrorMsg != "Vượt giới hạn đóng góp hôm nay." {
		t.Fatalf("expected daily cap error, got: %q", res.ErrorMsg)
	}

	// 10. Nghiên cứu kỹ năng (C672) & Học kỹ năng (C320)
	// Đặt level của pMember lên 20 để đủ điều kiện học kỹ năng (nCharLevelMin = 11)
	pMember.Level = 20
	if _, err := pool.Exec(ctx, "UPDATE profiles SET level = 20 WHERE profile_id = $1", pMember.ProfileID); err != nil {
		t.Fatalf("update level: %v", err)
	}

	// a) Thành viên thử học kỹ năng khi chưa nghiên cứu -> "Guild chưa nghiên cứu cấp kỹ năng này."
	wLearn := protocol.NewWriter(8)
	wLearn.WriteU32(1100) // skill group 1100
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildSkillLearn, wLearn.Bytes(), false, online)
	if res.ErrorMsg != "Guild chưa nghiên cứu cấp kỹ năng này." {
		t.Fatalf("expected unresearched error, got: %q", res.ErrorMsg)
	}

	// b) Chủ bang nghiên cứu group 1100 cấp 1 (C672)
	wResearch := protocol.NewWriter(8)
	wResearch.WriteU32(1100)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildResearchSkill, wResearch.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("research skill failed: %s", res.ErrorMsg)
	}

	// c) Thành viên học kỹ năng group 1100 cấp 1 (C320)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildSkillLearn, wLearn.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("learn skill failed: %s", res.ErrorMsg)
	}

	// 11. Đổi tên bang (C77) & Đổi tên đội (C76)
	buyRenameGuild := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardRenameID, 2, economy.GuildCardPrice, 1)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCBuyCosmetic, buyRenameGuild, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("buy rename guild card failed: %s", res.ErrorMsg)
	}
	wRenameGuild := protocol.NewWriter(16)
	wRenameGuild.WritePString("NewGuild")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildRename, wRenameGuild.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("rename guild failed: %s", res.ErrorMsg)
	}

	// 12. Rời bang & Đuổi thành viên
	// a) Chủ bang rời bang khi còn thành viên khác -> "Hãy chuyển chức chủ hội trước khi rời Guild."
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildLeave, nil, false, online)
	if res.ErrorMsg != "Hãy chuyển chức chủ hội trước khi rời Guild." {
		t.Fatalf("expected cannot leave error, got: %q", res.ErrorMsg)
	}

	// b) Chủ bang đuổi thành viên (C653)
	wKick := protocol.NewWriter(24)
	wKick.WritePString(pMember.Name)
	wKick.WriteU32(uint32(tid))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildKick, wKick.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("kick member failed: %s", res.ErrorMsg)
	}
	if _, err := sqlcdb.New(pool).GetGuildMemberByProfile(ctx, pMember.ProfileID); err == nil {
		t.Fatalf("expected member deleted after kick")
	}

	// c) Chủ bang (thành viên duy nhất còn lại) rời bang -> giải tán bang
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildLeave, nil, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("sole member leave failed: %s", res.ErrorMsg)
	}
	if _, err := sqlcdb.New(pool).GetGuildByID(ctx, gid); err == nil {
		t.Fatalf("expected guild deleted after sole member leaves")
	}
}

func TestGuildDonationCumulativeLimitParity(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	p := seedProfileForEconomy(t, ctx, pool, "overflow_user", 10000, 500000, 0)
	online := map[int64]bool{p.ProfileID: true}

	// Mua thẻ tạo bang & tạo bang
	buyCard := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardCreateID, 2, economy.GuildCardPrice, 1)
	economy.ApplyGuildOp(ctx, pool, cat, clk, p.ProfileID, protocol.MsgCBuyCosmetic, buyCard, false, online)
	wCreate := protocol.NewWriter(32)
	wCreate.WritePString("LimitGuild")
	wCreate.WritePString("LimitTeam")
	res := economy.ApplyGuildOp(ctx, pool, cat, clk, p.ProfileID, protocol.MsgCGuildCreate, wCreate.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("create guild failed: %s", res.ErrorMsg)
	}

	// Đẩy AllMerit của member lên gần MAX_INT32
	q := sqlcdb.New(pool)
	m, err := q.GetGuildMemberByProfile(ctx, p.ProfileID)
	if err != nil {
		t.Fatalf("GetGuildMemberByProfile: %v", err)
	}
	m.AllMerit = math.MaxInt32 - 5
	_ = q.UpdateGuildMember(ctx, sqlcdb.UpdateGuildMemberParams{
		ProfileID:        m.ProfileID,
		TeamID:           m.TeamID,
		TransferredAtSec: m.TransferredAtSec,
		Merit:            m.Merit,
		AllMerit:         m.AllMerit,
	})

	// Thử đóng góp 1 count (amount = 10 points), AllMerit sẽ vượt MaxInt32
	donate := encodeGuildBuyPayload(8, economy.GuildGoodsBase+economy.GuildDonationItem, 2, 100, 1)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, p.ProfileID, protocol.MsgCBuyCosmetic, donate, false, online)
	expectedErrMsg := "Tổng cống hiến sẽ vượt giới hạn 2.147.483.647 của giao thức. Chưa trừ tiền."
	if res.ErrorMsg != expectedErrMsg {
		t.Fatalf("expected exact overflow error %q, got: %q", expectedErrMsg, res.ErrorMsg)
	}
}

func TestGuildTeamPvEFlagAndDailyReset(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()

	pLeader := seedProfileForEconomy(t, ctx, pool, "tpve_g_lead", 10000, 500000, 0)
	pMember := seedProfileForEconomy(t, ctx, pool, "tpve_g_mem", 10000, 500000, 0)
	online := map[int64]bool{pLeader.ProfileID: true, pMember.ProfileID: true}

	// Create guild + default team (coin starts at 1000).
	buyCard := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardCreateID, 2, economy.GuildCardPrice, 1)
	res := economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCBuyCosmetic, buyCard, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("buy card failed: %s", res.ErrorMsg)
	}
	wCreate := protocol.NewWriter(32)
	wCreate.WritePString("PvEGuild")
	wCreate.WritePString("PvETeam")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildCreate, wCreate.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("create guild failed: %s", res.ErrorMsg)
	}
	gid := res.GuildID

	q := sqlcdb.New(pool)
	mLead, err := q.GetGuildMemberByProfile(ctx, pLeader.ProfileID)
	if err != nil {
		t.Fatalf("GetGuildMemberByProfile: %v", err)
	}
	teamID := mLead.TeamID

	// Recruit pMember into the same team.
	wApply := protocol.NewWriter(16)
	wApply.WriteU32(uint32(gid))
	wApply.WritePString("")
	wApply.WriteU8(0)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildApply, wApply.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("apply failed: %s", res.ErrorMsg)
	}
	wAccept := protocol.NewWriter(24)
	wAccept.WritePString(pMember.Name)
	wAccept.WriteU32(uint32(teamID))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildAcceptApply, wAccept.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("accept failed: %s", res.ErrorMsg)
	}

	// 1. Non-leader member cannot toggle C671.
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pMember.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{1}, false, online)
	if res.ErrorMsg == "" {
		t.Fatalf("expected non-leader C671 to fail")
	}

	// 2. Insufficient team coin (1000 < 2000) cannot open.
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{1}, false, online)
	if res.ErrorMsg == "" {
		t.Fatalf("expected insufficient team coin C671 to fail")
	}

	// 3. Seed team coin to 4500 -> open deducts 2000 -> coin=2500, ext_flag=1.
	team, err := q.GetGuildTeamByID(ctx, teamID)
	if err != nil {
		t.Fatalf("GetGuildTeamByID: %v", err)
	}
	if err := q.UpdateGuildTeam(ctx, sqlcdb.UpdateGuildTeamParams{
		ID: team.ID, Name: team.Name, LeaderProfileID: team.LeaderProfileID,
		Level: team.Level, Coin: 4500, Glory: team.Glory, Merit: team.Merit,
	}); err != nil {
		t.Fatalf("UpdateGuildTeam: %v", err)
	}

	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{1}, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("open C671 failed: %s", res.ErrorMsg)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 2500 || uint32(team.ExtFlag) != economy.TeamExtFlagOpenPvE {
		t.Fatalf("after open: coin=%d ext_flag=%d, want 2500, 1", team.Coin, team.ExtFlag)
	}

	// 4. Close sets TMEF_WILL_CLOSE_PVE (ext_flag=3), stays open today; re-open clears bit 2 without charging.
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{0}, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("close C671 failed: %s", res.ErrorMsg)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 2500 || uint32(team.ExtFlag) != (economy.TeamExtFlagOpenPvE|economy.TeamExtFlagWillClosePvE) {
		t.Fatalf("after close: coin=%d ext_flag=%d, want 2500, 3", team.Coin, team.ExtFlag)
	}
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{1}, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("re-open C671 failed: %s", res.ErrorMsg)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 2500 || uint32(team.ExtFlag) != economy.TeamExtFlagOpenPvE {
		t.Fatalf("after re-open same day: coin=%d ext_flag=%d, want 2500, 1", team.Coin, team.ExtFlag)
	}

	// 5. Advance 1 day while open -> lazy upkeep deducts 2000 (coin=500, ext_flag=1).
	clk.Advance(24 * time.Hour)
	_, _, open, err := economy.LoadProfileTeamPvEStatus(ctx, pool, cat, clk, pMember.ProfileID)
	if err != nil || !open {
		t.Fatalf("day+1 LoadProfileTeamPvEStatus = (open=%v, err=%v), want true, nil", open, err)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 500 || uint32(team.ExtFlag) != economy.TeamExtFlagOpenPvE {
		t.Fatalf("day+1 upkeep: coin=%d ext_flag=%d, want 500, 1", team.Coin, team.ExtFlag)
	}

	// 6. Advance another day when coin=500 < 2000 -> auto-closes (ext_flag=0).
	clk.Advance(24 * time.Hour)
	_, _, open, err = economy.LoadProfileTeamPvEStatus(ctx, pool, cat, clk, pMember.ProfileID)
	if err != nil || open {
		t.Fatalf("day+2 low coin LoadProfileTeamPvEStatus = (open=%v, err=%v), want false, nil", open, err)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 500 || team.ExtFlag != 0 {
		t.Fatalf("day+2 auto-close: coin=%d ext_flag=%d, want 500, 0", team.Coin, team.ExtFlag)
	}

	// 7. Re-fund, open, mark WILL_CLOSE, advance 1 day -> closes to 0 without deducting fee.
	_ = q.UpdateGuildTeam(ctx, sqlcdb.UpdateGuildTeamParams{
		ID: team.ID, Name: team.Name, LeaderProfileID: team.LeaderProfileID,
		Level: team.Level, Coin: 5000, Glory: team.Glory, Merit: team.Merit,
	})
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{1}, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("re-fund open failed: %s", res.ErrorMsg)
	}
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, pLeader.ProfileID, protocol.MsgCGuildChangeTeamPvEFlag, []byte{0}, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("mark close failed: %s", res.ErrorMsg)
	}
	clk.Advance(24 * time.Hour)
	_, _, open, err = economy.LoadProfileTeamPvEStatus(ctx, pool, cat, clk, pLeader.ProfileID)
	if err != nil || open {
		t.Fatalf("day+3 after WILL_CLOSE = (open=%v, err=%v), want false, nil", open, err)
	}
	team, _ = q.GetGuildTeamByID(ctx, teamID)
	if team.Coin != 3000 || team.ExtFlag != 0 {
		t.Fatalf("day+3 WILL_CLOSE reset: coin=%d ext_flag=%d, want 3000, 0", team.Coin, team.ExtFlag)
	}
}
