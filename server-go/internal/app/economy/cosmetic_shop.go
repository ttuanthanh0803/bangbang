package economy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const cosmeticPriceSilver = 100

var cosmeticCapacities = map[int]int{
	4: 100,
	7: 80,
}

type cosmeticCatalogEntry struct {
	ID        int `json:"id"`
	Container int `json:"container"`
	Label     int `json:"label"`
}

// CosmeticResult captures the wire frames and resulting avatar/decorate state after C250/C153.
type CosmeticResult struct {
	Frames     [][]byte
	Avatar     int32
	DecorateID int32
	ErrorMsg   string
	VIPChanged bool
}

func cosmeticCatalogMap(cat *gamedata.Catalog) (map[int]cosmeticCatalogEntry, error) {
	if cat == nil {
		return nil, errors.New("catalog unavailable")
	}
	var raw map[string]cosmeticCatalogEntry
	if err := json.Unmarshal(cat.CosmeticShopCatalog(), &raw); err != nil {
		return nil, err
	}
	out := make(map[int]cosmeticCatalogEntry, len(raw))
	for k, v := range raw {
		if id, err := strconv.Atoi(k); err == nil {
			if v.ID == 0 {
				v.ID = id
			}
			out[id] = v
		}
	}
	return out, nil
}

// ApplyCosmeticBuy executes an atomic C250 permanent avatar/decorate purchase for 100 silver.
func ApplyCosmeticBuy(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.")
	}
	if normRes, handled := tryNormalShopBuy(ctx, pool, cat, clk, profileID, payload); handled {
		return normRes
	}
	tplID, err := protocol.DecodeCosmeticBuy(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error())
	}
	cosMap, err := cosmeticCatalogMap(cat)
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Danh mục shop chưa sẵn sàng.")
	}
	entry, ok := cosMap[int(tplID)]
	if !ok {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Món này chưa đủ tài nguyên để mở bán.")
	}
	capLimit := cosmeticCapacities[entry.Container]
	if capLimit <= 0 {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Túi không hỗ trợ vật phẩm này.")
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		occupied := make(map[int16]bool)
		for _, it := range items {
			if int(it.Container) != entry.Container {
				continue
			}
			if it.TemplateID == int32(tplID) && it.Count > 0 {
				return errors.New("Bạn đã sở hữu món này vĩnh viễn, không cần mua lại.")
			}
			occupied[it.SlotNo] = true
		}
		freeSlot := int16(-1)
		for s := int16(0); int(s) < capLimit; s++ {
			if !occupied[s] {
				freeSlot = s
				break
			}
		}
		if freeSlot < 0 {
			return errors.New("Túi avatar/nền đã đầy.")
		}

		refID := fmt.Sprintf("cosmetic_buy:%d:%d", profileID, tplID)
		if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencySilver, -cosmeticPriceSilver, "cosmetic_buy", refID); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return errors.New("Bạn không đủ 100 bạc.")
			}
			return err
		}

		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		itemUUID := "cosmetic-" + hex.EncodeToString(rnd[:])
		nowSec := int32(clk.Now().Unix())
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  profileID,
			Container:  int32(entry.Container),
			Uuid:       itemUUID,
			TemplateID: int32(tplID),
			Count:      1,
			CreateTime: nowSec,
			SlotNo:     freeSlot,
		}); err != nil {
			return err
		}

		wireItem := protocol.InventoryItem{
			UUID:       itemUUID,
			TemplateID: tplID,
			Count:      1,
			CreateTime: uint32(nowSec),
			SlotNo:     freeSlot,
		}
		res.Avatar = profile.Avatar
		res.DecorateID = profile.DecorateID
		res.Frames = [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(uint32(entry.Container), []protocol.InventoryItem{wireItem}, 2)),
			protocol.EncodeTip(uint32(protocol.MsgCBuyCosmetic), "Đã mua vĩnh viễn. Vào Túi đồ để chọn sử dụng."),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error())
	}
	return res
}

// ApplyCosmeticUse equips or unequips an owned permanent avatar/background (C153)
// or opens boxes/eggs if container is grocery (container 2).
func ApplyCosmeticUse(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	charUUID string,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	useReq, err := protocol.DecodeItemUse(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, "Yêu cầu shop không hợp lệ.")
	}

	if useReq.Container == 2 {
		if inRestrictedPhase {
			return cosmeticErr(protocol.MsgCUseItem, "Hãy về sảnh hoặc phòng chờ để mở trứng và sử dụng vật phẩm.")
		}
		if useReq.Slot < 0 {
			return cosmeticErr(protocol.MsgCUseItem, "Yêu cầu sử dụng không hợp lệ.")
		}
		return applyBoxOpen(ctx, pool, cat, profileID, useReq)
	}

	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCUseItem, "Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.")
	}
	minSlot := int16(0)
	if useReq.Container == 7 {
		minSlot = -1
	}
	if (useReq.Container != 4 && useReq.Container != 7) || useReq.Slot < minSlot || (useReq.Count != 0 && useReq.Count != 1) || useReq.AutoUse != 0 || (useReq.Target != "" && useReq.Target != charUUID) {
		return cosmeticErr(protocol.MsgCUseItem, "Chỉ hỗ trợ chọn avatar/nền đã sở hữu cho nhân vật của bạn.")
	}

	container := useReq.Container
	slot := useReq.Slot
	cosMap, err := cosmeticCatalogMap(cat)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, "Danh mục shop chưa sẵn sàng.")
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var contItems []sqlcdb.InventoryItem
		var target *sqlcdb.InventoryItem
		for _, it := range items {
			if uint32(it.Container) != container {
				continue
			}
			contItems = append(contItems, it)
			if it.SlotNo == slot && it.Count > 0 {
				copyIt := it
				target = &copyIt
			}
		}
		removing := container == 7 && slot == -1
		if !removing && (target == nil || target.LifeTime != 0) {
			return errors.New("Không tìm thấy avatar/nền vĩnh viễn trong túi.")
		}
		if !removing {
			entry, ok := cosMap[int(target.TemplateID)]
			if !ok || uint32(entry.Container) != container {
				return errors.New("Món này chưa đủ tài nguyên để sử dụng.")
			}
		}

		newVal := int32(0)
		if !removing {
			newVal = target.TemplateID
		}
		if container == 4 {
			profile.Avatar = newVal
		} else {
			profile.DecorateID = newVal
		}
		if err := q.UpdateProfileCosmetic(ctx, sqlcdb.UpdateProfileCosmeticParams{
			ProfileID:  profileID,
			Avatar:     profile.Avatar,
			DecorateID: profile.DecorateID,
		}); err != nil {
			return err
		}

		wireItems := make([]protocol.InventoryItem, 0, len(contItems))
		for _, it := range contItems {
			nextFlag := it.ExtFlag &^ 32
			if target != nil && it.Uuid == target.Uuid {
				nextFlag |= 32
			}
			if nextFlag != it.ExtFlag {
				if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
					ProfileID: profileID,
					Container: it.Container,
					Uuid:      it.Uuid,
					Count:     it.Count,
					ExtFlag:   nextFlag,
				}); err != nil {
					return err
				}
				it.ExtFlag = nextFlag
			}
			wireItems = append(wireItems, dbItemToWire(it))
		}

		var notifyFrame []byte
		if container == 4 {
			notifyFrame = protocol.EncodeAvatarUpdate(uint32(profile.Avatar))
		} else {
			notifyFrame = protocol.EncodeDecorateUpdate(uint32(profile.DecorateID))
		}
		res.Avatar = profile.Avatar
		res.DecorateID = profile.DecorateID
		res.Frames = [][]byte{
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(container, wireItems, 1)),
			notifyFrame,
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, err.Error())
	}
	return res
}

