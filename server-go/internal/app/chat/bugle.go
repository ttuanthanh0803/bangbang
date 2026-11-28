package chat

import (
	"context"
	"errors"
	"time"

	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

var errInsufficientBugle = errors.New("insufficient bugle item")

func bugleTemplateForChannel(ch int32) (int32, bool) {
	switch ch {
	case protocol.ChatChannelWorld:
		return ItemSmallBugle, true
	case protocol.ChatChannelBugle:
		return ItemLargeBugle, true
	case protocol.ChatChannelGlobal:
		return ItemGlobalBugle, true
	default:
		return 0, false
	}
}

func (s *Service) handleBugle(
	ctx context.Context,
	senderID int64,
	outMsg protocol.ChatMessage,
	now time.Time,
) error {
	templateID, ok := bugleTemplateForChannel(outMsg.Contents.Channel)
	if !ok {
		return nil
	}

	var invFrames [][]byte
	err := pgstore.WithTx(ctx, s.pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		items, err := q.ListInventoryItemsByTemplateForUpdate(txCtx, sqlcdb.ListInventoryItemsByTemplateForUpdateParams{
			ProfileID:  senderID,
			Container:  int32(BugleContainer),
			TemplateID: templateID,
		})
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return errInsufficientBugle
		}
		it := items[0]
		var deltaFrame []byte
		if it.Count > 1 {
			if err := q.UpdateInventoryItemCountAndFlags(txCtx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
				ProfileID: senderID,
				Container: it.Container,
				Uuid:      it.Uuid,
				Count:     it.Count - 1,
				ExtFlag:   it.ExtFlag,
			}); err != nil {
				return err
			}
			it.Count--
			deltaFrame = protocol.EncodeFrame(
				protocol.MsgSInventoryList,
				protocol.EncodeInventoryList(BugleContainer, toWireInventoryItems([]sqlcdb.InventoryItem{it}), 2),
			)
		} else {
			if err := q.DeleteInventoryItem(txCtx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: senderID,
				Container: it.Container,
				Uuid:      it.Uuid,
			}); err != nil {
				return err
			}
			deltaFrame = protocol.EncodeInventoryDelete(BugleContainer, []int16{it.SlotNo}, []string{it.Uuid})
		}

		updatedRows, err := q.ListInventoryItemsByProfileAndContainer(txCtx, sqlcdb.ListInventoryItemsByProfileAndContainerParams{
			ProfileID: senderID,
			Container: int32(BugleContainer),
		})
		if err != nil {
			return err
		}
		wireItems := toWireInventoryItems(updatedRows)
		snapFrame := protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(BugleContainer, wireItems, 1),
		)
		invFrames = [][]byte{deltaFrame, snapFrame}
		return nil
	})
	if err != nil {
		if errors.Is(err, errInsufficientBugle) {
			if s.sendGateFrames != nil {
				s.sendGateFrames(senderID, [][]byte{
					protocol.EncodeTip(uint32(protocol.MsgCChatMessage), "Không đủ loa để gửi tin nhắn."),
				})
			}
			return nil
		}
		return err
	}

	s.stampRateLimit(senderID, outMsg.Contents.Channel, now)

	// Inventory updates must go over the GATE socket because ChatServerProxy ignores S1100/S1103.
	if s.sendGateFrames != nil && len(invFrames) > 0 {
		s.sendGateFrames(senderID, invFrames)
	}

	s.sendToAll(protocol.EncodeChatMessage(outMsg))

	if s.onBugleUsed != nil {
		s.onBugleUsed(ctx, senderID, outMsg.Contents.Channel)
	}
	return nil
}

func toWireInventoryItems(rows []sqlcdb.InventoryItem) []protocol.InventoryItem {
	out := make([]protocol.InventoryItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.InventoryItem{
			UUID:       r.Uuid,
			TemplateID: uint32(r.TemplateID),
			LifeTime:   uint32(r.LifeTime),
			ExtFlag:    uint32(r.ExtFlag),
			Count:      r.Count,
			Level:      uint8(r.Level),
			UpLevel:    uint8(r.UpLevel),
			Exp:        r.Exp,
			Rank:       uint8(r.Rank),
			UpCost:     r.UpCost,
			RankCost:   r.RankCost,
			CreateTime: uint32(r.CreateTime),
			SlotNo:     r.SlotNo,
		})
	}
	return out
}
