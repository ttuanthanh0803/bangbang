package arena

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// OrdinaryMapObjectTemplates matches map_objects.py::ORDINARY_TEMPLATES.
var OrdinaryMapObjectTemplates = func() map[int]bool {
	m := make(map[int]bool, 52)
	for id := 2000; id <= 2041; id++ {
		m[id] = true
	}
	for id := 3004; id <= 3009; id++ {
		m[id] = true
	}
	m[5030] = true
	m[5031] = true
	m[9003] = true
	return m
}()

// PickupTemplates matches map_objects.py::PICKUPS.
var PickupTemplates = []int{105, 106, 412, 413, 414, 417, 418}

// MapDropItem represents a ground pickup or air-drop item on the arena floor.
type MapDropItem struct {
	ID       uint32
	Template int
	Pos      geometry.IntPoint
}

// MapObjectsState holds active ground drops, air-drop timing, opened spider nests, and mode hooks.
type MapObjectsState struct {
	Installed    bool
	Drops        *pycompat.OrderedMap[uint32, MapDropItem]
	AirDropDueAt Deadline
	OpenedNests  map[int]bool

	OnGrantXP            func(a *Arena, tank *TankActor, amount int, pos geometry.IntPoint, nowMS int64) bool
	OnOpenNest           func(a *Arena, point int, nowMS int64)
	OnPvEAmbush          func(a *Arena, nowMS int64)
	OnPvEObjectDestroyed func(a *Arena, obj *TankActor, nowMS int64)
}

// NewMapObjectsState creates an initialized MapObjectsState.
func NewMapObjectsState() *MapObjectsState {
	return &MapObjectsState{
		Drops:       pycompat.NewOrderedMap[uint32, MapDropItem](16),
		OpenedNests: make(map[int]bool),
	}
}

// RegisterDeadlines registers MapObjectsState deadlines with an Arena registry.
func (s *MapObjectsState) RegisterDeadlines(reg *DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.AirDropDueAt)
}

// InBush returns the bush ID at pos on the arena map, or 0 if not in a bush (maya_map.py::in_bush).
func InBush(a *Arena, pos geometry.Point) int {
	if a == nil || a.Map == nil || a.Map.Data == nil || len(a.Map.Data.Bushes) == 0 {
		return 0
	}
	w := a.Map.Data.Width
	if w <= 0 {
		return 0
	}
	col := int(pos.X) / 24
	row := int(pos.Y) / 24
	key := strconv.Itoa(row*(w/24) + col)
	return a.Map.Data.Bushes[key]
}

// VisibleFrom checks whether observer can see target with respect to Map 1 bush concealment (maya_map.py::visible_from).
func VisibleFrom(a *Arena, observer, target *TankActor, nowMS int64) bool {
	if target == nil {
		return false
	}
	bush := InBush(a, target.PositionAt(nowMS))
	if bush == 0 {
		return true
	}
	if observer == nil {
		return false
	}
	return InBush(a, observer.PositionAt(nowMS)) == bush
}

// MissileTargetPresent reports whether an already-acquired homing missile target is still present on the battlefield
// (map_objects.py::missile_target_present).
func MissileTargetPresent(a *Arena, target *TankActor, nowMS int64) bool {
	if target == nil || !target.Alive || target.InStasis(nowMS) {
		return false
	}
	if target.UntargetableFlag && target.DamageImmuneFlag {
		return false
	}
	if target.IsUntargetable(a, nowMS) {
		types := target.BuffTypes(a, nowMS)
		if _, stealth := types[26]; !stealth {
			return false
		}
	}
	return true
}

// InstallMapObjects installs all non-script-only map objects and turrets from a.Map.Data.NPCs
// matching map_objects.py::install.
func InstallMapObjects(a *Arena, nowMS int64) {
	InstallMapObjectsWithBombGuard(a, nil, nowMS)
}

