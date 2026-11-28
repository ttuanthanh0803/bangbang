package economy

import (
	"context"
	"fmt"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// GrantQuestRewardsTx atomically validates and delivers quest currency and item
// rewards on an open profile-locked transaction, returning native sync frames.
func GrantQuestRewardsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profile *sqlcdb.Profile,
	grants []BoxRewardGrant,
	reason string,
	refPrefix string,
) ([][]byte, error) {
	if len(grants) == 0 {
		return nil, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	effCat := buildMailRewardsCatalog(cat)

	items, err := q.ListInventoryItemsByProfile(ctx, profile.ProfileID)
	if err != nil {
		return nil, err
	}
	garage, err := q.ListGarageTanksByProfile(ctx, profile.ProfileID)
	if err != nil {
		return nil, err
	}

	sim := cloneSimState(*profile, items, garage)
	if err := simulateGrants(&sim, grants, effCat, cat); err != nil {
		return nil, err
	}

	touchedContainers := make(map[int]bool)
	walletChanged := false
	silverGained := int64(0)

	for gIdx, g := range grants {
		desc := resolveRewardDesc(effCat, cat, g.Kind, g.ID)
		switch g.Kind {
		case "currency":
			col, err := CatalogCurrencyToColumn(fmt.Sprint(g.ID))
			if err != nil {
				return nil, err
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, profile, col, int64(g.Quantity),
				reason, fmt.Sprintf("%s:grant_%d", refPrefix, gIdx),
			); err != nil {
				return nil, err
			}
			walletChanged = true
			if col == CurrencySilver && g.Quantity > 0 {
				silverGained += int64(g.Quantity)
			}

		case "item":
			iid, _ := grantIDInt(g.ID)
			cont := desc.Container
			if cont <= 0 {
				cont = 2
			}
			stackMax := desc.StackMax
			if stackMax <= 0 {
				stackMax = 1
			}
			touchedContainers[cont] = true
			remaining := g.Quantity
			usedSlots := make(map[int]bool)
			for i := range items {
				it := &items[i]
				if int(it.Container) != cont {
					continue
				}
				usedSlots[int(it.SlotNo)] = true
				if remaining > 0 && int(it.TemplateID) == iid && it.LifeTime == 0 &&
					int(it.Level) == desc.Level && it.UpLevel == 0 && it.Rank == 0 && int(it.Count) < stackMax {
					add := min(remaining, stackMax-int(it.Count))
					it.Count += int32(add)
					remaining -= add
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profile.ProfileID,
						Container: it.Container,
						Uuid:      it.Uuid,
						Count:     it.Count,
						ExtFlag:   it.ExtFlag,
					}); err != nil {
						return nil, err
					}
				}
			}
			capLimit := capacityForContainer(cont, *profile)
			slot := 0
			for remaining > 0 {
				for slot < capLimit && usedSlots[slot] {
					slot++
				}
				if slot >= capLimit {
					return nil, newMailError("bag_full", "Túi không đủ ô. Hãy dọn túi rồi nhận thưởng nhiệm vụ.")
				}
				add := min(remaining, stackMax)
				usedSlots[slot] = true
				itUUID := fmt.Sprintf("quest-item-%s-%s", newHex8(), newHex8())
				newIt := sqlcdb.InventoryItem{
					ProfileID:  profile.ProfileID,
					Container:  int32(cont),
					Uuid:       itUUID,
					TemplateID: int32(iid),
					ExtFlag:    1,
					Count:      int32(add),
					Level:      int16(desc.Level),
					CreateTime: int32(clk.Now().Unix()),
					SlotNo:     int16(slot),
				}
				if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
					ProfileID:  newIt.ProfileID,
					Container:  newIt.Container,
					Uuid:       newIt.Uuid,
					TemplateID: newIt.TemplateID,
					ExtFlag:    newIt.ExtFlag,
					Count:      newIt.Count,
					Level:      newIt.Level,
					CreateTime: newIt.CreateTime,
					SlotNo:     newIt.SlotNo,
				}); err != nil {
					return nil, err
				}
				items = append(items, newIt)
				remaining -= add
			}
		}
	}

	var frames [][]byte
	if walletChanged {
		frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(*profile)))
	}
	if silverGained > 0 {
		if poolFrame, pErr := AddGoldenPoolTx(ctx, q, profile, silverGained/2); pErr == nil && len(poolFrame) > 0 {
			frames = append(frames, poolFrame)
		}
	}
	for _, cont := range snapshotContainers {
		if !touchedContainers[cont] {
			continue
		}
		var wire []protocol.InventoryItem
		for _, it := range items {
			if int(it.Container) == cont {
				wire = append(wire, dbItemToWire(it))
			}
		}
		frames = append(frames, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(cont), wire, 1),
		))
	}
	return frames, nil
}
