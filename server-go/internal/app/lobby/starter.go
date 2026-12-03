// Package lobby implements account character initialization, starter profile/garage/inventory,
// Sixcube AUTH/GATE/CHAT lobby handlers, and player settings persistence.
package lobby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	ashAvatarTemplateID = 2801001
	containerCloset     = 4
)

// EnsureProfile returns the player's normalized Postgres profile, creating the starter profile,
// 3 basic tanks, Ash avatar outfit, and initial ledger entries atomically on first bind.
func EnsureProfile(ctx context.Context, pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, username string) (sqlcdb.Profile, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	q := sqlcdb.New(pool)
	existing, err := q.GetProfileByUsername(ctx, username)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return sqlcdb.Profile{}, fmt.Errorf("lookup profile %q: %w", username, err)
	}

	var profile sqlcdb.Profile
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, txq *sqlcdb.Queries) error {
		created, err := EnsureProfileInTx(ctx, txq, catalog, clk, username)
		if err != nil {
			return err
		}
		profile = created
		return nil
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return q.GetProfileByUsername(ctx, username)
		}
		return sqlcdb.Profile{}, err
	}
	return profile, nil
}

// EnsureProfileInTx creates the starter profile within an existing database transaction if absent.
func EnsureProfileInTx(ctx context.Context, q *sqlcdb.Queries, catalog *gamedata.Catalog, clk clock.Clock, username string) (sqlcdb.Profile, error) {
	if existing, err := q.GetProfileByUsername(ctx, username); err == nil {
		return existing, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return sqlcdb.Profile{}, fmt.Errorf("check profile %q: %w", username, err)
	}

	if clk == nil {
		clk = clock.NewReal()
	}
	now := clk.Now()
	nowSec := int32(now.Unix())

	starter := catalog.StarterProfile()
	profileID, err := q.NextProfileID(ctx)
	if err != nil {
		return sqlcdb.Profile{}, fmt.Errorf("next profile id: %w", err)
	}
	charUUID := fmt.Sprintf("multiplayer-char-%d", profileID)

	selectedTankID := starter.SelectedTankID
	if selectedTankID == 0 && len(starter.Tanks) > 0 {
		selectedTankID = starter.Tanks[0].TankID
	}
	selectedTankUUID := fmt.Sprintf("char-%d-tank-%d", profileID, selectedTankID)
	selectedTankLevel := int16(1)
	selectedTankStrength := int16(0)
	selectedTankExt := int32(0)

	type starterGarageRow struct {
		ordinal int32
		tank    gamedata.StarterTank
		uuid    string
		extID   int32
		extFlag int32
	}
	garageRows := make([]starterGarageRow, 0, len(starter.Tanks))
	for i, t := range starter.Tanks {
		extID := resolveTankExternal(catalog, t.TankID, t.Level)
		uuid := fmt.Sprintf("char-%d-tank-%d", profileID, t.TankID)
		extFlag := int32(0)
		if t.TankID == selectedTankID {
			extFlag = 2
			selectedTankLevel = int16(t.Level)
			selectedTankStrength = int16(t.StthLevel)
			selectedTankExt = extID
		}
		garageRows = append(garageRows, starterGarageRow{
			ordinal: int32(i),
			tank:    t,
			uuid:    uuid,
			extID:   extID,
			extFlag: extFlag,
		})
	}

	profile, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        profileID,
		Username:         username,
		CharUuid:         charUUID,
		Name:             username,
		Level:            int16(starter.Level),
		Sex:              int16(starter.Sex),
		VipLevel:         int16(starter.VIPLevel),
		Avatar:           int32(starter.Avatar),
		DecorateID:       int32(starter.DecorateID),
		InventorySlots:   int16(starter.InventorySlots),
		SelectedTankUuid: selectedTankUUID,
		TankID:           int32(selectedTankID),
		TankLevel:        selectedTankLevel,
		TankStrength:     selectedTankStrength,
		TankExt:          selectedTankExt,
		HaloID:           0,
		SkinFrameType:    0,
		Gold:             starter.Currency.Gold,
		Silver:           starter.Currency.Silver,
		Voucher:          starter.Currency.Voucher,
		Honor:            0,
		Crystal:          0,
		PresentPoint:     0,
	})
	if err != nil {
		return sqlcdb.Profile{}, fmt.Errorf("create starter profile: %w", err)
	}

	for _, row := range garageRows {
		if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
			ProfileID:     profileID,
			Ordinal:       row.ordinal,
			Uuid:          row.uuid,
			TankID:        int32(row.tank.TankID),
			Level:         int16(row.tank.Level),
			ExtFlag:       row.extFlag,
			StthLevel:     int16(row.tank.StthLevel),
			ExternalID:    row.extID,
			OwnTime:       nowSec,
			TalPageUuid:   "",
			SkinFrameType: 0,
		}); err != nil {
			return sqlcdb.Profile{}, fmt.Errorf("insert starter tank %d: %w", row.tank.TankID, err)
		}
	}
	if len(garageRows) > 0 {
		starterGarage := make([]sqlcdb.GarageTank, 0, len(garageRows))
		for _, row := range garageRows {
			starterGarage = append(starterGarage, sqlcdb.GarageTank{
				TankID:   int32(row.tank.TankID),
				Level:    int16(row.tank.Level),
				ContType: 0,
			})
		}
		if err := economy.RecordMilitaryStarsTx(ctx, q, profileID, economy.CountMilitaryStars(starterGarage), clk.Now().UnixNano()); err != nil {
			return sqlcdb.Profile{}, fmt.Errorf("record starter military stars: %w", err)
		}
	}

	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  profileID,
		Container:  containerCloset,
		Uuid:       fmt.Sprintf("starter-ash-%d", profileID),
		TemplateID: ashAvatarTemplateID,
		ExtFlag:    32,
		Count:      1,
		CreateTime: nowSec,
		SlotNo:     0,
	}); err != nil {
		return sqlcdb.Profile{}, fmt.Errorf("insert starter ash item: %w", err)
	}

	if starter.Currency.Gold > 0 {
		if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    profileID,
			Currency:     "gold",
			Delta:        starter.Currency.Gold,
			BalanceAfter: starter.Currency.Gold,
			Reason:       "starter_grant",
			RefID:        fmt.Sprintf("starter:%d:gold", profileID),
		}); err != nil {
			return sqlcdb.Profile{}, fmt.Errorf("insert starter gold ledger: %w", err)
		}
	}
	if starter.Currency.Silver > 0 {
		if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    profileID,
			Currency:     "silver",
			Delta:        starter.Currency.Silver,
			BalanceAfter: starter.Currency.Silver,
			Reason:       "starter_grant",
			RefID:        fmt.Sprintf("starter:%d:silver", profileID),
		}); err != nil {
			return sqlcdb.Profile{}, fmt.Errorf("insert starter silver ledger: %w", err)
		}
	}
	if starter.Currency.Voucher > 0 {
		if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    profileID,
			Currency:     "voucher",
			Delta:        starter.Currency.Voucher,
			BalanceAfter: starter.Currency.Voucher,
			Reason:       "starter_grant",
			RefID:        fmt.Sprintf("starter:%d:voucher", profileID),
		}); err != nil {
			return sqlcdb.Profile{}, fmt.Errorf("insert starter voucher ledger: %w", err)
		}
	}

	return profile, nil
}

