package economy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/auth"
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

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// LoadOrCreateAdminKey reads a 64-hex-char admin key from keyPath, creating it with mode 0600 if absent.
func LoadOrCreateAdminKey(keyPath string) (string, error) {
	if keyPath == "" {
		return "", errors.New("admin key path is required")
	}
	for _, part := range strings.Split(filepath.ToSlash(keyPath), "/") {
		if part == ".." {
			return "", errors.New("admin key path must not contain parent traversal")
		}
	}
	clean := filepath.Clean(keyPath)
	if abs, absErr := filepath.Abs(clean); absErr == nil {
		for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
			if dirInfo, dErr := os.Lstat(dir); dErr == nil {
				if dirInfo.Mode()&os.ModeSymlink != 0 {
					return "", errors.New("admin key path must not contain symlinks")
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
	}
	if info, lErr := os.Lstat(clean); lErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("admin key path must not be a symlink")
		}
		if !info.Mode().IsRegular() || info.Size() > 128 {
			return "", errors.New("admin key must be a small regular file")
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			return "", errors.New("admin key must be chmod 600")
		}
		f, err := os.Open(clean)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		fInfo, err := f.Stat()
		if err != nil {
			return "", err
		}
		if !os.SameFile(info, fInfo) {
			return "", errors.New("admin key changed while opening")
		}
		buf := make([]byte, 129)
		n, err := f.Read(buf)
		if err != nil && err.Error() != "EOF" {
			return "", err
		}
		tok := strings.TrimSpace(string(buf[:n]))
		if !isHex64(tok) {
			return "", errors.New("invalid admin key format")
		}
		return tok, nil
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return "", lErr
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

// CheckAdminKeyOutsideWWW rejects admin key paths located inside wwwDir (matching admin_buff.py::_safe_key_path).
func CheckAdminKeyOutsideWWW(keyPath, wwwDir string) error {
	if strings.TrimSpace(wwwDir) == "" {
		return nil
	}
	absKey, err := filepath.Abs(filepath.Clean(keyPath))
	if err != nil {
		return err
	}
	absWWW, err := filepath.Abs(filepath.Clean(wwwDir))
	if err != nil {
		return err
	}
	if resolvedWWW, rErr := filepath.EvalSymlinks(absWWW); rErr == nil {
		absWWW = resolvedWWW
	}
	if resolvedDir, dErr := filepath.EvalSymlinks(filepath.Dir(absKey)); dErr == nil {
		absKey = filepath.Join(resolvedDir, filepath.Base(absKey))
	}
	rel, err := filepath.Rel(absWWW, absKey)
	if err != nil {
		return err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return errors.New("admin key must be outside www")
	}
	return nil
}

// LoadOrCreateAdminKeyInDir enforces CheckAdminKeyOutsideWWW before LoadOrCreateAdminKey.
func LoadOrCreateAdminKeyInDir(keyPath, wwwDir string) (string, error) {
	if err := CheckAdminKeyOutsideWWW(keyPath, wwwDir); err != nil {
		return "", err
	}
	return LoadOrCreateAdminKey(keyPath)
}

// VerifyAdminKey performs a constant-time SHA-256 comparison between expected and provided tokens.
func VerifyAdminKey(expected, provided string) bool {
	provided = strings.TrimSpace(provided)
	if !isHex64(expected) || !isHex64(provided) {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	gotHash := sha256.Sum256([]byte(provided))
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
					extRaw := row["nExternal"]
					if extRaw == "" {
						extRaw = row["nExternalId"]
					}
					if v, pErr := strconv.Atoi(extRaw); pErr == nil {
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
		res.TotalGarageSize = len(existingGarage) + res.TanksGranted
		allGarage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		if len(allGarage) > 0 {
			if err := RecordMilitaryStarsTx(ctx, q, profileID, CountMilitaryStars(allGarage), clk.Now().UnixNano()); err != nil {
				return err
			}
		}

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

// AdminResetPassword updates an account Argon2id password hash and revokes existing sessions.
func AdminResetPassword(ctx context.Context, pool *pgxpool.Pool, username, newPassword string) error {
	username = strings.TrimSpace(username)
	minRunes := 6
	if username == "1" {
		minRunes = 1
	}
	runeCount := utf8.RuneCountInString(newPassword)
	if username == "" || runeCount < minRunes || runeCount > 256 || len([]byte(newPassword)) > 1024 || strings.ContainsRune(newPassword, 0) {
		return errors.New("invalid username or password")
	}
	hashStr, err := auth.DefaultHasher().Hash(newPassword)
	if err != nil {
		return err
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if err != nil {
			return err
		}
		if u.Disabled {
			return errors.New("account is disabled; enable it before resetting password")
		}
		n, err := q.UpdateUserPasswordHash(ctx, sqlcdb.UpdateUserPasswordHashParams{
			Username:     username,
			PasswordHash: hashStr,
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

// AdminError mirrors admin_buff.py::AdminError / admin_accounts.py::AccountError with HTTP status & error code.
type AdminError struct {
	Status  int
	Code    string
	Message string
}

func (e *AdminError) Error() string {
	return e.Message
}

func newAdminError(status int, code, message string) *AdminError {
	return &AdminError{Status: status, Code: code, Message: message}
}

// --- M8.13 Offline Installer Entitlements (account_entitlements_m813.py) ---

const (
	m813Username  = "1"
	m813CardID    = int32(2600002)
	m813CardCount = int32(9999)
	m813ReceiptOp = "m813_entitlements_once"
)

var m813SupportedHalos = []int32{5500002, 5500004, 5500005, 5500006, 5500007}

// M813EntitlementsResult mirrors account_entitlements_m813.py::grant() receipt.
type M813EntitlementsResult struct {
	AlreadyApplied        bool    `json:"already_applied"`
	ProfileID             int64   `json:"profile_id"`
	Username              string  `json:"username"`
	RenameCardsAdded      int32   `json:"rename_cards_added"`
	HalosAdded            []int32 `json:"halos_added"`
	HalosAvailable        []int32 `json:"halos_available"`
	GroceryCapacityBefore int     `json:"grocery_capacity_before"`
	GroceryCapacityAfter  int     `json:"grocery_capacity_after"`
	GrantedAt             int64   `json:"granted_at"`
}

// GrantM813Entitlements ports account_entitlements_m813.py::grant for username "1".
func GrantM813Entitlements(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	username string,
) (M813EntitlementsResult, error) {
	if username == "" {
		username = m813Username
	}
	if username != m813Username {
		return M813EntitlementsResult{}, errors.New("M8.13 chỉ cấp cho tài khoản 1 đã được chỉ định.")
	}
	if cat == nil {
		return M813EntitlementsResult{}, errors.New("catalog is required for M8.13 grant")
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	// Validate item templates against ItemTemplate_table.xml before opening tx.
	type tplSpec struct {
		container int32
		limit     int32
	}
	templates := make(map[int32]tplSpec, len(m813SupportedHalos)+1)
	checkList := make([]int32, 0, len(m813SupportedHalos)+1)
	checkList = append(checkList, m813SupportedHalos...)
	checkList = append(checkList, m813CardID)
	for _, itemID := range checkList {
		row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
			"nItemId": strconv.FormatInt(int64(itemID), 10),
		})
		if err != nil {
			return M813EntitlementsResult{}, fmt.Errorf("Sai dữ liệu gốc vật phẩm %d; chưa cấp đồ.", itemID)
		}
		cont, cErr := strconv.Atoi(row["nContType"])
		stackMax, sErr := strconv.Atoi(row["iStackMax"])
		expCont, expStack := 9, 1
		if itemID == m813CardID {
			expCont, expStack = 2, 9999
		}
		if cErr != nil || sErr != nil || cont != expCont || stackMax != expStack {
			return M813EntitlementsResult{}, fmt.Errorf("Sai dữ liệu gốc vật phẩm %d; chưa cấp đồ.", itemID)
		}
		templates[itemID] = tplSpec{container: int32(expCont), limit: int32(expStack)}
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return M813EntitlementsResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	profMeta, err := q.GetProfileByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return M813EntitlementsResult{}, errors.New("Chưa có nhân vật của tài khoản 1. Đăng nhập tạo nhân vật rồi chạy lại bước cấp đồ.")
		}
		return M813EntitlementsResult{}, err
	}
	profile, err := q.GetProfileForUpdate(ctx, profMeta.ProfileID)
	if err != nil {
		return M813EntitlementsResult{}, err
	}

	if prev, rErr := q.GetShopReceipt(ctx, sqlcdb.GetShopReceiptParams{
		ProfileID:   profile.ProfileID,
		OperationID: m813ReceiptOp,
	}); rErr == nil {
		var receipt M813EntitlementsResult
		if uErr := json.Unmarshal(prev.ReceiptJson, &receipt); uErr == nil {
			receipt.AlreadyApplied = true
			return receipt, nil
		}
	} else if !errors.Is(rErr, pgx.ErrNoRows) {
		return M813EntitlementsResult{}, rErr
	}

	items, err := q.ListInventoryItemsByProfile(ctx, profile.ProfileID)
	if err != nil {
		return M813EntitlementsResult{}, err
	}
	byCont := make(map[int32][]sqlcdb.InventoryItem)
	occupiedByCont := make(map[int32]map[int16]bool)
	for _, it := range items {
		byCont[it.Container] = append(byCont[it.Container], it)
		if occupiedByCont[it.Container] == nil {
			occupiedByCont[it.Container] = make(map[int16]bool)
		}
		occupiedByCont[it.Container][it.SlotNo] = true
	}

	nowSec := int32(clk.Now().Unix())
	addItem := func(itemID, count int32) error {
		spec := templates[itemID]
		bag := byCont[spec.container]
		sort.SliceStable(bag, func(i, j int) bool {
			return bag[i].SlotNo < bag[j].SlotNo
		})
		for idx := range bag {
			it := &bag[idx]
			if it.TemplateID == itemID && it.LifeTime == 0 && it.Count > 0 && it.Count < spec.limit {
				take := spec.limit - it.Count
				if count < take {
					take = count
				}
				it.Count += take
				count -= take
				if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
					ProfileID: profile.ProfileID,
					Container: it.Container,
					Uuid:      it.Uuid,
					Count:     it.Count,
					ExtFlag:   it.ExtFlag,
				}); err != nil {
					return err
				}
				if count == 0 {
					return nil
				}
			}
		}
		occ := occupiedByCont[spec.container]
		if occ == nil {
			occ = make(map[int16]bool)
			occupiedByCont[spec.container] = occ
		}
		for count > 0 {
			var freeSlot int16 = -1
			for s := int16(0); s < 32767; s++ {
				if !occ[s] {
					freeSlot = s
					break
				}
			}
			if freeSlot < 0 {
				return errors.New("inventory slot limit reached")
			}
			qty := spec.limit
			if count < qty {
				qty = count
			}
			var rnd [16]byte
			_, _ = rand.Read(rnd[:])
			newItem := sqlcdb.InventoryItem{
				ProfileID:  profile.ProfileID,
				Container:  spec.container,
				Uuid:       "m813-" + hex.EncodeToString(rnd[:]),
				TemplateID: itemID,
				Count:      qty,
				CreateTime: nowSec,
				SlotNo:     freeSlot,
			}
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  newItem.ProfileID,
				Container:  newItem.Container,
				Uuid:       newItem.Uuid,
				TemplateID: newItem.TemplateID,
				Count:      newItem.Count,
				CreateTime: newItem.CreateTime,
				SlotNo:     newItem.SlotNo,
			}); err != nil {
				return err
			}
			occ[freeSlot] = true
			byCont[spec.container] = append(byCont[spec.container], newItem)
			count -= qty
		}
		return nil
	}

	haloAdded := make([]int32, 0, len(m813SupportedHalos))
	for _, halo := range m813SupportedHalos {
		owned := false
		for _, it := range byCont[9] {
			if it.TemplateID == halo && it.Count > 0 && it.LifeTime == 0 {
				owned = true
				break
			}
		}
		if !owned {
			if err := addItem(halo, 1); err != nil {
				return M813EntitlementsResult{}, err
			}
			haloAdded = append(haloAdded, halo)
		}
	}
	if err := addItem(m813CardID, m813CardCount); err != nil {
		return M813EntitlementsResult{}, err
	}

	oldCap := capacityForContainer(2, profile)
	maxSlot := -1
	for _, it := range byCont[2] {
		if int(it.SlotNo) > maxSlot {
			maxSlot = int(it.SlotNo)
		}
	}
	newCap := oldCap
	if 1+maxSlot > newCap {
		newCap = 1 + maxSlot
	}
	if newCap > oldCap {
		if _, err := tx.Exec(ctx, "UPDATE profiles SET inventory_slots = $2, updated_at = NOW() WHERE profile_id = $1", profile.ProfileID, int16(newCap)); err != nil {
			return M813EntitlementsResult{}, err
		}
	}

	halosAvail := make([]int32, len(m813SupportedHalos))
	copy(halosAvail, m813SupportedHalos)
	receipt := M813EntitlementsResult{
		AlreadyApplied:        false,
		ProfileID:             profile.ProfileID,
		Username:              username,
		RenameCardsAdded:      m813CardCount,
		HalosAdded:            haloAdded,
		HalosAvailable:        halosAvail,
		GroceryCapacityBefore: oldCap,
		GroceryCapacityAfter:  newCap,
		GrantedAt:             clk.Now().Unix(),
	}
	recJSON, err := json.Marshal(receipt)
	if err != nil {
		return M813EntitlementsResult{}, err
	}
	if err := q.InsertShopReceipt(ctx, sqlcdb.InsertShopReceiptParams{
		ProfileID:   profile.ProfileID,
		OperationID: m813ReceiptOp,
		IntentHash:  m813ReceiptOp,
		ReceiptJson: recJSON,
	}); err != nil {
		return M813EntitlementsResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return M813EntitlementsResult{}, err
	}
	return receipt, nil
}

// --- Account Create / Soft-Delete / Restore & Two-Step Preview Proof (admin_accounts.py, admin_buff.py) ---

var (
	reAdminRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reAdminRevision  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const (
	adminSessionTTLSeconds = int64(1800)
	adminPreviewTTLSeconds = int64(300)
	adminMaxSessions       = 8
	adminMaxFailures       = 5
	adminFailureWindowSec  = int64(60)
	adminMaxProofsPerSess  = 32
	legacyProtectedPID     = int64(30000800)
)

func validateAdminUsername(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "1" {
		return u, nil
	}
	runes := utf8.RuneCountInString(u)
	if runes < 3 || runes > 32 || len([]byte(u)) > 128 {
		return "", newAdminError(400, "account_username_invalid", "Tên đăng nhập cần 3–32 ký tự, không chứa khoảng trắng/ký tự điều khiển hoặc < > &; tài khoản test 1 được giữ ngoại lệ.")
	}
	for _, r := range u {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '<' || r == '>' || r == '&' {
			return "", newAdminError(400, "account_username_invalid", "Tên đăng nhập cần 3–32 ký tự, không chứa khoảng trắng/ký tự điều khiển hoặc < > &; tài khoản test 1 được giữ ngoại lệ.")
		}
	}
	return u, nil
}

func validateAdminPassword(raw, username string) (string, error) {
	minRunes := 6
	if username == "1" {
		minRunes = 1
	}
	runes := utf8.RuneCountInString(raw)
	if runes < minRunes || runes > 256 || len([]byte(raw)) > 1024 || strings.ContainsRune(raw, 0) {
		return "", newAdminError(400, "account_password_invalid", fmt.Sprintf("Mật khẩu cần %d–256 ký tự, tối đa 1.024 byte UTF-8.", minRunes))
	}
	return raw, nil
}

// AdminCreateAccount creates a new user account with Argon2id password hashing (admin_accounts.py create).
func AdminCreateAccount(ctx context.Context, pool *pgxpool.Pool, username, password string) (AdminAccountSummary, error) {
	u, err := validateAdminUsername(username)
	if err != nil {
		return AdminAccountSummary{}, err
	}
	pw, err := validateAdminPassword(password, u)
	if err != nil {
		return AdminAccountSummary{}, err
	}
	hashStr, err := auth.DefaultHasher().Hash(pw)
	if err != nil {
		return AdminAccountSummary{}, err
	}

	var out AdminAccountSummary
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		existing, gErr := q.GetUserByUsername(ctx, u)
		if gErr == nil {
			if existing.Disabled {
				return newAdminError(409, "account_exists", "Tên này đã được xóa mềm. Chọn Khôi phục để dùng lại đúng dữ liệu cũ.")
			}
			return newAdminError(409, "account_exists", "Tên đăng nhập đã tồn tại.")
		}
		if !errors.Is(gErr, pgx.ErrNoRows) {
			return gErr
		}
		created, cErr := q.CreateUser(ctx, sqlcdb.CreateUserParams{
			Username:     u,
			PasswordHash: hashStr,
		})
		if cErr != nil {
			return cErr
		}
		out = AdminAccountSummary{
			Username:  created.Username,
			ProfileID: 0,
			Disabled:  created.Disabled,
		}
		return nil
	})
	return out, err
}

// AdminDeleteAccount soft-deletes an account (preserving data) and revokes sessions (admin_accounts.py delete).
func AdminDeleteAccount(ctx context.Context, pool *pgxpool.Pool, username, confirmation string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return newAdminError(400, "account_target_invalid", "username is required")
	}
	if confirmation != "XOA "+username {
		return newAdminError(400, "account_confirmation_required", "Gõ đúng XOA và tên đăng nhập để xác nhận xóa mềm.")
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return newAdminError(409, "account_missing", "Tài khoản không còn tồn tại. Tải lại danh sách.")
			}
			return err
		}
		if u.Disabled {
			return newAdminError(409, "account_deleted", "Khôi phục tài khoản trước khi xóa mềm.")
		}
		prof, pErr := q.GetProfileByUsername(ctx, username)
		if pErr == nil {
			if prof.ProfileID == legacyProtectedPID || username == "danchoi36" {
				return newAdminError(409, "account_legacy_protected", "Không xóa tài khoản gốc dùng cho dữ liệu nền/migration. Vẫn có thể đổi mật khẩu khi đã đóng game.")
			}
			if _, gmErr := q.GetGuildMemberByProfile(ctx, prof.ProfileID); gmErr == nil {
				return newAdminError(409, "account_guild_member", "Nhân vật còn trong Guild. Chuyển quyền trưởng nếu cần và rời Guild trong game trước khi xóa mềm.")
			}
		} else if !errors.Is(pErr, pgx.ErrNoRows) {
			return pErr
		}
		if _, err := q.SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
			Username: username,
			Disabled: true,
		}); err != nil {
			return err
		}
		_, err = q.DeleteSessionsByUsername(ctx, username)
		return err
	})
}

