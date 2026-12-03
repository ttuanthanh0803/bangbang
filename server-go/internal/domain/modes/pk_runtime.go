package modes

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

// PickupTemplates lists the standard map item pickup templates (map_objects.py::PICKUPS).
var PickupTemplates = []int{105, 106, 412, 413, 414, 417, 418}

// MapBonusBuffs lists the shared PvP bonus buffs applied on standard/mode maps (quicksand_map.py::BONUSES).
var MapBonusBuffs = []int{10400231, 10400232, 10400233}

var ordinaryMapObjectTemplates = func() map[int]bool {
	m := map[int]bool{5030: true, 5031: true, 9003: true}
	for id := 2000; id <= 2041; id++ {
		m[id] = true
	}
	for id := 3004; id <= 3009; id++ {
		m[id] = true
	}
	return m
}()

var introLockMaps = map[int]bool{
	1: true, 4: true, 9: true, 10: true, 12: true, 14: true, 17: true,
	20: true, 21: true, 30: true, 40: true, 34: true, 35: true, 36: true, 37: true,
	50: true, 70: true, 169: true, 170: true,
}

var airDropMaps = map[int]bool{
	4: true, 12: true, 14: true, 17: true, 21: true, 30: true, 40: true,
	34: true, 35: true, 36: true, 50: true, 70: true, 169: true,
}

var mapBonusMaps = map[int]bool{
	1: true, 4: true, 12: true, 14: true, 17: true, 21: true, 34: true,
	35: true, 36: true, 50: true, 70: true, 169: true, 170: true,
}

var mapBonusRespawnMaps = map[int]bool{
	1: true, 4: true, 12: true, 14: true, 17: true, 21: true, 30: true, 40: true,
	34: true, 35: true, 36: true, 50: true, 70: true, 169: true, 170: true,
}

// IntroBuffEntry tracks one non-NPC actor's 3-second intro lock and shield buff IDs (50353, 336302, 4083, 1).
type IntroBuffEntry struct {
	ActorID int
	InstIDs [4]uint32
}

// DropItem tracks an active ground pickup item spawned from destroyed blocks or air drops.
type DropItem struct {
	ID       uint32
	Template int
	Pos      geometry.IntPoint
}

// PKRuntime coordinates live map objects, repair boxes, pickups, portals, robos,
// intro locks, and map-specific mode state for an active PK Arena.
type PKRuntime struct {
	MapID             int
	IntroUntil        arena.Deadline
	IntroBuffs        []IntroBuffEntry
	IntroBuffsCleared bool

	Drops        map[uint32]DropItem
	DropOrder    []uint32
	AirDropDueAt arena.Deadline
	NextMapTick  arena.Deadline

	Portals      *PortalsState
	Occupy       *OccupyState
	lastFlagWire []FlagWireState
	Base         *BaseState
	Death        *DeathState
	Escort       *EscortState
	Cow          *CowState
	Totem        *TotemState
	Maya         *MayaState
	Quicksand    *QuicksandState
	Lightning    *LightningState
	Fastfood     *FastfoodState
}