func aggregateGrants(grants []BoxRewardGrant) []BoxRewardGrant {
	var result []BoxRewardGrant
	indexMap := make(map[string]int)
	for _, g := range grants {
		key := fmt.Sprintf("%s:%v", g.Kind, g.ID)
		if idx, exists := indexMap[key]; exists {
			result[idx].Quantity += g.Quantity
		} else {
			indexMap[key] = len(result)
			result = append(result, g)
		}
	}
	return result
}

func useTankCard(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	shopCat *NormalShopCatalog,
	profileID int64,
	profile sqlcdb.Profile,
	target *sqlcdb.InventoryItem,
	garage []sqlcdb.GarageTank,
	items []sqlcdb.InventoryItem,
	itemRow gamedata.Row,
) (CosmeticResult, error) {
	tid, err := strconv.Atoi(itemRow["iReuseA"])
	if err != nil || tid <= 0 {
		return CosmeticResult{}, errors.New("Thẻ Tank này có cấu hình xe không hợp lệ.")
	}
	for _, t := range garage {
		if int(t.TankID) == tid && t.ContType == 0 {
			return CosmeticResult{}, errors.New("Bạn đã sở hữu xe tank này trong Gara rồi.")
		}
	}

	flags := uint32(target.ExtFlag)
	if flags&2 != 0 {
		return CosmeticResult{}, errors.New("Vật phẩm đang khóa bảo vệ; không sử dụng.")
	}

	refConsume := shopItemRef{
		Container:    int(target.Container),
		UUID:         target.Uuid,
		TemplateID:   uint32(target.TemplateID),
		Count:        int(target.Count),
		SlotNo:       int(target.SlotNo),
		ConsumeCount: 1,
	}

	commitBranch := plannedBranch{
		outcome: "use_tank_card",
		grants: []BoxRewardGrant{{
			Kind:     "tank",
			ID:       tid,
			Quantity: 1,
		}},
		consume: &refConsume,
	}

	opID := fmt.Sprintf("use-card-%d-%d", profileID, time.Now().UnixNano())
	nativeFrames, err := commitShopBranch(ctx, q, cat, clock.NewReal(), profileID, opID, &profile, &items, &garage, commitBranch, shopCat)
	if err != nil {
		return CosmeticResult{}, err
	}

	tankName := itemRow["szName"]
	if baseRow, bErr := cat.TableRow("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(tid)}); bErr == nil && baseRow["szName"] != "" {
		tankName = baseRow["szName"]
	}

	settleFrame := protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
		OpType:  3,
		TankIDs: []uint32{uint32(tid)},
		IsShow:  1,
	})
	nativeFrames = append(nativeFrames, settleFrame)

	tipMsg := fmt.Sprintf("Kích hoạt Thẻ Tank thành công: Nhận được Tank %s!", tankName)
	tipFrame := protocol.EncodeTip(uint32(protocol.MsgCUseItem), tipMsg)
	nativeFrames = append(nativeFrames, tipFrame)

	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     nativeFrames,
	}, nil
}

func validateConsumableItem(target *sqlcdb.InventoryItem, reqCount int32) (int, error) {
	flags := uint32(target.ExtFlag)
	if flags&2 != 0 {
		return 0, errors.New("Vật phẩm/trợ thủ đang khóa bảo vệ; không sử dụng.")
	}
	if flags&^uint32(17) != 0 {
		return 0, errors.New("Vật phẩm đang có cờ bảo vệ/trạng thái chưa hỗ trợ; chưa sử dụng.")
	}
	if target.LifeTime != 0 {
		return 0, errors.New("Chưa hỗ trợ sử dụng vật phẩm có thời hạn.")
	}
	batchLimit := 1
	if reqCount <= 0 {
		batchLimit = int(target.Count)
	} else {
		batchLimit = int(reqCount)
		if batchLimit > int(target.Count) {
			batchLimit = int(target.Count)
		}
	}
	if batchLimit <= 0 {
		return 0, errors.New("Số lượng sử dụng không hợp lệ.")
	}
	return batchLimit, nil
}

func consumeInventoryItemTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	profileID int64,
	items *[]sqlcdb.InventoryItem,
	targetUUID string,
	container int32,
	consumeQty int32,
) ([][]byte, error) {
	for i := range *items {
		it := &(*items)[i]
		if it.Container != container || it.Uuid != targetUUID {
			continue
		}
		if it.Count < consumeQty {
			return nil, errors.New("Số lượng vật phẩm không đủ.")
		}
		if it.Count <= consumeQty {
			slot := it.SlotNo
			uid := it.Uuid
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: it.Container,
				Uuid:      it.Uuid,
			}); err != nil {
				return nil, err
			}
			*items = append((*items)[:i], (*items)[i+1:]...)
			return [][]byte{protocol.EncodeInventoryDelete(uint32(container), []int16{slot}, []string{uid})}, nil
		}
		it.Count -= consumeQty
		if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
			ProfileID: profileID,
			Container: it.Container,
			Uuid:      it.Uuid,
			Count:     it.Count,
			ExtFlag:   it.ExtFlag,
		}); err != nil {
			return nil, err
		}
		return [][]byte{protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(container), []protocol.InventoryItem{dbItemToWire(*it)}, 2),
		)}, nil
	}
	return nil, errors.New("Không tìm thấy vật phẩm trong ô đã chọn.")
}