// AdminRestoreAccount restores a soft-deleted account without re-granting starter items (admin_accounts.py restore).
func AdminRestoreAccount(ctx context.Context, pool *pgxpool.Pool, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return newAdminError(400, "account_target_invalid", "username is required")
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return newAdminError(409, "account_missing", "Tài khoản không còn tồn tại. Tải lại danh sách.")
			}
			return err
		}
		if !u.Disabled {
			return newAdminError(409, "account_not_deleted", "Tài khoản này đang hoạt động; không cần khôi phục.")
		}
		_, err = q.SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
			Username: username,
			Disabled: false,
		})
		return err
	})
}

// AdminSession represents an authenticated loopback cookie session.
type AdminSession struct {
	SessionID string
	CSRF      string
	ExpiresAt int64
	previews  map[string]adminPreviewProof
}

type adminPreviewProof struct {
	payloadHash string
	expiresAt   int64
}

// AdminAccess manages cookie sessions, 5-try/60s rate limit, 8-session cap, and 300s preview proofs.
type AdminAccess struct {
	mu         sync.Mutex
	secretHash [32]byte
	clk        clock.Clock
	sessions   map[[32]byte]*AdminSession
	failures   []int64
}

// NewAdminAccess constructs an AdminAccess controller for a 64-hex secret.
func NewAdminAccess(secret string, clk clock.Clock) (*AdminAccess, error) {
	if !isHex64(secret) {
		return nil, errors.New("admin key must be a random 256-bit hex key")
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	return &AdminAccess{
		secretHash: sha256.Sum256([]byte(secret)),
		clk:        clk,
		sessions:   make(map[[32]byte]*AdminSession),
	}, nil
}

// SecretKey returns the SHA-256 secret hash bytes for HMAC operations.
func (a *AdminAccess) SecretKey() []byte {
	out := make([]byte, 32)
	copy(out, a.secretHash[:])
	return out
}

// Unlock validates secret with 5-try/60s rate limit and 8-session cap.
func (a *AdminAccess) Unlock(secret string) (string, *AdminSession, error) {
	now := a.clk.Now().Unix()
	a.mu.Lock()
	defer a.mu.Unlock()

	kept := a.failures[:0]
	for _, ts := range a.failures {
		if now-ts < adminFailureWindowSec {
			kept = append(kept, ts)
		}
	}
	a.failures = kept
	if len(a.failures) >= adminMaxFailures {
		return "", nil, newAdminError(429, "rate_limited", "Đã nhập sai nhiều lần. Chờ một phút rồi thử lại.")
	}

	valid := isHex64(secret)
	var providedHash [32]byte
	if valid {
		providedHash = sha256.Sum256([]byte(secret))
	}
	if !valid || subtle.ConstantTimeCompare(providedHash[:], a.secretHash[:]) != 1 {
		a.failures = append(a.failures, now)
		return "", nil, newAdminError(401, "unlock_failed", "Khóa quản trị không đúng.")
	}

	a.pruneLocked(now)
	if len(a.sessions) >= adminMaxSessions {
		return "", nil, newAdminError(429, "session_limit", "Đã mở đủ 8 phiên quản trị. Đăng xuất phiên cũ hoặc chờ hết hạn.")
	}

	tok := randomHex(32)
	sess := &AdminSession{
		SessionID: randomHex(16),
		CSRF:      randomHex(32),
		ExpiresAt: now + adminSessionTTLSeconds,
		previews:  make(map[string]adminPreviewProof),
	}
	a.sessions[sha256.Sum256([]byte(tok))] = sess
	a.failures = nil
	return tok, sess, nil
}

func (a *AdminAccess) pruneLocked(now int64) {
	for k, s := range a.sessions {
		if s.ExpiresAt <= now {
			delete(a.sessions, k)
		}
	}
}

// Session returns the active AdminSession for token, or nil if invalid/expired.
func (a *AdminAccess) Session(token string) *AdminSession {
	if !isHex64(token) {
		return nil
	}
	now := a.clk.Now().Unix()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked(now)
	return a.sessions[sha256.Sum256([]byte(token))]
}

// Logout revokes a cookie session.
func (a *AdminAccess) Logout(token string) {
	if !isHex64(token) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sha256.Sum256([]byte(token)))
}