// InstallPKRuntime installs static map objects, turrets, robos, portals, air drops,
// intro locks, respawn/death/match-end hooks, and mode state onto a and pk.
func InstallPKRuntime(a *arena.Arena, pk *PKState, nowMS int64) *PKRuntime {
	rt := &PKRuntime{
		MapID: a.MapID,
		Drops: make(map[uint32]DropItem),
	}

	if a.IsPK || introLockMaps[a.MapID] {
		introMS := nowMS + 3000
		rt.IntroUntil.Set(introMS)
		a.SetIntroUntil(introMS)
		a.RegisterDeadline(&rt.IntroUntil)
		for _, act := range a.ActorsInOrder() {
			if act != nil && !act.IsNPC && !act.IsSummon {
				act.PKSafeUntil.Set(introMS)
				rt.IntroBuffs = append(rt.IntroBuffs, IntroBuffEntry{
					ActorID: act.ID,
					InstIDs: [4]uint32{
						a.NewObjectID(arena.ObjectTypeBuff),
						a.NewObjectID(arena.ObjectTypeBuff),
						a.NewObjectID(arena.ObjectTypeBuff),
						a.NewObjectID(arena.ObjectTypeBuff),
					},
				})
			}
		}
	}

	if a.Map != nil && a.Map.Data != nil {
		installMapObjectsAndRobos(a, nowMS)
		_ = a.FlushPackets() // Initial S1556 snapshots are emitted via StaticPackets on entry.
		if (a.MapID == 35 || a.MapID == 40) && len(a.Map.Portals) > 0 {
			portals := make([]*PortalState, 0, len(a.Map.Portals))
			for _, p := range a.Map.Portals {
				dests := make([]int, len(p.Destinations))
				copy(dests, p.Destinations)
				portals = append(portals, &PortalState{
					Index:        p.Index,
					Position:     p.Position,
					Radius:       p.Radius,
					State:        p.State,
					CooldownMS:   p.CooldownMS,
					Destinations: dests,
				})
			}
			rt.Portals = InstallPortals(a.MapID, portals)
			rt.Portals.RegisterDeadlines(a.Deadlines)
		}

		if len(a.Map.Data.Flags) > 0 && IsOccupyMap(a.MapID) {
			flags := make([]*FlagState, 0, len(a.Map.Data.Flags))
			for _, f := range a.Map.Data.Flags {
				flags = append(flags, &FlagState{
					Index:     f.Index,
					Position:  f.Position,
					Camp:      f.Camp,
					Locked:    f.Locked,
					CaptureMS: f.CaptureMS,
					Score:     f.Score,
				})
			}
			rt.Occupy = InstallOccupy(flags, rt.introOrNow(nowMS))
			rt.Occupy.RegisterDeadlines(a.Deadlines)
		}

		if IsBaseMap(a.MapID) {
			waves := make([]BaseWaveState, 0, len(a.Map.Data.BaseWaves))
			for i, w := range a.Map.Data.BaseWaves {
				waves = append(waves, BaseWaveState{
					WaveIndex:       i,
					Camp:            w.Camp,
					Position:        w.Position,
					BeginSeconds:    w.BeginSeconds,
					IntervalSeconds: w.IntervalSeconds,
				})
			}
			var turrets []*BaseTurretState
			for _, act := range a.ActorsInOrder() {
				if act != nil && (act.IsMapTurret || act.IsBase) {
					var unlockedBy []int
					if tb, ok := act.Behavior.(*arena.TurretBehavior); ok {
						unlockedBy = append([]int(nil), tb.UnlockedBy...)
					} else if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok {
						unlockedBy = append([]int(nil), mb.UnlockedBy...)
					}
					hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
					maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
					turrets = append(turrets, &BaseTurretState{
						ID:         act.ID,
						Camp:       act.Camp,
						Position:   act.Position,
						IsBase:     act.IsBase,
						UnlockedBy: unlockedBy,
						Alive:      act.Alive,
						HP:         hpCeil,
						MaxHP:      maxCeil,
					})
				}
			}
			rt.Base = InstallBase(pk.Begin.AtMS, waves, turrets)
			rt.Base.RegisterDeadlines(a.Deadlines)
		}

		if IsDeathModeMap(a.MapID) {
			rt.Death = InstallDeath(a.MapID, rt.introOrNow(nowMS))
			rt.Death.RegisterDeadlines(a.Deadlines)
			pk.Begin.Set(rt.introOrNow(nowMS))
			pk.End.Set(rt.introOrNow(nowMS) + DeathDurationMS)
			a.SetInputGate(func(ar *arena.Arena, curMS int64) bool {
				return rt.Death == nil || rt.Death.RoundPhase == "playing"
			})
		}
	}

	if airDropMaps[a.MapID] && a.Map != nil && len(a.Map.AirDrops) > 0 {
		rt.AirDropDueAt.Set(pk.Begin.AtMS + 60000)
		a.RegisterDeadline(&rt.AirDropDueAt)
	}

	readyAt := rt.introOrNow(nowMS)
	firstMapTick := readyAt
	if !a.IsPK && !introLockMaps[a.MapID] {
		firstMapTick = readyAt + 50
	}
	rt.NextMapTick.Set(firstMapTick)
	a.RegisterDeadline(&rt.NextMapTick)

	// Schedule the 50ms map tick loop on Arena's event heap so it runs regardless of intro lock.
	scheduleNextMapTick(a, pk, rt, firstMapTick)

	// Wire respawn delay, respawn packet emission, map object drops/base win, and match end checks.
	a.SetRespawnDelayFn(func(ar *arena.Arena, actor *arena.TankActor, ts int64) int64 {
		if actor.IsRobo {
			return 30000
		}
		if actor.IsMapObject || actor.IsMapTurret || actor.IsSummon || actor.OwnerID != 0 {
			return -1
		}
		if actor.IsNPC {
			return actor.RespawnDelayMS
		}
		if IsDeathModeMap(ar.MapID) {
			if actor.Human {
				ar.EmitPacket(arena.Packet{MsgID: 1588, ViewerID: actor.ID})
			}
			return -1
		}
		if IsBaseMap(ar.MapID) || ar.MapID == 70 {
			return BaseRespawnDelayMS(pk.Begin.AtMS, ts)
		}
		return 5000
	})

	a.SetRespawnHook(func(ar *arena.Arena, actor *arena.TankActor, ts int64) {
		for _, pkt := range BuildRespawnPackets(ar, pk, actor, ts) {
			ar.EmitPacket(pkt)
		}
		if mapBonusRespawnMaps[ar.MapID] && !actor.IsNPC && !actor.IsSummon && actor.Alive {
			applyMapBonusBuffs(ar, actor, ts)
		}
	})

	a.SetMapObjectDeathHook(func(ar *arena.Arena, obj, _ *arena.TankActor, ts int64) {
		if rt.Base != nil && obj.IsBase {
			if rt.Base.OnBaseDestroyed(obj.ID) {
				pk.Winner = rt.Base.Winner
				ar.FinishWithWinner(rt.Base.Winner, ts)
				return
			}
		}
		if !obj.IsBase && !obj.IsMapTurret {
			rt.DropItem(ar, obj.Position)
		}
	})

	a.SetMatchEndHook(func(ar *arena.Arena, _ int64) (int, bool) {
		if rt.Base != nil && rt.Base.Finished {
			return rt.Base.Winner, true
		}
		if rt.Occupy != nil && rt.Occupy.Finished {
			return rt.Occupy.Winner, true
		}
		if rt.Death != nil && rt.Death.Finished {
			return rt.Death.Winner, true
		}
		if pk != nil && pk.ReachedTarget(ar) {
			if pk.Scores[1] >= StandardPKTargetScore {
				return 1, true
			}
			return 2, true
		}
		return 0, false
	})

	return rt
}

