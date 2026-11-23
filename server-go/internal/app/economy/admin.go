package economy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	adminBuffGoldTarget    int64 = 10_000_000
	adminBuffSilverTarget  int64 = 50_000_000
	adminBuffVoucherTarget int64 = 10_000_000
	adminBuffHonorTarget   int64 = 1_000_000
	adminBuffCrystalTarget int64 = 1_000_000
	adminBuffMatQty        int32 = 999
)

var adminBuffMaterialIDs = []int32{
	2600002, // Tank upgrade stone
	2600003, // Team rename card
	2600006, // Guild rename card
	2600007, // Guild create card
	4000001, // Strengthen stone
	8000002, // Guild donation item
	8000024, // Booster material
}

// AdminBuffResult summarizes what AdminBuff granted to a profile.
type AdminBuffResult struct {
	ProfileID       int64 `json:"profile_id"`
	TanksGranted    int   `json:"tanks_granted"`
	MaterialsAdded  int   `json:"materials_added"`
	LedgerEntries   int   `json:"ledger_entries"`
	TotalGarageSize int   `json:"total_garage_size"`
}

// AdminAccountSummary describes an account for local admin listing/lifecycle.
type AdminAccountSummary struct {
	Username  string `json:"username"`
	ProfileID int64  `json:"profile_id"`
	CharUUID  string `json:"char_uuid"`
	Name      string `json:"name"`
	Disabled  bool   `json:"disabled"`
}

// LoadOrCreateAdminKey reads a 64-hex-char admin key from keyPath, creating it with mode 0600 if absent.
func LoadOrCreateAdminKey(keyPath string) (string, error) {
	if keyPath == "" {
		return "", errors.New("admin key path is required")
	}
	clean := filepath.Clean(keyPath)
	raw, err := os.ReadFile(clean)
	if err == nil {
		tok := strings.TrimSpace(string(raw))
		if len(tok) != 64 {
			return "", errors.New("invalid admin key length")
		}
		return tok, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return "", err
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf[:])
	f, err := os.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, wErr := f.WriteString(tok + "\n")
	cErr := f.Close()
	if wErr != nil {
		return "", wErr
	}
	if cErr != nil {
		return "", cErr
	}
	return tok, nil
}

