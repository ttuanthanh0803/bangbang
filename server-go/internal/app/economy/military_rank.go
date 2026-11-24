package economy

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"
	"github.com/jackc/pgx/v5"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// MilitaryAttr holds one aggregated attribute bonus entry (attrType, valueType, decimalString).
type MilitaryAttr struct {
	AttrType  int
	ValueType int
	Value     string
}

// MilitaryRankBuild summarizes cumulative military bonuses matching military_rank.build().
type MilitaryRankBuild struct {
	Stars      int
	RankID     int
	Name       string
	Attributes []MilitaryAttr
}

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

type militaryThreshold struct {
	stars  int
	rankID int
	name   string
	attrs  []struct {
		attrType  int
		valueType int
		value     *apd.Decimal
	}
}

// BuildMilitaryRank aggregates cumulative MilitaryRankTemplate + CrystalAttrTemplate bonuses for stars.
func BuildMilitaryRank(cat *gamedata.Catalog, stars int) (MilitaryRankBuild, error) {
	if cat == nil {
		return MilitaryRankBuild{}, errors.New("catalog unavailable")
	}
	attrTable, ok := cat.Table("CrystalAttrTemplate_table.xml")
	if !ok {
		return MilitaryRankBuild{}, errors.New("missing CrystalAttrTemplate_table.xml")
	}
	type rawAttr struct {
		attrType  int
		valueType int
		value     *apd.Decimal
	}
	groups := make(map[int][]rawAttr)
	for _, row := range attrTable.Rows() {
		gid, err := strconv.Atoi(row["nAttrGroupId"])
		if err != nil {
			continue
		}
		at, _ := strconv.Atoi(row["nAttrType"])
		vt, _ := strconv.Atoi(row["nValueType"])
		dec, err := pycompat.ParseDecimal(row["fAttrValue"])
		if err != nil {
			return MilitaryRankBuild{}, fmt.Errorf("invalid military attr %q: %w", row["fAttrValue"], err)
		}
		groups[gid] = append(groups[gid], rawAttr{attrType: at, valueType: vt, value: dec})
	}

	rankTable, ok := cat.Table("MilitaryRankTemplate_table.xml")
	if !ok {
		return MilitaryRankBuild{}, errors.New("missing MilitaryRankTemplate_table.xml")
	}
	var thresholds []militaryThreshold
	for _, row := range rankTable.Rows() {
		th, _ := strconv.Atoi(row["nTankStar"])
		rid, _ := strconv.Atoi(row["nRankId"])
		mt := militaryThreshold{
			stars:  th,
			rankID: rid,
			name:   row["szRankName"],
		}
		for _, key := range [2]string{"nAttrGroupId", "nSpecAttrGroupId"} {
			gid, _ := strconv.Atoi(row[key])
			if gid == 0 {
				continue
			}
			attrs, exists := groups[gid]
			if !exists {
				return MilitaryRankBuild{}, fmt.Errorf("missing military rank attribute group %d", gid)
			}
			for _, a := range attrs {
				validFlat := a.valueType == 1 && len(militaryFlatFields[a.attrType]) > 0
				validCooldown := a.valueType == 2 && a.attrType == 14
				if !validFlat && !validCooldown {
					return MilitaryRankBuild{}, fmt.Errorf("unsupported military rank attribute (%d, %d)", a.attrType, a.valueType)
				}
				mt.attrs = append(mt.attrs, struct {
					attrType  int
					valueType int
					value     *apd.Decimal
				}{attrType: a.attrType, valueType: a.valueType, value: a.value})
			}
		}
		thresholds = append(thresholds, mt)
	}
	sort.SliceStable(thresholds, func(i, j int) bool { return thresholds[i].stars < thresholds[j].stars })
	if len(thresholds) == 0 || thresholds[0].stars != 0 {
		return MilitaryRankBuild{}, errors.New("invalid military rank thresholds")
	}

	dc := pycompat.NewDecimalContext()
	type ak struct {
		attr int
		kind int
	}
	totals := make(map[ak]*apd.Decimal)
	rankID := 1
	rankName := ""
	for _, th := range thresholds {
		if th.stars > stars {
			break
		}
		rankID = th.rankID
		rankName = th.name
		if th.stars == 0 {
			continue // Native UI deliberately starts summing at 1, despite threshold 0.
		}
		for _, a := range th.attrs {
			k := ak{attr: a.attrType, kind: a.valueType}
			cur := totals[k]
			if cur == nil {
				cur = pycompat.DecimalFromInt(0)
				totals[k] = cur
			}
			var sum apd.Decimal
			if err := dc.Add(&sum, cur, a.value); err != nil {
				return MilitaryRankBuild{}, err
			}
			totals[k] = &sum
		}
	}

	keys := make([]ak, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].attr != keys[j].attr {
			return keys[i].attr < keys[j].attr
		}
		return keys[i].kind < keys[j].kind
	})
	outAttrs := make([]MilitaryAttr, 0, len(keys))
	for _, k := range keys {
		outAttrs = append(outAttrs, MilitaryAttr{
			AttrType:  k.attr,
			ValueType: k.kind,
			Value:     totals[k].String(),
		})
	}
	return MilitaryRankBuild{
		Stars:      stars,
		RankID:     rankID,
		Name:       rankName,
		Attributes: outAttrs,
	}, nil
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