func (rt *PKRuntime) introOrNow(nowMS int64) int64 {
	if rt.IntroUntil.Active {
		return rt.IntroUntil.AtMS
	}
	return nowMS
}

func scheduleNextMapTick(a *arena.Arena, pk *PKState, rt *PKRuntime, dueMS int64) {
	a.Queue(dueMS, func(ar *arena.Arena, curMS int64) {
		if ar.Finished() || (pk != nil && pk.Finished) {
			return
		}
		rt.Tick(ar, pk, curMS)
		if !ar.Finished() && (pk == nil || !pk.Finished) {
			nextMS := curMS + 50
			rt.NextMapTick.Set(nextMS)
			scheduleNextMapTick(ar, pk, rt, nextMS)
		}
	})
}

func installMapObjectsAndRobos(a *arena.Arena, nowMS int64) {
	unlockedBy := make(map[int][]int)
	for _, n := range a.Map.Data.NPCs {
		srcID := (3 << 26) | n.Instance
		for _, targetInst := range n.Unlocks {
			unlockedBy[targetInst] = append(unlockedBy[targetInst], srcID)
		}
	}

	for _, npc := range a.Map.Data.NPCs {
		if npc.HP <= 0 || npc.ScriptOnly {
			continue
		}
		var row gamedata.Row
		if a.Catalog != nil {
			row, _ = a.Catalog.TableRowRef("NpcTemplate_table.xml", map[string]string{
				"nTemplateId": strconv.Itoa(npc.Template),
			})
		}
		iType, _ := strconv.Atoi(row["iType"])
		w, _ := strconv.Atoi(row["iWidth"])
		h, _ := strconv.Atoi(row["iHeight"])
		hw, hh := float64(w)/2.0, float64(h)/2.0
		mapRect := geometry.Rect{
			Left:   npc.X - hw,
			Top:    npc.Y - hh,
			Right:  npc.X + hw,
			Bottom: npc.Y + hh,
		}

		id := (3 << 26) | npc.Instance
		pos := geometry.IntPoint{X: int(pycompat.Round(npc.X)), Y: int(pycompat.Round(npc.Y))}
		stats := gamedata.Row{
			"iHp":       strconv.Itoa(npc.HP),
			"iArmor":    nonEmptyOr(row["iBdArmor"], "0"),
			"iEgArmor":  "0",
			"iAttack":   "0",
			"iEgAtk":    "0",
			"iCentesis": "0",
			"iEgCtsis":  "0",
			"iSpeed":    "0",
			"iMp":       "0",
		}
		if npc.Base {
			stats["base"] = "1"
		}
		stats["map_object"] = "1"

		camp := npc.Camp
		var beh arena.TankBehavior
		isTurret := iType == 4
		if isTurret {
			stats["map_turret"] = "1"
			stats["iAttack"] = nonEmptyOr(row["iAttack"], "0")
			stats["iEgAtk"] = nonEmptyOr(row["iEgAtk"], "0")
			stats["iFireInterv"] = nonEmptyOr(row["nInterval"], "1500")
			stats["nFireRange"] = nonEmptyOr(row["iAlertRange"], "600")
			skillID, _ := strconv.Atoi(row["nPropsId"])
			interv, _ := strconv.ParseInt(row["nInterval"], 10, 64)
			fireRange, _ := strconv.ParseFloat(row["iAlertRange"], 64)
			atkDec := pycompat.MustDecimal(nonEmptyOr(row["iAttack"], "0"))
			tb := arena.NewTurretBehavior(npc.Template, skillID, interv, fireRange, atkDec)
			tb.MapRect = mapRect
			tb.HasMapRect = w != 0 && h != 0
			tb.RemoveWall = true
			tb.UnlockedBy = append([]int(nil), unlockedBy[npc.Instance]...)
			beh = tb
		} else {
			ordinary := iType == 1 && ordinaryMapObjectTemplates[npc.Template] && npc.Explosion == nil && npc.SpiderNest == 0 && !npc.Base
			if ordinary {
				camp = 0
			}
			mb := arena.NewMapObjectBehavior(npc.Template, mapRect, ordinary)
			mb.HasMapRect = w != 0 && h != 0
			mb.RepairBox = iType == 6
			mb.Base = npc.Base
			mb.Explosion = npc.Explosion
			mb.ScriptRemoves = append([]int(nil), npc.Removes...)
			mb.SpiderNest = npc.SpiderNest
			mb.UnlockedBy = append([]int(nil), unlockedBy[npc.Instance]...)
			beh = mb
		}

		obj := arena.NewTankActor(arena.TankActorConfig{
			ID:                    id,
			Name:                  row["szName"],
			TankID:                10000019,
			TankLevel:             1,
			Camp:                  camp,
			IsNPC:                 true,
			IsMapObject:           true,
			IsMapTurret:           isTurret,
			IsBase:                npc.Base,
			SkillDamageMultiplier: npc.SkillDamageMultiplier,
			Position:              pos,
			RespawnDelayMS:        -1,
			Stats:                 stats,
			Behavior:              beh,
		})
		a.AddActor(obj, nowMS)
	}

	for _, r := range a.Map.Data.Robos {
		id := int(a.NewObjectID(arena.ObjectTypeRobo))
		var beh *arena.RoboBehavior
		var stats gamedata.Row
		name := "Robo"
		if a.MapID == 1 {
			beh = arena.NewMayaChieftainBehavior(r.Template)
			name = "Tù Trưởng (1 điểm)"
			stats = gamedata.Row{
				"iHp":         "1494",
				"iAttack":     "301.6",
				"iEgAtk":      "301.6",
				"iArmor":      "225",
				"iEgArmor":    "225",
				"iCentesis":   "0",
				"iEgCtsis":    "0",
				"iSpeed":      "90",
				"iFireInterv": "4000",
				"nFireRange":  "480",
				"iMp":         "0",
			}
		} else {
			beh = arena.NewRoboBehavior(r.Template)
			stats = gamedata.Row{
				"iHp":         "1800",
				"iAttack":     "187.2",
				"iEgAtk":      "187.2",
				"iArmor":      "100",
				"iEgArmor":    "200",
				"iCentesis":   "0",
				"iEgCtsis":    "0",
				"iSpeed":      "60",
				"iFireInterv": "2250",
				"nFireRange":  "480",
				"iMp":         "0",
			}
		}
		beh.InitialRoutePoint = r.Point
		beh.RoutePoint = r.Point
		beh.AutoAttack = true
		robo := arena.NewTankActor(arena.TankActorConfig{
			ID:             id,
			Name:           name,
			TankID:         10000019,
			TankLevel:      1,
			Camp:           r.Camp,
			IsNPC:          true,
			IsRobo:         true,
			Position:       r.Position,
			RespawnDelayMS: 30000,
			Stats:          stats,
			Behavior:       beh,
		})
		a.AddActor(robo, nowMS)
	}
}

