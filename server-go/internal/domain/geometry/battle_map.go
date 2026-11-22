package geometry

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// MapNPC captures an authored static map NPC spawn entry.
type MapNPC struct {
	Instance   int
	Template   int
	X          float64
	Y          float64
	Camp       int
	HP         int
	ScriptOnly bool
}

// MapData represents immutable parsed battle map geometry loaded from gamedata.Catalog.
type MapData struct {
	ID               int
	Width            int
	Height           int
	Bounds           Rect
	Walls            []Rect
	MovementWalls    []Rect
	Spawns           map[int][]IntPoint
	Respawns         map[int][]IntPoint
	NPCs             []MapNPC
	PVEBarriers      []Rect
	PlayableExterior []Rect
	WalkObjectRects  []Rect
}

// BattleMap holds per-Arena map geometry, dynamic obstacle removal state,
// and 192px spatial indexes matching server/domain/battle/battle_map.py.
type BattleMap struct {
	ID               int
	Width            int
	Height           int
	Bounds           Rect
	Data             *MapData
	Walls            []Rect
	MovementWalls    []Rect
	PlayableExterior []Rect

	walkObjectCounts map[Rect]int
	bulletIndex      *RectIndex
	moveIndex        *RectIndex
	walkTerrainIndex *RectIndex
	walkObjectIndex  *RectIndex
	walkCache        map[Point]bool
}

