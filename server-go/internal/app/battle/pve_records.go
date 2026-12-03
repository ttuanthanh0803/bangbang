package battle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/protocol"
)

const (
	// PvERecordNotifyNormal is NotifyPveRecord.NORMAL_NOTIFY (1) for C558 query responses.
	PvERecordNotifyNormal uint8 = 1
	// PvERecordNotifyNew is NotifyPveRecord.NEW_RECORD (2) pushed when a stage speed record is broken.
	PvERecordNotifyNew uint8 = 2
	// PvERecordValidSeconds matches PVE_RECORD_VALID_TYPE.RECORD_VALID_TIME (7 days).
	PvERecordValidSeconds int64 = 7 * 86400
)

// PvERecordPlayer mirrors sixcube.protocol.BulkDataType.RECORD_BRIEF.
type PvERecordPlayer struct {
	AcctID   uint32 `json:"acct_id"`
	CharUUID string `json:"char_uuid"`
	Name     string `json:"name"`
}

// PvERecord mirrors sixcube.protocol.CharMessage.OnePveRecord.
type PvERecord struct {
	MapID    uint32
	PassTime uint32
	UseTime  uint32
	Players  []PvERecordPlayer
}

// EncodeNotifyPvERecord builds MsgSNotifyPveRecord (1516) matching AS3 NotifyPveRecord.
func EncodeNotifyPvERecord(rec PvERecord, notifyType uint8) []byte {
	w := protocol.NewWriter(32 + len(rec.Players)*40)
	w.WriteU32(rec.MapID)
	w.WriteU32(rec.PassTime)
	w.WriteU32(rec.UseTime)
	w.WriteU16(uint16(len(rec.Players)))
	for _, p := range rec.Players {
		w.WriteU32(p.AcctID)
		w.WritePString(p.CharUUID)
		w.WritePString(p.Name)
	}
	w.WriteU8(notifyType)
	return protocol.EncodeFrame(1516, w.Bytes())
}

// GetPvERecord returns the active fastest clear record for mapID, or an empty record if none/expired.
func GetPvERecord(ctx context.Context, pool *pgxpool.Pool, mapID uint32, nowSec int64) (PvERecord, error) {
	empty := PvERecord{MapID: mapID}
	if pool == nil || mapID == 0 {
		return empty, nil
	}
	var passTime int64
	var useTime int32
	var rawPlayers []byte
	err := pool.QueryRow(ctx, `
		SELECT pass_time, use_time, players_json
		FROM pve_records
		WHERE map_id = $1
	`, int32(mapID)).Scan(&passTime, &useTime, &rawPlayers)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return empty, nil
		}
		return empty, fmt.Errorf("query pve_records for map %d: %w", mapID, err)
	}
	if passTime <= 0 || useTime <= 0 || (nowSec > 0 && nowSec-passTime >= PvERecordValidSeconds) {
		return empty, nil
	}
	var players []PvERecordPlayer
	if len(rawPlayers) > 0 {
		_ = json.Unmarshal(rawPlayers, &players)
	}
	return PvERecord{
		MapID:    mapID,
		PassTime: uint32(passTime),
		UseTime:  uint32(useTime),
		Players:  players,
	}, nil
}

// RecordPvEClear atomically updates pve_records if no active record exists or useTimeSec beats the existing record.
func RecordPvEClear(
	ctx context.Context,
	pool *pgxpool.Pool,
	mapID uint32,
	useTimeSec int,
	passTimeSec int64,
	players []PvERecordPlayer,
) (PvERecord, bool, error) {
	if pool == nil || mapID == 0 {
		return PvERecord{MapID: mapID}, false, nil
	}
	if useTimeSec < 1 {
		useTimeSec = 1
	}
	if passTimeSec < 1 {
		passTimeSec = 1
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return PvERecord{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curPass int64
	var curUse int32
	var curPlayersRaw []byte
	var hasRow bool
	err = tx.QueryRow(ctx, `
		SELECT pass_time, use_time, players_json
		FROM pve_records
		WHERE map_id = $1
		FOR UPDATE
	`, int32(mapID)).Scan(&curPass, &curUse, &curPlayersRaw)
	if err == nil {
		hasRow = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return PvERecord{}, false, fmt.Errorf("lock pve_records for map %d: %w", mapID, err)
	}

	expired := !hasRow || curPass <= 0 || curUse <= 0 || (passTimeSec-curPass >= PvERecordValidSeconds)
	if !expired && int32(useTimeSec) >= curUse {
		var curPlayers []PvERecordPlayer
		if len(curPlayersRaw) > 0 {
			_ = json.Unmarshal(curPlayersRaw, &curPlayers)
		}
		return PvERecord{
			MapID:    mapID,
			PassTime: uint32(curPass),
			UseTime:  uint32(curUse),
			Players:  curPlayers,
		}, false, nil
	}

	playersJSON, err := json.Marshal(players)
	if err != nil {
		return PvERecord{}, false, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO pve_records (map_id, pass_time, use_time, players_json, updated_at)
		VALUES ($1, $2, $3, $4::jsonb, NOW())
		ON CONFLICT (map_id) DO UPDATE
		SET pass_time = EXCLUDED.pass_time,
		    use_time = EXCLUDED.use_time,
		    players_json = EXCLUDED.players_json,
		    updated_at = NOW()
	`, int32(mapID), passTimeSec, int32(useTimeSec), string(playersJSON)); err != nil {
		return PvERecord{}, false, fmt.Errorf("upsert pve_records for map %d: %w", mapID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PvERecord{}, false, err
	}
	return PvERecord{
		MapID:    mapID,
		PassTime: uint32(passTimeSec),
		UseTime:  uint32(useTimeSec),
		Players:  players,
	}, true, nil
}
