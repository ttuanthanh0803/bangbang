package lobby

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const defaultQuickCastOptions = `{"skillSlot":[10,1,2,4],"keyBoardSet":[]}`

// LobbySnapshot holds all player-owned lobby records required to patch Sixcube bootstrap batches.
type LobbySnapshot struct {
	Profile        sqlcdb.Profile
	Tanks          []sqlcdb.GarageTank
	Items          map[uint32][]protocol.InventoryItem
	Settings       map[int32]string
	Stamina        *sqlcdb.PveStamina
	PvEProgress    *modes.PvEProgress
	TeamPvEOpen    bool
	TeamLevel      int
	GameToken      uint32
	MilitaryStar   uint32
	ELO            int
	ELOSection     int
	QueryURL       string
	NowUnix        int64
	C72ExtraFrames [][]byte
}

// BuildC56Batch patches frames 3..11 (character data + preferences), skipping 1003 and 1303.
func BuildC56Batch(catalog *gamedata.Catalog, snap LobbySnapshot) ([]byte, error) {
	frames := catalog.LobbyFrames()
	if len(frames) < 12 {
		return nil, fmt.Errorf("expected >= 12 lobby frames, got %d", len(frames))
	}
	return buildBatch(catalog, frames[3:12], snap)
}

// BuildC72Batch patches frames 12..21 (inventory containers + extra container 7, avatar 1023, garage 1150).
func BuildC72Batch(catalog *gamedata.Catalog, snap LobbySnapshot) ([]byte, error) {
	frames := catalog.LobbyFrames()
	if len(frames) < 22 {
		return nil, fmt.Errorf("expected >= 22 lobby frames, got %d", len(frames))
	}
	return buildBatch(catalog, frames[12:22], snap)
}

// BuildC165Batch patches frames 22..23 (final sync batch), skipping 1003 and 1303.
func BuildC165Batch(catalog *gamedata.Catalog, snap LobbySnapshot) ([]byte, error) {
	frames := catalog.LobbyFrames()
	if len(frames) < 24 {
		return nil, fmt.Errorf("expected >= 24 lobby frames, got %d", len(frames))
	}
	return buildBatch(catalog, frames[22:24], snap)
}

// BuildS1016Frame builds a standalone MsgSCharacterData (1016) frame for the given snapshot.
func BuildS1016Frame(catalog *gamedata.Catalog, snap LobbySnapshot) ([]byte, error) {
	for _, lf := range catalog.LobbyFrames() {
		if lf.MessageID == protocol.MsgSCharacterData && len(lf.Frame) >= protocol.HeaderSize {
			body := lf.Frame[protocol.HeaderSize:]
			patched, err := patchCharacterData1016(body, snap.Profile, snap.MilitaryStar, snap.Stamina, snap.NowUnix, snap.QueryURL)
			if err != nil {
				return nil, err
			}
			return protocol.EncodeFrame(protocol.MsgSCharacterData, patched), nil
		}
	}
	return nil, fmt.Errorf("MsgSCharacterData template frame not found")
}