func useGuildContribCard(
	ctx context.Context,
	q *sqlcdb.Queries,
	clk clock.Clock,
	profileID int64,
	profile sqlcdb.Profile,
	items *[]sqlcdb.InventoryItem,
	target *sqlcdb.InventoryItem,
	reqCount int32,
	itemRow gamedata.Row,
) (CosmeticResult, error) {
	usedCount, err := validateConsumableItem(target, reqCount)
	if err != nil {
		return CosmeticResult{}, err
	}
	mine, err := q.GetGuildMemberByProfile(ctx, profileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CosmeticResult{}, errors.New("Bạn chưa tham gia Guild.")
		}
		return CosmeticResult{}, err
	}
	g, err := q.GetGuildByIDForUpdate(ctx, mine.GuildID)
	if err != nil {
		return CosmeticResult{}, err
	}
	var t sqlcdb.GuildTeam
	hasTeam := mine.TeamID > 0
	if hasTeam {
		t, err = q.GetGuildTeamByID(ctx, mine.TeamID)
		if err != nil {
			return CosmeticResult{}, err
		}
	}

	guildCoinPer := int64(atoiDef(itemRow["iReuseA"]))
	meritPer := int64(atoiDef(itemRow["iReuseB"]))
	if meritPer <= 0 {
		meritPer = guildCoinPer
	}
	if guildCoinPer <= 0 && meritPer <= 0 {
		return CosmeticResult{}, errors.New("Thẻ cống hiến Guild chưa có cấu hình hợp lệ.")
	}
	guildCoinAdd := guildCoinPer * int64(usedCount)
	meritAdd := meritPer * int64(usedCount)

	if g.Coin < 0 || g.Coin > math.MaxInt32-guildCoinAdd ||
		mine.Merit < 0 || mine.Merit > math.MaxInt32-meritAdd ||
		mine.AllMerit < 0 || mine.AllMerit > math.MaxInt32-meritAdd ||
		(hasTeam && (t.Merit < 0 || t.Merit > math.MaxInt32-meritAdd)) {
		return CosmeticResult{}, errors.New("Quỹ hoặc cống hiến Guild sẽ vượt giới hạn tối đa.")
	}

	frames, err := consumeInventoryItemTx(ctx, q, profileID, items, target.Uuid, target.Container, int32(usedCount))
	if err != nil {
		return CosmeticResult{}, err
	}

	g.Coin += guildCoinAdd
	mine.Merit += meritAdd
	mine.AllMerit += meritAdd

	if err := saveGuildTx(ctx, q, g); err != nil {
		return CosmeticResult{}, err
	}
	if hasTeam {
		t.Merit += meritAdd
		if err := saveGuildTeamTx(ctx, q, t); err != nil {
			return CosmeticResult{}, err
		}
	}
	if err := q.UpdateGuildMember(ctx, sqlcdb.UpdateGuildMemberParams{
		ProfileID:        mine.ProfileID,
		TeamID:           mine.TeamID,
		TransferredAtSec: mine.TransferredAtSec,
		Merit:            mine.Merit,
		AllMerit:         mine.AllMerit,
	}); err != nil {
		return CosmeticResult{}, err
	}

	day := clk.Now().UTC().Format("2006-01-02")
	if guildFrames, gErr := BuildGuildSnapshot(ctx, q, profileID, day, nil); gErr == nil {
		frames = append(frames, guildFrames...)
	}
	frames = append(frames, protocol.EncodeTip(
		uint32(protocol.MsgCUseItem),
		fmt.Sprintf("Đóng góp thành công +%d quỹ Guild, +%d cống hiến!", guildCoinAdd, meritAdd),
	))
	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     frames,
	}, nil
}

func useExpCard(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	profile sqlcdb.Profile,
	items *[]sqlcdb.InventoryItem,
	target *sqlcdb.InventoryItem,
	reqCount int32,
	itemRow gamedata.Row,
) (CosmeticResult, error) {
	usedCount, err := validateConsumableItem(target, reqCount)
	if err != nil {
		return CosmeticResult{}, err
	}
	expPer := atoiDef(itemRow["iReuseA"])
	if expPer <= 0 {
		return CosmeticResult{}, errors.New("Thẻ kinh nghiệm chưa có cấu hình hợp lệ.")
	}
	totalExp64 := int64(expPer) * int64(usedCount)
	if totalExp64 <= 0 || totalExp64 > math.MaxInt32 {
		return CosmeticResult{}, errors.New("Số lượng kinh nghiệm vượt giới hạn.")
	}
	totalExp := int(totalExp64)
	frames, err := consumeInventoryItemTx(ctx, q, profileID, items, target.Uuid, target.Container, int32(usedCount))
	if err != nil {
		return CosmeticResult{}, err
	}

	oldLevel := max(1, int(profile.Level))
	newLevel := oldLevel
	newExp64 := int64(profile.Exp) + totalExp64
	if cat != nil {
		for {
			row, rErr := cat.TableRow("CharLevelTemplate_table.xml", map[string]string{"nLevel": strconv.Itoa(newLevel)})
			if rErr != nil {
				break
			}
			need := int64(atoiDef(strings.TrimSpace(row["iNeedExp"])))
			if need <= 0 || newExp64 < need {
				break
			}
			newExp64 -= need
			newLevel++
		}
	}
	if newExp64 > math.MaxInt32 {
		newExp64 = math.MaxInt32
	}
	newExp := int(newExp64)
	if _, err := q.UpdateProfileLevelAndExp(ctx, sqlcdb.UpdateProfileLevelAndExpParams{
		ProfileID: profileID,
		Level:     int16(newLevel),
		Exp:       int32(newExp),
	}); err != nil {
		return CosmeticResult{}, err
	}

	frames = append(frames, protocol.EncodeNotifyCharExp(uint32(newExp), int32(totalExp), 1))
	if newLevel > oldLevel {
		frames = append(frames, protocol.EncodeNotifyAddLevel(uint32(profileID), uint32(newLevel), 1))
	}
	frames = append(frames,
		protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
			OpType: 3,
			Exp:    int32(totalExp),
			IsShow: 1,
		}),
		protocol.EncodeTip(uint32(protocol.MsgCUseItem), fmt.Sprintf("Sử dụng thành công: +%d EXP!", totalExp)),
	)
	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     frames,
	}, nil
}

func useVoucherCard(
	ctx context.Context,
	q *sqlcdb.Queries,
	profileID int64,
	profile sqlcdb.Profile,
	items *[]sqlcdb.InventoryItem,
	target *sqlcdb.InventoryItem,
	reqCount int32,
	itemRow gamedata.Row,
) (CosmeticResult, error) {
	usedCount, err := validateConsumableItem(target, reqCount)
	if err != nil {
		return CosmeticResult{}, err
	}
	amountPer := int64(atoiDef(itemRow["iReuseB"]))
	if itemRow["nType"] == "50" {
		// Global gift pool prize card (5000001): iReuseA=100, iReuseB=10 -> 1000 voucher.
		if amountPer <= 10 {
			amountPer = 1000
		}
	}
	if amountPer <= 0 {
		return CosmeticResult{}, errors.New("Thẻ xu khóa chưa có cấu hình hợp lệ.")
	}
	totalVoucher := amountPer * int64(usedCount)
	if totalVoucher <= 0 || totalVoucher > math.MaxInt32 {
		return CosmeticResult{}, errors.New("Số lượng Xu Khóa vượt giới hạn.")
	}
	frames, err := consumeInventoryItemTx(ctx, q, profileID, items, target.Uuid, target.Container, int32(usedCount))
	if err != nil {
		return CosmeticResult{}, err
	}
	opID := fmt.Sprintf("use-voucher-%d-%d", profileID, time.Now().UnixNano())
	if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencyVoucher, totalVoucher, "use_voucher_card", opID); err != nil {
		return CosmeticResult{}, err
	}

	outFrames := append([][]byte{protocol.EncodeCurrencyUpdate(CurrenciesOf(profile))}, frames...)
	outFrames = append(outFrames,
		protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
			OpType: 3,
			Gift:   int32(totalVoucher),
			IsShow: 1,
		}),
		protocol.EncodeTip(uint32(protocol.MsgCUseItem), fmt.Sprintf("Nhận thành công %d Xu Khóa!", totalVoucher)),
	)
	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     outFrames,
	}, nil
}