type rawBattleMapJSON struct {
	Width         int              `json:"width"`
	Height        int              `json:"height"`
	Bounds        [4]float64       `json:"bounds"`
	Walls         [][4]float64     `json:"walls"`
	MovementWalls [][4]float64     `json:"movement_walls"`
	Spawns        map[string][][2]int `json:"spawns"`
	Respawns      map[string][][2]int `json:"respawns"`
	NPCs          []struct {
		Instance   int     `json:"instance"`
		Template   int     `json:"template"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Camp       int     `json:"camp"`
		HP         int     `json:"hp"`
		ScriptOnly bool    `json:"script_only"`
	} `json:"npcs"`
	PVEBarriers []struct {
		Rect [4]float64 `json:"rect"`
	} `json:"pve_barriers"`
}

// LoadMapData parses immutable MapData from catalog for mapID (supporting 101, 40002, and battle_map_*).
func LoadMapData(catalog *gamedata.Catalog, mapID int) (*MapData, error) {
	if catalog == nil {
		return nil, fmt.Errorf("nil gamedata catalog loading map %d", mapID)
	}
	if mapID == 101 {
		var rawWalls [][4]float64
		if err := json.Unmarshal(catalog.Map101Walls(), &rawWalls); err != nil {
			return nil, fmt.Errorf("parse map101_walls: %w", err)
		}
		walls := toRects(rawWalls)
		bounds, err := map101TankBounds(walls)
		if err != nil {
			return nil, err
		}
		return &MapData{
			ID:            101,
			Width:         1440,
			Height:        936,
			Bounds:        bounds,
			Walls:         walls,
			MovementWalls: append([]Rect(nil), walls...),
			Spawns:        map[int][]IntPoint{1: {{X: 444, Y: 612}}, 2: {{X: 780, Y: 804}}},
			Respawns:      map[int][]IntPoint{1: {{X: 444, Y: 612}}, 2: {{X: 780, Y: 804}}},
		}, nil
	}

	var rawBytes json.RawMessage
	if mapID == 40002 {
		rawBytes = catalog.WorldBossMap40002()
	} else {
		var ok bool
		rawBytes, ok = catalog.BattleMapByID(mapID)
		if !ok {
			return nil, fmt.Errorf("unsupported battle map %d", mapID)
		}
	}

	var raw rawBattleMapJSON
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return nil, fmt.Errorf("parse battle_map_%d: %w", mapID, err)
	}

	md := &MapData{
		ID:            mapID,
		Width:         raw.Width,
		Height:        raw.Height,
		Bounds:        Rect{Left: raw.Bounds[0], Top: raw.Bounds[1], Right: raw.Bounds[2], Bottom: raw.Bounds[3]},
		Walls:         toRects(raw.Walls),
		MovementWalls: toRects(raw.MovementWalls),
		Spawns:        make(map[int][]IntPoint, len(raw.Spawns)),
		Respawns:      make(map[int][]IntPoint, len(raw.Respawns)),
		NPCs:          make([]MapNPC, 0, len(raw.NPCs)),
	}
	for k, pts := range raw.Spawns {
		camp, err := strconv.Atoi(k)
		if err != nil {
			return nil, fmt.Errorf("map %d invalid spawn camp %q: %w", mapID, k, err)
		}
		out := make([]IntPoint, len(pts))
		for i, p := range pts {
			out[i] = IntPoint{X: p[0], Y: p[1]}
		}
		md.Spawns[camp] = out
	}
	for k, pts := range raw.Respawns {
		camp, err := strconv.Atoi(k)
		if err != nil {
			return nil, fmt.Errorf("map %d invalid respawn camp %q: %w", mapID, k, err)
		}
		out := make([]IntPoint, len(pts))
		for i, p := range pts {
			out[i] = IntPoint{X: p[0], Y: p[1]}
		}
		md.Respawns[camp] = out
	}

	if mapID == 7 {
		md.PlayableExterior = []Rect{
			{Left: 0, Top: 0, Right: float64(md.Width), Bottom: 216},
			{Left: 0, Top: 0, Right: 216, Bottom: 504},
		}
	}

	for _, n := range raw.NPCs {
		npc := MapNPC{
			Instance:   n.Instance,
			Template:   n.Template,
			X:          n.X,
			Y:          n.Y,
			Camp:       n.Camp,
			HP:         n.HP,
			ScriptOnly: n.ScriptOnly,
		}
		md.NPCs = append(md.NPCs, npc)
		if mapID == 70 && npc.ScriptOnly {
			continue
		}
		row, err := catalog.TableRow("NpcTemplate_table.xml", map[string]string{
			"nTemplateId": strconv.Itoa(npc.Template),
		})
		if err != nil {
			return nil, fmt.Errorf("map %d npc template %d: %w", mapID, npc.Template, err)
		}
		iType, _ := strconv.Atoi(row["iType"])
		if iType == 51 || iType == 52 || iType == 53 {
			continue
		}
		w, _ := strconv.Atoi(row["iWidth"])
		h, _ := strconv.Atoi(row["iHeight"])
		if w != 0 && h != 0 {
			hw, hh := float64(w)/2.0, float64(h)/2.0
			md.WalkObjectRects = append(md.WalkObjectRects, Rect{
				Left:   npc.X - hw,
				Top:    npc.Y - hh,
				Right:  npc.X + hw,
				Bottom: npc.Y + hh,
			})
		}
	}

	for _, b := range raw.PVEBarriers {
		r := Rect{Left: b.Rect[0], Top: b.Rect[1], Right: b.Rect[2], Bottom: b.Rect[3]}
		md.PVEBarriers = append(md.PVEBarriers, r)
		md.WalkObjectRects = append(md.WalkObjectRects, r)
	}

	return md, nil
}

// NewBattleMap constructs a mutable BattleMap instance from immutable MapData.
func NewBattleMap(md *MapData) *BattleMap {
	bm := &BattleMap{
		ID:               md.ID,
		Width:            md.Width,
		Height:           md.Height,
		Bounds:           md.Bounds,
		Data:             md,
		Walls:            append([]Rect(nil), md.Walls...),
		MovementWalls:    append([]Rect(nil), md.MovementWalls...),
		PlayableExterior: append([]Rect(nil), md.PlayableExterior...),
		walkObjectCounts: countRects(md.WalkObjectRects),
		walkCache:        make(map[Point]bool, 256),
	}
	terrain := subtractRectCounts(bm.MovementWalls, bm.walkObjectCounts)
	bm.bulletIndex = NewRectIndex(bm.Walls)
	bm.moveIndex = NewRectIndex(bm.MovementWalls)
	bm.walkTerrainIndex = NewRectIndex(terrain)
	bm.walkObjectIndex = NewRectIndex(md.WalkObjectRects)
	return bm
}

// LoadBattleMap loads MapData from catalog and creates a fresh BattleMap instance.
func LoadBattleMap(catalog *gamedata.Catalog, mapID int) (*BattleMap, error) {
	md, err := LoadMapData(catalog, mapID)
	if err != nil {
		return nil, err
	}
	return NewBattleMap(md), nil
}

// RemoveObjects subtracts individual dynamic NPC/obstacle rectangles, rebuilding indexes.
func (bm *BattleMap) RemoveObjects(rectangles []Rect) {
	removed := countRects(rectangles)
	bm.Walls = subtractRectCounts(bm.Data.Walls, removed)
	bm.MovementWalls = subtractRectCounts(bm.Data.MovementWalls, removed)
	remObjects := subtractRectCounts(bm.Data.WalkObjectRects, removed)
	bm.walkObjectCounts = countRects(remObjects)

	bm.bulletIndex = NewRectIndex(bm.Walls)
	bm.moveIndex = NewRectIndex(bm.MovementWalls)
	bm.walkObjectIndex = NewRectIndex(remObjects)
	clear(bm.walkCache)
}

// Spawn returns the spawn or respawn position for camp and slot index.
func (bm *BattleMap) Spawn(camp, index int, respawn bool) IntPoint {
	table := bm.Data.Spawns
	if respawn {
		table = bm.Data.Respawns
	}
	pts := table[camp]
	return pts[index%len(pts)]
}

// Inside reports whether pos lies inside the full map canvas [0, Width] x [0, Height].
func (bm *BattleMap) Inside(pos Point) bool {
	return pos.X >= 0 && pos.X <= float64(bm.Width) && pos.Y >= 0 && pos.Y <= float64(bm.Height)
}

// ClampTankPosition clamps pos within playable map Bounds using Python half-even rounding.
func (bm *BattleMap) ClampTankPosition(pos Point) IntPoint {
	cx := math.Min(bm.Bounds.Right, math.Max(bm.Bounds.Left, pos.X))
	cy := math.Min(bm.Bounds.Bottom, math.Max(bm.Bounds.Top, pos.Y))
	return IntPoint{
		X: int(pycompat.Round(cx)),
		Y: int(pycompat.Round(cy)),
	}
}

// InPlayableRegion guards against authored exterior voids (e.g., Map 7 north/west exterior).
func (bm *BattleMap) InPlayableRegion(pos Point) bool {
	if len(bm.PlayableExterior) == 0 {
		return true
	}
	_, hit := RectContact(pos, pos, bm.PlayableExterior, WalkBodyPadding)
	return !hit
}

func (bm *BattleMap) clipPlayableMotion(start, dest Point) IntPoint {
	if len(bm.PlayableExterior) == 0 {
		return IntPoint{X: int(pycompat.Round(dest.X)), Y: int(pycompat.Round(dest.Y))}
	}
	frac, hit := RectContact(start, dest, bm.PlayableExterior, WalkBodyPadding)
	if !hit {
		return IntPoint{X: int(pycompat.Round(dest.X)), Y: int(pycompat.Round(dest.Y))}
	}
	edge := PointAt(start, dest, frac)
	return roundTowardOrigin(edge, start, dest)
}

// ClipTankMotion stops a ray at the enclosing playable bounds and exterior void.
func (bm *BattleMap) ClipTankMotion(start, dest Point) IntPoint {
	clampedStart := bm.ClampTankPosition(start)
	s := Point{X: float64(clampedStart.X), Y: float64(clampedStart.Y)}
	frac := 1.0
	if dest.X > bm.Bounds.Right {
		frac = math.Min(frac, (bm.Bounds.Right-s.X)/(dest.X-s.X))
	} else if dest.X < bm.Bounds.Left {
		frac = math.Min(frac, (bm.Bounds.Left-s.X)/(dest.X-s.X))
	}
	if dest.Y > bm.Bounds.Bottom {
		frac = math.Min(frac, (bm.Bounds.Bottom-s.Y)/(dest.Y-s.Y))
	} else if dest.Y < bm.Bounds.Top {
		frac = math.Min(frac, (bm.Bounds.Top-s.Y)/(dest.Y-s.Y))
	}
	clampedDest := bm.ClampTankPosition(PointAt(s, dest, frac))
	return bm.clipPlayableMotion(s, Point{X: float64(clampedDest.X), Y: float64(clampedDest.Y)})
}

// ClearTankLanding ensures dash/teleport landings clear walls and exit dead-end pockets cleanly.
func (bm *BattleMap) ClearTankLanding(start, dest Point, water []Rect) IntPoint {
	dInt := bm.clipPlayableMotion(start, Point{
		X: float64(pycompat.Round(dest.X)),
		Y: float64(pycompat.Round(dest.Y)),
	})
	cur := Point{X: float64(dInt.X), Y: float64(dInt.Y)}

	landingWalls := make([]Rect, 0, len(bm.MovementWalls)+len(bm.PlayableExterior))
	landingWalls = append(landingWalls, bm.MovementWalls...)
	landingWalls = append(landingWalls, bm.PlayableExterior...)

	for range landingWalls {
		var blocked []Rect
		for _, r := range landingWalls {
			if _, hit := RectContact(cur, cur, []Rect{r}, WalkBodyPadding); hit {
				blocked = append(blocked, r)
			}
		}
		if len(blocked) == 0 {
			return bm.mobileTankLanding(start, cur, water)
		}
		minFrac := 2.0
		for _, r := range blocked {
			if f, hit := RectContact(start, cur, []Rect{r}, TankMoveHalf); hit && f < minFrac {
				minFrac = f
			}
		}
		if minFrac > 1.0 || minFrac <= 0 {
			return IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
		}
		edge := PointAt(start, cur, minFrac)
		rounded := roundTowardOrigin(edge, start, cur)
		cur = Point{X: float64(rounded.X), Y: float64(rounded.Y)}
	}
	return IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
}

func (bm *BattleMap) mobileTankLanding(start, dest Point, water []Rect) IntPoint {
	dirs := [8][2]int{
		{-1, -1}, {0, -1}, {1, -1}, {1, 0}, {1, 1}, {0, 1}, {-1, 1}, {-1, 0},
	}
	mobile := func(p Point) bool {
		for _, d := range dirs {
			next := Point{X: p.X + WalkGridStep*float64(d[0]), Y: p.Y + WalkGridStep*float64(d[1])}
			if bm.CanWalkStep(p, next, water) {
				return true
			}
		}
		return false
	}

	if mobile(dest) {
		return IntPoint{X: int(dest.X), Y: int(dest.Y)}
	}
	clampedStart := bm.ClampTankPosition(start)
	s := Point{X: float64(clampedStart.X), Y: float64(clampedStart.Y)}
	steps := max(1, int(math.Ceil(math.Max(math.Abs(dest.X-s.X), math.Abs(dest.Y-s.Y)))))
	prev := IntPoint{X: int(dest.X), Y: int(dest.Y)}
	for i := steps - 1; i >= 0; i-- {
		ptRaw := PointAt(s, dest, float64(i)/float64(steps))
		ptInt := IntPoint{X: int(pycompat.Round(ptRaw.X)), Y: int(pycompat.Round(ptRaw.Y))}
		if ptInt == prev {
			continue
		}
		prev = ptInt
		pt := Point{X: float64(ptInt.X), Y: float64(ptInt.Y)}
		if !bm.CanWalkTo(pt) {
			continue
		}
		if _, hit := bm.WallContact(pt, pt, WalkBodyPadding, nil, false); hit {
			continue
		}
		if _, hit := RectContact(s, pt, water, WalkBodyPadding); hit {
			continue
		}
		if mobile(pt) {
			return ptInt
		}
	}
	return IntPoint{X: int(dest.X), Y: int(dest.Y)}
}

// WallContact returns the earliest contact fraction against map walls (bullets or movement).
func (bm *BattleMap) WallContact(start, dest Point, padding float64, exclude []Rect, bullets bool) (float64, bool) {
	if bullets || padding == 0 {
		return bm.bulletIndex.ContactExcluding(start, dest, padding, exclude)
	}
	return bm.moveIndex.ContactExcluding(start, dest, padding, exclude)
}

func (bm *BattleMap) walkContact(start, end Point, objects bool) bool {
	if objects {
		_, hit := bm.walkObjectIndex.Contact(start, end, WalkBodyPadding)
		return hit
	}
	_, hit := bm.walkTerrainIndex.Contact(start, end, WalkBodyPadding)
	return hit
}

func (bm *BattleMap) walkBounds(pos Point) bool {
	return pos.X >= bm.Bounds.Left &&
		pos.X <= bm.Bounds.Right &&
		pos.Y >= bm.Bounds.Top &&
		pos.Y <= bm.Bounds.Bottom &&
		bm.InPlayableRegion(pos)
}

func walkGrid(pos Point) Point {
	gx := math.Floor((pos.X-TankMoveHalf)/WalkGridStep)*WalkGridStep + TankMoveHalf
	gy := math.Floor((pos.Y-TankMoveHalf)/WalkGridStep)*WalkGridStep + TankMoveHalf
	return Point{X: gx, Y: gy}
}

func (bm *BattleMap) walkGridClear(pos Point) bool {
	grid := walkGrid(pos)
	return bm.walkBounds(grid) && !bm.walkContact(grid, grid, false)
}

// CanWalkTo checks whether pos is legal for a 72px tank body (nine-cell grid or continuous body).
func (bm *BattleMap) CanWalkTo(pos Point) bool {
	if cached, ok := bm.walkCache[pos]; ok {
		return cached
	}
	ok := bm.walkBounds(pos) &&
		!bm.walkContact(pos, pos, true) &&
		(bm.walkGridClear(pos) || !bm.walkContact(pos, pos, false))
	if len(bm.walkCache) >= 8192 {
		clear(bm.walkCache)
	}
	bm.walkCache[pos] = ok
	return ok
}

// CanWalkStep validates every 24px grid occupancy interval along segment start -> dest.
func (bm *BattleMap) CanWalkStep(start, dest Point, water []Rect) bool {
	if !bm.CanWalkTo(start) || !bm.CanWalkTo(dest) {
		return false
	}
	if bm.walkContact(start, dest, true) {
		return false
	}
	if _, hit := RectContact(start, dest, water, WalkBodyPadding); hit {
		return false
	}
	if _, hit := RectContact(start, dest, bm.PlayableExterior, WalkBodyPadding); hit {
		return false
	}
	if !bm.walkContact(start, dest, false) {
		return true
	}

	cuts := []float64{0.0, 1.0}
	for _, pair := range [2][2]float64{{start.X, dest.X}, {start.Y, dest.Y}} {
		a, b := pair[0], pair[1]
		if a == b {
			continue
		}
		lo, hi := min(a, b), max(a, b)
		cStart := int(math.Floor((lo-TankMoveHalf)/WalkGridStep)) + 1
		cEnd := int(math.Ceil((hi - TankMoveHalf) / WalkGridStep))
		for cell := cStart; cell < cEnd; cell++ {
			fraction := (TankMoveHalf + WalkGridStep*float64(cell) - a) / (b - a)
			if fraction > 0 && fraction < 1 {
				cuts = append(cuts, fraction)
			}
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	for i := 1; i < len(cuts)-1; i++ {
		if !bm.CanWalkTo(PointAt(start, dest, cuts[i])) {
			return false
		}
	}
	for i := 0; i < len(cuts)-1; i++ {
		mid := PointAt(start, dest, (cuts[i]+cuts[i+1])/2.0)
		if bm.walkGridClear(mid) {
			continue
		}
		if bm.walkContact(PointAt(start, dest, cuts[i]), PointAt(start, dest, cuts[i+1]), false) {
			return false
		}
	}
	return true
}

// RecoverWalkPosition attempts a minimal boundary exit if pos has a shallow wall overlap.
func (bm *BattleMap) RecoverWalkPosition(pos Point, water []Rect, occupied []Point) (IntPoint, bool) {
	if bm.CanWalkTo(pos) {
		if _, hit := RectContact(pos, pos, water, WalkBodyPadding); !hit {
			return IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}, true
		}
	}
	if !bm.walkBounds(pos) {
		return IntPoint{}, false
	}

	allRects := uniqueRects(bm.MovementWalls, bm.PlayableExterior, water)
	var overlaps []Rect
	var others []Rect
	for _, r := range allRects {
		if _, hit := RectContact(pos, pos, []Rect{r}, WalkBodyPadding); hit {
			overlaps = append(overlaps, r)
		} else {
			others = append(others, r)
		}
	}
	if len(overlaps) == 0 {
		return IntPoint{}, false
	}

	xs := []int{int(pycompat.Round(pos.X))}
	ys := []int{int(pycompat.Round(pos.Y))}
	type exitSpec struct {
		r     Rect
		sides [4]bool
	}
	exits := make([]exitSpec, 0, len(overlaps))
	for _, ov := range overlaps {
		dists := [4]float64{
			pos.X - (ov.Left - TankMoveHalf),
			ov.Right + TankMoveHalf - pos.X,
			pos.Y - (ov.Top - TankMoveHalf),
			ov.Bottom + TankMoveHalf - pos.Y,
		}
		nearest := min(min(dists[0], dists[1]), min(dists[2], dists[3]))
		var sides [4]bool
		for i, d := range dists {
			if d <= nearest+0.001 {
				sides[i] = true
			}
		}
		exits = append(exits, exitSpec{r: ov, sides: sides})
		if sides[0] {
			xs = append(xs, int(math.Floor(ov.Left-TankMoveHalf)))
		}
		if sides[1] {
			xs = append(xs, int(math.Ceil(ov.Right+TankMoveHalf)))
		}
		if sides[2] {
			ys = append(ys, int(math.Floor(ov.Top-TankMoveHalf)))
		}
		if sides[3] {
			ys = append(ys, int(math.Ceil(ov.Bottom+TankMoveHalf)))
		}
	}

	slices.Sort(xs)
	xs = slices.Compact(xs)
	slices.Sort(ys)
	ys = slices.Compact(ys)

	bestSet := false
	bestDist := 0.0
	var bestPt IntPoint

	for _, x := range xs {
		for _, y := range ys {
			dest := Point{X: float64(x), Y: float64(y)}
			if (dest.X == pos.X && dest.Y == pos.Y) || math.Abs(dest.X-pos.X) > 24 || math.Abs(dest.Y-pos.Y) > 24 {
				continue
			}
			if !bm.CanWalkTo(dest) {
				continue
			}
			if _, hit := RectContact(dest, dest, allRects, WalkBodyPadding); hit {
				continue
			}
			tooClose := false
			for _, occ := range occupied {
				if Dist(dest, occ) < 72 {
					tooClose = true
					break
				}
			}
			if tooClose {
				continue
			}
			if _, hit := RectContact(pos, dest, others, WalkBodyPadding); hit {
				continue
			}
			validExits := true
			for _, ex := range exits {
				ok := (ex.sides[0] && dest.X <= ex.r.Left-TankMoveHalf) ||
					(ex.sides[1] && dest.X >= ex.r.Right+TankMoveHalf) ||
					(ex.sides[2] && dest.Y <= ex.r.Top-TankMoveHalf) ||
					(ex.sides[3] && dest.Y >= ex.r.Bottom+TankMoveHalf)
				if !ok {
					validExits = false
					break
				}
			}
			if !validExits {
				continue
			}
			d := Dist(pos, dest)
			cand := IntPoint{X: x, Y: y}
			if !bestSet || d < bestDist || (d == bestDist && (cand.X < bestPt.X || (cand.X == bestPt.X && cand.Y < bestPt.Y))) {
				bestSet = true
				bestDist = d
				bestPt = cand
			}
		}
	}
	return bestPt, bestSet
}

// WalkEnd steps along segment start -> dest in 24px increments stopping at the last safe point.
func (bm *BattleMap) WalkEnd(start, dest Point, water []Rect) IntPoint {
	steps := max(1, int(math.Ceil(math.Max(math.Abs(dest.X-start.X), math.Abs(dest.Y-start.Y))/WalkGridStep)))
	end := start
	for i := 1; i <= steps; i++ {
		rawPt := PointAt(start, dest, float64(i)/float64(steps))
		pt := Point{X: float64(pycompat.Round(rawPt.X)), Y: float64(pycompat.Round(rawPt.Y))}
		if !bm.CanWalkStep(end, pt, water) {
			break
		}
		end = pt
	}
	return IntPoint{X: int(pycompat.Round(end.X)), Y: int(pycompat.Round(end.Y))}
}

func map101TankBounds(walls []Rect) (Rect, error) {
	left := -math.MaxFloat64
	right := math.MaxFloat64
	top := -math.MaxFloat64
	bottom := math.MaxFloat64

	for _, w := range walls {
		if w.Left == 0 && w.Top == 0 && w.Bottom == 936 && w.Right > left {
			left = w.Right
		}
		if w.Right == 1440 && w.Top == 0 && w.Bottom == 936 && w.Left < right {
			right = w.Left
		}
	}
	for _, w := range walls {
		if w.Top == 0 && w.Left <= left && w.Right >= right && w.Bottom > top {
			top = w.Bottom
		}
		if w.Bottom == 936 && w.Left <= left && w.Right >= right && w.Top < bottom {
			bottom = w.Top
		}
	}
	if left == -math.MaxFloat64 || right == math.MaxFloat64 || top == -math.MaxFloat64 || bottom == math.MaxFloat64 {
		return Rect{}, fmt.Errorf("invalid map 101 bounding walls")
	}
	return Rect{
		Left:   left + TankMoveHalf,
		Top:    top + TankMoveHalf,
		Right:  right - TankMoveHalf,
		Bottom: bottom - TankMoveHalf,
	}, nil
}

func toRects(raw [][4]float64) []Rect {
	out := make([]Rect, len(raw))
	for i, r := range raw {
		out[i] = Rect{Left: r[0], Top: r[1], Right: r[2], Bottom: r[3]}
	}
	return out
}

func countRects(rects []Rect) map[Rect]int {
	counts := make(map[Rect]int, len(rects))
	for _, r := range rects {
		counts[r]++
	}
	return counts
}

func subtractRectCounts(base []Rect, sub map[Rect]int) []Rect {
	if len(sub) == 0 {
		return append([]Rect(nil), base...)
	}
	rem := make(map[Rect]int, len(sub))
	for k, v := range sub {
		rem[k] = v
	}
	out := make([]Rect, 0, len(base))
	for _, r := range base {
		if cnt := rem[r]; cnt > 0 {
			rem[r] = cnt - 1
			continue
		}
		out = append(out, r)
	}
	return out
}

func uniqueRects(groups ...[]Rect) []Rect {
	seen := make(map[Rect]struct{})
	var out []Rect
	for _, g := range groups {
		for _, r := range g {
			if _, ok := seen[r]; ok {
				continue
			}
			seen[r] = struct{}{}
			out = append(out, r)
		}
	}
	return out
}

func roundTowardOrigin(edge, start, dest Point) IntPoint {
	roundAxis := func(v, a, z float64) int {
		if z > a {
			return int(math.Floor(v))
		}
		if z < a {
			return int(math.Ceil(v))
		}
		return int(pycompat.Round(v))
	}
	return IntPoint{
		X: roundAxis(edge.X, start.X, dest.X),
		Y: roundAxis(edge.Y, start.Y, dest.Y),
	}
}