func buildBatch(catalog *gamedata.Catalog, slice []gamedata.LobbyFrame, snap LobbySnapshot) ([]byte, error) {
	var out []protocol.Frame
	for _, lf := range slice {
		if len(lf.Frame) < protocol.HeaderSize {
			continue
		}
		mid := lf.MessageID
		body := lf.Frame[protocol.HeaderSize:]

		switch mid {
		case protocol.MsgSPingReply, protocol.MsgSLegacyProgress:
			continue
		case protocol.MsgSEnterToken:
			w := protocol.NewWriter(8)
			w.WriteU32(uint32(snap.Profile.ProfileID))
			w.WriteU32(snap.GameToken)
			out = append(out, protocol.Frame{MsgID: mid, Payload: w.Bytes()})
		case protocol.MsgSCharacterData:
			patched, err := patchCharacterData1016(body, snap.Profile, snap.MilitaryStar, snap.Stamina, snap.NowUnix, snap.QueryURL)
			if err != nil {
				return nil, err
			}
			out = append(out, protocol.Frame{MsgID: mid, Payload: patched})
			if snap.ELO > 0 || snap.ELOSection > 0 {
				elo := snap.ELO
				if elo < ranked.InitialRating {
					elo = ranked.InitialRating
				}
				sec := snap.ELOSection
				if sec <= 0 {
					sec = ranked.SectionForRating(elo).ID
				}
				for _, rp := range ranked.EncodeRankUpdatePackets(elo, sec) {
					out = append(out, protocol.Frame{MsgID: rp.MsgID, Payload: rp.Payload})
				}
			}
		case protocol.MsgSAvatarUpdate:
			w := protocol.NewWriter(4)
			w.WriteU32(uint32(snap.Profile.Avatar))
			out = append(out, protocol.Frame{MsgID: mid, Payload: w.Bytes()})
		case protocol.MsgSSettingFlags:
			if raw, ok := snap.Settings[int32(protocol.MsgCSaveSettingFlags)]; ok {
				if val, err := strconv.ParseUint(raw, 10, 32); err == nil {
					w := protocol.NewWriter(4)
					w.WriteU32(uint32(val))
					out = append(out, protocol.Frame{MsgID: mid, Payload: w.Bytes()})
					continue
				}
			}
			out = append(out, protocol.Frame{MsgID: mid, Payload: body})
		case protocol.MsgSCharOptions:
			raw := defaultQuickCastOptions
			if saved, ok := snap.Settings[int32(protocol.MsgCSaveCharOptions)]; ok && saved != "" {
				var unquoted string
				if err := json.Unmarshal([]byte(saved), &unquoted); err == nil && unquoted != "" {
					raw = unquoted
				} else {
					raw = saved
				}
			}
			w := protocol.NewWriter(2 + len(raw))
			w.WritePString(raw)
			out = append(out, protocol.Frame{MsgID: mid, Payload: w.Bytes()})
		case protocol.MsgSGarageList:
			wireTanks := toWireGarage(snap.Tanks, snap.Profile.SelectedTankUuid)
			payload := protocol.EncodeGaragePayload(wireTanks, catalog.GarageTrailer())
			out = append(out, protocol.Frame{MsgID: mid, Payload: payload})
		case protocol.MsgSInventoryList:
			if len(body) < 4 {
				return nil, fmt.Errorf("short S1100 template body: %d", len(body))
			}
			container := binary.LittleEndian.Uint32(body[0:4])
			out = append(out, protocol.Frame{
				MsgID:   mid,
				Payload: protocol.EncodeInventoryList(container, snap.Items[container], 1),
			})
			if container == 4 {
				// Captured login predates container 7 (backgrounds); always sync it after container 4.
				out = append(out, protocol.Frame{
					MsgID:   mid,
					Payload: protocol.EncodeInventoryList(7, snap.Items[7], 1),
				})
				for _, rawFrame := range snap.C72ExtraFrames {
					if len(rawFrame) >= protocol.HeaderSize {
						extMID := binary.LittleEndian.Uint16(rawFrame[2:4])
						out = append(out, protocol.Frame{MsgID: extMID, Payload: rawFrame[protocol.HeaderSize:]})
					}
				}
				var pveProg modes.PvEProgress
				if snap.PvEProgress != nil {
					pveProg = *snap.PvEProgress
				}
				mid1303, body1303 := modes.CityBodyPacketWithTeamPvE(pveProg, snap.TeamPvEOpen, snap.TeamLevel)
				out = append(out, protocol.Frame{MsgID: mid1303, Payload: body1303})
			}
		default:
			out = append(out, protocol.Frame{MsgID: mid, Payload: body})
		}
	}
	return protocol.EncodeBatch(out)
}

