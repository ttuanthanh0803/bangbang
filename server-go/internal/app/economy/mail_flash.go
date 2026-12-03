package economy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// FlashMailResult holds frames to send back to the caller plus optional push frames for another online profile.
type FlashMailResult struct {
	Frames          [][]byte
	NotifyProfileID int64
	NotifyFrames    [][]byte
}

func flashMailFail(reqMsgID uint16, opType int32, mailUUID, tip string) FlashMailResult {
	var frames [][]byte
	if tip != "" {
		frames = append(frames, protocol.EncodeTip(uint32(reqMsgID), tip))
	}
	if opType != 0 {
		frames = append(frames, protocol.EncodeMailOperateResult(protocol.MailResultFail, opType, mailUUID))
	}
	return FlashMailResult{Frames: frames}
}

// HandleFlashMailSend handles C270 RequestSendMail.
func HandleFlashMailSend(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	senderProfileID int64,
	payload []byte,
	inRestrictedPhase bool,
) FlashMailResult {
	req, err := protocol.DecodeMailSend(payload)
	if err != nil {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Gói gửi thư không hợp lệ.")
	}
	if inRestrictedPhase {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Hãy về sảnh hoặc phòng chờ trước khi gửi thư.")
	}
	if pool == nil {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Máy chủ chưa sẵn sàng.")
	}

	recvName := strings.TrimSpace(req.Receiver)
	if recvName == "" {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Vui lòng nhập tên người nhận.")
	}
	title, err := validateMailText("subject", req.Title, 64, 192, false)
	if err != nil {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", err.Error())
	}
	if title == "" {
		title = "Thư"
	}
	body, err := validateMailText("body", req.Text, 500, 1500, false)
	if err != nil {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", err.Error())
	}
	if req.CashNum < 0 {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Số Xu đính kèm không hợp lệ.")
	}
	if len(req.EquipSlots)+len(req.GrocerySlots) > 10 {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", "Mỗi thư đính kèm tối đa 10 vật phẩm.")
	}

	isCOD := req.CashNum > 0 && req.Time > 0
	sendMode := int32(protocol.MailSendModeChar)
	if isCOD {
		sendMode = int32(protocol.MailSendModeForPay)
	}

	nowSec := clk.Now().Unix()
	mailID := "mail-" + newHex8() + newHex8() + newHex8() + newHex8()

	var callerFrames [][]byte
	var notifyID int64
	var notifyFrames [][]byte

	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {

		sender, err := q.GetProfileForUpdate(ctx, senderProfileID)
		if err != nil {
			return newMailError("sender_missing", "Không tìm thấy nhân vật gửi.")
		}
		receiver, err := q.GetProfileByNameInsensitive(ctx, recvName)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return newMailError("recipient_not_found", "Không tìm thấy người chơi nhận thư.")
			}
			return err
		}
		if receiver.ProfileID == sender.ProfileID {
			return newMailError("self_send", "Không thể tự gửi thư cho chính mình.")
		}

		// Ensure receiver mailbox has room after sweeping expired mails.
		if err := cleanupProfileMailsTx(ctx, q, receiver.ProfileID, nowSec); err != nil {
			return err
		}
		cnt, err := q.CountMailsByProfile(ctx, receiver.ProfileID)
		if err != nil {
			return err
		}
		if cnt.Total >= MailCapacity {
			if _, err := makeMailRoomTx(ctx, q, receiver.ProfileID, MailCapacity-1, nowSec); err != nil {
				return err
			}
			cnt, err = q.CountMailsByProfile(ctx, receiver.ProfileID)
			if err != nil {
				return err
			}
			if cnt.Total >= MailCapacity {
				return newMailError("mailbox_full", "Hòm thư người nhận đã đầy (30/30).")
			}
		}

		// Collect & validate attached inventory items.
		items, err := q.ListInventoryItemsByProfile(ctx, sender.ProfileID)
		if err != nil {
			return err
		}
		slotRequests := make([]struct {
			cont int32
			slot int32
		}, 0, len(req.EquipSlots)+len(req.GrocerySlots))
		seenSlots := make(map[string]bool)
		for _, s := range req.EquipSlots {
			key := fmt.Sprintf("1:%d", s)
			if seenSlots[key] {
				return newMailError("duplicate_slot", "Vật phẩm đính kèm bị trùng.")
			}
			seenSlots[key] = true
			slotRequests = append(slotRequests, struct {
				cont int32
				slot int32
			}{cont: 1, slot: s})
		}
		for _, s := range req.GrocerySlots {
			key := fmt.Sprintf("2:%d", s)
			if seenSlots[key] {
				return newMailError("duplicate_slot", "Vật phẩm đính kèm bị trùng.")
			}
			seenSlots[key] = true
			slotRequests = append(slotRequests, struct {
				cont int32
				slot int32
			}{cont: 2, slot: s})
		}

		attachedItems := make([]protocol.InventoryItem, 0, len(slotRequests))
		touchedContainers := make(map[int32]bool)
		for _, sr := range slotRequests {
			idx := -1
			for i := range items {
				if items[i].Container == sr.cont && int32(items[i].SlotNo) == sr.slot {
					idx = i
					break
				}
			}
			if idx < 0 {
				return newMailError("item_not_found", "Không tìm thấy vật phẩm trong túi.")
			}
			it := items[idx]
			if err := checkEconomyProtection(it, "", false); err != nil {
				return newMailError("item_protected", err.Error())
			}
			if !isItemSendable(cat, it.TemplateID) {
				return newMailError("item_not_sendable", "Vật phẩm này không thể gửi qua thư.")
			}
			touchedContainers[sr.cont] = true
			attachedItems = append(attachedItems, dbItemToWire(it))
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: sender.ProfileID,
				Container: it.Container,
				Uuid:      it.Uuid,
			}); err != nil {
				return err
			}
			items = append(items[:idx], items[idx+1:]...)
		}

		// Validate & detach tank if present.
		var attachedTank *protocol.GarageTank
		garageChanged := false
		var garage []sqlcdb.GarageTank
		if req.TankUUID != "" {
			garage, err = q.ListGarageTanksByProfile(ctx, sender.ProfileID)
			if err != nil {
				return err
			}
			if len(garage) <= 1 {
				return newMailError("last_tank", "Không thể gửi tank cuối cùng trong gara.")
			}
			if sender.SelectedTankUuid == req.TankUUID {
				return newMailError("tank_equipped", "Hãy chọn tank khác làm tank chính trước khi gửi.")
			}
			foundIdx := -1
			for i := range garage {
				if garage[i].Uuid == req.TankUUID {
					foundIdx = i
					break
				}
			}
			if foundIdx < 0 {
				return newMailError("tank_not_found", "Không tìm thấy tank trong gara.")
			}
			wt := garageTankToWire(garage[foundIdx], sender)
			attachedTank = &wt
			prevStars := CountMilitaryStars(garage)
			if err := q.DeleteGarageTankByUUID(ctx, sqlcdb.DeleteGarageTankByUUIDParams{
				ProfileID: sender.ProfileID,
				Uuid:      req.TankUUID,
			}); err != nil {
				return err
			}
			garage = append(garage[:foundIdx], garage[foundIdx+1:]...)
			garageChanged = true
			if len(garage) > 0 {
				newStars := CountMilitaryStars(garage)
				if err := RecordMilitaryStarsTx(ctx, q, sender.ProfileID, newStars, int64(nowSec)*1_000_000_000); err != nil {
					return err
				}
				if newStars != prevStars {
					callerFrames = append(callerFrames, protocol.EncodeMilitaryStarUpdate(uint32(newStars)))
				}
			}
		}

		if isCOD && len(attachedItems) == 0 && attachedTank == nil {
			return newMailError("cod_no_item", "Thư thu tiền phải đính kèm vật phẩm hoặc tank.")
		}

		// Deduct sender cash when gifting Xu (non-COD).
		walletChanged := false
		if req.CashNum > 0 && !isCOD {
			if sender.Gold < int64(req.CashNum) {
				return newMailError("insufficient_cash", "Không đủ Xu để gửi kèm thư.")
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, &sender, CurrencyGold, -int64(req.CashNum),
				"player_mail_send", "mail_send:"+mailID,
			); err != nil {
				return err
			}
			walletChanged = true
		}

		recipientJSON, _ := json.Marshal(MailRecipient{ID: receiver.ProfileID, Name: receiver.Name})
		itemsJSON, _ := json.Marshal(attachedItems)
		var tankJSON []byte
		if attachedTank != nil {
			tankJSON, _ = json.Marshal(attachedTank)
		}

		if err := q.InsertPlayerMail(ctx, sqlcdb.InsertPlayerMailParams{
			ID:              mailID,
			ProfileID:       receiver.ProfileID,
			RecipientJson:   recipientJSON,
			Subject:         title,
			Body:            body,
			RewardsJson:     []byte("[]"),
			CreatedAtSec:    nowSec,
			SenderProfileID: sender.ProfileID,
			SenderName:      sender.Name,
			MailType:        int32(protocol.MailTypeChar),
			SendMode:        sendMode,
			CashNum:         req.CashNum,
			ItemsJson:       itemsJSON,
			TankJson:        tankJSON,
		}); err != nil {
			return err
		}

		if walletChanged {
			callerFrames = append(callerFrames, protocol.EncodeCurrencyUpdate(CurrenciesOf(sender)))
		}
		for _, cont := range []int32{1, 2} {
			if !touchedContainers[cont] {
				continue
			}
			callerFrames = append(callerFrames, encodeContainerListFrame(cont, items))
		}
		if garageChanged {
			callerFrames = append(callerFrames, encodeGarageFrame(sender, garage, cat))
		}
		callerFrames = append(callerFrames, protocol.EncodeMailOperateResult(protocol.MailResultSucceed, protocol.MailOpSend, mailID))

		newMailRow, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
			ID:        mailID,
			ProfileID: receiver.ProfileID,
		})
		if err == nil {
			recvCnt, _ := q.CountMailsByProfile(ctx, receiver.ProfileID)
			notifyID = receiver.ProfileID
			notifyFrames = [][]byte{
				protocol.EncodeMailUnreadCount(int32(recvCnt.Unread)),
				protocol.EncodeMailBriefUpdate(mailRowToBrief(newMailRow, cat)),
			}
		}
		return nil
	})
	if txErr != nil {
		return flashMailFail(protocol.MsgCMailSend, protocol.MailOpSend, "", txErr.Error())
	}

	return FlashMailResult{
		Frames:          callerFrames,
		NotifyProfileID: notifyID,
		NotifyFrames:    notifyFrames,
	}
}