func applyBoxOpen(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	req protocol.ItemUseRequest,
) CosmeticResult {
	slog.Info("c_use_item request",
		"profile_id", profileID,
		"container", req.Container,
		"slot", req.Slot,
		"count", req.Count,
	)
	if cat == nil {
		return cosmeticErr(protocol.MsgCUseItem, "Danh mục shop chưa sẵn sàng.")
	}
	shopCat, err := LoadNormalShopCatalog(cat)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, "Danh mục shop chưa sẵn sàng.")
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}

		var target *sqlcdb.InventoryItem
		for i := range items {
			if items[i].Container == int32(req.Container) && items[i].SlotNo == req.Slot && items[i].Count > 0 {
				target = &items[i]
				break
			}
		}
		if target == nil && req.Slot < 0 {
			for i := range items {
				if items[i].Container == int32(req.Container) && items[i].Count > 0 {
					if _, _, needsHammer := requiredHammerForBox(cat, int(items[i].TemplateID)); needsHammer {
						continue
					}
					if _, exists := resolveShopBox(shopCat, cat, int(items[i].TemplateID)); exists {
						target = &items[i]
						break
					}
				}
			}
		}
		if target == nil {
			return errors.New("Không tìm thấy vật phẩm trong ô đã chọn.")
		}

		// Check direct-use ItemTemplate nType handlers before box resolution.
		if cat != nil {
			if itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(target.TemplateID))}); err == nil {
				switch itemRow["nType"] {
				case "46":
					cardRes, cErr := useTankCard(ctx, q, cat, shopCat, profileID, profile, target, garage, items, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				case "22", "54":
					cardRes, cErr := useVIPCard(ctx, q, cat, clock.NewReal(), profileID, profile, target, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				case "42":
					cardRes, cErr := useCashbackCard(ctx, q, cat, clock.NewReal(), profileID, profile, target, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				case "44":
					cardRes, cErr := useGuildContribCard(ctx, q, clock.NewReal(), profileID, profile, &items, target, req.Count, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				case "25":
					cardRes, cErr := useExpCard(ctx, q, cat, profileID, profile, &items, target, req.Count, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				case "50", "51":
					cardRes, cErr := useVoucherCard(ctx, q, profileID, profile, &items, target, req.Count, itemRow)
					if cErr != nil {
						return cErr
					}
					res = cardRes
					return nil
				}
			}
		}

		box, ok := resolveShopBox(shopCat, cat, int(target.TemplateID))
		if !ok {
			slog.Warn("c_use_item unsupported",
				"profile_id", profileID,
				"template_id", target.TemplateID,
				"container", target.Container,
				"slot_no", target.SlotNo,
				"boxes_count", len(shopCat.Boxes),
				"revision", shopCat.Revision,
			)
			return errors.New("Vật phẩm này chưa có cơ chế sử dụng được hỗ trợ.")
		}

		batchLimit, err := validateConsumableItem(target, req.Count)
		if err != nil {
			return err
		}

		// Some boxes (e.g. iReuseB pointing to an nType=34 hammer) require 1 hammer per open.
		var requiredHammerID int
		if hID, hName, needsHammer := requiredHammerForBox(cat, int(target.TemplateID)); needsHammer {
			requiredHammerID = hID
			hammerAvail := 0
			for _, it := range items {
				if it.Container == 2 && int(it.TemplateID) == requiredHammerID && it.Count > 0 && (uint32(it.ExtFlag)&2) == 0 && it.LifeTime == 0 {
					hammerAvail += int(it.Count)
				}
			}
			if hammerAvail <= 0 {
				return fmt.Errorf("Cần có %s để mở vật phẩm này.", hName)
			}
			if batchLimit > hammerAvail {
				batchLimit = hammerAvail
			}
		}

		ref := shopItemRef{
			Container:  int(target.Container),
			UUID:       target.Uuid,
			TemplateID: uint32(target.TemplateID),
			Count:      int(target.Count),
			SlotNo:     int(target.SlotNo),
		}

		branches, err := buildBoxBranches(box, &ref)
		if err != nil {
			return err
		}

		if !box.AllowSameContainer {
			for _, br := range branches {
				for _, g := range br.grants {
					if g.Kind == "item" {
						desc := resolveRewardDesc(shopCat, cat, g.Kind, g.ID)
						if desc.Container == ref.Container {
							return errors.New("Hộp có phần thưởng cùng ngăn chưa được kiểm tra; chưa mở hộp.")
						}
					}
				}
			}
		}

		for _, g := range box.MainRewards {
			desc := resolveRewardDesc(shopCat, cat, g.Kind, g.ID)
			switch g.Kind {
			case "tank":
				tid, _ := grantIDInt(g.ID)
				tankOwned := false
				for _, t := range garage {
					if int(t.TankID) == tid && t.ContType == 0 {
						tankOwned = true
						break
					}
				}
				if tankOwned {
					hasCard := false
					if cat != nil {
						_, _, hasCard = cat.FindTankCardItem(tid)
					}
					if !hasCard {
						return errors.New("Bạn đã sở hữu phần thưởng vĩnh viễn trong hộp.")
					}
				}
			case "item":
				if !desc.Unique {
					continue
				}
				iid, _ := grantIDInt(g.ID)
				for _, it := range items {
					if int(it.TemplateID) == iid && it.Count > 0 && it.LifeTime == 0 {
						return errors.New("Bạn đã sở hữu phần thưởng vĩnh viễn trong hộp.")
					}
				}
			}
		}

		// Pre-flight check: ensure at least one egg can be opened under all potential branches.
		refSingle := ref
		refSingle.ConsumeCount = 1
		for _, br := range branches {
			sim := cloneSimState(profile, items, garage)
			if err := simulateConsumeBox(&sim, &refSingle); err != nil {
				return err
			}
			effectiveBrGrants := make([]BoxRewardGrant, len(br.grants))
			copy(effectiveBrGrants, br.grants)
			for gIdx, g := range effectiveBrGrants {
				if g.Kind == "tank" {
					tid, _ := grantIDInt(g.ID)
					tankOwned := false
					for _, gt := range sim.garage {
						if int(gt.TankID) == tid && gt.ContType == 0 {
							tankOwned = true
							break
						}
					}
					if tankOwned {
						if cardID, _, hasCard := cat.FindTankCardItem(tid); hasCard {
							effectiveBrGrants[gIdx] = BoxRewardGrant{
								Kind:     "item",
								ID:       cardID,
								Quantity: 1,
							}
						}
					}
				}
			}
			if err := simulateGrants(&sim, effectiveBrGrants, shopCat, cat); err != nil {
				var se *shopError
				if errors.As(err, &se) {
					if se.code == "already_owned" {
						return errors.New("Bạn đã sở hữu phần thưởng vĩnh viễn trong hộp. Hộp được giữ nguyên; không quay lại hoặc đổi thành vật phẩm khác.")
					}
					if se.code == "bag_full" {
						return errors.New("Cần đủ chỗ cho mọi phần thưởng có thể nhận. Dọn túi rồi mở lại; hộp được giữ nguyên.")
					}
					if se.code == "wallet_overflow" {
						return errors.New("Ví sẽ vượt giới hạn; hộp được giữ nguyên.")
					}
				}
				return err
			}
		}

		// Simulation and execution loop for batch open.
		// Duplicate tanks won in the batch are automatically converted to Thẻ Tank in bag.
		sim := cloneSimState(profile, items, garage)
		var actualOpened int
		var chosenGrants []BoxRewardGrant
		var hasMainOutcome bool

		for i := 0; i < batchLimit; i++ {
			simRollback := cloneSimState(sim.profile, sim.items, sim.garage)
			refOne := ref
			refOne.ConsumeCount = 1
			if err := simulateConsumeBox(&sim, &refOne); err != nil {
				sim = simRollback
				if actualOpened == 0 {
					return err
				}
				break
			}

			var chosen plannedBranch
			if box.Mode == "fixed" {
				chosen = branches[0]
			} else {
				var err error
				chosen, err = selectBranchForBox("open_box", box, branches)
				if err != nil {
					sim = simRollback
					if actualOpened == 0 {
						return err
					}
					break
				}
			}

			// If a tank reward is won and the player ALREADY owns this tank in sim.garage:
			// convert it into the corresponding Thẻ Tank item!
			effectiveGrants := make([]BoxRewardGrant, len(chosen.grants))
			copy(effectiveGrants, chosen.grants)
			for gIdx, g := range effectiveGrants {
				if g.Kind == "tank" {
					tid, _ := grantIDInt(g.ID)
					tankOwned := false
					for _, gt := range sim.garage {
						if int(gt.TankID) == tid && gt.ContType == 0 {
							tankOwned = true
							break
						}
					}
					if tankOwned {
						if cardID, _, hasCard := cat.FindTankCardItem(tid); hasCard {
							qty := g.Quantity
							if qty <= 0 {
								qty = 1
							}
							effectiveGrants[gIdx] = BoxRewardGrant{
								Kind:     "item",
								ID:       cardID,
								Quantity: qty,
							}
						}
					}
				}
			}

			if err := simulateGrants(&sim, effectiveGrants, shopCat, cat); err != nil {
				sim = simRollback
				if actualOpened == 0 {
					var se *shopError
					if errors.As(err, &se) {
						if se.code == "bag_full" {
							return errors.New("Cần đủ chỗ cho mọi phần thưởng có thể nhận. Dọn túi rồi mở lại; hộp được giữ nguyên.")
						}
						if se.code == "wallet_overflow" {
							return errors.New("Ví sẽ vượt giới hạn; hộp được giữ nguyên.")
						}
					}
					return err
				}
				break
			}

			actualOpened++
			chosenGrants = append(chosenGrants, effectiveGrants...)
			if chosen.outcome == "main" {
				hasMainOutcome = true
			}
		}

		if actualOpened == 0 {
			return errors.New("Không thể mở vật phẩm.")
		}

		aggregatedGrants := aggregateGrants(chosenGrants)
		refConsume := ref
		refConsume.ConsumeCount = actualOpened

		outcome := "material"
		if hasMainOutcome {
			outcome = "main"
		} else if box.Mode == "fixed" {
			outcome = "fixed"
		}

		commitBranch := plannedBranch{
			outcome: outcome,
			grants:  aggregatedGrants,
			consume: &refConsume,
		}

		nowSec := time.Now().Unix()
		opID := fmt.Sprintf("use-%d-%d", profileID, time.Now().UnixNano())
		nativeFrames, err := commitShopBranch(ctx, q, cat, clock.NewReal(), profileID, opID, &profile, &items, &garage, commitBranch, shopCat)
		if err != nil {
			return err
		}

		if requiredHammerID > 0 {
			rem := int32(actualOpened)
			for rem > 0 {
				var hammerUUID string
				var take int32
				for _, it := range items {
					if it.Container == 2 && int(it.TemplateID) == requiredHammerID && it.Count > 0 && (uint32(it.ExtFlag)&2) == 0 && it.LifeTime == 0 {
						hammerUUID = it.Uuid
						take = min(rem, it.Count)
						break
					}
				}
				if hammerUUID == "" || take <= 0 {
					return errors.New("Không đủ búa để mở vật phẩm.")
				}
				hFrames, hErr := consumeInventoryItemTx(ctx, q, profileID, &items, hammerUUID, 2, take)
				if hErr != nil {
					return hErr
				}
				nativeFrames = append(nativeFrames, hFrames...)
				rem -= take
			}
		}

		receipt := map[string]any{
			"operation_id":  opID,
			"profile_id":    profileID,
			"intent_hash":   "c153_use_box",
			"committed_at":  nowSec,
			"box_id":        box.ItemID,
			"actual_opened": actualOpened,
			"outcome":       commitBranch.outcome,
			"rewards":       shopCat.describeGrantsWithGD(commitBranch.grants, cat),
		}
		recBytes, _ := json.Marshal(receipt)
		_ = q.InsertShopReceipt(ctx, sqlcdb.InsertShopReceiptParams{
			ProfileID:   profileID,
			OperationID: opID,
			IntentHash:  "c153_use_box",
			ReceiptJson: recBytes,
		})

		var settleItems []protocol.AwardEntry
		var settleTanks []uint32
		var settleCash, settleGift, settleGold int32

		for _, g := range commitBranch.grants {
			qty := int32(g.Quantity)
			if qty <= 0 {
				qty = 1
			}
			switch g.Kind {
			case "tank":
				tid, _ := grantIDInt(g.ID)
				settleTanks = append(settleTanks, uint32(tid))
			case "item":
				iid, _ := grantIDInt(g.ID)
				settleItems = append(settleItems, protocol.AwardEntry{
					TemplateID: uint32(iid),
					Count:      qty,
				})
			case "currency":
				switch fmt.Sprint(g.ID) {
				case "cash", CurrencyGold:
					settleCash += qty
				case "gift", CurrencyVoucher:
					settleGift += qty
				default:
					settleGold += qty
				}
			}
		}

		settleFrame := protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
			OpType:  3, // SETTLE_TYPE.ST_USE_ITEM
			Cash:    settleCash,
			Gift:    settleGift,
			Golden:  settleGold,
			Entries: settleItems,
			TankIDs: settleTanks,
			IsShow:  1,
		})
		nativeFrames = append(nativeFrames, settleFrame)

		res.Avatar = profile.Avatar
		res.DecorateID = profile.DecorateID
		res.Frames = nativeFrames
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, err.Error())
	}
	return res
}