// Prove issues a 300s preview_token bound to payloadHash on sess.
func (a *AdminAccess) Prove(sess *AdminSession, payloadHash string) (string, int64) {
	now := a.clk.Now().Unix()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, p := range sess.previews {
		if p.expiresAt <= now {
			delete(sess.previews, k)
		}
	}
	if len(sess.previews) >= adminMaxProofsPerSess {
		for k := range sess.previews {
			delete(sess.previews, k)
			break
		}
	}
	tok := randomHex(32)
	exp := now + adminPreviewTTLSeconds
	sess.previews[tok] = adminPreviewProof{payloadHash: payloadHash, expiresAt: exp}
	return tok, exp
}

// CheckProof verifies a 300s preview_token against payloadHash.
func (a *AdminAccess) CheckProof(sess *AdminSession, token, payloadHash string) bool {
	if sess == nil || !isHex64(token) {
		return false
	}
	now := a.clk.Now().Unix()
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := sess.previews[token]
	if !ok || p.expiresAt <= now {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(p.payloadHash), []byte(payloadHash)) == 1
}

func randomHex(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func adminMAC(key []byte, domain string, v any) string {
	raw, _ := json.Marshal(v)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(domain))
	m.Write([]byte{0})
	m.Write(raw)
	return hex.EncodeToString(m.Sum(nil))
}