type seedDocument struct {
	State struct {
		Level        int32 `json:"level"`
		VIPLevel     int32 `json:"vip_level"`
		TankID       int32 `json:"tank_id"`
		TankLevel    int32 `json:"tank_level"`
		TankStrength int32 `json:"tank_strength"`
		TankExt      int32 `json:"tank_ext"`
	} `json:"state"`
	Tanks []struct {
		TankID          int32  `json:"tank_id"`
		Level           int16  `json:"level"`
		NExp            int32  `json:"n_exp"`
		ExtFlag         int32  `json:"ext_flag"`
		StthLevel       int16  `json:"stth_level"`
		ExternalID      int32  `json:"external_id"`
		HaloID          int32  `json:"halo_id"`
		SkinFrameType   int16  `json:"skin_frame_type"`
		OwnTime         int32  `json:"own_time"`
		StthCount       int16  `json:"stth_count"`
		ComSkillID      int32  `json:"com_skill_id"`
		CrystalSchemeID int16  `json:"crystal_scheme_id"`
		TalPageUUID     string `json:"tal_page_uuid"`
	} `json:"tanks"`
	Currency []int64 `json:"currency"`
}

// BuffProfileAll91Tanks upgrades a test/dev profile to level 36 and unlocks all 91 tanks
// from character_seed_v1.json, strictly callable from loopback /admin/buff/.
func BuffProfileAll91Tanks(ctx context.Context, pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, profileID int64) (int, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	var seed seedDocument
	if err := json.Unmarshal(catalog.CharacterSeedV1(), &seed); err != nil {
		return 0, fmt.Errorf("decode character_seed_v1: %w", err)
	}
	if len(seed.Tanks) == 0 {
		return 0, errors.New("character_seed_v1 has no tanks")
	}

	selectedUUID := ""
	var selectedTankID = seed.State.TankID
	if selectedTankID == 0 {
		selectedTankID = seed.Tanks[0].TankID
	}

	nowSec := int32(clk.Now().Unix())
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		for i, t := range seed.Tanks {
			uuid := fmt.Sprintf("char-%d-tank-%d", profileID, t.TankID)
			extFlag := t.ExtFlag &^ 2
			if t.TankID == selectedTankID {
				extFlag |= 2
				selectedUUID = uuid
			}
			ownTime := t.OwnTime
			if ownTime == 0 {
				ownTime = nowSec
			}
			if err := q.UpsertGarageTank(ctx, sqlcdb.UpsertGarageTankParams{
				ProfileID:       profileID,
				Ordinal:         int32(i),
				Uuid:            uuid,
				TankID:          t.TankID,
				Level:           t.Level,
				NExp:            t.NExp,
				ExtFlag:         extFlag,
				StthLevel:       t.StthLevel,
				ExternalID:      t.ExternalID,
				HaloID:          t.HaloID,
				SkinFrameType:   t.SkinFrameType,
				OwnTime:         ownTime,
				StthCount:       t.StthCount,
				ComSkillID:      t.ComSkillID,
				CrystalSchemeID: t.CrystalSchemeID,
				TalPageUuid:     t.TalPageUUID,
			}); err != nil {
				return fmt.Errorf("upsert tank %d: %w", t.TankID, err)
			}
		}
		if selectedUUID == "" {
			selectedUUID = fmt.Sprintf("char-%d-tank-%d", profileID, seed.Tanks[0].TankID)
		}

		newGold := profile.Gold
		newSilver := profile.Silver
		newVoucher := profile.Voucher
		if len(seed.Currency) >= 3 {
			if seed.Currency[0] > newGold {
				newGold = seed.Currency[0]
			}
			if seed.Currency[1] > newSilver {
				newSilver = seed.Currency[1]
			}
			if seed.Currency[2] > newVoucher {
				newVoucher = seed.Currency[2]
			}
		}

		if err := q.UpdateProfileAdminBuff(ctx, sqlcdb.UpdateProfileAdminBuffParams{
			ProfileID:        profileID,
			Level:            int16(seed.State.Level),
			VipLevel:         int16(seed.State.VIPLevel),
			SelectedTankUuid: selectedUUID,
			TankID:           selectedTankID,
			TankLevel:        int16(seed.State.TankLevel),
			TankStrength:     int16(seed.State.TankStrength),
			TankExt:          seed.State.TankExt,
			Gold:             newGold,
			Silver:           newSilver,
			Voucher:          newVoucher,
		}); err != nil {
			return err
		}
		allGarage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		if len(allGarage) > 0 {
			if err := economy.RecordMilitaryStarsTx(ctx, q, profileID, economy.CountMilitaryStars(allGarage), clk.Now().UnixNano()); err != nil {
				return err
			}
		}

		if delta := newGold - profile.Gold; delta > 0 {
			if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
				ProfileID:    profileID,
				Currency:     "gold",
				Delta:        delta,
				BalanceAfter: newGold,
				Reason:       "admin_buff_91",
				RefID:        fmt.Sprintf("admin-buff:%d:gold:%d", profileID, clk.Now().UnixNano()),
			}); err != nil {
				return err
			}
		}
		if delta := newSilver - profile.Silver; delta > 0 {
			if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
				ProfileID:    profileID,
				Currency:     "silver",
				Delta:        delta,
				BalanceAfter: newSilver,
				Reason:       "admin_buff_91",
				RefID:        fmt.Sprintf("admin-buff:%d:silver:%d", profileID, clk.Now().UnixNano()),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(seed.Tanks), nil
}

func resolveTankExternal(catalog *gamedata.Catalog, tankID, level int) int32 {
	if catalog == nil {
		return 0
	}
	row, err := catalog.TableRow("TankUpTemplate_table.xml", map[string]string{
		"nTankId": strconv.Itoa(tankID),
		"nLevel":  strconv.Itoa(level),
	})
	if err != nil {
		return 0
	}
	ext, err := strconv.ParseInt(row["nExternal"], 10, 32)
	if err != nil {
		return 0
	}
	return int32(ext)
}