// HandleFlashMailOperate handles C271 RequestMailOperate.
func HandleFlashMailOperate(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) FlashMailResult {
	mailUUID, opType, err := protocol.DecodeMailOperate(payload)
	if err != nil {
		return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Gói thao tác thư không hợp lệ.")
	}
	if pool == nil {
		return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Máy chủ chưa sẵn sàng.")
	}
	nowSec := clk.Now().Unix()

	switch opType {
	case protocol.MailOpCloseBox:
		return FlashMailResult{}

	case protocol.MailOpOpenBox:
		var frames [][]byte
		txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
			if err := cleanupProfileMailsTx(ctx, q, profileID, nowSec); err != nil {
				return err
			}
			rows, err := q.ListMailsByProfile(ctx, sqlcdb.ListMailsByProfileParams{
				ProfileID: profileID,
				Limit:     MailCapacity,
				Offset:    0,
			})
			if err != nil {
				return err
			}
			briefs := make([]protocol.MailBriefInfo, 0, len(rows))
			for _, m := range rows {
				briefs = append(briefs, mailRowToBrief(m, cat))
			}
			cnt, err := q.CountMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			frames = append(frames,
				protocol.EncodeMailList(briefs),
				protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
			)
			return nil
		})
		if txErr != nil {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, txErr.Error())
		}
		return FlashMailResult{Frames: frames}

	case protocol.MailOpRead:
		var frames [][]byte
		txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
			m, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        mailUUID,
				ProfileID: profileID,
			})
			if err != nil {
				return newMailError("mail_not_found", "Không tìm thấy thư.")
			}
			if !m.ReadAtSec.Valid {
				if err := q.MarkMailRead(ctx, sqlcdb.MarkMailReadParams{
					ID:        m.ID,
					ProfileID: profileID,
					ReadAtSec: pgInt8(nowSec),
				}); err != nil {
					return err
				}
				m.ReadAtSec = pgInt8(nowSec)
			}
			cnt, err := q.CountMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			frames = append(frames,
				protocol.EncodeMailInsideInfo(mailRowToInside(m, cat)),
				protocol.EncodeMailBriefUpdate(mailRowToBrief(m, cat)),
				protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
			)
			return nil
		})
		if txErr != nil {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, txErr.Error())
		}
		return FlashMailResult{Frames: frames}

	case protocol.MailOpDelete:
		var frames [][]byte
		txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
			m, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        mailUUID,
				ProfileID: profileID,
			})
			if err != nil {
				return newMailError("mail_not_found", "Không tìm thấy thư.")
			}
			if mailHasUnclaimed(m) {
				return newMailError("mail_unclaimed", "Thư còn quà. Hãy nhận hết quà trước khi xóa.")
			}
			if _, err := deleteMailRowsTx(ctx, q, []sqlcdb.Mail{m}, nowSec); err != nil {
				return err
			}
			cnt, err := q.CountMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			frames = append(frames,
				protocol.EncodeMailOperateResult(protocol.MailResultSucceed, protocol.MailOpDelete, mailUUID),
				protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
			)
			return nil
		})
		if txErr != nil {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, txErr.Error())
		}
		return FlashMailResult{Frames: frames}

	case protocol.MailOpBack:
		if inRestrictedPhase {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Hãy về sảnh hoặc phòng chờ trước khi trả thư.")
		}
		var frames [][]byte
		var notifyID int64
		var notifyFrames [][]byte
		txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
			m, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        mailUUID,
				ProfileID: profileID,
			})
			if err != nil {
				return newMailError("mail_not_found", "Không tìm thấy thư.")
			}
			if m.SenderProfileID <= 0 || m.MailType != int32(protocol.MailTypeChar) {
				return newMailError("cannot_return", "Chỉ có thể trả lại thư do người chơi gửi.")
			}
			if !mailHasUnclaimed(m) {
				return newMailError("mail_empty", "Thư không còn vật phẩm hay tiền để trả lại.")
			}
			origSender, err := q.GetProfileByID(ctx, m.SenderProfileID)
			if err != nil {
				return newMailError("sender_missing", "Không tìm thấy người gửi ban đầu.")
			}
			receiver, err := q.GetProfileByID(ctx, profileID)
			if err != nil {
				return err
			}
			recipientJSON, _ := json.Marshal(MailRecipient{ID: origSender.ProfileID, Name: origSender.Name})
			if err := q.ReturnMailToSender(ctx, sqlcdb.ReturnMailToSenderParams{
				ID:              m.ID,
				ProfileID:       profileID,
				ProfileID_2:     origSender.ProfileID,
				RecipientJson:   recipientJSON,
				SenderProfileID: receiver.ProfileID,
				SenderName:      receiver.Name,
				MailType:        int32(protocol.MailTypeBack),
				SendMode:        int32(protocol.MailSendModeBack),
			}); err != nil {
				return err
			}
			cnt, err := q.CountMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			frames = append(frames,
				protocol.EncodeMailOperateResult(protocol.MailResultSucceed, protocol.MailOpBack, mailUUID),
				protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
			)
			if returnedRow, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        m.ID,
				ProfileID: origSender.ProfileID,
			}); err == nil {
				origCnt, _ := q.CountMailsByProfile(ctx, origSender.ProfileID)
				notifyID = origSender.ProfileID
				notifyFrames = [][]byte{
					protocol.EncodeMailUnreadCount(int32(origCnt.Unread)),
					protocol.EncodeMailBriefUpdate(mailRowToBrief(returnedRow, cat)),
				}
			}
			return nil
		})
		if txErr != nil {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, txErr.Error())
		}
		return FlashMailResult{
			Frames:          frames,
			NotifyProfileID: notifyID,
			NotifyFrames:    notifyFrames,
		}

	case protocol.MailOpPayCash:
		if inRestrictedPhase {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Hãy về sảnh hoặc phòng chờ để thanh toán thư.")
		}
		var frames [][]byte
		var notifyID int64
		var notifyFrames [][]byte
		txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
			m, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        mailUUID,
				ProfileID: profileID,
			})
			if err != nil {
				return newMailError("mail_not_found", "Không tìm thấy thư.")
			}
			if m.SendMode != int32(protocol.MailSendModeForPay) || m.CashNum <= 0 {
				return newMailError("not_cod", "Thư này không yêu cầu thanh toán.")
			}
			profile, err := q.GetProfileForUpdate(ctx, profileID)
			if err != nil {
				return err
			}
			if profile.Gold < int64(m.CashNum) {
				return newMailError("insufficient_cash", "Không đủ Xu để thanh toán thư.")
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, &profile, CurrencyGold, -int64(m.CashNum),
				"player_mail_cod_pay", "mail_cod:"+m.ID,
			); err != nil {
				return err
			}

			// Send COD payment mail to original sender.
			if m.SenderProfileID > 0 {
				if origSender, err := q.GetProfileByID(ctx, m.SenderProfileID); err == nil {
					payMailID := "mail-" + newHex8() + newHex8() + newHex8() + newHex8()
					recipJSON, _ := json.Marshal(MailRecipient{ID: origSender.ProfileID, Name: origSender.Name})
					if err := q.InsertPlayerMail(ctx, sqlcdb.InsertPlayerMailParams{
						ID:              payMailID,
						ProfileID:       origSender.ProfileID,
						RecipientJson:   recipJSON,
						Subject:         "Tiền thanh toán thư: " + m.Subject,
						Body:            fmt.Sprintf("%s đã thanh toán %d Xu.", profile.Name, m.CashNum),
						RewardsJson:     []byte("[]"),
						CreatedAtSec:    nowSec,
						SenderProfileID: profile.ProfileID,
						SenderName:      profile.Name,
						MailType:        int32(protocol.MailTypeChar),
						SendMode:        int32(protocol.MailSendModePay),
						CashNum:         m.CashNum,
						ItemsJson:       []byte("[]"),
					}); err == nil {
						if payRow, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
							ID:        payMailID,
							ProfileID: origSender.ProfileID,
						}); err == nil {
							origCnt, _ := q.CountMailsByProfile(ctx, origSender.ProfileID)
							notifyID = origSender.ProfileID
							notifyFrames = [][]byte{
								protocol.EncodeMailUnreadCount(int32(origCnt.Unread)),
								protocol.EncodeMailBriefUpdate(mailRowToBrief(payRow, cat)),
							}
						}
					}
				}
			}

			m.CashNum = 0
			m.SendMode = int32(protocol.MailSendModeChar)
			if err := q.UpdateMailAttachments(ctx, sqlcdb.UpdateMailAttachmentsParams{
				ID:           m.ID,
				ProfileID:    profileID,
				CashNum:      0,
				ItemsJson:    m.ItemsJson,
				TankJson:     m.TankJson,
				SendMode:     m.SendMode,
				RewardsJson:  m.RewardsJson,
				ClaimedAtSec: m.ClaimedAtSec,
				ReadAtSec:    pgInt8(nowSec),
			}); err != nil {
				return err
			}
			frames = append(frames,
				protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
				protocol.EncodeMailInsideInfo(mailRowToInside(m, cat)),
				protocol.EncodeMailBriefUpdate(mailRowToBrief(m, cat)),
				protocol.EncodeMailOperateResult(protocol.MailResultSucceed, protocol.MailOpPayCash, mailUUID),
			)
			return nil
		})
		if txErr != nil {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, txErr.Error())
		}
		return FlashMailResult{
			Frames:          frames,
			NotifyProfileID: notifyID,
			NotifyFrames:    notifyFrames,
		}

	case protocol.MailOpPickUpCash, protocol.MailOpPickUpTank:
		if inRestrictedPhase {
			return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Hãy về sảnh hoặc phòng chờ trước khi nhận quà thư.")
		}
		return pickupFlashMailAttachment(ctx, pool, cat, clk, profileID, mailUUID, "", opType)

	default:
		return flashMailFail(protocol.MsgCMailOperate, opType, mailUUID, "Thao tác thư chưa được hỗ trợ.")
	}
}