// InstallMapObjectsWithBombGuard installs map objects and turrets, applying bombGuard to mark pve_bomb_only barriers.
func InstallMapObjectsWithBombGuard(a *Arena, bombGuard func(def geometry.MapNPC) bool, nowMS int64) {
	if a == nil || a.Map == nil || a.Map.Data == nil {
		return
	}
	if a.MapObjects != nil {
		a.MapObjects.Installed = true
		if isAirDropMap(a.MapID) && !a.MapObjects.AirDropDueAt.Active {
			a.MapObjects.AirDropDueAt.Set(nowMS + 60000)
		}
	}

	for _, def := range a.Map.Data.NPCs {
		if def.HP <= 0 || def.ScriptOnly {
			continue
		}
		var row gamedata.Row
		if a.Catalog != nil {
			if r, err := a.Catalog.TableRowRef("NpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(def.Template)}); err == nil {
				row = r
			}
		}

		id := (3 << 26) | def.Instance
		name := row["szName"]
		if name == "" {
			name = fmt.Sprintf("NPC_%d", def.Template)
		}
		iType := int(statIntOrDefault(row, "iType", 1))
		w := float64(statIntOrDefault(row, "iWidth", 0))
		h := float64(statIntOrDefault(row, "iHeight", 0))
		x := def.X
		y := def.Y
		mapRect := geometry.Rect{
			Left:   x - w/2,
			Top:    y - h/2,
			Right:  x + w/2,
			Bottom: y + h/2,
		}

		var unlockedBy []int
		for _, other := range a.Map.Data.NPCs {
			for _, u := range other.Unlocks {
				if u == def.Instance {
					unlockedBy = append(unlockedBy, (3<<26)|other.Instance)
					break
				}
			}
		}

		armorStr := row["iBdArmor"]
		if armorStr == "" {
			armorStr = "0"
		}
		hpStr := strconv.Itoa(def.HP)
		stats := gamedata.Row{
			"iHp":       hpStr,
			"iArmor":    armorStr,
			"iEgArmor":  "0",
			"iAttack":   "0",
			"iEgAtk":    "0",
			"iCentesis": "0",
			"iEgCtsis":  "0",
			"iSpeed":    "0",
			"iMp":       "0",
		}

		camp := def.Camp
		var beh TankBehavior
		isTurret := false

		if iType == 4 {
			isTurret = true
			skillID := int(statIntOrDefault(row, "nPropsId", 301))
			intervalMS := statIntOrDefault(row, "nInterval", 1500)
			fireRange := float64(statIntOrDefault(row, "iAlertRange", 600))
			atkStr := row["iAttack"]
			if atkStr == "" {
				atkStr = "0"
			}
			egAtkStr := row["iEgAtk"]
			if egAtkStr == "" {
				egAtkStr = "0"
			}
			stats["iAttack"] = atkStr
			stats["iEgAtk"] = egAtkStr
			stats["iFireInterv"] = strconv.FormatInt(intervalMS, 10)
			stats["nFireRange"] = strconv.Itoa(int(fireRange))

			atkDec := statDecimalOrDefault(row, "iAttack", "0")
			tb := NewTurretBehavior(def.Template, skillID, intervalMS, fireRange, atkDec)
			tb.MapRect = mapRect
			tb.HasMapRect = w > 0 && h > 0
			tb.RemoveWall = true
			tb.UnlockedBy = unlockedBy
			if a.Catalog != nil {
				if skRow, err := a.Catalog.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(skillID)}); err == nil {
					if lt := statIntOrDefault(skRow, "iLifeTime", 480); lt > 0 {
						tb.ShotLifetimeMS = lt
					}
				}
			}
			beh = tb
		} else {
			ordinary := iType == 1 &&
				OrdinaryMapObjectTemplates[def.Template] &&
				def.Explosion == nil &&
				def.SpiderNest == 0 &&
				!def.Base
			if ordinary {
				camp = 0
			}
			mb := NewMapObjectBehavior(def.Template, mapRect, ordinary)
			mb.HasMapRect = w > 0 && h > 0
			mb.RepairBox = iType == 6
			mb.Base = def.Base
			mb.Explosion = def.Explosion
			mb.ScriptRemoves = append([]int(nil), def.Removes...)
			mb.SpiderNest = def.SpiderNest
			mb.UnlockedBy = unlockedBy
			if bombGuard != nil && bombGuard(def) {
				mb.PvEBombOnly = true
			}
			beh = mb
		}

		mult := def.SkillDamageMultiplier
		if mult == 0 {
			mult = 1
		}
		actor := NewTankActor(TankActorConfig{
			ID:                    id,
			Name:                  name,
			TankID:                10000019,
			TankLevel:             1,
			Camp:                  camp,
			IsNPC:                 true,
			IsMapObject:           true,
			IsMapTurret:           isTurret,
			IsBase:                def.Base,
			SkillDamageMultiplier: mult,
			Position:              geometry.IntPoint{X: int(pycompat.Round(def.X)), Y: int(pycompat.Round(def.Y))},
			RespawnDelayMS:        -1,
			Stats:                 stats,
			Behavior:              beh,
		})
		actor.InRoom = true
		a.AddActor(actor, nowMS)
	}
}

func emitDropSpawnPacket(a *Arena, item MapDropItem) {
	a.EmitPacket(EncodeSpawnObject(
		a.SceneID,
		item.ID,
		uint32(item.Template),
		int16(item.Pos.X),
		int16(item.Pos.Y),
		1,
		0,
		1,
		0,
	))
}