func nonEmptyOr(val, fallback string) string {
	if val == "" {
		return fallback
	}
	return val
}

// DropItem rolls a 30% chance to spawn a pickup item at pos when a destructible map object dies.
func (rt *PKRuntime) DropItem(a *arena.Arena, pos geometry.IntPoint) {
	if rt == nil || a == nil {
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
	if idx < 0 {
		idx = 0
	}
	item := DropItem{
		ID:       a.NewObjectID(arena.ObjectTypeMapObject),
		Template: PickupTemplates[idx],
		Pos:      pos,
	}
	rt.addDrop(a, item)
}

func (rt *PKRuntime) addDrop(a *arena.Arena, item DropItem) {
	rt.Drops[item.ID] = item
	rt.DropOrder = append(rt.DropOrder, item.ID)
	a.EmitPacket(encodeDropPacket(a.SceneID, item))
}

func (rt *PKRuntime) removeDrop(id uint32) {
	delete(rt.Drops, id)
	for i, did := range rt.DropOrder {
		if did == id {
			rt.DropOrder = append(rt.DropOrder[:i], rt.DropOrder[i+1:]...)
			break
		}
	}
}

func encodeDropPacket(sceneID uint32, item DropItem) arena.Packet {
	return arena.EncodeSpawnObject(
		sceneID,
		item.ID,
		uint32(item.Template),
		int16(item.Pos.X),
		int16(item.Pos.Y),
		1,
		0,
		1,
		0,
	)
}

// Tick advances map objects (repair boxes, pickups, air drops), portals, bonuses, and map mode logic.
func (rt *PKRuntime) Tick(a *arena.Arena, pk *PKState, nowMS int64) {
	if rt == nil || a == nil || a.Finished() || (pk != nil && pk.Finished) {
		return
	}
	if rt.IntroUntil.Active && nowMS < rt.IntroUntil.AtMS {
		return
	}
	if !rt.IntroBuffsCleared {
		rt.IntroBuffsCleared = true
		for _, entry := range rt.IntroBuffs {
			for _, instID := range entry.InstIDs {
				a.EmitPacket(arena.EncodeBuffRemove(uint32(entry.ActorID), instID))
			}
		}
		rt.IntroBuffs = nil
	}

	rt.tickMapObjects(a, nowMS)
	if airDropMaps[a.MapID] && a.Map != nil && len(a.Map.AirDrops) > 0 {
		if mapBonusMaps[a.MapID] {
			for _, act := range a.ActorsInOrder() {
				if act != nil && act.Alive && !act.IsNPC && !act.IsSummon {
					applyMapBonusBuffs(a, act, nowMS)
				}
			}
		}
		if rt.AirDropDueAt.Active && rt.AirDropDueAt.Due(nowMS) {
			pool := PickupTemplates
			if IsBaseMap(a.MapID) {
				pool = append(append([]int(nil), PickupTemplates...), 30110)
			}
			tpl := pool[a.RNG.Intn(len(pool))]
			pos := a.Map.AirDrops[a.RNG.Intn(len(a.Map.AirDrops))]
			item := DropItem{
				ID:       a.NewObjectID(arena.ObjectTypeMapObject),
				Template: tpl,
				Pos:      pos,
			}
			rt.addDrop(a, item)
			rt.AirDropDueAt.Set(rt.AirDropDueAt.AtMS + 60000)
		}
	}

	if rt.Portals != nil {
		rt.tickPortals(a, nowMS)
	}
	if rt.Occupy != nil {
		rt.tickOccupy(a, pk, nowMS)
	}
	if rt.Base != nil {
		rt.tickBase(a, nowMS)
	}
}

func (rt *PKRuntime) tickBase(a *arena.Arena, nowMS int64) {
	if rt.Base == nil || rt.Base.Finished || a.Map == nil || a.Map.Data == nil {
		return
	}
	dueWaves := TickBase(rt.Base, nowMS)
	for _, wi := range dueWaves {
		if wi < 0 || wi >= len(a.Map.Data.BaseWaves) {
			continue
		}
		w := a.Map.Data.BaseWaves[wi]
		id := int(a.NewObjectID(arena.ObjectTypeRobo))
		beh := NewBaseRobotBehavior(w.Template, w.Point)
		robot := arena.NewTankActor(arena.TankActorConfig{
			ID:             id,
			Name:           "Robot Siêu Cấp",
			TankID:         10000019,
			TankLevel:      1,
			Camp:           w.Camp,
			IsNPC:          true,
			IsRobo:         true,
			Position:       w.Position,
			RespawnDelayMS: -1,
			Stats: gamedata.Row{
				"iHp":         "2598",
				"iAttack":     "730.8",
				"iEgAtk":      "730.8",
				"iArmor":      "191",
				"iEgArmor":    "191",
				"iCentesis":   "0",
				"iEgCtsis":    "0",
				"iSpeed":      "90",
				"iFireInterv": "2400",
				"nFireRange":  "650",
				"iMp":         "0",
				"base_robot":  "1",
				"wave_index":  strconv.Itoa(wi),
			},
			Behavior: beh,
		})
		a.AddActor(robot, nowMS)
	}
}

func (rt *PKRuntime) tickMapObjects(a *arena.Arena, nowMS int64) {
	var tanks []*arena.TankActor
	for _, act := range a.ActorsInOrder() {
		if act != nil && act.Alive && !act.IsNPC && !act.IsSummon && !act.InStasis(nowMS) {
			tanks = append(tanks, act)
		}
	}
	sort.SliceStable(tanks, func(i, j int) bool { return tanks[i].ID < tanks[j].ID })

	// Repair boxes (iType == 6)
	for _, box := range a.ActorsInOrder() {
		if box == nil || !box.Alive || !box.IsMapObject {
			continue
		}
		beh, ok := box.Behavior.(*arena.MapObjectBehavior)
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
			if repairContact(a, box, beh.MapRect, tank.PositionAt(nowMS), nowMS) {
				beh.StartRepair(a, box, tank, nowMS)
				break
			}
		}
	}

	// Ground pickups
	dropIDs := append([]uint32(nil), rt.DropOrder...)
	for _, id := range dropIDs {
		item, exists := rt.Drops[id]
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
			case 412:
				if tank.HP.Cmp(tank.MaxHP) >= 0 {
					consumed = false
				} else {
					var healAmt apd.Decimal
					_ = a.DecCtx.Mul(&healAmt, tank.MaxHP, pycompat.MustDecimal("0.1"))
					_, _ = tank.RestoreHP(a, &healAmt, tank, nowMS)
				}
			case 413:
				if _, ok := tank.ApplyBuff(a, arena.BuffSpec{TemplateID: 30101, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS); ok {
					tank.MapShieldHits = 3
				}
			case 414:
				for _, buffID := range []int{30102, 30108, 30109} {
					tank.ApplyBuff(a, arena.BuffSpec{TemplateID: buffID, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS)
				}
			case 417:
				tank.ApplyBuff(a, arena.BuffSpec{TemplateID: 30105, SourceID: tank.ID, DurationMS: 10000, HasDuration: true}, nowMS)
			case 418:
				tank.ApplyBuff(a, arena.BuffSpec{TemplateID: 30106, SourceID: tank.ID, DurationMS: 30000, HasDuration: true}, nowMS)
			case 105, 106:
				tank.RemoveBuffByTemplate(a, 30103, nowMS)
				tank.RemoveBuffByTemplate(a, 30104, nowMS)
				tank.MapAmmoTemplate = item.Template
				tank.MapAmmoRemaining = 15
				buffID := 30104
				if item.Template == 105 {
					buffID = 30103
				}
				tank.ApplyBuff(a, arena.BuffSpec{TemplateID: buffID, SourceID: tank.ID, DurationMS: -1, HasDuration: true}, nowMS)
			case 30110:
				// Battle XP orb (consumed if battle_levels active; remove cleanly)
			default:
				consumed = false
			}
			if consumed {
				rt.removeDrop(id)
				a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, id)
				break
			}
		}
	}
}