// HandleFlashMailPickUpItem handles C272 ReuqestPickUpMailItem.
func HandleFlashMailPickUpItem(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) FlashMailResult {
	mailUUID, itemUUID, err := protocol.DecodeMailPickUpItem(payload)
	if err != nil {
		return flashMailFail(protocol.MsgCMailPickUpItem, protocol.MailOpPickUpItem, mailUUID, "Gói nhận vật phẩm thư không hợp lệ.")
	}
	if inRestrictedPhase {
		return flashMailFail(protocol.MsgCMailPickUpItem, protocol.MailOpPickUpItem, mailUUID, "Hãy về sảnh hoặc phòng chờ trước khi nhận vật phẩm.")
	}
	if pool == nil {
		return flashMailFail(protocol.MsgCMailPickUpItem, protocol.MailOpPickUpItem, mailUUID, "Máy chủ chưa sẵn sàng.")
	}
	return pickupFlashMailAttachment(ctx, pool, cat, clk, profileID, mailUUID, itemUUID, protocol.MailOpPickUpItem)
}

func pickupFlashMailAttachment(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	mailUUID string,
	itemUUID string,
	opType int32,
) FlashMailResult {
	reqMsgID := protocol.MsgCMailOperate
	if opType == protocol.MailOpPickUpItem {
		reqMsgID = protocol.MsgCMailPickUpItem
	}
	nowSec := clk.Now().Unix()
	var frames [][]byte

	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		m, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
			ID:        mailUUID,
			ProfileID: profileID,
		})
		if err != nil {
			return newMailError("mail_not_found", "Không tìm thấy thư.")
		}
		if m.SendMode == int32(protocol.MailSendModeForPay) && m.CashNum > 0 {
			return newMailError("cod_unpaid", "Thư thu tiền; hãy thanh toán Xu trước khi nhận.")
		}
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}

		// Legacy / Admin mail backed by rewards_json: claim all rewards atomically via existing claimMailRewardsTx.
		if hasPendingAdminRewards(m) {
			effCat := mailShopCatalog(buildMailRewardsCatalog(cat))
			rewardFrames, err := claimMailRewardsTx(ctx, q, cat, clk, &profile, m, effCat, nowSec)
			if err != nil {
				return err
			}
			_ = q.MarkMailRead(ctx, sqlcdb.MarkMailReadParams{
				ID:        m.ID,
				ProfileID: profileID,
				ReadAtSec: pgInt8(nowSec),
			})
			updated, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        m.ID,
				ProfileID: profileID,
			})
			if err != nil {
				return err
			}
			cnt, _ := q.CountMailsByProfile(ctx, profileID)
			frames = append(frames, rewardFrames...)
			frames = append(frames,
				protocol.EncodeMailInsideInfo(mailRowToInside(updated, cat)),
				protocol.EncodeMailBriefUpdate(mailRowToBrief(updated, cat)),
				protocol.EncodeMailOperateResult(protocol.MailResultSucceed, opType, mailUUID),
				protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
			)
			return nil
		}

		var attachedItems []protocol.InventoryItem
		if len(m.ItemsJson) > 0 {
			_ = json.Unmarshal(m.ItemsJson, &attachedItems)
		}
		var attachedTank *protocol.GarageTank
		if len(m.TankJson) > 0 && string(m.TankJson) != "null" {
			var t protocol.GarageTank
			if err := json.Unmarshal(m.TankJson, &t); err == nil && t.UUID != "" {
				attachedTank = &t
			}
		}

		switch opType {
		case protocol.MailOpPickUpCash:
			if m.CashNum <= 0 {
				return newMailError("no_cash", "Thư không có Xu để nhận.")
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, &profile, CurrencyGold, int64(m.CashNum),
				"player_mail_pickup_cash", "mail_cash:"+m.ID,
			); err != nil {
				return err
			}
			m.CashNum = 0
			frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))

		case protocol.MailOpPickUpTank:
			if attachedTank == nil {
				return newMailError("no_tank", "Thư không có tank để nhận.")
			}
			garage, err := q.ListGarageTanksByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			maxOrd := int32(-1)
			for _, g := range garage {
				if g.Ordinal > maxOrd {
					maxOrd = g.Ordinal
				}
			}
			maxOrd++
			newTankUUID := fmt.Sprintf("mail-tank-%s-%s", newHex8(), newHex8())
			gt := sqlcdb.GarageTank{
				ProfileID:  profileID,
				Ordinal:    maxOrd,
				Uuid:       newTankUUID,
				TankID:     int32(attachedTank.TankID),
				Level:      int16(attachedTank.Level),
				ExternalID: int32(attachedTank.ExternalID),
				OwnTime:    int32(nowSec),
			}
			if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
				ProfileID:  gt.ProfileID,
				Ordinal:    gt.Ordinal,
				Uuid:       gt.Uuid,
				TankID:     gt.TankID,
				Level:      gt.Level,
				ExternalID: gt.ExternalID,
				OwnTime:    gt.OwnTime,
			}); err != nil {
				return err
			}
			prevStars := CountMilitaryStars(garage)
			garage = append(garage, gt)
			attachedTank = nil
			m.TankJson = nil
			if len(garage) > 0 {
				newStars := CountMilitaryStars(garage)
				if err := RecordMilitaryStarsTx(ctx, q, profileID, newStars, int64(nowSec)*1_000_000_000); err != nil {
					return err
				}
				if newStars != prevStars {
					frames = append(frames, protocol.EncodeMilitaryStarUpdate(uint32(newStars)))
				}
			}
			frames = append(frames, encodeGarageFrame(profile, garage, cat))

		case protocol.MailOpPickUpItem:
			idx := -1
			for i := range attachedItems {
				if attachedItems[i].UUID == itemUUID {
					idx = i
					break
				}
			}
			if idx < 0 {
				return newMailError("item_not_found", "Không tìm thấy vật phẩm trong thư.")
			}
			picked := attachedItems[idx]
			items, err := q.ListInventoryItemsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			cont := int32(2)
			if cat != nil {
				if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(picked.TemplateID))}); err == nil {
					if c := atoiDef(row["nContType"]); c > 0 {
						cont = int32(c)
					}
				}
			}
			usedSlots := make(map[int]bool)
			for _, it := range items {
				if it.Container == cont {
					usedSlots[int(it.SlotNo)] = true
				}
			}
			capLimit := capacityForContainer(int(cont), profile)
			slot := 0
			for slot < capLimit && usedSlots[slot] {
				slot++
			}
			if slot >= capLimit {
				return newMailError("bag_full", "Túi không đủ ô. Hãy dọn túi rồi nhận lại.")
			}
			newItemUUID := fmt.Sprintf("mail-item-%s-%s", newHex8(), newHex8())
			newIt := sqlcdb.InventoryItem{
				ProfileID:  profileID,
				Container:  cont,
				Uuid:       newItemUUID,
				TemplateID: int32(picked.TemplateID),
				LifeTime:   int32(picked.LifeTime),
				ExtFlag:    int32(picked.ExtFlag),
				Count:      picked.Count,
				Level:      int16(picked.Level),
				UpLevel:    int16(picked.UpLevel),
				Exp:        picked.Exp,
				Rank:       int16(picked.Rank),
				UpCost:     picked.UpCost,
				RankCost:   picked.RankCost,
				CreateTime: int32(nowSec),
				SlotNo:     int16(slot),
			}
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  newIt.ProfileID,
				Container:  newIt.Container,
				Uuid:       newIt.Uuid,
				TemplateID: newIt.TemplateID,
				LifeTime:   newIt.LifeTime,
				ExtFlag:    newIt.ExtFlag,
				Count:      newIt.Count,
				Level:      newIt.Level,
				UpLevel:    newIt.UpLevel,
				Exp:        newIt.Exp,
				Rank:       newIt.Rank,
				UpCost:     newIt.UpCost,
				RankCost:   newIt.RankCost,
				CreateTime: newIt.CreateTime,
				SlotNo:     newIt.SlotNo,
			}); err != nil {
				return err
			}
			items = append(items, newIt)
			attachedItems = append(attachedItems[:idx], attachedItems[idx+1:]...)
			frames = append(frames, encodeContainerListFrame(cont, items))
		}

		itemsJSON, _ := json.Marshal(attachedItems)
		var tankJSON []byte
		if attachedTank != nil {
			tankJSON, _ = json.Marshal(attachedTank)
		}
		claimedAt := m.ClaimedAtSec
		if m.CashNum == 0 && len(attachedItems) == 0 && attachedTank == nil {
			claimedAt = pgInt8(nowSec)
		}
		if err := q.UpdateMailAttachments(ctx, sqlcdb.UpdateMailAttachmentsParams{
			ID:           m.ID,
			ProfileID:    profileID,
			CashNum:      m.CashNum,
			ItemsJson:    itemsJSON,
			TankJson:     tankJSON,
			SendMode:     m.SendMode,
			RewardsJson:  m.RewardsJson,
			ClaimedAtSec: claimedAt,
			ReadAtSec:    pgInt8(nowSec),
		}); err != nil {
			return err
		}
		m.ItemsJson = itemsJSON
		m.TankJson = tankJSON
		m.ClaimedAtSec = claimedAt
		if !m.ReadAtSec.Valid {
			m.ReadAtSec = pgInt8(nowSec)
		}
		cnt, _ := q.CountMailsByProfile(ctx, profileID)
		frames = append(frames,
			protocol.EncodeMailInsideInfo(mailRowToInside(m, cat)),
			protocol.EncodeMailBriefUpdate(mailRowToBrief(m, cat)),
			protocol.EncodeMailOperateResult(protocol.MailResultSucceed, opType, mailUUID),
			protocol.EncodeMailUnreadCount(int32(cnt.Unread)),
		)
		return nil
	})
	if txErr != nil {
		return flashMailFail(reqMsgID, opType, mailUUID, txErr.Error())
	}
	return FlashMailResult{Frames: frames}
}

