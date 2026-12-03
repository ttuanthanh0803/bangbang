// Package economy implements atomic Postgres ledger accounting, cosmetic shop,
// source-priced normal shop, and reward box transactions ported from M4/M45.
package economy

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// Canonical currency names stored in the immutable ledger table.
const (
	CurrencyGold         = "gold"
	CurrencySilver       = "silver"
	CurrencyVoucher      = "voucher"
	CurrencyHonor        = "honor"
	CurrencyCrystal      = "crystal"
	CurrencyPresentPoint = "present_point"
)

var (
	// ErrInsufficientFunds indicates a balance would become negative or invalid.
	ErrInsufficientFunds = errors.New("insufficient funds")
	// ErrWalletOverflow indicates a balance would exceed Sixcube's signed 32-bit wire max.
	ErrWalletOverflow = errors.New("wallet overflow")
)

// CurrenciesOf extracts the 6 Sixcube wire currency counters from a Postgres profile row.
func CurrenciesOf(p sqlcdb.Profile) [6]int32 {
	return [6]int32{
		clampI32(p.Gold),
		clampI32(p.Silver),
		clampI32(p.Voucher),
		clampI32(p.Honor),
		clampI32(p.Crystal),
		clampI32(p.PresentPoint),
	}
}

func clampI32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// CurrencyLabel returns the Vietnamese label for standard shop currencies.
func CurrencyLabel(currency string) string {
	switch currency {
	case CurrencyGold:
		return "Xu"
	case CurrencySilver:
		return "Bạc"
	case CurrencyVoucher:
		return "Xu khóa"
	case CurrencyHonor:
		return "Huân chương"
	case CurrencyCrystal:
		return "Tinh thể"
	case CurrencyPresentPoint:
		return "Điểm tặng"
	default:
		return currency
	}
}

// CoinTypeToCurrency maps Sixcube coinType integers (1=cash/gold, 2=golden/silver, 3=gift/voucher, 4=honor, 5=crystal, 6=present_point).
func CoinTypeToCurrency(coinType int) (string, error) {
	switch coinType {
	case 1:
		return CurrencyGold, nil
	case 2:
		return CurrencySilver, nil
	case 3:
		return CurrencyVoucher, nil
	case 4:
		return CurrencyHonor, nil
	case 5:
		return CurrencyCrystal, nil
	case 6:
		return CurrencyPresentPoint, nil
	default:
		return "", fmt.Errorf("unsupported coinType %d", coinType)
	}
}

// CurrencyToCoinType maps canonical/catalog currency identifiers to Sixcube coinType (1..6).
func CurrencyToCoinType(cur string) int {
	switch cur {
	case CurrencyGold, "cash":
		return 1
	case CurrencySilver, "golden":
		return 2
	case CurrencyVoucher, "gift":
		return 3
	case CurrencyHonor:
		return 4
	case CurrencyCrystal:
		return 5
	case CurrencyPresentPoint:
		return 6
	default:
		return 0
	}
}

// CatalogCurrencyToColumn converts normal_shop_catalog currency keys to DB column names.
func CatalogCurrencyToColumn(key string) (string, error) {
	switch key {
	case "cash", CurrencyGold:
		return CurrencyGold, nil
	case "golden", CurrencySilver:
		return CurrencySilver, nil
	case "gift", CurrencyVoucher:
		return CurrencyVoucher, nil
	case CurrencyHonor:
		return CurrencyHonor, nil
	case CurrencyCrystal:
		return CurrencyCrystal, nil
	case CurrencyPresentPoint:
		return CurrencyPresentPoint, nil
	default:
		return "", fmt.Errorf("unsupported catalog currency %q", key)
	}
}

// ApplyCurrencyDeltaTx mutates profile's currency column in memory + Postgres and writes an immutable ledger row.
// Must be called inside a transaction holding `SELECT ... FOR UPDATE` on profiles.
func ApplyCurrencyDeltaTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	profile *sqlcdb.Profile,
	currency string,
	delta int64,
	reason string,
	refID string,
) error {
	if profile == nil {
		return errors.New("profile is required")
	}
	if refID == "" {
		return errors.New("ledger ref_id is required")
	}

	var cur *int64
	switch currency {
	case CurrencyGold:
		cur = &profile.Gold
	case CurrencySilver:
		cur = &profile.Silver
	case CurrencyVoucher:
		cur = &profile.Voucher
	case CurrencyHonor:
		cur = &profile.Honor
	case CurrencyCrystal:
		cur = &profile.Crystal
	case CurrencyPresentPoint:
		cur = &profile.PresentPoint
	default:
		return fmt.Errorf("unknown currency %q", currency)
	}

	next := *cur + delta
	if next < 0 {
		return fmt.Errorf("%w: %s (%d + %d < 0)", ErrInsufficientFunds, currency, *cur, delta)
	}
	if next > math.MaxInt32 {
		return fmt.Errorf("%w: %s (%d > MaxInt32)", ErrWalletOverflow, currency, next)
	}
	*cur = next

	if err := q.UpdateProfileCurrencies(ctx, sqlcdb.UpdateProfileCurrenciesParams{
		ProfileID:    profile.ProfileID,
		Gold:         profile.Gold,
		Silver:       profile.Silver,
		Voucher:      profile.Voucher,
		Honor:        profile.Honor,
		Crystal:      profile.Crystal,
		PresentPoint: profile.PresentPoint,
	}); err != nil {
		return fmt.Errorf("update profile currencies: %w", err)
	}

	if delta == 0 {
		return nil
	}
	if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
		ProfileID:    profile.ProfileID,
		Currency:     currency,
		Delta:        delta,
		BalanceAfter: next,
		Reason:       reason,
		RefID:        refID,
	}); err != nil {
		return fmt.Errorf("insert ledger entry %s: %w", refID, err)
	}
	return nil
}
