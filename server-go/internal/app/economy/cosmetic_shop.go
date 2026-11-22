package economy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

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
				return errors.New("bạn đã sở hữu món này vĩnh viễn, không cần mua lại")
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
			return errors.New("túi avatar/nền đã đầy")
		}

		refID := fmt.Sprintf("cosmetic_buy:%d:%d", profileID, tplID)
		if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencySilver, -cosmeticPriceSilver, "cosmetic_buy", refID); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return errors.New("bạn không đủ 100 bạc")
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

// ApplyCosmeticUse equips or unequips an owned permanent avatar/background (C153).
func ApplyCosmeticUse(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	charUUID string,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCUseItem, "Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.")
	}
	container, slot, err := protocol.DecodeCosmeticUse(payload, charUUID)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, err.Error())
	}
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
			return errors.New("không tìm thấy avatar/nền vĩnh viễn trong túi")
		}
		if !removing {
			entry, ok := cosMap[int(target.TemplateID)]
			if !ok || uint32(entry.Container) != container {
				return errors.New("món này chưa đủ tài nguyên để sử dụng")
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