// AdminAccountPublic mirrors admin_accounts.py::_public.
type AdminAccountPublic struct {
	Username   string  `json:"username"`
	ProfileID  *int64  `json:"profile_id"`
	Name       *string `json:"name"`
	CreatedAt  int64   `json:"created_at"`
	Deleted    bool    `json:"deleted"`
	Revision   string  `json:"revision"`
	Online     bool    `json:"online"`
	InProgress bool    `json:"in_progress"`
}

// AdminAccountTarget identifies an existing account for password/delete/restore.
type AdminAccountTarget struct {
	Username  string `json:"username"`
	ProfileID *int64 `json:"profile_id"`
	Revision  string `json:"revision"`
}

// AdminAccountOpRequest represents a preview intent payload.
type AdminAccountOpRequest struct {
	Action    string              `json:"action"`
	RequestID string              `json:"request_id"`
	Username  string              `json:"username,omitempty"`
	Password  string              `json:"password,omitempty"`
	Target    *AdminAccountTarget `json:"target,omitempty"`
}

// AdminAccountExecuteRequest represents an execute confirmation payload.
type AdminAccountExecuteRequest struct {
	Intent       AdminAccountOpRequest `json:"intent"`
	PreviewToken string                `json:"preview_token"`
	Confirmation string                `json:"confirmation,omitempty"`
}

// AdminAccountReceipt represents a prepared/completed/cancelled account operation receipt.
type AdminAccountReceipt struct {
	RequestID string         `json:"request_id"`
	Status    string         `json:"status"`
	Action    string         `json:"action,omitempty"`
	Summary   map[string]any `json:"summary,omitempty"`
	Result    map[string]any `json:"result,omitempty"`
	Duplicate bool           `json:"duplicate,omitempty"`
}

type adminOpRecord struct {
	requestID   string
	fingerprint string
	action      string
	summary     map[string]any
	status      string
	result      map[string]any
}