func repairContact(a *arena.Arena, box *arena.TankActor, boxRect geometry.Rect, pos geometry.Point, nowMS int64) bool {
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

func (rt *PKRuntime) tickPortals(a *arena.Arena, nowMS int64) {
	changed := false
	moved := make(map[int]bool)
	water := a.WaterWallRects(nowMS)
	actors := a.ActorsInOrder()
	sort.SliceStable(actors, func(i, j int) bool { return actors[i].ID < actors[j].ID })

	if a.MapID == 40 {
		for _, act := range actors {
			if act != nil && act.PortalExitID != 0 {
				if exitP, ok := rt.Portals.Portals[act.PortalExitID]; ok {
					pos := act.PositionAt(nowMS)
					if geometry.Dist(pos, geometry.Point{X: float64(exitP.Position.X), Y: float64(exitP.Position.Y)}) > exitP.Radius {
						act.PortalExitID = 0
					}
				}
			}
		}
	}

	for _, idx := range rt.Portals.PortalOrder {
		portal := rt.Portals.Portals[idx]
		if len(portal.Destinations) == 0 {
			continue
		}
		if portal.State == 2 && portal.ReadyAt.Due(nowMS) {
			portal.State = 1
			portal.ReadyAt.Clear()
			changed = true
		}
		if portal.State != 1 {
			continue
		}
		center := geometry.Point{X: float64(portal.Position.X), Y: float64(portal.Position.Y)}
		destPortal, ok := rt.Portals.Portals[portal.Destinations[0]]
		if !ok {
			continue
		}
		for _, act := range actors {
			if act == nil || moved[act.ID] || !portalEligible(a, act, nowMS) {
				continue
			}
			pos := act.PositionAt(nowMS)
			if geometry.Dist(pos, center) > portal.Radius {
				continue
			}
			if _, hit := a.Map.WallContact(pos, center, 0, nil, false); hit {
				continue
			}
			if _, hit := geometry.RectContact(pos, center, water, 0); hit {
				continue
			}
			dest, hasDest := portalLanding(a, act, destPortal.Position, water, nowMS)
			if !hasDest {
				continue
			}
			act.Position = dest
			act.Motion = nil
			if a.MapID == 40 {
				act.PortalExitID = portal.Destinations[0]
			}
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(act.ID), int16(dest.X), int16(dest.Y)))
			moved[act.ID] = true
			portal.State = 2
			portal.ReadyAt.Set(nowMS + portal.CooldownMS)
			changed = true
			break
		}
	}
	if changed {
		cmd, body := PortalsSnapshotPacket(rt.Portals)
		a.EmitPacket(arena.Packet{MsgID: cmd, Payload: body})
	}
}