func isItemSendable(cat *gamedata.Catalog, templateID int32) bool {
	if cat == nil {
		return false
	}
	row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
		"nItemId": strconv.Itoa(int(templateID)),
	})
	if err != nil {
		return false
	}
	return row["iCanSent"] == "1"
}

func encodeContainerListFrame(cont int32, items []sqlcdb.InventoryItem) []byte {
	var wire []protocol.InventoryItem
	for _, it := range items {
		if it.Container == cont {
			wire = append(wire, dbItemToWire(it))
		}
	}
	return protocol.EncodeFrame(
		protocol.MsgSInventoryList,
		protocol.EncodeInventoryList(uint32(cont), wire, 1),
	)
}

func hasPendingAdminRewards(m sqlcdb.Mail) bool {
	if m.ClaimedAtSec.Valid {
		return false
	}
	var rews []MailReward
	if err := json.Unmarshal(m.RewardsJson, &rews); err != nil {
		return false
	}
	return len(rews) > 0
}

func mailHasUnclaimed(m sqlcdb.Mail) bool {
	if hasPendingAdminRewards(m) {
		return true
	}
	if m.CashNum > 0 {
		return true
	}
	var items []protocol.InventoryItem
	if len(m.ItemsJson) > 0 && json.Unmarshal(m.ItemsJson, &items) == nil && len(items) > 0 {
		return true
	}
	var tank protocol.GarageTank
	if len(m.TankJson) > 0 && string(m.TankJson) != "null" && json.Unmarshal(m.TankJson, &tank) == nil && tank.UUID != "" {
		return true
	}
	return false
}