// AdminAccountOpManager implements two-step preview/execute/cancel/receipt for account administration.
type AdminAccountOpManager struct {
	mu  sync.Mutex
	key []byte
	ops map[string]*adminOpRecord
}

// NewAdminAccountOpManager creates an operation manager bound to secretKey.
func NewAdminAccountOpManager(secretKey []byte) *AdminAccountOpManager {
	k := make([]byte, len(secretKey))
	copy(k, secretKey)
	return &AdminAccountOpManager{
		key: k,
		ops: make(map[string]*adminOpRecord),
	}
}

func (m *AdminAccountOpManager) canonical(req AdminAccountOpRequest) (AdminAccountOpRequest, string, error) {
	switch req.Action {
	case "create", "password", "delete", "restore":
	default:
		return AdminAccountOpRequest{}, "", newAdminError(400, "account_action_invalid", "Chọn chức năng tài khoản hợp lệ.")
	}
	if !reAdminRequestID.MatchString(req.RequestID) {
		return AdminAccountOpRequest{}, "", newAdminError(400, "account_request_invalid", "Mã thao tác tài khoản không hợp lệ.")
	}
	out := AdminAccountOpRequest{
		Action:    req.Action,
		RequestID: req.RequestID,
	}
	var uname string
	if req.Action == "create" {
		if req.Target != nil {
			return AdminAccountOpRequest{}, "", newAdminError(400, "account_payload_invalid", "Nội dung thao tác tài khoản không hợp lệ.")
		}
		u, err := validateAdminUsername(req.Username)
		if err != nil {
			return AdminAccountOpRequest{}, "", err
		}
		out.Username = u
		uname = u
	} else {
		if req.Target == nil || req.Target.Username == "" || len(req.Target.Username) > 128 || !reAdminRevision.MatchString(req.Target.Revision) {
			return AdminAccountOpRequest{}, "", newAdminError(400, "account_target_invalid", "Chọn lại đúng tài khoản từ danh sách.")
		}
		if req.Target.ProfileID != nil && (*req.Target.ProfileID <= 0 || *req.Target.ProfileID > 0xFFFFFFFF) {
			return AdminAccountOpRequest{}, "", newAdminError(400, "account_target_invalid", "Chọn lại đúng tài khoản từ danh sách.")
		}
		out.Target = &AdminAccountTarget{
			Username:  req.Target.Username,
			ProfileID: req.Target.ProfileID,
			Revision:  req.Target.Revision,
		}
		uname = req.Target.Username
	}
	if req.Action == "create" || req.Action == "password" {
		pw, err := validateAdminPassword(req.Password, uname)
		if err != nil {
			return AdminAccountOpRequest{}, "", err
		}
		out.Password = pw
	}
	fp := adminMAC(m.key, "m31-account-intent-v1", out)
	return out, fp, nil
}

func (m *AdminAccountOpManager) publicAccount(u sqlcdb.User, prof *sqlcdb.Profile) AdminAccountPublic {
	var pid *int64
	var name *string
	var charUUID string
	if prof != nil {
		p := prof.ProfileID
		n := prof.Name
		pid = &p
		name = &n
		charUUID = prof.CharUuid
	}
	rev := adminMAC(m.key, "m31-account-revision-v1", []any{
		u.Username, u.CreatedAt.Unix(), u.PasswordHash, pid, charUUID, name, u.Disabled,
	})
	return AdminAccountPublic{
		Username:  u.Username,
		ProfileID: pid,
		Name:      name,
		CreatedAt: u.CreatedAt.Unix(),
		Deleted:   u.Disabled,
		Revision:  rev,
	}
}

