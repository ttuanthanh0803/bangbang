package economy_test

import (
	"context"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeBuySkinChip(batch uint8, skinID, coinType uint32) []byte {
	w := protocol.NewWriter(9)
	w.WriteU8(batch)
	w.WriteU32(skinID)
	w.WriteU32(coinType)
	return w.Bytes()
}

func encodeGetTankSkin(skinID uint32) []byte {
	w := protocol.NewWriter(4)
	w.WriteU32(skinID)
	return w.Bytes()
}

func hasFrameMsgID(frames [][]byte, msgID uint16) bool {
	for _, f := range frames {
		if protocol.FrameMsgID(f) == msgID {
			return true
		}
	}
	return false
}

func TestSkinGachaFramesTimedAndConvertE2E(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	// Give 2000 gold (Xu)
	prof := seedProfileForEconomy(t, ctx, pool, "skin_gacha_user", 2000, 0, 0)
	tankUUID := prof.SelectedTankUuid
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 0, Uuid: tankUUID, TankID: 10000001, Level: 1, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("InsertGarageTank: %v", err)
	}

	// 1. Single draw with Xu (99) +3 crit (roll=50 in [10, 160)), then batch draw with Xu (980) -> +1*10 = 13
	res1 := economy.BuyTankSkinChip(ctx, pool, cat, clk, prof.ProfileID, encodeBuySkinChip(0, 2901001, 1), false, func(int) int { return 50 })
	if res1.ErrorMsg != "" {
		t.Fatalf("C212 single cash failed: %s", res1.ErrorMsg)
	}
	if !hasFrameMsgID(res1.Frames, protocol.MsgSSkinChipResult) || !hasFrameMsgID(res1.Frames, protocol.MsgSCurrencyUpdate) {
		t.Fatalf("expected S1164 and S1039 in C212 response")
	}
	chips, err := q.ListSkinChipsByProfile(ctx, prof.ProfileID)
	if err != nil || len(chips) != 1 || chips[0].Schedule != 3 {
		t.Fatalf("expected schedule=3 after crit roll, got %+v (err=%v)", chips, err)
	}

	// Claim too early -> GetTankSkinNotComplete (no skin granted)
	early := economy.GetTankSkin(ctx, pool, cat, clk, prof.ProfileID, encodeGetTankSkin(2901001), false)
	if early.ErrorMsg == "" || !hasFrameMsgID(early.Frames, protocol.MsgSGetTankSkinResult) {
		t.Fatalf("expected early C213 to fail with S1165")
	}

	// 2. Grant 10 Skin Research Tokens (8000009) in container 3 and do batch draw hitting jackpot (roll=0 < 10 -> 150)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "tok-8000009", TemplateID: economy.SkinResearchTokenItemID, ExtFlag: 1, Count: 10, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert token 8000009: %v", err)
	}
	res2 := economy.BuyTankSkinChip(ctx, pool, cat, clk, prof.ProfileID, encodeBuySkinChip(1, 2901001, 7), false, func(int) int { return 0 })
	if res2.ErrorMsg != "" {
		t.Fatalf("C212 batch token jackpot failed: %s", res2.ErrorMsg)
	}
	chips, _ = q.ListSkinChipsByProfile(ctx, prof.ProfileID)
	if len(chips) != 1 || chips[0].Schedule != 150 {
		t.Fatalf("expected schedule=150 after jackpot, got %+v", chips)
	}

	// 3. Claim 2901001 (Bão Sa Mạc, IronMan quality 2) via C213
	claim := economy.GetTankSkin(ctx, pool, cat, clk, prof.ProfileID, encodeGetTankSkin(2901001), false)
	if claim.ErrorMsg != "" {
		t.Fatalf("C213 claim failed: %s", claim.ErrorMsg)
	}
	if !hasFrameMsgID(claim.Frames, protocol.MsgSGetTankSkinResult) || !hasFrameMsgID(claim.Frames, protocol.MsgSTankSkinChipInfo) {
		t.Fatalf("expected S1165 and S1163 after claim")
	}

	// 4. Equip 2901001 (one of the 110 exterior skins) via C207 -> must succeed!
	items, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	var skin1UUID string
	for _, it := range items {
		if it.Container == 6 && it.TemplateID == 2901001 && it.Count > 0 {
			skin1UUID = it.Uuid
		}
	}
	if skin1UUID == "" {
		t.Fatal("expected 2901001 in container 6")
	}
	w207 := protocol.NewWriter(8 + len(tankUUID) + len(skin1UUID))
	w207.WritePString(tankUUID)
	w207.WritePString(skin1UUID)
	w207.WriteU8(0)
	if eq := economy.ApplyTankSkin(ctx, pool, cat, clk, prof.ProfileID, w207.Bytes(), false); eq.ErrorMsg != "" {
		t.Fatalf("C207 equip 2901001 failed: %s", eq.ErrorMsg)
	}

	// 5. Buying chip for owned permanent skin 2901001 must fail (owned skin)
	dupChip := economy.BuyTankSkinChip(ctx, pool, cat, clk, prof.ProfileID, encodeBuySkinChip(0, 2901001, 1), false, nil)
	if dupChip.ErrorMsg == "" {
		t.Fatal("expected C212 on owned permanent skin to fail")
	}

	// 6. C155 duplicate skin convert (recipe 101: 26x 3000151 + 10000 silver -> 2901001) must reject!
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "ticket-3000151", TemplateID: 3000151, ExtFlag: 1, Count: 100, CreateTime: 1700000000, SlotNo: 1,
	}); err != nil {
		t.Fatalf("Insert ticket 3000151: %v", err)
	}
	w155 := protocol.NewWriter(10)
	w155.WriteU16(1)
	w155.WriteU32(101)
	w155.WriteU32(1)
	dup155 := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCExchangeCrystal, w155.Bytes(), false, nil)
	if dup155.ErrorMsg == "" {
		t.Fatal("expected C155 duplicate permanent skin exchange to fail")
	}

	// 7. Simulate C213 duplicate conversion (insert schedule=150 for 2901001 and claim -> S1185 + 3000151)
	if err := q.UpsertSkinChip(ctx, sqlcdb.UpsertSkinChipParams{ProfileID: prof.ProfileID, SkinItemID: 2901001, Schedule: 150}); err != nil {
		t.Fatalf("UpsertSkinChip: %v", err)
	}
	dupClaim := economy.GetTankSkin(ctx, pool, cat, clk, prof.ProfileID, encodeGetTankSkin(2901001), false)
	if dupClaim.ErrorMsg != "" || !hasFrameMsgID(dupClaim.Frames, protocol.MsgSRepeatGiveTankSkin) {
		t.Fatalf("expected C213 duplicate claim to emit S1185, err=%s", dupClaim.ErrorMsg)
	}

	// 8. Automatic Purple/Orange frames + timed skin expiry cleanup:
	// Add timed quality-3 skin 2900112 (expires at +100s) -> 2 different qualities (4+3) -> Purple (1)
	expAt := int32(clk.Now().Unix() + 100)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 6, Uuid: "timed-skin-2900112", TemplateID: 2900112, ExtFlag: 1, Count: 1, LifeTime: expAt, CreateTime: 1700000000, SlotNo: 1,
	}); err != nil {
		t.Fatalf("Insert timed skin: %v", err)
	}
	if err := economy.CleanupExpiredSkinsTxForTest(ctx, pool, cat, prof.ProfileID, clk.Now().Unix()); err != nil {
		t.Fatalf("Recompute frame: %v", err)
	}
	tk, _ := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: tankUUID})
	if tk.SkinFrameType != 1 {
		t.Fatalf("expected Purple SkinFrameType=1 with qualities 4+3, got %d", tk.SkinFrameType)
	}

	// Equip timed skin 2900112 while active
	w207t := protocol.NewWriter(8 + len(tankUUID) + len("timed-skin-2900112"))
	w207t.WritePString(tankUUID)
	w207t.WritePString("timed-skin-2900112")
	w207t.WriteU8(0)
	if eq := economy.ApplyTankSkin(ctx, pool, cat, clk, prof.ProfileID, w207t.Bytes(), false); eq.ErrorMsg != "" {
		t.Fatalf("C207 equip active timed skin failed: %s", eq.ErrorMsg)
	}

	// Add quality-5 (SSS) skin 2900121 -> 3 different qualities (4+3+5) + SSS -> Orange (2)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 6, Uuid: "perm-sss-2900121", TemplateID: 2900121, ExtFlag: 1, Count: 1, LifeTime: 0, CreateTime: 1700000000, SlotNo: 2,
	}); err != nil {
		t.Fatalf("Insert SSS skin: %v", err)
	}
	if err := economy.CleanupExpiredSkinsTxForTest(ctx, pool, cat, prof.ProfileID, clk.Now().Unix()); err != nil {
		t.Fatalf("Recompute orange frame: %v", err)
	}
	tk, _ = q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: tankUUID})
	if tk.SkinFrameType != 2 {
		t.Fatalf("expected Orange SkinFrameType=2 with qualities 4+3+5, got %d", tk.SkinFrameType)
	}

	// Advance clock past expiry (+200s) -> timed skin 2900112 deleted, tank ExternalID reset to 0, frame drops from Orange (2) to Purple (1) (qualities 4+5)
	clk.Advance(200 * time.Second)
	cleanFrames, err := economy.CleanupExpiredSkins(ctx, pool, cat, prof.ProfileID, clk.Now().Unix())
	if err != nil {
		t.Fatalf("CleanupExpiredSkins: %v", err)
	}
	if !hasFrameMsgID(cleanFrames, protocol.MsgSInventoryDelete) || !hasFrameMsgID(cleanFrames, protocol.MsgSTankUpdate) {
		t.Fatalf("expected S1103 and S1151 on timed skin expiry")
	}
	tk, _ = q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: tankUUID})
	if tk.ExternalID != 0 {
		t.Fatalf("expected ExternalID reset to 0 after timed skin expired, got %d", tk.ExternalID)
	}
	if tk.SkinFrameType != 1 {
		t.Fatalf("expected SkinFrameType=1 (qualities 2+5) after timed skin expired, got %d", tk.SkinFrameType)
	}
}