func dbItemToWire(it sqlcdb.InventoryItem) protocol.InventoryItem {
	return protocol.InventoryItem{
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
	}
}

func cosmeticErr(reqMsgID uint16, msg string) CosmeticResult {
	return CosmeticResult{
		Frames:   [][]byte{protocol.EncodeTip(uint32(reqMsgID), msg)},
		ErrorMsg: msg,
	}
}

func tryNormalShopBuy(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
) (CosmeticResult, bool) {
	pkt, err := protocol.DecodeBuyPacket(payload)
	if err != nil || cat == nil {
		return CosmeticResult{}, false
	}
	if vipRes, vipHandled := buyOpenVIP(ctx, pool, cat, clk, profileID, pkt); vipHandled {
		return vipRes, true
	}
	if cbRes, cbHandled := buyCashbackCard(ctx, pool, cat, clk, profileID, pkt); cbHandled {
		return cbRes, true
	}
	shopCat, err := LoadNormalShopCatalog(cat)
	if err != nil {
		shopCat = &NormalShopCatalog{}
	}
	var offer *ShopOffer
	for i := range shopCat.Offers {
		if shopCat.Offers[i].Available && shopCat.Offers[i].GoodsID == int(pkt.Goods) {
			offer = &shopCat.Offers[i]
			break
		}
	}
	if offer == nil {
		if ticketOffer, ok := RouletteTicketOfferByGoodsID(int(pkt.Goods)); ok {
			shopCopy := *shopCat
			shopCopy.Offers = append(append([]ShopOffer(nil), shopCat.Offers...), ticketOffer)
			shopCat = &shopCopy
			offer = &shopCat.Offers[len(shopCat.Offers)-1]
		}
	}
	if offer == nil {
		return CosmeticResult{}, false
	}

	paidCoins := make(map[uint32]int64, len(pkt.Coins))
	var paidTotal int64
	for k, v := range pkt.Coins {
		if v > 0 {
			paidCoins[k] = int64(v)
			paidTotal += int64(v)
		}
	}

	var payment *ShopPayment
	if len(pkt.Coins) == 0 {
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == int(pkt.Coin) {
				payment = &offer.Payments[i]
				break
			}
		}
	} else if len(paidCoins) == 1 {
		var onlyCoin uint32
		for k := range paidCoins {
			onlyCoin = k
		}
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == int(onlyCoin) {
				payment = &offer.Payments[i]
				break
			}
		}
		if payment == nil && offer.CanUseGift && (onlyCoin == 1 || onlyCoin == 3) {
			for i := range offer.Payments {
				if offer.Payments[i].CoinType == 1 || offer.Payments[i].CoinType == 3 {
					payment = &offer.Payments[i]
					break
				}
			}
		}
	} else if len(paidCoins) == 2 && offer.CanUseGift && paidCoins[1] > 0 && paidCoins[3] > 0 {
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == 1 || offer.Payments[i].CoinType == 3 {
				payment = &offer.Payments[i]
				break
			}
		}
	}

	if payment == nil || pkt.Count < 1 || (len(pkt.Coins) > 0 && len(paidCoins) == 0) {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Cách trả hoặc số lượng mua không hợp lệ."), true
	}
	expectedTotal := int64(payment.Price) * int64(pkt.Count)
	if len(pkt.Coins) == 0 {
		if int64(pkt.Price) != int64(payment.Price) {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá hoặc loại tiền thanh toán không khớp danh mục."), true
		}
		paidCoins[uint32(payment.CoinType)] = expectedTotal
	} else {
		if (int64(pkt.Price) != int64(payment.Price) && pkt.Price != 0) || paidTotal != expectedTotal {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá hoặc loại tiền thanh toán không khớp danh mục."), true
		}
	}
	splitGiftMix := len(paidCoins) > 1 || paidCoins[uint32(payment.CoinType)] != expectedTotal
	if clk == nil {
		clk = clock.NewReal()
	}

	var res CosmeticResult
	opID := "flash-" + newHex8()
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		req := &shopRequest{
			IntentKind: "buy",
			BuyGoodsID: offer.GoodsID,
			BuyPayment: payment.Key,
			BuyQty:     int(pkt.Count),
		}
		planProfile := profile
		if splitGiftMix {
			for _, ct := range []uint32{1, 3} {
				amt := paidCoins[ct]
				if amt <= 0 {
					continue
				}
				curCol, err := CoinTypeToCurrency(int(ct))
				if err != nil {
					return err
				}
				if err := ApplyCurrencyDeltaTx(
					ctx, q, &profile, curCol, -amt,
					"normal_shop_buy", fmt.Sprintf("shop_v1:%s:debit:%d", opID, ct),
				); err != nil {
					if errors.Is(err, ErrInsufficientFunds) {
						return errors.New("Không đủ " + CurrencyLabel(curCol) + "; chưa mua.")
					}
					return err
				}
			}
			if payment.CoinType == 1 && planProfile.Gold < expectedTotal {
				planProfile.Gold = expectedTotal
			}
			if payment.CoinType == 3 && planProfile.Voucher < expectedTotal {
				planProfile.Voucher = expectedTotal
			}
		}
		_, branches, err := planShopAction(req, shopCat, cat, planProfile, items, garage)
		if err != nil {
			return err
		}
		branch := branches[0]
		if splitGiftMix {
			branch.debit.amount = 0
		}
		frames, err := commitShopBranch(ctx, q, cat, clk, profileID, opID, &profile, &items, &garage, branch, shopCat)
		if err != nil {
			return err
		}
		if splitGiftMix && paidCoins[1] > 0 {
			if vf, _, vErr := AddVIPPointsFromCashTx(ctx, q, cat, clk, &profile, paidCoins[1]); vErr == nil && len(vf) > 0 {
				frames = append(frames, vf...)
				res.VIPChanged = true
			}
		} else if branch.debit.currency == CurrencyGold && branch.debit.amount > 0 {
			res.VIPChanged = true
		}
		if splitGiftMix {
			frames = append([][]byte{protocol.EncodeCurrencyUpdate(CurrenciesOf(profile))}, frames...)
		}
		frames = append(frames, protocol.EncodeTip(uint32(protocol.MsgCBuyCosmetic), fmt.Sprintf("Đã mua %s.", offer.Name)))
		res.Frames = frames
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error()), true
	}
	return res, true
}