// ListAccounts returns filtered/paginated accounts with revision HMACs (admin_accounts.py::accounts).
func (m *AdminAccountOpManager) ListAccounts(
	ctx context.Context,
	pool *pgxpool.Pool,
	query, status string,
	offset, limit int,
) ([]AdminAccountPublic, int, error) {
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "deleted" && status != "all" {
		return nil, 0, newAdminError(400, "account_filter_invalid", "Bộ lọc tài khoản không hợp lệ.")
	}
	rows, err := pool.Query(ctx, `
		SELECT u.username, u.password_hash, u.disabled, u.created_at, u.updated_at,
		       p.profile_id, p.char_uuid, p.name
		FROM users u
		LEFT JOIN profiles p ON p.username = u.username
		ORDER BY LOWER(u.username) ASC, u.username ASC`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	qFold := strings.ToLower(strings.TrimSpace(query))
	matched := make([]AdminAccountPublic, 0)
	for rows.Next() {
		var u sqlcdb.User
		var pid *int64
		var charUUID, pName *string
		if err := rows.Scan(&u.Username, &u.PasswordHash, &u.Disabled, &u.CreatedAt, &u.UpdatedAt, &pid, &charUUID, &pName); err != nil {
			return nil, 0, err
		}
		if status != "all" && u.Disabled != (status == "deleted") {
			continue
		}
		var prof *sqlcdb.Profile
		if pid != nil {
			prof = &sqlcdb.Profile{ProfileID: *pid}
			if charUUID != nil {
				prof.CharUuid = *charUUID
			}
			if pName != nil {
				prof.Name = *pName
			}
		}
		pub := m.publicAccount(u, prof)
		if qFold != "" {
			pidStr := ""
			if pub.ProfileID != nil {
				pidStr = strconv.FormatInt(*pub.ProfileID, 10)
			}
			nameStr := ""
			if pub.Name != nil {
				nameStr = *pub.Name
			}
			if !strings.Contains(strings.ToLower(pub.Username), qFold) &&
				!strings.Contains(strings.ToLower(pidStr), qFold) &&
				!strings.Contains(strings.ToLower(nameStr), qFold) {
				continue
			}
		}
		matched = append(matched, pub)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	total := len(matched)
	if offset >= total {
		return []AdminAccountPublic{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return matched[offset:end], total, nil
}

func (m *AdminAccountOpManager) checkTargetAndConditions(ctx context.Context, q *sqlcdb.Queries, req AdminAccountOpRequest) (*AdminAccountPublic, error) {
	if req.Action == "create" {
		u, err := q.GetUserByUsername(ctx, req.Username)
		if err == nil {
			if u.Disabled {
				return nil, newAdminError(409, "account_exists", "Tên này đã được xóa mềm. Chọn Khôi phục để dùng lại đúng dữ liệu cũ.")
			}
			return nil, newAdminError(409, "account_exists", "Tên đăng nhập đã tồn tại.")
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		return &AdminAccountPublic{Username: req.Username}, nil
	}

	u, err := q.GetUserByUsername(ctx, req.Target.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, newAdminError(409, "account_missing", "Tài khoản không còn tồn tại. Tải lại danh sách.")
		}
		return nil, err
	}
	var prof *sqlcdb.Profile
	if p, pErr := q.GetProfileByUsername(ctx, u.Username); pErr == nil {
		prof = &p
	} else if !errors.Is(pErr, pgx.ErrNoRows) {
		return nil, pErr
	}
	pub := m.publicAccount(u, prof)
	pidMatch := (pub.ProfileID == nil && req.Target.ProfileID == nil) ||
		(pub.ProfileID != nil && req.Target.ProfileID != nil && *pub.ProfileID == *req.Target.ProfileID)
	if !pidMatch || subtle.ConstantTimeCompare([]byte(pub.Revision), []byte(req.Target.Revision)) != 1 {
		return nil, newAdminError(409, "account_changed", "Tài khoản đã thay đổi từ lúc chọn. Hủy thao tác chờ rồi chọn lại.")
	}
	if req.Action == "restore" && !pub.Deleted {
		return nil, newAdminError(409, "account_not_deleted", "Tài khoản này đang hoạt động; không cần khôi phục.")
	}
	if req.Action != "restore" && pub.Deleted {
		return nil, newAdminError(409, "account_deleted", "Khôi phục tài khoản trước khi đổi mật khẩu.")
	}
	if req.Action == "delete" && prof != nil {
		if prof.ProfileID == legacyProtectedPID || u.Username == "danchoi36" {
			return nil, newAdminError(409, "account_legacy_protected", "Không xóa tài khoản gốc dùng cho dữ liệu nền/migration. Vẫn có thể đổi mật khẩu khi đã đóng game.")
		}
		if _, gmErr := q.GetGuildMemberByProfile(ctx, prof.ProfileID); gmErr == nil {
			return nil, newAdminError(409, "account_guild_member", "Nhân vật còn trong Guild. Chuyển quyền trưởng nếu cần và rời Guild trong game trước khi xóa mềm.")
		}
	}
	return &pub, nil
}

// Preview validates and prepares a two-step account operation, returning (receipt, payloadHash, error).
func (m *AdminAccountOpManager) Preview(ctx context.Context, pool *pgxpool.Pool, raw AdminAccountOpRequest) (AdminAccountReceipt, string, error) {
	req, fp, err := m.canonical(raw)
	if err != nil {
		return AdminAccountReceipt{}, "", err
	}

	m.mu.Lock()
	prior := m.ops[req.RequestID]
	if prior != nil {
		if prior.status == "cancelled" {
			m.mu.Unlock()
			return AdminAccountReceipt{}, "", newAdminError(409, "account_operation_cancelled", "Thao tác này đã hủy; không được dùng lại mã cũ.")
		}
		if subtle.ConstantTimeCompare([]byte(prior.fingerprint), []byte(fp)) != 1 {
			m.mu.Unlock()
			return AdminAccountReceipt{}, "", newAdminError(409, "account_idempotency_conflict", "Mã thao tác đã gắn với nội dung khác; kiểm tra biên nhận cũ trước.")
		}
		if prior.status == "completed" {
			rec := AdminAccountReceipt{
				RequestID: prior.requestID,
				Status:    prior.status,
				Action:    prior.action,
				Summary:   prior.summary,
				Result:    prior.result,
			}
			m.mu.Unlock()
			return rec, "", nil
		}
	}
	m.mu.Unlock()

	q := sqlcdb.New(pool)
	acct, err := m.checkTargetAndConditions(ctx, q, req)
	if err != nil {
		return AdminAccountReceipt{}, "", err
	}
	labels := map[string]string{
		"create":   "Tạo tài khoản",
		"password": "Đổi mật khẩu",
		"delete":   "Xóa mềm (giữ dữ liệu)",
		"restore":  "Khôi phục tài khoản",
	}
	warnings := map[string][]string{
		"delete":   {"Xóa mềm sẽ khóa đăng nhập và ẩn tài khoản khỏi danh sách hoạt động; toàn bộ đồ, nhân vật, thư và biên nhận được giữ để khôi phục."},
		"restore":  {"Giữ nguyên tài khoản/nhân vật và dữ liệu cũ; không cấp lại vật phẩm khởi đầu."},
		"password": {"Thu hồi các phiên web và mã đăng nhập game cũ; đăng nhập lại bằng mật khẩu mới."},
		"create":   {"Chỉ tạo tên đăng nhập và mật khẩu. Nhân vật được tạo theo thiết lập hiện có ở lần vào game đầu tiên; không buff thêm đồ."},
	}
	summary := map[string]any{
		"action":   req.Action,
		"label":    labels[req.Action],
		"account":  acct,
		"warnings": warnings[req.Action],
	}

	m.mu.Lock()
	if m.ops[req.RequestID] == nil {
		m.ops[req.RequestID] = &adminOpRecord{
			requestID:   req.RequestID,
			fingerprint: fp,
			action:      req.Action,
			summary:     summary,
			status:      "prepared",
		}
	}
	m.mu.Unlock()

	return AdminAccountReceipt{
		RequestID: req.RequestID,
		Status:    "prepared",
		Action:    req.Action,
		Summary:   summary,
	}, fp, nil
}

// Execute completes a prepared account operation after verifying the 300s preview_token proof.
func (m *AdminAccountOpManager) Execute(
	ctx context.Context,
	pool *pgxpool.Pool,
	body AdminAccountExecuteRequest,
	checkProof func(token, payloadHash string) bool,
) (AdminAccountReceipt, error) {
	req, fp, err := m.canonical(body.Intent)
	if err != nil {
		return AdminAccountReceipt{}, err
	}

	m.mu.Lock()
	prior := m.ops[req.RequestID]
	if prior != nil && prior.status == "completed" {
		if subtle.ConstantTimeCompare([]byte(prior.fingerprint), []byte(fp)) != 1 {
			m.mu.Unlock()
			return AdminAccountReceipt{}, newAdminError(409, "account_idempotency_conflict", "Mã thao tác đã gắn với nội dung khác.")
		}
		rec := AdminAccountReceipt{
			RequestID: prior.requestID,
			Status:    prior.status,
			Action:    prior.action,
			Summary:   prior.summary,
			Result:    prior.result,
			Duplicate: true,
		}
		m.mu.Unlock()
		return rec, nil
	}
	if prior == nil || prior.status != "prepared" {
		m.mu.Unlock()
		return AdminAccountReceipt{}, newAdminError(409, "account_operation_cancelled", "Không có thao tác đã kiểm tra còn hiệu lực; chưa thay đổi tài khoản.")
	}
	if subtle.ConstantTimeCompare([]byte(prior.fingerprint), []byte(fp)) != 1 {
		m.mu.Unlock()
		return AdminAccountReceipt{}, newAdminError(409, "account_idempotency_conflict", "Nội dung xác nhận không khớp nội dung đã kiểm tra.")
	}
	m.mu.Unlock()

	if checkProof == nil || !checkProof(body.PreviewToken, fp) {
		return AdminAccountReceipt{}, newAdminError(409, "account_preview_required", "Xác nhận đã hết hạn/đổi phiên. Hủy thao tác chờ rồi nhập lại; chưa đổi tài khoản.")
	}

	uname := req.Username
	if req.Target != nil {
		uname = req.Target.Username
	}
	if req.Action == "delete" && body.Confirmation != "XOA "+uname {
		return AdminAccountReceipt{}, newAdminError(400, "account_confirmation_required", "Gõ đúng XOA và tên đăng nhập để xác nhận xóa mềm.")
	}

	var acct *AdminAccountPublic
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		if _, cErr := m.checkTargetAndConditions(ctx, q, req); cErr != nil {
			return cErr
		}
		switch req.Action {
		case "create":
			hashStr, hErr := auth.DefaultHasher().Hash(req.Password)
			if hErr != nil {
				return hErr
			}
			if _, cErr := q.CreateUser(ctx, sqlcdb.CreateUserParams{
				Username:     uname,
				PasswordHash: hashStr,
			}); cErr != nil {
				return cErr
			}
		case "password":
			hashStr, hErr := auth.DefaultHasher().Hash(req.Password)
			if hErr != nil {
				return hErr
			}
			if _, uErr := q.UpdateUserPasswordHash(ctx, sqlcdb.UpdateUserPasswordHashParams{
				Username:     uname,
				PasswordHash: hashStr,
			}); uErr != nil {
				return uErr
			}
			if _, dErr := q.DeleteSessionsByUsername(ctx, uname); dErr != nil {
				return dErr
			}
		case "delete":
			if _, sErr := q.SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
				Username: uname,
				Disabled: true,
			}); sErr != nil {
				return sErr
			}
			if _, dErr := q.DeleteSessionsByUsername(ctx, uname); dErr != nil {
				return dErr
			}
		case "restore":
			if _, sErr := q.SetUserDisabled(ctx, sqlcdb.SetUserDisabledParams{
				Username: uname,
				Disabled: false,
			}); sErr != nil {
				return sErr
			}
		}
		u, gErr := q.GetUserByUsername(ctx, uname)
		if gErr != nil {
			return gErr
		}
		var prof *sqlcdb.Profile
		if p, pErr := q.GetProfileByUsername(ctx, uname); pErr == nil {
			prof = &p
		}
		pub := m.publicAccount(u, prof)
		acct = &pub
		return nil
	})
	if err != nil {
		return AdminAccountReceipt{}, err
	}

	msgs := map[string]string{
		"create":   "Đã tạo tài khoản; đăng nhập game để tạo nhân vật.",
		"password": "Đã đổi mật khẩu và thu hồi phiên đăng nhập cũ.",
		"delete":   "Đã xóa mềm: không thể đăng nhập, dữ liệu được giữ để khôi phục.",
		"restore":  "Đã khôi phục đúng tài khoản và dữ liệu cũ; hãy đăng nhập lại.",
	}
	resMap := map[string]any{
		"operation": req.Action,
		"account":   acct,
		"message":   msgs[req.Action],
	}

	m.mu.Lock()
	rec := m.ops[req.RequestID]
	rec.status = "completed"
	rec.result = resMap
	out := AdminAccountReceipt{
		RequestID: rec.requestID,
		Status:    rec.status,
		Action:    rec.action,
		Summary:   rec.summary,
		Result:    rec.result,
		Duplicate: false,
	}
	m.mu.Unlock()
	return out, nil
}