// VerifyAdminKey performs a constant-time SHA-256 comparison between expected and provided tokens.
func VerifyAdminKey(expected, provided string) bool {
	if expected == "" || provided == "" {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	gotHash := sha256.Sum256([]byte(strings.TrimSpace(provided)))
	return subtle.ConstantTimeCompare(expHash[:], gotHash[:]) == 1
}

// AdminBuff grants all 91 playable tanks (tanks.PlayableTanks), upgrade materials, and currencies with ledger entries.
func AdminBuff(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	opID string,
) (AdminBuffResult, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	if opID == "" {
		opID = strconv.FormatInt(clk.Now().UnixNano(), 10)
	}
	nowSec := int32(clk.Now().Unix())
	var res AdminBuffResult
	res.ProfileID = profileID

	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		existingGarage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		ownedByID := make(map[int32]sqlcdb.GarageTank, len(existingGarage))
		maxOrd := int32(-1)
		for _, gt := range existingGarage {
			ownedByID[gt.TankID] = gt
			if gt.Ordinal > maxOrd {
				maxOrd = gt.Ordinal
			}
		}

		for _, spec := range tanks.PlayableTanks {
			tid := int32(spec.ID)
			if _, ok := ownedByID[tid]; ok {
				continue
			}
			maxOrd++
			extID := int32(0)
			if cat != nil {
				if row, rErr := cat.TableRow("TankUpTemplate_table.xml", map[string]string{
					"nTankId": strconv.Itoa(spec.ID),
					"nLevel":  "1",
				}); rErr == nil {
					if v, pErr := strconv.Atoi(row["nExternalId"]); pErr == nil {
						extID = int32(v)
					}
				}
			}
			tUUID := fmt.Sprintf("admin-tank-%d-%d", profileID, tid)
			if err := q.UpsertGarageTank(ctx, sqlcdb.UpsertGarageTankParams{
				ProfileID:  profileID,
				Ordinal:    maxOrd,
				Uuid:       tUUID,
				TankID:     tid,
				Level:      1,
				ExternalID: extID,
				OwnTime:    nowSec,
			}); err != nil {
				return fmt.Errorf("upsert tank %d: %w", tid, err)
			}
			res.TanksGranted++
		}
		res.TotalGarageSize = len(tanks.PlayableTanks)

		// Grant upgrade materials in container 2 (grocery bag).
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		usedSlots := make(map[int]bool)
		byTpl := make(map[int32]*sqlcdb.InventoryItem)
		for i := range items {
			if items[i].Container == 2 {
				usedSlots[int(items[i].SlotNo)] = true
				if _, exists := byTpl[items[i].TemplateID]; !exists {
					byTpl[items[i].TemplateID] = &items[i]
				}
			}
		}
		capLimit := capacityForContainer(2, profile)
		slot := 0
		for _, matID := range adminBuffMaterialIDs {
			if existing, ok := byTpl[matID]; ok {
				if existing.Count < adminBuffMatQty {
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profileID,
						Container: existing.Container,
						Uuid:      existing.Uuid,
						Count:     adminBuffMatQty,
						ExtFlag:   existing.ExtFlag,
					}); err != nil {
						return err
					}
					res.MaterialsAdded++
				}
				continue
			}
			for slot < capLimit && usedSlots[slot] {
				slot++
			}
			if slot >= capLimit {
				break
			}
			usedSlots[slot] = true
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  profileID,
				Container:  2,
				Uuid:       fmt.Sprintf("admin-mat-%d-%d", profileID, matID),
				TemplateID: matID,
				ExtFlag:    1,
				Count:      adminBuffMatQty,
				CreateTime: nowSec,
				SlotNo:     int16(slot),
			}); err != nil {
				return err
			}
			res.MaterialsAdded++
		}

		// Top up currencies with immutable ledger entries.
		targets := []struct {
			currency string
			current  int64
			target   int64
		}{
			{CurrencyGold, profile.Gold, adminBuffGoldTarget},
			{CurrencySilver, profile.Silver, adminBuffSilverTarget},
			{CurrencyVoucher, profile.Voucher, adminBuffVoucherTarget},
			{CurrencyHonor, profile.Honor, adminBuffHonorTarget},
			{CurrencyCrystal, profile.Crystal, adminBuffCrystalTarget},
		}
		for _, t := range targets {
			if delta := t.target - t.current; delta > 0 {
				if err := ApplyCurrencyDeltaTx(
					ctx, q, &profile, t.currency, delta,
					"admin_buff_91", fmt.Sprintf("admin-buff:%d:%s:%s", profileID, t.currency, opID),
				); err != nil {
					return err
				}
				res.LedgerEntries++
			}
		}
		return nil
	})
	if err != nil {
		return AdminBuffResult{}, err
	}
	return res, nil
}

// AdminDisableAccount soft-disables an account and revokes all active HTTP sessions.
func AdminDisableAccount(ctx context.Context, pool *pgxpool.Pool, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("username is required")
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		n, err := q.SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
			Username: username,
			Disabled: true,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		_, err = q.DeleteSessionsByUsername(ctx, username)
		return err
	})
}

// AdminEnableAccount re-enables a soft-disabled account.
func AdminEnableAccount(ctx context.Context, pool *pgxpool.Pool, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("username is required")
	}
	n, err := sqlcdb.New(pool).SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
		Username: username,
		Disabled: false,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// AdminResetPassword updates an account password hash and revokes existing sessions.
func AdminResetPassword(ctx context.Context, pool *pgxpool.Pool, username, newPassword string) error {
	username = strings.TrimSpace(username)
	if username == "" || len(newPassword) < 1 || len(newPassword) > 256 {
		return errors.New("invalid username or password")
	}
	hashBytes, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		n, err := q.UpdateUserPasswordHash(ctx, sqlcdb.UpdateUserPasswordHashParams{
			Username:     username,
			PasswordHash: string(hashBytes),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		_, err = q.DeleteSessionsByUsername(ctx, username)
		return err
	})
}

// AdminListAccounts returns all profiles joined with their user disabled status.
func AdminListAccounts(ctx context.Context, pool *pgxpool.Pool) ([]AdminAccountSummary, error) {
	q := sqlcdb.New(pool)
	profiles, err := q.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AdminAccountSummary, 0, len(profiles))
	for _, p := range profiles {
		u, err := q.GetUserByUsername(ctx, p.Username)
		disabled := false
		if err == nil {
			disabled = u.Disabled
		}
		out = append(out, AdminAccountSummary{
			Username:  p.Username,
			ProfileID: p.ProfileID,
			CharUUID:  p.CharUuid,
			Name:      p.Name,
			Disabled:  disabled,
		})
	}
	return out, nil
}