// ApplySaleItem handles Flash C151 RequestSaleItem (<Ih: container, slot_no) atomically.
func ApplySaleItem(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCSaleItem, "Hãy về sảnh hoặc phòng chờ để bán vật phẩm.")
	}
	container, slotNo, err := protocol.DecodeSaleItem(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCSaleItem, err.Error())
	}
	if container != 2 && container != 3 {
		return cosmeticErr(protocol.MsgCSaleItem, "Chỉ hỗ trợ bán vật phẩm ở ngăn Vật phẩm hoặc Nguyên liệu.")
	}
	if cat == nil {
		return cosmeticErr(protocol.MsgCSaleItem, "Danh mục vật phẩm chưa sẵn sàng.")
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var target *sqlcdb.InventoryItem
		for i := range items {
			if uint32(items[i].Container) == container && items[i].SlotNo == slotNo && items[i].Count > 0 {
				target = &items[i]
				break
			}
		}
		if target == nil {
			return errors.New("Không tìm thấy vật phẩm trong ô đã chọn.")
		}
		row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(target.TemplateID))})
		if err != nil {
			return errors.New("Vật phẩm này không thể bán.")
		}
		salePrice, _ := strconv.Atoi(row["iSalePrice"])
		saleCoin, _ := strconv.Atoi(row["nSaleCoinType"])
		if salePrice <= 0 || saleCoin < 1 || saleCoin > 6 {
			return errors.New("Vật phẩm này không thể bán.")
		}
		curCol, err := CoinTypeToCurrency(saleCoin)
		if err != nil {
			return err
		}
		total := int64(salePrice) * int64(target.Count)
		if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
			ProfileID: profileID,
			Container: target.Container,
			Uuid:      target.Uuid,
		}); err != nil {
			return err
		}
		if err := ApplyCurrencyDeltaTx(ctx, q, &profile, curCol, total, "sale_item", "sale:"+target.Uuid); err != nil {
			return err
		}
		name := strings.TrimSpace(row["szName"])
		if name == "" {
			name = fmt.Sprintf("#%d", target.TemplateID)
		}
		res.Frames = [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
			protocol.EncodeInventoryDelete(container, []int16{slotNo}, []string{target.Uuid}),
			protocol.EncodeTip(uint32(protocol.MsgCSaleItem), fmt.Sprintf("Đã bán %s x%d.", name, target.Count)),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCSaleItem, err.Error())
	}
	return res
}