func portalEligible(a *arena.Arena, act *arena.TankActor, nowMS int64) bool {
	if !act.Alive || act.IsNPC || act.IsSummon || act.IsUntargetable(a, nowMS) || act.PortalExitID != 0 || act.Blocked(a, "move", nowMS) {
		return false
	}
	if act.Motion != nil && act.Motion.End.AtMS > nowMS && act.Motion.Kind != 0 {
		return false
	}
	return true
}

func portalLanding(a *arena.Arena, actor *arena.TankActor, center geometry.IntPoint, water []geometry.Rect, nowMS int64) (geometry.IntPoint, bool) {
	var candidates []geometry.IntPoint
	for x := -3; x <= 3; x++ {
		for y := -3; y <= 3; y++ {
			if math.Hypot(float64(x), float64(y)) <= 3.0 {
				candidates = append(candidates, geometry.IntPoint{X: center.X + 24*x, Y: center.Y + 24*y})
			}
		}
	}
	centerPt := geometry.Point{X: float64(center.X), Y: float64(center.Y)}
	sort.SliceStable(candidates, func(i, j int) bool {
		di := geometry.Dist(centerPt, geometry.Point{X: float64(candidates[i].X), Y: float64(candidates[i].Y)})
		dj := geometry.Dist(centerPt, geometry.Point{X: float64(candidates[j].X), Y: float64(candidates[j].Y)})
		if di != dj {
			return di < dj
		}
		if candidates[i].X != candidates[j].X {
			return candidates[i].X < candidates[j].X
		}
		return candidates[i].Y < candidates[j].Y
	})

	var occupied []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other == nil || other.ID == actor.ID || !other.Alive || other.IsMapObject || other.IsUntargetable(a, nowMS) {
			continue
		}
		occupied = append(occupied, other.PositionAt(nowMS))
	}

	for _, c := range candidates {
		pt := geometry.Point{X: float64(c.X), Y: float64(c.Y)}
		if a.Map.ClampTankPosition(pt) != c {
			continue
		}
		if _, hit := a.Map.WallContact(pt, pt, 35.999, nil, false); hit {
			continue
		}
		if _, hit := a.Map.WallContact(centerPt, pt, 0, nil, false); hit {
			continue
		}
		if _, hit := geometry.RectContact(pt, pt, water, 35.999); hit {
			continue
		}
		tooClose := false
		for _, occ := range occupied {
			if geometry.Dist(pt, occ) < 72.0 {
				tooClose = true
				break
			}
		}
		if !tooClose {
			return c, true
		}
	}
	return geometry.IntPoint{}, false
}