func isAirDropMap(mapID int) bool {
	switch mapID {
	case 4, 12, 14, 17, 21, 30, 40, 34, 35, 36, 50, 70, 169:
		return true
	default:
		return false
	}
}

// AirDropTick spawns one public air-drop every 60s when due (map_objects.py::air_drop_tick).
func AirDropTick(a *Arena, st *MapObjectsState, nowMS int64) {
	if a == nil || st == nil || a.Finished() || !st.AirDropDueAt.Active || !st.AirDropDueAt.Due(nowMS) {
		return
	}
	if a.Map == nil || len(a.Map.AirDrops) == 0 {
		return
	}
	pool := PickupTemplates
	if a.MapID == 12 || a.MapID == 14 || a.MapID == 50 || a.MapID == 169 {
		pool = append(append([]int(nil), PickupTemplates...), 30110)
	}
	tpl := pool[a.RNG.Intn(len(pool))]
	pos := a.Map.AirDrops[a.RNG.Intn(len(a.Map.AirDrops))]
	id := a.NewObjectID(ObjectTypeMapObject)
	item := MapDropItem{ID: id, Template: tpl, Pos: pos}
	st.Drops.Set(id, item)
	st.AirDropDueAt.Set(st.AirDropDueAt.AtMS + 60000)
	emitDropSpawnPacket(a, item)
}

// DropItemAt rolls a 30% chance to spawn a random pickup at pos (map_objects.py::drop_item).
func DropItemAt(a *Arena, st *MapObjectsState, pos geometry.IntPoint) {
	if a == nil || st == nil {
		return
	}
	draw := a.RNG.Float64()
	if draw >= 0.3 {
		return
	}
	idx := int(draw / 0.3 * float64(len(PickupTemplates)))
	if idx >= len(PickupTemplates) {
		idx = len(PickupTemplates) - 1
	}
	tpl := PickupTemplates[idx]
	id := a.NewObjectID(ObjectTypeMapObject)
	item := MapDropItem{ID: id, Template: tpl, Pos: pos}
	st.Drops.Set(id, item)
	emitDropSpawnPacket(a, item)
}

// RepairContact checks whether pos is adjacent to box without crossing walls or water (map_objects.py::repair_contact).
func RepairContact(a *Arena, box *TankActor, boxRect geometry.Rect, pos geometry.Point, nowMS int64) bool {
	if a == nil || box == nil || a.Map == nil {
		return false
	}
	if _, hit := geometry.RectContact(pos, pos, []geometry.Rect{boxRect}, 60.0-0.001); !hit {
		return false
	}
	boxPt := geometry.Point{X: float64(box.Position.X), Y: float64(box.Position.Y)}
	contact, hasContact := geometry.RectContact(pos, boxPt, []geometry.Rect{boxRect}, 36.0)
	frac := 0.0
	if hasContact && contact > 0.0001 {
		frac = contact - 0.0001
	}
	end := geometry.PointAt(pos, boxPt, frac)
	if _, wallHit := a.Map.WallContact(pos, end, 35.999, nil, false); wallHit {
		return false
	}
	if _, waterHit := geometry.RectContact(pos, end, a.WaterWallRects(nowMS), 35.999); waterHit {
		return false
	}
	return true
}