func mailRowToBrief(m sqlcdb.Mail, cat *gamedata.Catalog) protocol.MailBriefInfo {
	state := protocol.MailStateNoRead
	if m.SendMode == int32(protocol.MailSendModeForPay) && m.CashNum > 0 {
		state = protocol.MailStateNoPay
	} else if m.ReadAtSec.Valid {
		state = protocol.MailStateRead
	}
	inside := mailRowToInside(m, cat)
	var affix uint32
	if len(inside.Items) > 0 {
		affix |= protocol.MailAffixItem
	}
	if inside.CashNum > 0 {
		affix |= protocol.MailAffixMoney
	}
	if inside.Tank.UUID != "" {
		affix |= protocol.MailAffixTank
	}
	sender := m.SenderName
	if sender == "" {
		sender = MailSenderName
	}
	sendUUID := "0"
	if m.SenderProfileID > 0 {
		sendUUID = strconv.FormatInt(m.SenderProfileID, 10)
	}
	return protocol.MailBriefInfo{
		UUID:       m.ID,
		SendUUID:   sendUUID,
		Sender:     sender,
		Title:      m.Subject,
		ArriveTime: uint32(m.CreatedAtSec),
		MailType:   uint32(m.MailType),
		MailState:  state,
		SendMode:   uint32(m.SendMode),
		AffixSign:  affix,
		CreateTime: uint32(m.CreatedAtSec),
	}
}

