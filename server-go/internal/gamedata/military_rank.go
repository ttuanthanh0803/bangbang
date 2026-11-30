package gamedata

import (
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/pycompat"
)

// MilitaryAttr holds one aggregated military rank attribute bonus entry.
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

var militaryValidFlatTypes = map[int]bool{
	1:  true,
	3:  true,
	6:  true,
	7:  true,
	12: true,
}

type militaryRankEntry struct {
	stars      int
	rankID     int
	name       string
	attributes []MilitaryAttr
}

// MilitaryRankTable holds precomputed cumulative military rank bonuses indexed by star threshold.
type MilitaryRankTable struct {
	entries []militaryRankEntry
	byStar  []int
	maxStar int
}

func compileMilitaryRankTable(cat *Catalog) (*MilitaryRankTable, error) {
	if cat == nil {
		return nil, errors.New("catalog unavailable")
	}
	attrTable, ok := cat.Table("CrystalAttrTemplate_table.xml")
	if !ok {
		return nil, errors.New("missing CrystalAttrTemplate_table.xml")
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
			return nil, fmt.Errorf("invalid military attr %q: %w", row["fAttrValue"], err)
		}
		groups[gid] = append(groups[gid], rawAttr{attrType: at, valueType: vt, value: dec})
	}

	rankTable, ok := cat.Table("MilitaryRankTemplate_table.xml")
	if !ok {
		return nil, errors.New("missing MilitaryRankTemplate_table.xml")
	}
	type threshold struct {
		stars  int
		rankID int
		name   string
		attrs  []rawAttr
	}
	var thresholds []threshold
	for _, row := range rankTable.Rows() {
		th, _ := strconv.Atoi(row["nTankStar"])
		rid, _ := strconv.Atoi(row["nRankId"])
		mt := threshold{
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
				return nil, fmt.Errorf("missing military rank attribute group %d", gid)
			}
			for _, a := range attrs {
				validFlat := a.valueType == 1 && militaryValidFlatTypes[a.attrType]
				validCooldown := a.valueType == 2 && a.attrType == 14
				if !validFlat && !validCooldown {
					return nil, fmt.Errorf("unsupported military rank attribute (%d, %d)", a.attrType, a.valueType)
				}
				mt.attrs = append(mt.attrs, a)
			}
		}
		thresholds = append(thresholds, mt)
	}
	sort.SliceStable(thresholds, func(i, j int) bool { return thresholds[i].stars < thresholds[j].stars })
	if len(thresholds) == 0 || thresholds[0].stars != 0 {
		return nil, errors.New("invalid military rank thresholds")
	}

	dc := pycompat.NewDecimalContext()
	type ak struct {
		attr int
		kind int
	}
	totals := make(map[ak]*apd.Decimal)
	entries := make([]militaryRankEntry, 0, len(thresholds))
	for _, th := range thresholds {
		if th.stars != 0 {
			for _, a := range th.attrs {
				k := ak{attr: a.attrType, kind: a.valueType}
				cur := totals[k]
				if cur == nil {
					cur = pycompat.DecimalFromInt(0)
					totals[k] = cur
				}
				var sum apd.Decimal
				if err := dc.Add(&sum, cur, a.value); err != nil {
					return nil, err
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
		entries = append(entries, militaryRankEntry{
			stars:      th.stars,
			rankID:     th.rankID,
			name:       th.name,
			attributes: outAttrs,
		})
	}

	maxStar := entries[len(entries)-1].stars
	if maxStar > 2048 {
		maxStar = 2048
	}
	var byStar []int
	if maxStar >= 0 {
		byStar = make([]int, maxStar+1)
		idx := 0
		for s := 0; s <= maxStar; s++ {
			for idx+1 < len(entries) && entries[idx+1].stars <= s {
				idx++
			}
			byStar[s] = idx
		}
	}

	return &MilitaryRankTable{
		entries: entries,
		byStar:  byStar,
		maxStar: maxStar,
	}, nil
}

// Lookup returns the precomputed MilitaryRankBuild for stars in O(1) without XML parsing.
func (t *MilitaryRankTable) Lookup(stars int) MilitaryRankBuild {
	if stars < 0 || len(t.entries) == 0 {
		return MilitaryRankBuild{
			Stars:      stars,
			RankID:     1,
			Name:       "",
			Attributes: []MilitaryAttr{},
		}
	}
	var idx int
	if stars <= t.maxStar && len(t.byStar) > stars {
		idx = t.byStar[stars]
	} else {
		idx = sort.Search(len(t.entries), func(i int) bool {
			return t.entries[i].stars > stars
		}) - 1
		if idx < 0 {
			return MilitaryRankBuild{
				Stars:      stars,
				RankID:     1,
				Name:       "",
				Attributes: []MilitaryAttr{},
			}
		}
	}
	entry := t.entries[idx]
	attrs := make([]MilitaryAttr, len(entry.attributes))
	copy(attrs, entry.attributes)
	return MilitaryRankBuild{
		Stars:      stars,
		RankID:     entry.rankID,
		Name:       entry.name,
		Attributes: attrs,
	}
}

// BuildMilitaryRank returns the precomputed cumulative military rank build for stars.
func (c *Catalog) BuildMilitaryRank(stars int) (MilitaryRankBuild, error) {
	if c == nil {
		return MilitaryRankBuild{}, errors.New("catalog unavailable")
	}
	c.militaryRanksOnce.Do(func() {
		c.militaryRanks, c.militaryRanksErr = compileMilitaryRankTable(c)
	})
	if c.militaryRanksErr != nil {
		return MilitaryRankBuild{}, c.militaryRanksErr
	}
	return c.militaryRanks.Lookup(stars), nil
}