// Cancel cancels a prepared operation or persists a tombstone against late preview/execute.
func (m *AdminAccountOpManager) Cancel(requestID string) (AdminAccountReceipt, error) {
	if !reAdminRequestID.MatchString(requestID) {
		return AdminAccountReceipt{}, newAdminError(400, "account_request_invalid", "Mã thao tác tài khoản không hợp lệ.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.ops[requestID]
	if rec == nil {
		rec = &adminOpRecord{
			requestID: requestID,
			status:    "cancelled",
			summary:   map[string]any{},
		}
		m.ops[requestID] = rec
	} else if rec.status == "prepared" {
		rec.status = "cancelled"
	}
	return AdminAccountReceipt{
		RequestID: rec.requestID,
		Status:    rec.status,
		Action:    rec.action,
		Summary:   rec.summary,
		Result:    rec.result,
	}, nil
}

// Receipt looks up an account operation receipt by requestID.
func (m *AdminAccountOpManager) Receipt(requestID string) (AdminAccountReceipt, error) {
	if !reAdminRequestID.MatchString(requestID) {
		return AdminAccountReceipt{}, newAdminError(400, "account_request_invalid", "Mã thao tác tài khoản không hợp lệ.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.ops[requestID]
	if rec == nil {
		return AdminAccountReceipt{RequestID: requestID, Status: "unknown"}, nil
	}
	return AdminAccountReceipt{
		RequestID: rec.requestID,
		Status:    rec.status,
		Action:    rec.action,
		Summary:   rec.summary,
		Result:    rec.result,
	}, nil
}

// --- Admin Mail Recipients, Catalog & Preview Helpers (admin_buff.py) ---

// AdminRecipientRow represents a recipient entry returned by GET /api/admin/recipients.
type AdminRecipientRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

// AdminListRecipients lists non-disabled profiles matching query with pagination.
func AdminListRecipients(ctx context.Context, pool *pgxpool.Pool, query string, offset, limit int) ([]AdminRecipientRow, int, error) {
	rows, err := pool.Query(ctx, `
		SELECT p.profile_id, p.name, p.username
		FROM profiles p
		JOIN users u ON u.username = p.username
		WHERE NOT u.disabled
		ORDER BY LOWER(p.name) ASC, p.profile_id ASC`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	qFold := strings.ToLower(strings.TrimSpace(query))
	matched := make([]AdminRecipientRow, 0)
	for rows.Next() {
		var r AdminRecipientRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Username); err != nil {
			return nil, 0, err
		}
		if qFold != "" {
			if !strings.Contains(strings.ToLower(r.Name), qFold) &&
				!strings.Contains(strings.ToLower(r.Username), qFold) &&
				!strings.Contains(strconv.FormatInt(r.ID, 10), qFold) {
				continue
			}
		}
		matched = append(matched, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	total := len(matched)
	if offset >= total {
		return []AdminRecipientRow{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return matched[offset:end], total, nil
}

var adminMailCategories = []map[string]string{
	{"id": "currency", "label": "Tiền tệ"},
	{"id": "tank", "label": "Xe tăng"},
	{"id": "material", "label": "Vật liệu"},
	{"id": "crystal", "label": "Tinh thể"},
	{"id": "helper", "label": "Trợ thủ"},
	{"id": "skin", "label": "Trang phục"},
	{"id": "halo", "label": "Vòng sáng"},
	{"id": "avatar", "label": "Ảnh đại diện"},
	{"id": "background", "label": "Khung nền"},
}

// AdminMailCatalog lists mail-eligible rewards matching category & query.
func AdminMailCatalog(cat *gamedata.Catalog, category, query string, offset, limit int) (map[string]any, error) {
	if category == "" {
		category = "all"
	}
	validCat := category == "all"
	for _, c := range adminMailCategories {
		if c["id"] == category {
			validCat = true
			break
		}
	}
	qFold := strings.ToLower(query)
	if !validCat || len(qFold) > 128 {
		return nil, newAdminError(400, "query_invalid", "Bộ lọc danh mục không hợp lệ.")
	}

	effCat := buildMailRewardsCatalog(cat)
	selected := make([]RewardDescriptor, 0, len(effCat.Rewards))
	for _, r := range effCat.Rewards {
		if category != "all" && r.Category != category {
			continue
		}
		if qFold != "" &&
			!strings.Contains(strings.ToLower(r.Name), qFold) &&
			!strings.Contains(strings.ToLower(fmt.Sprintf("%v", r.ID)), qFold) {
			continue
		}
		selected = append(selected, r)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Category != selected[j].Category {
			return selected[i].Category < selected[j].Category
		}
		ni, nj := strings.ToLower(selected[i].Name), strings.ToLower(selected[j].Name)
		if ni != nj {
			return ni < nj
		}
		return fmt.Sprintf("%v", selected[i].ID) < fmt.Sprintf("%v", selected[j].ID)
	})
	total := len(selected)
	var pageRows []RewardDescriptor
	if offset < total {
		end := offset + limit
		if end > total {
			end = total
		}
		pageRows = selected[offset:end]
	} else {
		pageRows = []RewardDescriptor{}
	}
	return map[string]any{
		"rows":       pageRows,
		"total":      total,
		"offset":     offset,
		"limit":      limit,
		"categories": adminMailCategories,
	}, nil
}

// AdminMailPreview validates a mail payload without mutating state and returns (responseMap, payloadHash, canSend, error).
func AdminMailPreview(ctx context.Context, pool *pgxpool.Pool, cat *gamedata.Catalog, req MailSendRequest) (map[string]any, string, bool, error) {
	if req.Recipient.ID < 1 || req.Recipient.ID > 0xFFFFFFFF || req.Recipient.Name == "" || utf8.RuneCountInString(req.Recipient.Name) > 128 {
		return nil, "", false, newMailError("recipient_invalid", "Chọn chính xác ID và tên nhân vật nhận thư.")
	}
	var err error
	req.Subject, err = validateMailText("subject", req.Subject, 80, 240, true)
	if err != nil {
		return nil, "", false, err
	}
	req.Body, err = validateMailText("body", req.Body, 2000, 6000, false)
	if err != nil {
		return nil, "", false, err
	}
	effCat := buildMailRewardsCatalog(cat)
	req.Rewards, err = normalizeMailRewards(req.Rewards, effCat)
	if err != nil {
		return nil, "", false, err
	}
	hash, err := mailPayloadHash(req)
	if err != nil {
		return nil, "", false, err
	}

	q := sqlcdb.New(pool)
	prof, err := q.GetProfileByID(ctx, req.Recipient.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", false, newMailError("recipient_missing", "Nhân vật không tồn tại; không tự tạo tài khoản nhận quà.")
		}
		return nil, "", false, err
	}
	if u, uErr := q.GetUserByUsername(ctx, prof.Username); uErr == nil && u.Disabled {
		return nil, "", false, newMailError("recipient_deleted", "Tài khoản đã bị khóa; khôi phục tài khoản trước khi gửi thư mới.")
	}
	if prof.Name != req.Recipient.Name {
		return nil, "", false, newMailError("recipient_changed", "Tên nhân vật đã đổi; chọn lại đúng ID và xem trước lần nữa.")
	}

	return map[string]any{
		"can_send":  true,
		"recipient": req.Recipient,
		"subject":   req.Subject,
		"body":      req.Body,
		"rewards":   req.Rewards,
		"warnings":  []string{},
	}, hash, true, nil
}

// AdminMailHashAndReceipt computes the canonical mail payload hash and checks if a receipt already exists for request_id.
func AdminMailHashAndReceipt(ctx context.Context, pool *pgxpool.Pool, cat *gamedata.Catalog, req MailSendRequest) (string, *MailSendResult, error) {
	if !reAdminRequestID.MatchString(req.RequestID) {
		return "", nil, newMailError("request_id_invalid", "Mã yêu cầu cần 1–64 ký tự chữ/số/gạch nối.")
	}
	var err error
	req.Subject, err = validateMailText("subject", req.Subject, 80, 240, true)
	if err != nil {
		return "", nil, err
	}
	req.Body, err = validateMailText("body", req.Body, 2000, 6000, false)
	if err != nil {
		return "", nil, err
	}
	effCat := buildMailRewardsCatalog(cat)
	req.Rewards, err = normalizeMailRewards(req.Rewards, effCat)
	if err != nil {
		return "", nil, err
	}
	hash, err := mailPayloadHash(req)
	if err != nil {
		return "", nil, err
	}
	prev, err := sqlcdb.New(pool).GetMailSendReceiptByRequestID(ctx, req.RequestID)
	if err == nil {
		if prev.PayloadHash != hash {
			return "", nil, newMailError("idempotency_conflict", "Mã yêu cầu này đã dùng cho nội dung khác; không gửi thêm thư.")
		}
		var rec MailRecipient
		_ = json.Unmarshal(prev.RecipientJson, &rec)
		status := "pending"
		if prev.LiveClaimedAtSec.Valid || prev.ClaimedAtSec.Valid {
			status = "claimed"
		}
		return hash, &MailSendResult{
			MailID:    prev.MailID,
			RequestID: req.RequestID,
			Recipient: rec,
			Status:    status,
			Duplicate: true,
			CreatedAt: prev.CreatedAtSec,
			Removed:   prev.DeletedAtSec.Valid,
		}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, err
	}
	return hash, nil, nil
}