func (rt *PKRuntime) tickOccupy(a *arena.Arena, pk *PKState, nowMS int64) {
	var actors []MapModeActor
	for _, act := range a.ActorsInOrder() {
		if act == nil || !act.Alive || act.IsNPC || act.IsSummon || (act.Camp != 1 && act.Camp != 2) {
			continue
		}
		types := act.BuffTypes(a, nowMS)
		_, stealth := types[26]
		pos := act.PositionAt(nowMS)
		actors = append(actors, MapModeActor{
			ID:           act.ID,
			Camp:         act.Camp,
			Position:     geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))},
			Alive:        act.Alive,
			Untargetable: act.IsUntargetable(a, nowMS),
			InStasis:     act.InStasis(nowMS),
			Stealthed:    stealth,
		})
	}
	scoreEvs, finished := TickOccupy(rt.Occupy, actors, nowMS)
	if pk != nil {
		pk.Scores = rt.Occupy.Scores
	}
	wireChanged := len(rt.lastFlagWire) != len(rt.Occupy.Flags)
	newWire := make([]FlagWireState, len(rt.Occupy.Flags))
	for i, f := range rt.Occupy.Flags {
		newWire[i] = FlagWire(f, nowMS)
		if !wireChanged && newWire[i] != rt.lastFlagWire[i] {
			wireChanged = true
		}
	}
	if wireChanged {
		rt.lastFlagWire = newWire
		cmd, body := OccupySnapshotPacket(rt.Occupy, nowMS)
		a.EmitPacket(arena.Packet{MsgID: cmd, Payload: body})
	}
	for _, ev := range scoreEvs {
		cmd, body := OccupyScorePacket(ev.FlagIndex, ev.Camp, ev.Gain)
		a.EmitPacket(arena.Packet{MsgID: cmd, Payload: body})
	}
	if finished {
		if pk != nil {
			pk.Winner = rt.Occupy.Winner
		}
		a.FinishWithWinner(rt.Occupy.Winner, nowMS)
	}
}

func applyMapBonusBuffs(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	for _, buffID := range MapBonusBuffs {
		if !actor.HasBuff(buffID, nowMS) {
			actor.ApplyBuff(a, arena.BuffSpec{
				TemplateID:  buffID,
				SourceID:    actor.ID,
				DurationMS:  -1,
				HasDuration: true,
				Stacks:      1,
				HasStacks:   true,
			}, nowMS)
		}
	}
}

// StaticPackets builds S1556 packets for all static map NPCs (boxes, bricks, turrets, decorations),
// living Robo NPCs, and active ground pickup drops matching pk_rules.static_packets.
func StaticPackets(a *arena.Arena, rt *PKRuntime, nowMS int64) []arena.Packet {
	if a == nil || a.Map == nil || a.Map.Data == nil {
		return nil
	}
	var pkts []arena.Packet
	for _, npc := range a.Map.Data.NPCs {
		if npc.ScriptOnly {
			continue
		}
		id := uint32((3 << 26) | npc.Instance)
		if act, ok := a.Actor(int(id)); ok {
			if act.Alive {
				pos := act.PositionAt(nowMS)
				hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
				maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
				pkts = append(pkts, arena.EncodeSpawnObject(
					a.SceneID,
					id,
					uint32(npc.Template),
					int16(pycompat.Round(pos.X)),
					int16(pycompat.Round(pos.Y)),
					int32(hpCeil),
					uint8(act.Camp),
					int32(maxCeil),
					0,
				))
			}
			continue
		}
		if npc.HP > 0 {
			continue
		}
		hpVal := int32(0)
		maxHPVal := int32(0)
		if a.MapID == 70 && (npc.Template == 4103 || npc.Template == 4104) && (npc.Camp == 1 || npc.Camp == 2) {
			hpVal = escortBaseHPForPct(escortCampBasePct(rt, npc.Camp))
			maxHPVal = escortBaseMaxHP
		}
		pkts = append(pkts, arena.EncodeSpawnObject(
			a.SceneID,
			id,
			uint32(npc.Template),
			int16(pycompat.Round(npc.X)),
			int16(pycompat.Round(npc.Y)),
			hpVal,
			uint8(npc.Camp),
			maxHPVal,
			0,
		))
	}
	for _, act := range a.ActorsInOrder() {
		if act == nil || !act.Alive {
			continue
		}
		if act.IsRobo {
			if rp, ok := act.Behavior.(interface{ RoboState() *arena.RoboBehavior }); ok {
				if rb := rp.RoboState(); rb != nil && rb.TemplateID > 0 {
					pos := act.PositionAt(nowMS)
					hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
					maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
					pkts = append(pkts, arena.EncodeSpawnObject(
						a.SceneID,
						uint32(act.ID),
						uint32(rb.TemplateID),
						int16(pycompat.Round(pos.X)),
						int16(pycompat.Round(pos.Y)),
						int32(hpCeil),
						uint8(act.Camp),
						int32(maxCeil),
						0,
					))
				}
			}
		} else if act.IsNPC && act.NPCTemplateID > 0 && (act.Stats == nil || act.Stats["map_object"] != "1") {
			pos := act.PositionAt(nowMS)
			hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
			maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
			pkts = append(pkts, arena.EncodeSpawnObject(
				a.SceneID,
				uint32(act.ID),
				uint32(act.NPCTemplateID),
				int16(pycompat.Round(pos.X)),
				int16(pycompat.Round(pos.Y)),
				int32(hpCeil),
				uint8(act.Camp),
				int32(maxCeil),
				0,
			))
		}
	}
	if rt != nil {
		for _, id := range rt.DropOrder {
			if item, ok := rt.Drops[id]; ok {
				pkts = append(pkts, encodeDropPacket(a.SceneID, item))
			}
		}
	}
	return pkts
}

