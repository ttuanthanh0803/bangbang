package economy

import (
	"context"
	"errors"

	"github.com/cockroachdb/apd/v3"
	"github.com/jackc/pgx/v5"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// MilitaryAttr holds one aggregated attribute bonus entry (attrType, valueType, decimalString).
type MilitaryAttr = gamedata.MilitaryAttr

// MilitaryRankBuild summarizes cumulative military bonuses matching military_rank.build().
type MilitaryRankBuild = gamedata.MilitaryRankBuild

var militaryFlatFields = map[int][]string{
	1:  {"iAttack", "iEgAtk"},
	3:  {"iCentesis", "iEgCtsis"},
	6:  {"iArmor"},
	7:  {"iEgArmor"},
	12: {"iHp"},
}

// CountMilitaryStars computes total military stars across permanent owned garage tanks (cont_type == 0),
// matching military_rank.count_stars (sum of max_level(tank) - 1 across 1..6).
func CountMilitaryStars(garage []sqlcdb.GarageTank) int {
	best := make(map[int32]int, len(garage))
	for _, g := range garage {
		if g.ContType != 0 {
			continue
		}
		lvl := int(g.Level)
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		if cur, ok := best[g.TankID]; !ok || lvl > cur {
			best[g.TankID] = lvl
		}
	}
	total := 0
	for _, lvl := range best {
		total += lvl - 1
	}
	return total
}

// BuildMilitaryRank returns precomputed cumulative MilitaryRankTemplate + CrystalAttrTemplate bonuses for stars in O(1).
func BuildMilitaryRank(cat *gamedata.Catalog, stars int) (MilitaryRankBuild, error) {
	if cat == nil {
		return MilitaryRankBuild{}, errors.New("catalog unavailable")
	}
	return cat.BuildMilitaryRank(stars)
}

// RecordMilitaryStarsTx updates military_rank_stamps inside tx only when star count changes.
func RecordMilitaryStarsTx(ctx context.Context, q *sqlcdb.Queries, profileID int64, stars int, nowNS int64) error {
	old, err := q.GetMilitaryRankStamp(ctx, profileID)
	if err == nil && int(old.Stars) == stars {
		return nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return q.UpsertMilitaryRankStamp(ctx, sqlcdb.UpsertMilitaryRankStampParams{
		ProfileID:    profileID,
		Stars:        int32(stars),
		AchievedAtNs: nowNS,
	})
}

// ApplyMilitaryFlat adds flat military bonuses to stats, matching Python military_rank.py::apply_flat.
func ApplyMilitaryFlat(stats map[string]*apd.Decimal, military MilitaryRankBuild) {
	dc := pycompat.NewDecimalContext()
	for _, a := range military.Attributes {
		if a.ValueType != 1 {
			continue
		}
		val, err := pycompat.ParseDecimal(a.Value)
		if err != nil {
			continue
		}
		fields := militaryFlatFields[a.AttrType]
		for _, f := range fields {
			cur := stats[f]
			if cur == nil {
				cur = pycompat.DecimalFromInt(0)
			}
			var sum apd.Decimal
			_ = dc.Add(&sum, cur, val)
			stats[f] = &sum
		}
	}
}

// MilitaryCooldownRate sums cooldown reduction rate (attr 14, valueType 2) matching Python military_rank.py::cooldown_rate.
func MilitaryCooldownRate(military MilitaryRankBuild) *apd.Decimal {
	dc := pycompat.NewDecimalContext()
	total := pycompat.DecimalFromInt(0)
	for _, a := range military.Attributes {
		if a.AttrType == 14 && a.ValueType == 2 {
			val, err := pycompat.ParseDecimal(a.Value)
			if err == nil {
				var sum apd.Decimal
				_ = dc.Add(&sum, total, val)
				total = &sum
			}
		}
	}
	return total
}