// ApplyCleanUpCont handles Flash C152 RequestCleanUpCont (<I: container) by stacking, sorting, and compacting slots.
func ApplyCleanUpCont(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCCleanUpCont, "Hãy về sảnh hoặc phòng chờ để sắp xếp túi.")
	}
	container, err := protocol.DecodeCleanUpCont(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCCleanUpCont, err.Error())
	}
	switch container {
	case 2, 3, 4, 5, 7:
	default:
		return cosmeticErr(protocol.MsgCCleanUpCont, "Ngăn túi không hỗ trợ sắp xếp.")
	}
	stackLimits := make(map[int32]int32)
	if cat != nil {
		if tbl, ok := cat.Table("ItemTemplate_table.xml"); ok {
			for _, r := range tbl.Rows() {
				id, idErr := strconv.Atoi(r["nItemId"])
				if idErr != nil {
					continue
				}
				lim, _ := strconv.Atoi(r["iStackMax"])
				if lim < 1 {
					lim = 1
				}
				stackLimits[int32(id)] = int32(lim)
			}
		}
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		if _, err := q.GetProfileForUpdate(ctx, profileID); err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var contItems []sqlcdb.InventoryItem
		var allContItems []sqlcdb.InventoryItem
		for _, it := range items {
			if uint32(it.Container) == container {
				allContItems = append(allContItems, it)
				if it.Count > 0 {
					contItems = append(contItems, it)
				}
			}
		}
		merged := make([]sqlcdb.InventoryItem, 0, len(contItems))
		for _, it := range contItems {
			lim := stackLimits[it.TemplateID]
			if lim <= 1 || it.Count >= lim {
				merged = append(merged, it)
				continue
			}
			rem := it.Count
			for j := range merged {
				ex := &merged[j]
				if ex.TemplateID == it.TemplateID &&
					ex.LifeTime == it.LifeTime &&
					ex.ExtFlag == it.ExtFlag &&
					ex.Level == it.Level &&
					ex.UpLevel == it.UpLevel &&
					ex.Exp == it.Exp &&
					ex.Rank == it.Rank &&
					ex.Count < lim {
					take := lim - ex.Count
					if rem < take {
						take = rem
					}
					ex.Count += take
					rem -= take
					if rem == 0 {
						break
					}
				}
			}
			if rem > 0 {
				it.Count = rem
				merged = append(merged, it)
			}
		}
		sort.SliceStable(merged, func(i, j int) bool {
			a, b := merged[i], merged[j]
			if a.TemplateID != b.TemplateID {
				return a.TemplateID < b.TemplateID
			}
			if a.Level != b.Level {
				return a.Level > b.Level
			}
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			if a.CreateTime != b.CreateTime {
				return a.CreateTime < b.CreateTime
			}
			return a.Uuid < b.Uuid
		})
		for _, old := range allContItems {
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: old.Container,
				Uuid:      old.Uuid,
			}); err != nil {
				return err
			}
		}
		wireItems := make([]protocol.InventoryItem, 0, len(merged))
		for idx := range merged {
			merged[idx].SlotNo = int16(idx)
			it := merged[idx]
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  profileID,
				Container:  it.Container,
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
			wireItems = append(wireItems, dbItemToWire(it))
		}
		res.Frames = [][]byte{
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(container, wireItems, 1)),
			protocol.EncodeTip(uint32(protocol.MsgCCleanUpCont), "Đã sắp xếp túi đồ."),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCCleanUpCont, err.Error())
	}
	return res
}

func parseShopQueryParams(qs url.Values) (gt, st, page, size int) {
	gt, st, page, size = 3, 1, 0, 3
	if v := qs.Get("gt"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, 0, 0, 3
		}
		gt = parsed
	}
	if v := qs.Get("st"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, 0, 0, 3
		}
		st = parsed
	}
	if v := qs.Get("p"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, 0, 0, 3
		}
		page = parsed
	}
	if v := qs.Get("r"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, 0, 0, 3
		}
		size = parsed
	}
	size = max(1, min(100, size))
	page = max(0, page)
	return gt, st, page, size
}

// BuildCosmeticShopXML serializes goods shop XML query matching cosmetic_shop.py::shop_query.
func BuildCosmeticShopXML(catalog *gamedata.Catalog, qs url.Values, nowSec int64) []byte {
	gt, st, page, size := parseShopQueryParams(qs)
	if gt != 3 && gt != 9 {
		return BuildNormalShopXML(catalog, gt, st, page, size, nowSec)
	}

	var rows []cosmeticCatalogEntry
	if catalog != nil && st == 1 {
		cosMap, err := cosmeticCatalogMap(catalog)
		if err == nil {
			for _, entry := range cosMap {
				if entry.Label == gt {
					rows = append(rows, entry)
				}
			}
		}
	}
	slices.SortFunc(rows, func(a, b cosmeticCatalogEntry) int {
		return a.ID - b.ID
	})

	start := min(page*size, len(rows))
	end := min((page+1)*size, len(rows))

	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, len(rows), nowSec)
	for _, row := range rows[start:end] {
		writeCosmeticShopRow(&b, row.ID, gt)
	}
	b.WriteString(`</query>`)
	return []byte(b.String())
}

func writeCosmeticShopRow(b *strings.Builder, id, gt int) {
	goodsType := 8
	if gt == 3 {
		goodsType = 3
	}
	fmt.Fprintf(
		b,
		`<row goods_id="%d" template_oid="%d" slot_no="0" first_label="%d" second_label="1" goods_type="%d" coin_type="2" price1="100" price2="0" price3="0" count_1="0" count_2="0" count_3="0" coin_type2="0" is_agio="0" is_new="0" is_hot="0" is_limit_time="0" is_limit_count="0" limit_level="0" vip_level="0" can_use_gift="0" />`,
		protocol.CosmeticGoodsBase+id, id, gt, goodsType,
	)
}