func mailRowToInside(m sqlcdb.Mail, cat *gamedata.Catalog) protocol.MailInsideInfo {
	info := protocol.MailInsideInfo{
		UUID:    m.ID,
		Text:    m.Body,
		CashNum: m.CashNum,
	}
	if len(m.ItemsJson) > 0 {
		_ = json.Unmarshal(m.ItemsJson, &info.Items)
	}
	if len(m.TankJson) > 0 && string(m.TankJson) != "null" {
		_ = json.Unmarshal(m.TankJson, &info.Tank)
	}
	if hasPendingAdminRewards(m) {
		var rews []MailReward
		if json.Unmarshal(m.RewardsJson, &rews) == nil {
			for i, r := range rews {
				switch r.Kind {
				case "currency":
					if fmt.Sprint(r.ID) == "cash" {
						info.CashNum += int32(r.Quantity)
					}
				case "item":
					iid, ok := grantIDInt(r.ID)
					if ok && iid > 0 {
						info.Items = append(info.Items, protocol.InventoryItem{
							UUID:       fmt.Sprintf("admin-item-%d", i),
							TemplateID: uint32(iid),
							Count:      int32(r.Quantity),
							Level:      1,
							ExtFlag:    1,
						})
					}
				case "tank":
					tid, ok := grantIDInt(r.ID)
					if ok && tid > 0 && info.Tank.UUID == "" {
						extID := uint32(0)
						if cat != nil {
							if row, err := cat.TableRow("TankUpTemplate_table.xml", map[string]string{
								"nTankId": strconv.Itoa(tid),
								"nLevel":  "1",
							}); err == nil {
								extRaw := row["nExternal"]
								if extRaw == "" {
									extRaw = row["nExternalId"]
								}
								if v, err := strconv.Atoi(extRaw); err == nil {
									extID = uint32(v)
								}
							}
						}
						info.Tank = protocol.GarageTank{
							UUID:       fmt.Sprintf("admin-tank-%d", i),
							TankID:     uint32(tid),
							Level:      1,
							ExternalID: extID,
						}
					}
				}
			}
		}
	}
	return info
}