func TestBlockedSkin10142MaintenanceLockAndCleanup(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "spider_lock_u", 0, 10000, 0)
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 1, Uuid: "spider-tank-1", TankID: 10000008, Level: 1,
		ExtFlag: 2, ExternalID: 10142, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("InsertGarageTank: %v", err)
	}
	if err := q.UpdateProfileSelectedTank(ctx, sqlcdb.UpdateProfileSelectedTankParams{
		ProfileID: prof.ProfileID, SelectedTankUuid: "spider-tank-1", TankID: 10000008, TankLevel: 1, TankExt: 10142,
	}); err != nil {
		t.Fatalf("UpdateProfileSelectedTank: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 6, Uuid: "spider-skin-2900802", TemplateID: 2900802,
		ExtFlag: 1, Count: 1, LifeTime: 0, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}

	// 1. C207 refuses to equip maintenance-locked skin 10142.
	w207 := protocol.NewWriter(8 + len("spider-tank-1") + len("spider-skin-2900802"))
	w207.WritePString("spider-tank-1")
	w207.WritePString("spider-skin-2900802")
	w207.WriteU8(0)
	if eq := economy.ApplyTankSkin(ctx, pool, cat, clk, prof.ProfileID, w207.Bytes(), false); eq.ErrorMsg == "" {
		t.Fatal("expected C207 to reject maintenance-locked skin 10142")
	}

	// 2. CleanupExpiredSkins clears already-equipped 10142 from tank and profile, while keeping skin in bag.
	cleanFrames, err := economy.CleanupExpiredSkins(ctx, pool, cat, prof.ProfileID, clk.Now().Unix())
	if err != nil {
		t.Fatalf("CleanupExpiredSkins: %v", err)
	}
	if !hasFrameMsgID(cleanFrames, protocol.MsgSTankUpdate) {
		t.Fatalf("expected S1151 tank update when clearing blocked skin")
	}
	tk, _ := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: "spider-tank-1"})
	if tk.ExternalID != 0 {
		t.Fatalf("garage tank ExternalID = %d, want 0", tk.ExternalID)
	}
	gotProf, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if gotProf.TankExt != 0 {
		t.Fatalf("profile TankExt = %d, want 0", gotProf.TankExt)
	}
	items, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	kept := false
	for _, it := range items {
		if it.Container == 6 && it.Uuid == "spider-skin-2900802" && it.Count > 0 {
			kept = true
		}
	}
	if !kept {
		t.Fatal("expected blocked skin item 2900802 to remain preserved in container 6")
	}
}