// BuildNormalShopXML serializes normal shop catalog tabs matching cosmetic_shop.py::_normal_shop_xml.
func BuildNormalShopXML(catalog *gamedata.Catalog, gt, st, page, size int, nowSec int64) []byte {
	var offers []ShopOffer
	if shopCat, err := LoadNormalShopCatalog(catalog); err == nil {
		for _, o := range shopCat.Offers {
			if !o.Available || o.Tab != gt || len(o.Payments) == 0 {
				continue
			}
			if st == 0 || st == 1 {
				offers = append(offers, o)
			} else if st == 3 {
				hasGift := o.CanUseGift
				for _, p := range o.Payments {
					if p.CoinType == 3 {
						hasGift = true
						break
					}
				}
				if hasGift {
					offers = append(offers, o)
				}
			}
		}
	}
	start := min(page*size, len(offers))
	end := min((page+1)*size, len(offers))

	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, len(offers), nowSec)
	secondLabel := st
	if secondLabel == 0 {
		secondLabel = 1
	}
	for idx, o := range offers[start:end] {
		writeNormalShopOfferRow(&b, o, idx, gt, secondLabel)
	}
	b.WriteString(`</query>`)
	return []byte(b.String())
}

func writeNormalShopOfferRow(b *strings.Builder, o ShopOffer, idx, gt, secondLabel int) {
	primary := o.Payments[0]
	coinType2, price21 := 0, 0
	// Flash BuyItemAskView treats coin_type=1 + coin_type2=3 as an unknown
	// CurrencyTypeFrameState (""), rendering 0 Xu / 0 Xu Khoa / 0 Xu Bac.
	// Gift/Xu Khoa fallback is handled via can_use_gift="1" with coin_type2="0".
	if len(o.Payments) > 1 && !(primary.CoinType == 1 && o.Payments[1].CoinType == 3) {
		coinType2 = o.Payments[1].CoinType
		price21 = o.Payments[1].Price
	}
	goodsType := 4
	switch o.GrantKind {
	case "tank":
		goodsType = 2
	case "skin":
		goodsType = 6
	}
	count1 := 0
	if primary.Quantity > 1 {
		count1 = primary.Quantity
	}
	isNewHot := 0
	if gt == 1 {
		isNewHot = 1
	}
	canUseGift := 0
	if o.CanUseGift {
		canUseGift = 1
	}
	fmt.Fprintf(
		b,
		`<row goods_uuid="offline-goods-%d" goods_id="%d" template_oid="%d" slot_no="%d" goods_sort="%d" first_label="%d" second_label="%d" goods_type="%d" coin_type="%d" token_itemid="0" price1="%d" price2="0" price3="0" count_1="%d" count_2="0" count_3="0" coin_type2="%d" price2_1="%d" price2_2="0" price2_3="0" is_agio="0" agio_price1="0" agio_price2="0" agio_price3="0" agio_price2_1="0" agio_price2_2="0" agio_price2_3="0" agio_time="0000-00-00 00:00:00" agio_time_out="0000-00-00 00:00:00" is_new="%d" is_hot="%d" is_limit_time="0" sale_time="0000-00-00 00:00:00" sale_time_out="0000-00-00 00:00:00" is_limit_count="0" limit_count="0" char_limit_count="0" char_limit_cyc="0" space_count="0" salesum="0" char_count="" limit_level="0" vip_level="0" can_use_gift="%d" />`,
		o.GoodsID, o.GoodsID, o.ItemID, idx, idx, gt, secondLabel, goodsType, primary.CoinType, primary.Price, count1, coinType2, price21, isNewHot, isNewHot, canUseGift,
	)
}

// BuildQuickShopXML serializes /goodsshopquickquery.php?tid=... for guild, normal-shop, and cosmetic items.
func BuildQuickShopXML(catalog *gamedata.Catalog, qs url.Values, nowSec int64) []byte {
	var tids []int
	seenTID := make(map[int]struct{})
	for _, part := range strings.Split(qs.Get("tid"), ",") {
		tid, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || tid <= 0 {
			continue
		}
		if _, dup := seenTID[tid]; dup {
			continue
		}
		seenTID[tid] = struct{}{}
		tids = append(tids, tid)
	}

	var shopOffersByItem map[int]ShopOffer
	if catalog != nil {
		if shopCat, err := LoadNormalShopCatalog(catalog); err == nil {
			shopOffersByItem = make(map[int]ShopOffer)
			for _, o := range shopCat.Offers {
				if !o.Available || len(o.Payments) == 0 {
					continue
				}
				if _, exists := shopOffersByItem[o.ItemID]; !exists {
					shopOffersByItem[o.ItemID] = o
				}
			}
		}
	}

	var cosByID map[int]cosmeticCatalogEntry
	if catalog != nil {
		if cosMap, err := cosmeticCatalogMap(catalog); err == nil {
			cosByID = make(map[int]cosmeticCatalogEntry, len(cosMap))
			for _, entry := range cosMap {
				cosByID[entry.ID] = entry
			}
		}
	}

	var rowsBuf strings.Builder
	amount := 0
	for _, tid := range tids {
		isCard := tid == GuildCardCreateID || tid == GuildCardRenameID || tid == GuildCardRenameTeamID
		isDonate := tid == GuildDonationItem
		if isCard || isDonate {
			coinType := 2
			price1 := GuildCardPrice
			coinType2 := 0
			price21 := 0
			if isDonate {
				coinType = 1
				price1 = 1
				coinType2 = 2
				price21 = 100
			}
			fmt.Fprintf(
				&rowsBuf,
				`<row goods_id="%d" first_label="100" second_label="0" goods_type="4" template_oid="%d" limit_level="0" vip_level="0" count_1="0" count_2="0" count_3="0" coin_type="%d" price1="%d" price2="0" price3="0" coin_type2="%d" price2_1="%d" price2_2="0" price2_3="0" is_new="0" is_hot="0" is_agio="0" is_limit_time="0" is_limit_count="0" can_use_gift="0" slot_no="0" goods_uuid="guild-goods-%d" />`,
				GuildGoodsBase+tid, tid, coinType, price1, coinType2, price21, tid,
			)
			amount++
			continue
		}
		if vo, ok := VIPPayOfferByItemID(tid); ok {
			writeNormalShopOfferRow(&rowsBuf, vo.ToShopOffer(), amount, 4, 1)
			amount++
			continue
		}
		if ro, ok := RouletteTicketOfferByItemID(tid); ok {
			writeNormalShopOfferRow(&rowsBuf, ro, amount, 4, 1)
			amount++
			continue
		}
		if o, ok := shopOffersByItem[tid]; ok {
			writeNormalShopOfferRow(&rowsBuf, o, amount, o.Tab, 1)
			amount++
			continue
		}
		if entry, ok := cosByID[tid]; ok {
			writeCosmeticShopRow(&rowsBuf, entry.ID, entry.Label)
			amount++
		}
	}

	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, amount, nowSec)
	b.WriteString(rowsBuf.String())
	b.WriteString(`</query>`)
	return []byte(b.String())
}