func patchCharacterData1016(body []byte, p sqlcdb.Profile, militaryStar uint32, stamina *sqlcdb.PveStamina, nowUnix int64, queryURL string) ([]byte, error) {
	if len(body) < 126 {
		return nil, fmt.Errorf("S1016 template body too short: %d", len(body))
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	r := protocol.NewReader(body[126:])
	if _, err := r.ReadPString(); err != nil {
		return nil, fmt.Errorf("S1016 read template name: %w", err)
	}
	if _, err := r.ReadPString(); err != nil {
		return nil, fmt.Errorf("S1016 read template uuid: %w", err)
	}
	tailStart := 126 + r.Offset()
	tail := body[tailStart:]
	if len(tail) < 26 {
		return nil, fmt.Errorf("S1016 tail too short for currencies and queryUrl: %d", len(tail))
	}
	qr := protocol.NewReader(tail[24:])
	if _, err := qr.ReadPString(); err != nil {
		return nil, fmt.Errorf("S1016 read template queryUrl: %w", err)
	}
	technoTail := tail[24+qr.Offset():]

	head := make([]byte, 126)
	copy(head, body[:126])
	binary.LittleEndian.PutUint32(head[0:4], uint32(p.ProfileID))
	head[4] = uint8(p.Sex)
	head[5] = uint8(p.Level)
	binary.LittleEndian.PutUint32(head[6:10], vip.ExpiryTimestampU32(p.VipExpiresAt))
	binary.LittleEndian.PutUint32(head[10:14], uint32(p.Exp))
	if p.VipPoints > 0 {
		binary.LittleEndian.PutUint32(head[46:50], uint32(p.VipPoints))
	} else {
		binary.LittleEndian.PutUint32(head[46:50], 0)
	}
	if p.VipPointsToday > 0 {
		todayPts := int(p.VipPointsToday)
		if todayPts > 65535 {
			todayPts = 65535
		}
		binary.LittleEndian.PutUint16(head[50:52], uint16(todayPts))
	} else {
		binary.LittleEndian.PutUint16(head[50:52], 0)
	}
	binary.LittleEndian.PutUint32(head[52:56], uint32(p.Avatar))
	binary.LittleEndian.PutUint32(head[56:60], uint32(p.DecorateID))
	binary.LittleEndian.PutUint32(head[68:72], 0)
	const thewOffset = 76
	if stamina != nil {
		binary.LittleEndian.PutUint16(head[thewOffset:thewOffset+2], uint16(stamina.Thew))
		binary.LittleEndian.PutUint16(head[thewOffset+2:thewOffset+4], uint16(stamina.ThewBuy))
	}
	if p.GoldenPool > 0 {
		binary.LittleEndian.PutUint32(head[92:96], uint32(p.GoldenPool))
	} else {
		binary.LittleEndian.PutUint32(head[92:96], 0)
	}
	bonusSlots := int(p.InventorySlots) - 45
	if bonusSlots < 0 {
		bonusSlots = 0
	}
	binary.LittleEndian.PutUint16(head[118:120], uint16(bonusSlots))
	binary.LittleEndian.PutUint32(head[122:126], militaryStar)

	w := protocol.NewWriter(len(head) + 4 + len(p.Name) + len(p.CharUuid) + 24 + 2 + len(queryURL) + len(technoTail))
	w.WriteBytes(head)
	w.WritePString(p.Name)
	w.WritePString(p.CharUuid)
	currencies := [6]int64{p.Gold, p.Silver, p.Voucher, p.Honor, p.Crystal, p.PresentPoint}
	for _, v := range currencies {
		w.WriteU32(uint32(clampInt32(v)))
	}
	w.WritePString(queryURL)
	w.WriteBytes(technoTail)
	return w.Bytes(), nil
}

func clampInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func toWireGarage(rows []sqlcdb.GarageTank, selectedUUID string) []protocol.GarageTank {
	out := make([]protocol.GarageTank, 0, len(rows))
	for _, r := range rows {
		extFlag := uint32(r.ExtFlag) &^ 2
		if r.Uuid == selectedUUID {
			extFlag |= 2
		}
		out = append(out, protocol.GarageTank{
			UUID:            r.Uuid,
			TankID:          uint32(r.TankID),
			Level:           uint8(r.Level),
			Exp:             uint32(r.NExp),
			ExtFlag:         extFlag,
			StthLevel:       uint8(r.StthLevel),
			ExternalID:      uint32(r.ExternalID),
			WarCount:        uint32(r.WarCount),
			WeekWarCount:    uint32(r.WeekWarCount),
			ContType:        uint8(r.ContType),
			CashHire:        uint8(r.CashHire),
			CoinHire:        uint8(r.CoinHire),
			ExistTime:       uint32(r.ExistTime),
			HaloID:          uint32(r.HaloID),
			SkinFrameType:   uint8(r.SkinFrameType),
			OwnTime:         uint32(r.OwnTime),
			StthCount:       uint8(r.StthCount),
			ComSkillID:      uint32(r.ComSkillID),
			CrystalSchemeID: uint8(r.CrystalSchemeID),
			TalPageUUID:     r.TalPageUuid,
			ProfVal:         uint32(r.ProfVal),
			BattleGains:     r.BattleGains,
		})
	}
	return out
}