// TickMapObjects runs turret updates, repair-box proximity channels, and ground pickup collection
// matching map_objects.py::tick.
func TickMapObjects(a *Arena, st *MapObjectsState, nowMS int64) {
	if a == nil {
		return
	}
	var tanks []*TankActor
	for _, act := range a.ActorsInOrder() {
		if act != nil && act.Alive && !act.IsNPC && !act.IsSummon && !act.InStasis(nowMS) {
			tanks = append(tanks, act)
		}
	}
	sort.SliceStable(tanks, func(i, j int) bool { return tanks[i].ID < tanks[j].ID })

	for _, box := range a.ActorsInOrder() {
		if box == nil {
			continue
		}
		if tb, ok := box.Behavior.(*TurretBehavior); ok && box.IsMapTurret {
			tb.Update(a, box, nowMS)
		}
		if !box.IsMapObject || !box.Alive {
			continue
		}
		beh, ok := box.Behavior.(*MapObjectBehavior)
		if !ok || !beh.RepairBox {
			continue
		}
		if beh.RepairActive {
			tgt, ok := a.Actor(beh.RepairTargetID)
			if !ok || !tgt.Alive || tgt.Generation != beh.RepairTargetGen {
				beh.CancelRepair(a, box, nowMS)
			} else {
				continue
			}
		}
		for _, tank := range tanks {
			if box.Camp != 0 && box.Camp != tank.Camp {
				continue
			}
			if tank.HP.Cmp(tank.MaxHP) >= 0 {
				continue
			}
			if tank.RepairReadyAt.Active && nowMS < tank.RepairReadyAt.AtMS {
				continue
			}
			if RepairContact(a, box, beh.MapRect, tank.PositionAt(nowMS), nowMS) {
				beh.StartRepair(a, box, tank, nowMS)
				break
			}
		}
	}

	if st == nil || st.Drops == nil {
		return
	}
	dropIDs := st.Drops.Keys()
	for _, id := range dropIDs {
		item, exists := st.Drops.Get(id)
		if !exists {
			continue
		}
		itemPt := geometry.Point{X: float64(item.Pos.X), Y: float64(item.Pos.Y)}
		for _, tank := range tanks {
			if geometry.Dist(tank.PositionAt(nowMS), itemPt) > 48.0 {
				continue
			}
			consumed := true
			switch item.Template {
			case 30110:
				if st.OnGrantXP == nil || !st.OnGrantXP(a, tank, 150, item.Pos, nowMS) {
					consumed = false
				}
			case 412:
				if tank.HP.Cmp(tank.MaxHP) >= 0 {
					consumed = false
				} else {
					var healAmt apd.Decimal
					_ = a.DecCtx.Mul(&healAmt, tank.MaxHP, pycompat.MustDecimal("0.25"))
					_, _ = tank.RestoreHP(a, &healAmt, tank, nowMS)
				}
			case 413:
				tank.ApplyBuff(a, BuffSpec{TemplateID: 30101, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS)
				if tank.HasBuff(30101, nowMS) {
					tank.MapShieldHits = 3
				}
			case 414:
				for _, buffID := range []int{30102, 30108, 30109} {
					tank.ApplyBuff(a, BuffSpec{TemplateID: buffID, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS)
				}
			case 417:
				tank.ApplyBuff(a, BuffSpec{TemplateID: 30105, SourceID: tank.ID, DurationMS: 10000, HasDuration: true}, nowMS)
			case 418:
				tank.ApplyBuff(a, BuffSpec{TemplateID: 30106, SourceID: tank.ID, DurationMS: 30000, HasDuration: true}, nowMS)
			case 105, 106:
				tank.RemoveBuffByTemplate(a, 30103, nowMS)
				tank.RemoveBuffByTemplate(a, 30104, nowMS)
				tank.MapAmmoTemplate = item.Template
				tank.MapAmmoRemaining = 15
				buffID := 30104
				if item.Template == 105 {
					buffID = 30103
				}
				tank.ApplyBuff(a, BuffSpec{TemplateID: buffID, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS)
			default:
				consumed = false
			}
			if consumed {
				st.Drops.Delete(id)
				a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, id)
				break
			}
		}
	}
}

// RebuildMapGeometry rebuilds a.Map collision/walkability from all dead MapObjects
// plus any extra barrier rects (e.g. PvE open_doors), matching map_objects.py::rebuild_geometry.
func RebuildMapGeometry(a *Arena, extraRemoved ...geometry.Rect) {
	if a == nil || a.Map == nil {
		return
	}
	removed := make([]geometry.Rect, 0, len(extraRemoved))
	for _, act := range a.ActorsInOrder() {
		if act != nil && act.IsMapObject && !act.Alive {
			if beh, ok := act.Behavior.(*MapObjectBehavior); ok && beh.HasMapRect {
				removed = append(removed, beh.MapRect)
			}
		}
	}
	removed = append(removed, extraRemoved...)
	a.Map.RemoveObjects(removed)
}

// HandleMapObjectDeath runs post-destruction map-object effects: random pickup drop, spider_nest, pve_ambush,
// and PvE chapter object_destroyed callback (map_objects.py::MapObject.commit_hp).
func HandleMapObjectDeath(a *Arena, st *MapObjectsState, obj, _ *TankActor, nowMS int64) {
	if a == nil || obj == nil || !obj.IsMapObject {
		return
	}
	beh, ok := obj.Behavior.(*MapObjectBehavior)
	if !ok || beh.Base {
		return
	}
	if st != nil {
		DropItemAt(a, st, obj.Position)
		if !a.Finished() && beh.SpiderNest > 0 {
			st.OpenedNests[beh.SpiderNest] = true
			if st.OnOpenNest != nil {
				st.OnOpenNest(a, beh.SpiderNest, nowMS)
			}
		}
		if !a.Finished() && beh.PvEAmbush && st.OnPvEAmbush != nil {
			st.OnPvEAmbush(a, nowMS)
		}
		if !a.Finished() && st.OnPvEObjectDestroyed != nil {
			st.OnPvEObjectDestroyed(a, obj, nowMS)
		}
	}
	RebuildMapGeometry(a)
}