// BuildRespawnPackets produces the S1550/S1560/S1572 (self) and S1552 (others) packets on respawn,
// matching tank_actions._respawn.
func BuildRespawnPackets(a *arena.Arena, pk *PKState, actor *arena.TankActor, nowMS int64) []arena.Packet {
	if a == nil || actor == nil || actor.IsNPC || actor.IsSummon {
		return nil
	}
	var pkts []arena.Packet
	if actor.Human {
		selfData, rawFireInterval, needsAttrSync := buildSelfDataPacket(a, pk, actor, nowMS)
		pkts = append(pkts, arena.Packet{
			MsgID:    protocol.MsgSBattleSelfData,
			Payload:  selfData,
			ViewerID: actor.ID,
		})
		if needsAttrSync {
			syncPkt := arena.EncodeAttrSync(actor.AcctID, 4, rawFireInterval)
			syncPkt.ViewerID = actor.ID
			pkts = append(pkts, syncPkt)
		}
		if actor.Cooldowns != nil {
			slots := actor.Cooldowns.Values()
			sort.SliceStable(slots, func(i, j int) bool { return slots[i].Slot < slots[j].Slot })
			for _, cd := range slots {
				cdPkt := actor.CooldownPacket(a, cd.Slot, nowMS)
				cdPkt.ViewerID = actor.ID
				pkts = append(pkts, cdPkt)
			}
		}
		pkts = append(pkts, arena.Packet{
			MsgID:           protocol.MsgSBattleOtherEnter,
			Payload:         EncodeTankInfo(actor, nowMS),
			ExcludeViewerID: actor.ID,
		})
		return pkts
	}
	pkts = append(pkts, arena.Packet{
		MsgID:   protocol.MsgSBattleOtherEnter,
		Payload: EncodeTankInfo(actor, nowMS),
	})
	return pkts
}

func encodeIntroLocks(rt *PKRuntime, nowMS int64) []arena.Packet {
	if rt == nil || !rt.IntroUntil.Active || nowMS >= rt.IntroUntil.AtMS {
		return nil
	}
	rem := uint32(rt.IntroUntil.AtMS - nowMS)
	templates := [4]uint32{50353, 336302, 4083, 1}
	var pkts []arena.Packet
	for _, entry := range rt.IntroBuffs {
		for i, tmpl := range templates {
			pkts = append(pkts, arena.EncodeBuffAdd(
				uint32(entry.ActorID),
				tmpl,
				entry.InstIDs[i],
				1,
				uint32(entry.ActorID),
				rem,
			))
		}
	}
	return pkts
}

func encodeDeathRoundPacket(d *DeathState, sceneID uint32) arena.Packet {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(d.Begin.AtMS/1000))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(d.RoundNumber))
	binary.LittleEndian.PutUint32(buf[8:12], sceneID)
	return arena.Packet{MsgID: 1734, Payload: buf}
}

const escortBaseMaxHP int32 = 115

// escortBaseHPForPct maps a base HP percentage [0, 100] to the 0..115 HP scale
// of Map 70 base templates 4103/4104 so Flash HomeModeProxy displays 0%..100%.
func escortBaseHPForPct(pct int) int32 {
	if pct <= 0 {
		return 0
	}
	if pct >= 100 {
		return escortBaseMaxHP
	}
	return int32(math.Ceil(float64(pct) * float64(escortBaseMaxHP) / 100.0))
}

func escortCampBasePct(rt *PKRuntime, camp int) int {
	if rt != nil && rt.Escort != nil && (camp == 1 || camp == 2) {
		return rt.Escort.BasePct[camp]
	}
	return 100
}
