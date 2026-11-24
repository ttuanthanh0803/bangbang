package modes

import (
	"encoding/json"
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// WorldBossSpawnDef defines an authored World Boss spawn point and patrol logic group.
type WorldBossSpawnDef struct {
	Point    int   `json:"point"`
	Position []int `json:"position"`
	Logic    int   `json:"logic"`
}

// WorldBossLogicNode defines one patrol node inside a logic group.
type WorldBossLogicNode struct {
	ID   int   `json:"id"`
	Next []int `json:"next"`
}

// WorldBossLogicGroup defines a named patrol graph.
type WorldBossLogicGroup struct {
	ID     int                  `json:"id"`
	Points []WorldBossLogicNode `json:"points"`
}

// WorldBossPath defines a waypoint edge between two patrol nodes.
type WorldBossPath struct {
	Ends   []int   `json:"ends"`
	Points [][]int `json:"points"`
}

// WorldBossMapData holds parsed world_boss_map_40002.json spawn/patrol definitions.
type WorldBossMapData struct {
	Spawns []WorldBossSpawnDef   `json:"world_boss_spawns"`
	Logic  []WorldBossLogicGroup `json:"world_boss_logic"`
	Paths  []WorldBossPath       `json:"pve_paths"`
}

// ParseWorldBossMapData parses world_boss_map_40002.json from Catalog (or returns defaults if nil).
func ParseWorldBossMapData(cat *gamedata.Catalog) *WorldBossMapData {
	if cat != nil {
		if raw := cat.WorldBossMap40002(); len(raw) > 0 {
			var md WorldBossMapData
			if err := json.Unmarshal(raw, &md); err == nil && len(md.Spawns) > 0 {
				return &md
			}
		}
	}
	return &WorldBossMapData{
		Spawns: []WorldBossSpawnDef{
			{Point: 1, Position: []int{636, 300}, Logic: 1},
			{Point: 33, Position: []int{1092, 132}, Logic: 3},
			{Point: 37, Position: []int{156, 252}, Logic: 2},
		},
	}
}

func (m *WorldBossMapData) spawnDef(point int) (WorldBossSpawnDef, bool) {
	if m == nil {
		return WorldBossSpawnDef{}, false
	}
	for _, s := range m.Spawns {
		if s.Point == point {
			return s, true
		}
	}
	return WorldBossSpawnDef{}, false
}

// WorldBossNpcBehavior implements arena.TankBehavior for the World Boss (10001) and its minions (20004).
type WorldBossNpcBehavior struct {
	arena.BaseBehavior
	State      *WorldBossArenaState
	MapData    *WorldBossMapData
	Point      int
	TemplateID int
	IsMain     bool
	Summoned   bool

	LifeEndAt arena.Deadline
	NoticeAt  arena.Deadline

	RoutePoint    int
	RoutePrevious int
	RouteQueue    []geometry.IntPoint
	Goal          *geometry.IntPoint
	registered    bool
}

// NewWorldBossNpcBehavior creates a WorldBossNpcBehavior for point (1=main boss, 33/37=minion).
func NewWorldBossNpcBehavior(state *WorldBossArenaState, mapData *WorldBossMapData, point int, summoned bool) *WorldBossNpcBehavior {
	tpl := WorldBossMinionTemplate
	isMain := point == 1
	if isMain {
		tpl = WorldBossMainTemplate
	}
	return &WorldBossNpcBehavior{
		State:      state,
		MapData:    mapData,
		Point:      point,
		TemplateID: tpl,
		IsMain:     isMain,
		Summoned:   summoned,
	}
}

// ShiftDeadlines shifts per-NPC deadlines and (for main boss) dynamic State.Spawns/Drops deadlines.
func (b *WorldBossNpcBehavior) ShiftDeadlines(deltaMS int64) {
	b.LifeEndAt.Shift(deltaMS)
	b.NoticeAt.Shift(deltaMS)
	if b.IsMain && b.State != nil {
		b.State.ShiftDeadlines(deltaMS)
	}
}

// CCImmune reports true for the main World Boss (10001).
func (b *WorldBossNpcBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return b.IsMain
}

// HealBlocked blocks all healing on the main World Boss (10001).
func (b *WorldBossNpcBehavior) HealBlocked(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return b.IsMain
}

// StatLoanDelta zeroes iArmor and iEgArmor during Phase 4 (Weak) on the main World Boss.
func (b *WorldBossNpcBehavior) StatLoanDelta(key string, nowMS int64) *apd.Decimal {
	if !b.IsMain || b.State == nil {
		return nil
	}
	if (key == "iArmor" || key == "iEgArmor") && b.State.Boss.IsWeak(nowMS) {
		return pycompat.DecimalFromInt(-WorldBossMainArmor)
	}
	return nil
}

// OnSpawn initializes stats, cycle/life deadlines, and emits S1556 spawn packet.
func (b *WorldBossNpcBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if a == nil || self == nil {
		return
	}
	if !b.registered {
		a.RegisterDeadline(&b.LifeEndAt, &b.NoticeAt)
		b.registered = true
	}
	b.RoutePoint = b.Point
	b.RoutePrevious = 0
	b.RouteQueue = nil
	b.Goal = nil
	b.NoticeAt.Set(nowMS)
	if b.Summoned {
		b.LifeEndAt.Set(nowMS + WorldBossSummonLifeMS)
	} else {
		b.LifeEndAt.Clear()
	}
	if b.IsMain && b.State != nil {
		b.State.BossActorID = self.ID
		b.State.Boss.CycleAt.Set(nowMS + WorldBossCycleMS)
	}
	pos := self.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(b.TemplateID),
		int16(pycompat.Round(pos.X)),
		int16(pycompat.Round(pos.Y)),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		0,
	))
}

// Cast executes the main boss's 5% true-dmg projectile (1020092) or minion's 10% true-dmg melee (1020098).
func (b *WorldBossNpcBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot != 0 || !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) {
		return false
	}
	if cd, ok := self.Cooldowns.Get(0); ok && cd.End.Active && cd.End.AtMS > nowMS {
		return false
	}
	if b.IsMain && b.State != nil && !b.State.Boss.CanAct(nowMS) {
		return false
	}
	target, ok := a.Actor(req.TargetID)
	if !ok || !target.Alive {
		return false
	}

	cdMS := WorldBossMinionAttackCDMS
	if b.IsMain {
		cdMS = WorldBossBossAttackCDMS
	}
	self.SetCooldown(0, 0, nowMS+cdMS)

	if b.IsMain {
		rawDmg := fractionOfDecimal(a.DecCtx, target.MaxHP, "0.05")
		self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 1020092,
			School:        combatmath.SchoolTrue,
			Basic:         true,
			Raw:           rawDmg,
			Target:        target,
			Context:       "wb_basic_5pct",
		}, nowMS)
		return true
	}

	start := self.PositionAt(nowMS)
	tPos := target.PositionAt(nowMS)
	if math.Hypot(tPos.X-start.X, tPos.Y-start.Y) > WorldBossMinionAttackRange || !wbIsTargetableEnemy(a, self, target, nowMS) {
		return false
	}
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner:   uint32(self.ID),
		Target:  uint32(target.ID),
		SkillID: 1020098,
		SX:      int16(pycompat.Round(start.X)),
		SY:      int16(pycompat.Round(start.Y)),
		DX:      int16(req.Dest.X),
		DY:      int16(req.Dest.Y),
		Ready:   0,
	})
	rawDmg := fractionOfDecimal(a.DecCtx, target.MaxHP, "0.1")
	_, _ = self.Damage(a, target, rawDmg, arena.DamageOptions{
		School:  combatmath.SchoolTrue,
		Basic:   true,
		SkillID: 1020098,
	}, nowMS)
	return true
}

// OnBulletHit applies burn debuff 10200921 (5 ticks x 3% max HP true dmg) on 1020092 hit.
func (b *WorldBossNpcBehavior) OnBulletHit(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj == nil || proj.SkillTemplate != 1020092 || target == nil || !target.Alive {
		return
	}
	_, applied := target.ApplyBuff(a, arena.BuffSpec{
		TemplateID:  WorldBossBossBurnDebuff,
		DurationMS:  WorldBossBossBurnDurationMS,
		HasDuration: true,
		SourceID:    self.ID,
	}, nowMS)
	if !applied && !target.HasBuff(WorldBossBossBurnDebuff, nowMS) {
		return
	}
	targetID := target.ID
	targetGen := target.Generation
	sourceID := self.ID
	sourceGen := self.Generation
	buffVer := target.BuffVersions[WorldBossBossBurnDebuff]

	var scheduleBurn func(dueMS int64, ticksLeft int)
	scheduleBurn = func(dueMS int64, ticksLeft int) {
		a.Queue(dueMS, func(ar *arena.Arena, tickMS int64) {
			if b.State != nil && b.State.Finished {
				return
			}
			src, okS := ar.Actor(sourceID)
			tgt, okT := ar.Actor(targetID)
			if !okS || !okT || !tgt.Alive || tgt.Generation != targetGen || tgt.BuffVersions[WorldBossBossBurnDebuff] != buffVer {
				return
			}
			rawDmg := fractionOfDecimal(ar.DecCtx, tgt.MaxHP, "0.03")
			_, _ = src.Damage(ar, tgt, rawDmg, arena.DamageOptions{
				School:           combatmath.SchoolTrue,
				Periodic:         true,
				SourceGeneration: sourceGen,
				HasSourceGen:     true,
			}, tickMS)
			if ticksLeft > 1 {
				scheduleBurn(tickMS+WorldBossBossBurnIntervalMS, ticksLeft-1)
			}
		})
	}
	scheduleBurn(nowMS+WorldBossBossBurnIntervalMS, WorldBossBossBurnTicks)
}

// Update advances summoned expiry, boss 5-phase specials, target acquisition, and movement.
func (b *WorldBossNpcBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive || (b.State != nil && b.State.Finished) {
		return
	}
	if b.Summoned && b.LifeEndAt.Due(nowMS) {
		self.HP = pycompat.DecimalFromInt(0)
		self.Alive = false
		self.Motion = nil
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
		return
	}
	if b.IsMain && b.State != nil && b.State.Boss.CycleAt.Due(nowMS) {
		b.executeSpecial(a, self, nowMS)
	}
	if b.IsMain && b.State != nil && !b.State.Boss.CanAct(nowMS) {
		wbStopMotion(a, self, nowMS)
		return
	}

	if b.NoticeAt.Due(nowMS) {
		b.NoticeAt.Set(nowMS + 200)
		sight := 600.0
		attackRange := WorldBossMinionAttackRange
		if b.IsMain {
			sight = 2000.0
			attackRange = 2000.0
		}
		target := wbFindNearestTarget(a, self, sight, nowMS)
		pos := self.PositionAt(nowMS)
		if target != nil {
			dest := target.PositionAt(nowMS)
			dist := math.Hypot(dest.X-pos.X, dest.Y-pos.Y)
			if b.IsMain {
				patrol := b.nextPatrolGoal(a, self, nowMS)
				b.Goal = &patrol
			} else if dist <= attackRange {
				cur := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
				b.Goal = &cur
			} else {
				tgtPt := geometry.IntPoint{X: int(pycompat.Round(dest.X)), Y: int(pycompat.Round(dest.Y))}
				b.Goal = &tgtPt
			}
			if dist <= attackRange {
				b.Cast(a, self, arena.CastRequest{
					Slot:     0,
					Start:    geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))},
					Dest:     geometry.IntPoint{X: int(pycompat.Round(dest.X)), Y: int(pycompat.Round(dest.Y))},
					TargetID: target.ID,
				}, nowMS)
			}
		} else {
			patrol := b.nextPatrolGoal(a, self, nowMS)
			b.Goal = &patrol
		}
	}

	if b.Goal != nil {
		wbWalkToward(a, self, *b.Goal, nowMS)
	}
}

func (b *WorldBossNpcBehavior) executeSpecial(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	phase := b.State.Boss.AdvancePhase(nowMS)
	if phase == WorldBossPhaseWeak {
		wbStopMotion(a, self, nowMS)
		for _, buffID := range []int{10200961, 10200962, 10200963} {
			self.ApplyBuff(a, arena.BuffSpec{
				TemplateID:  buffID,
				DurationMS:  WorldBossWeakDurationMS,
				HasDuration: true,
				SourceID:    self.ID,
			}, nowMS)
		}
		return
	}

	target := wbFindNearestTarget(a, self, 2000.0, nowMS)
	if target == nil {
		return
	}
	wbStopMotion(a, self, nowMS)
	startF := self.PositionAt(nowMS)
	destF := target.PositionAt(nowMS)
	start := geometry.IntPoint{X: int(pycompat.Round(startF.X)), Y: int(pycompat.Round(startF.Y))}
	dest := geometry.IntPoint{X: int(pycompat.Round(destF.X)), Y: int(pycompat.Round(destF.Y))}
	bossID := self.ID
	bossGen := self.Generation

	switch phase {
	case WorldBossPhaseQuake:
		positions := []geometry.IntPoint{dest}
		used := map[geometry.IntPoint]bool{dest: true}
		for i := 0; i < 4; i++ {
			var candidates []geometry.IntPoint
			if a.Map != nil {
				for x := 108; x < a.Map.Width-108; x += 72 {
					for y := 108; y < a.Map.Height-108; y += 72 {
						pt := geometry.IntPoint{X: x, Y: y}
						if !used[pt] && a.Map.CanWalkTo(geometry.Point{X: float64(x), Y: float64(y)}) {
							candidates = append(candidates, pt)
						}
					}
				}
			}
			if len(candidates) > 0 {
				pick := candidates[a.RNG.Intn(len(candidates))]
				positions = append(positions, pick)
				used[pick] = true
			}
		}
		for _, pos := range positions {
			qPos := pos
			visID := a.AddObject(10200931, self.Camp, self.ID, qPos)
			a.Queue(nowMS+WorldBossQuakeDelayMS, func(ar *arena.Arena, tickMS int64) {
				if b.State.Finished {
					return
				}
				boss, ok := ar.Actor(bossID)
				if !ok || !boss.Alive || boss.Generation != bossGen {
					return
				}
				ar.RemoveObject(visID, true)
				expID := ar.AddObject(10200932, boss.Camp, boss.ID, qPos)
				ar.Queue(tickMS+500, func(ar2 *arena.Arena, _ int64) {
					ar2.RemoveObject(expID, true)
				})
				for _, tgt := range wbTargetsInRange(ar, boss, geometry.Point{X: float64(qPos.X), Y: float64(qPos.Y)}, WorldBossQuakeRadius, tickMS) {
					raw := fractionOfDecimal(ar.DecCtx, tgt.MaxHP, "0.1")
					_, _ = boss.Damage(ar, tgt, raw, arena.DamageOptions{School: combatmath.SchoolTrue}, tickMS)
					if tgt.Alive {
						tgt.ApplyBuff(ar, arena.BuffSpec{
							TemplateID:  WorldBossQuakeDebuff,
							DurationMS:  WorldBossQuakeDebuffDuration,
							HasDuration: true,
							SourceID:    boss.ID,
						}, tickMS)
					}
				}
			})
		}

	case WorldBossPhaseLaser:
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner:   uint32(self.ID),
			Target:  0,
			SkillID: 1020095,
			SX:      int16(start.X),
			SY:      int16(start.Y),
			DX:      int16(dest.X),
			DY:      int16(dest.Y),
			Ready:   1,
		})
		a.Queue(nowMS+WorldBossLaserDelayMS, func(ar *arena.Arena, tickMS int64) {
			if b.State.Finished {
				return
			}
			boss, ok := ar.Actor(bossID)
			if !ok || !boss.Alive || boss.Generation != bossGen || start == dest {
				return
			}
			dx := float64(dest.X - start.X)
			dy := float64(dest.Y - start.Y)
			dist := math.Hypot(dx, dy)
			end := geometry.IntPoint{
				X: int(pycompat.Round(float64(start.X) + dx*WorldBossLaserLength/dist)),
				Y: int(pycompat.Round(float64(start.Y) + dy*WorldBossLaserLength/dist)),
			}
			fireID := ar.NewObjectID(2)
			ar.QueueSceneUpdate().Fires = append(ar.QueueSceneUpdate().Fires, arena.FireEvent{
				BulletID:      fireID,
				Owner:         uint32(boss.ID),
				SX:            int16(start.X),
				SY:            int16(start.Y),
				DX:            int16(end.X),
				DY:            int16(end.Y),
				Speed:         32767,
				SkillTemplate: 1020095,
			})
			ar.Queue(tickMS+200, func(ar2 *arena.Arena, _ int64) {
				ar2.QueueSceneUpdate().ExpiredBullets = append(ar2.QueueSceneUpdate().ExpiredBullets, fireID)
			})
			startPt := geometry.Point{X: float64(start.X), Y: float64(start.Y)}
			endPt := geometry.Point{X: float64(end.X), Y: float64(end.Y)}
			for _, tgt := range wbTargetsInRange(ar, boss, startPt, 560.0, tickMS) {
				if geometry.InStrip(tgt.PositionAt(tickMS), startPt, endPt, WorldBossLaserLength, WorldBossLaserWidth) {
					raw := fractionOfDecimal(ar.DecCtx, tgt.MaxHP, "0.4")
					_, _ = boss.Damage(ar, tgt, raw, arena.DamageOptions{School: combatmath.SchoolTrue}, tickMS)
				}
			}
		})

	case WorldBossPhaseSummon:
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner:   uint32(self.ID),
			Target:  0,
			SkillID: 1020094,
			SX:      int16(start.X),
			SY:      int16(start.Y),
			DX:      int16(start.X),
			DY:      int16(start.Y),
			Ready:   1,
		})
		a.Queue(nowMS+WorldBossSummonDelayMS, func(ar *arena.Arena, tickMS int64) {
			if b.State.Finished {
				return
			}
			boss, ok := ar.Actor(bossID)
			if !ok || !boss.Alive || boss.Generation != bossGen {
				return
			}
			SpawnWorldBossNpc(ar, b.State, b.MapData, 33, true, 0, tickMS)
			SpawnWorldBossNpc(ar, b.State, b.MapData, 37, true, 0, tickMS)
		})

	case WorldBossPhaseHole:
		visID := a.AddObject(10200931, self.Camp, self.ID, dest)
		a.Queue(nowMS+WorldBossHoleDelayMS, func(ar *arena.Arena, tickMS int64) {
			if b.State.Finished {
				return
			}
			boss, ok := ar.Actor(bossID)
			if !ok || !boss.Alive || boss.Generation != bossGen {
				return
			}
			ar.RemoveObject(visID, true)
			holeID := ar.AddObject(10200971, boss.Camp, boss.ID, dest)
			holeEnd := tickMS + WorldBossHoleDurationMS
			hit := make(map[arena.ActorGenKey]bool)
			holePos := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}

			var scheduleHole func(dueMS int64)
			scheduleHole = func(dueMS int64) {
				ar.Queue(dueMS, func(ar2 *arena.Arena, hMS int64) {
					if b.State.Finished {
						return
					}
					bs, okB := ar2.Actor(bossID)
					if !okB || !bs.Alive || bs.Generation != bossGen || hMS > holeEnd {
						ar2.RemoveObject(holeID, true)
						return
					}
					for _, tgt := range wbTargetsInRange(ar2, bs, holePos, WorldBossHoleRadius, hMS) {
						raw := fractionOfDecimal(ar2.DecCtx, tgt.MaxHP, "0.175")
						_, _ = bs.Damage(ar2, tgt, raw, arena.DamageOptions{
							School:   combatmath.SchoolTrue,
							Periodic: true,
						}, hMS)
						key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
						if tgt.Alive && !hit[key] {
							hit[key] = true
							tgt.ApplyBuff(ar2, arena.BuffSpec{
								TemplateID:  WorldBossHoleDebuff,
								DurationMS:  WorldBossHoleDebuffDuration,
								HasDuration: true,
								SourceID:    bs.ID,
							}, hMS)
						}
					}
					if hMS < holeEnd {
						scheduleHole(hMS + WorldBossHoleTickMS)
					} else {
						ar2.RemoveObject(holeID, true)
					}
				})
			}
			scheduleHole(tickMS + WorldBossHoleTickMS)
		})
	}
}

func (b *WorldBossNpcBehavior) nextPatrolGoal(a *arena.Arena, self *arena.TankActor, nowMS int64) geometry.IntPoint {
	posF := self.PositionAt(nowMS)
	pos := geometry.IntPoint{X: int(pycompat.Round(posF.X)), Y: int(pycompat.Round(posF.Y))}
	def, ok := b.MapData.spawnDef(b.Point)
	if !ok {
		return pos
	}
	var nodes []WorldBossLogicNode
	for _, g := range b.MapData.Logic {
		if g.ID == def.Logic {
			nodes = g.Points
			break
		}
	}
	if len(b.RouteQueue) == 0 {
		var curNode *WorldBossLogicNode
		for i := range nodes {
			if nodes[i].ID == b.RoutePoint {
				curNode = &nodes[i]
				break
			}
		}
		if curNode == nil || len(curNode.Next) == 0 {
			return pos
		}
		var choices []int
		for _, nxt := range curNode.Next {
			if nxt != b.RoutePrevious {
				choices = append(choices, nxt)
			}
		}
		if len(choices) == 0 {
			choices = curNode.Next
		}
		end := choices[a.RNG.Intn(len(choices))]
		for _, edge := range b.MapData.Paths {
			if len(edge.Ends) == 2 && ((edge.Ends[0] == b.RoutePoint && edge.Ends[1] == end) || (edge.Ends[1] == b.RoutePoint && edge.Ends[0] == end)) {
				pts := edge.Points
				reverse := edge.Ends[0] != b.RoutePoint
				for i := 0; i < len(pts); i++ {
					idx := i
					if reverse {
						idx = len(pts) - 1 - i
					}
					pt := geometry.IntPoint{X: pts[idx][0], Y: pts[idx][1]}
					if a.Map == nil || a.Map.CanWalkTo(geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}) {
						b.RouteQueue = append(b.RouteQueue, pt)
					}
				}
				break
			}
		}
		b.RoutePrevious, b.RoutePoint = b.RoutePoint, end
	}
	for len(b.RouteQueue) > 0 && math.Hypot(float64(b.RouteQueue[0].X)-posF.X, float64(b.RouteQueue[0].Y)-posF.Y) < 24 {
		b.RouteQueue = b.RouteQueue[1:]
	}
	if len(b.RouteQueue) > 0 {
		return b.RouteQueue[0]
	}
	return pos
}

// SpawnWorldBossNpc spawns (or respawns reusing dead slot) a WorldBossNpc in the Arena.
func SpawnWorldBossNpc(
	a *arena.Arena,
	state *WorldBossArenaState,
	mapData *WorldBossMapData,
	point int,
	summoned bool,
	roundHPThousandths int64,
	nowMS int64,
) *arena.TankActor {
	def, ok := mapData.spawnDef(point)
	if !ok {
		return nil
	}
	pos := geometry.IntPoint{X: def.Position[0], Y: def.Position[1]}
	isMain := point == 1
	tpl := WorldBossMinionTemplate
	if isMain {
		tpl = WorldBossMainTemplate
	}

	var old *arena.TankActor
	for _, actor := range a.ActorsInOrder() {
		if actor.IsNPC && !actor.Alive {
			if beh, okB := actor.Behavior.(*WorldBossNpcBehavior); okB && beh.Point == point && beh.Summoned == summoned {
				old = actor
				break
			}
		}
	}

	beh := NewWorldBossNpcBehavior(state, mapData, point, summoned)
	stats := map[string]string{
		"iHp":      "1000",
		"iSpeed":   "150",
		"iArmor":   "20",
		"iEgArmor": "20",
	}
	maxHP := pycompat.DecimalFromInt(1000)
	hp := maxHP
	if isMain {
		stats["iHp"] = "10000000"
		stats["iArmor"] = "100"
		stats["iEgArmor"] = "100"
		maxHP = pycompat.DecimalFromInt(WorldBossMaxHP)
		if roundHPThousandths > 0 && roundHPThousandths < WorldBossMaxHPThousandth {
			hp = decimalFromThousandths(roundHPThousandths)
		} else {
			hp = maxHP
		}
	}

	if old != nil {
		for _, buff := range old.Buffs.Values() {
			old.RemoveBuffByTemplate(a, buff.TemplateID, nowMS)
		}
		old.Generation++
		old.Alive = true
		old.Position = pos
		old.Motion = nil
		old.HP = hp
		old.MaxHP = maxHP
		old.Stats = stats
		old.Behavior = beh
		old.InRoom = true
		beh.OnSpawn(a, old, nowMS)
		return old
	}

	ident := int(a.NewObjectID(5))
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID:             ident,
		Name:           "WorldBossNPC",
		TankID:         tpl,
		TankLevel:      1,
		Camp:           2,
		IsNPC:          true,
		Position:       pos,
		RespawnDelayMS: -1,
		Stats:          stats,
		Behavior:       beh,
	})
	npc.HP = hp
	npc.MaxHP = maxHP
	a.AddActor(npc, nowMS)
	return npc
}

type worldBossPlayerBehavior struct {
	arena.TankBehavior
	state  *WorldBossArenaState
	player *arena.TankActor
}

func (p *worldBossPlayerBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if p.state != nil && p.state.BeamActive {
		return true
	}
	return p.TankBehavior.Blocked(a, self, action, nowMS)
}

func (p *worldBossPlayerBehavior) SkillSealed(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) bool {
	if p.state != nil && p.state.BeamActive {
		return true
	}
	if ss, ok := p.TankBehavior.(arena.SkillSealer); ok {
		return ss.SkillSealed(a, self, slot, nowMS)
	}
	return false
}

func (p *worldBossPlayerBehavior) DamageImmune(a *arena.Arena, self *arena.TankActor, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	if p.state != nil && p.state.BeamActive {
		return true
	}
	return p.TankBehavior.DamageImmune(a, self, src, opts, nowMS)
}

func (p *worldBossPlayerBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot == 1 && p.state != nil && p.state.Energy == WorldBossEnergyMax && !p.state.EnergyEndAt.Due(nowMS) && !p.state.BeamActive {
		if !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 1, nowMS) || (self.ForcedUntil.Active && !self.ForcedUntil.Due(nowMS)) {
			return false
		}
		startF := self.PositionAt(nowMS)
		start := geometry.IntPoint{X: int(pycompat.Round(startF.X)), Y: int(pycompat.Round(startF.Y))}
		if start == req.Dest || (a.Map != nil && !a.Map.Inside(geometry.Point{X: float64(req.Dest.X), Y: float64(req.Dest.Y)})) {
			return false
		}
		if !p.state.CastBeam(start, req.Dest, nowMS) {
			return false
		}
		self.Behavior.Interrupt(a, self, "world_boss_beam", nowMS)
		self.Position = start
		self.Motion = nil
		visualID := a.NewObjectID(2)
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(start.X), int16(start.Y)))
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner:   uint32(self.ID),
			Target:  0,
			SkillID: WorldBossBeamSkillID,
			SX:      int16(start.X),
			SY:      int16(start.Y),
			DX:      int16(p.state.BeamDest.X),
			DY:      int16(p.state.BeamDest.Y),
			Ready:   1,
		})
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  WorldBossBeamBuffID,
			DurationMS:  WorldBossBeamDuration,
			HasDuration: true,
			SourceID:    self.ID,
		}, nowMS)

		gen := self.Generation
		beamStart := p.state.BeamStart
		beamDest := p.state.BeamDest

		var schedulePulse func(dueMS int64, index int)
		schedulePulse = func(dueMS int64, index int) {
			a.Queue(dueMS, func(ar *arena.Arena, tickMS int64) {
				if p.state.Finished || !p.state.BeamActive || !self.Alive || self.Generation != gen {
					return
				}
				ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
					Owner:   uint32(self.ID),
					Target:  0,
					SkillID: WorldBossBeamSkillID,
					SX:      int16(beamStart.X),
					SY:      int16(beamStart.Y),
					DX:      int16(beamDest.X),
					DY:      int16(beamDest.Y),
					Ready:   0,
				})
				if index == 0 {
					ar.QueueSceneUpdate().Fires = append(ar.QueueSceneUpdate().Fires, arena.FireEvent{
						BulletID:      visualID,
						Owner:         uint32(self.ID),
						SX:            int16(beamStart.X),
						SY:            int16(beamStart.Y),
						DX:            int16(beamDest.X),
						DY:            int16(beamDest.Y),
						Speed:         32767,
						SkillTemplate: WorldBossBeamSkillID,
					})
				}
				sPt := geometry.Point{X: float64(beamStart.X), Y: float64(beamStart.Y)}
				ePt := geometry.Point{X: float64(beamDest.X), Y: float64(beamDest.Y)}
				dmg := pycompat.DecimalFromInt(WorldBossBeamDamage)
				for _, tgt := range wbTargetsInRange(ar, self, sPt, 1036.0, tickMS) {
					if geometry.InStrip(tgt.PositionAt(tickMS), sPt, ePt, WorldBossBeamLength, WorldBossBeamWidth) {
						_, _ = self.Damage(ar, tgt, dmg, arena.DamageOptions{School: combatmath.SchoolTrue}, tickMS)
					}
				}
				if index < WorldBossBeamPulses-1 {
					schedulePulse(tickMS+WorldBossBeamInterval, index+1)
				}
			})
		}
		schedulePulse(nowMS+200, 0)
		a.Queue(nowMS+WorldBossBeamDuration, func(ar *arena.Arena, tickMS int64) {
			if p.state.Finished || !p.state.BeamActive || !self.Alive || self.Generation != gen {
				return
			}
			wbClearPlayerEnergy(ar, p.state, self, visualID, tickMS)
		})
		return true
	}
	return p.TankBehavior.Cast(a, self, req, nowMS)
}

// AttachWorldBossArena wires live Arena lifecycle hooks, spawns, drops, and 8-stack energy beam.
func AttachWorldBossArena(
	a *arena.Arena,
	state *WorldBossArenaState,
	mapData *WorldBossMapData,
	player *arena.TankActor,
	roundHPThousandths int64,
	nowMS int64,
) {
	if a == nil || state == nil || player == nil {
		return
	}
	if mapData == nil {
		mapData = ParseWorldBossMapData(nil)
	}
	state.RegisterDeadlines(a.Deadlines)
	if player.Behavior != nil {
		player.Behavior = &worldBossPlayerBehavior{
			TankBehavior: player.Behavior,
			state:        state,
			player:       player,
		}
	}

	a.SetHPHook(func(ar *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, _ int64) {
		if state.Finished || target == nil || target.ID != state.BossActorID || src == nil {
			return
		}
		if src.ID != player.ID && src.OwnerID != player.ID {
			return
		}
		if target.HP.Cmp(beforeHP) >= 0 {
			return
		}
		var loss apd.Decimal
		_ = ar.DecCtx.Sub(&loss, beforeHP, target.HP)
		var scaled apd.Decimal
		_ = ar.DecCtx.Mul(&scaled, &loss, pycompat.DecimalFromInt(1000))
		if thou, err := scaled.Int64(); err == nil && thou > 0 {
			state.RecordDamage(thou)
		}
	})

	a.SetDeathHook(func(ar *arena.Arena, victim, _ *arena.TankActor, tickMS int64) {
		if victim == nil {
			return
		}
		if victim.ID == player.ID {
			wbClearPlayerEnergy(ar, state, player, 0, tickMS)
			return
		}
		if beh, ok := victim.Behavior.(*WorldBossNpcBehavior); ok && !beh.IsMain {
			dropID := int(ar.NewObjectID(4))
			vPos := victim.PositionAt(tickMS)
			pos := geometry.IntPoint{X: int(pycompat.Round(vPos.X)), Y: int(pycompat.Round(vPos.Y))}
			state.OnMinionDeath(dropID, beh.Point, pos, beh.Summoned, tickMS)
			ar.EmitPacket(arena.EncodeSpawnObject(
				ar.SceneID,
				uint32(dropID),
				WorldBossDropTemplate,
				int16(pos.X),
				int16(pos.Y),
				1,
				0,
				1,
				0,
			))
		}
	})

	a.SetTickHook(func(ar *arena.Arena, tickMS int64) {
		if state.Finished {
			return
		}
		if state.Energy > 0 && state.EnergyEndAt.Active && state.EnergyEndAt.Due(tickMS) && !state.BeamActive {
			wbClearPlayerEnergy(ar, state, player, 0, tickMS)
		}
		prevDrops := append([]WorldBossDropItem(nil), state.Drops...)
		pPos := player.PositionAt(tickMS)
		pInt := geometry.IntPoint{X: int(pycompat.Round(pPos.X)), Y: int(pycompat.Round(pPos.Y))}
		prevEnergy := state.Energy
		collected := state.TickDropsWithStasis(pInt, player.Alive, player.InStasis(tickMS), tickMS)
		if collected > 0 {
			for tmpl := 483; tmpl < 490; tmpl++ {
				player.RemoveBuffByTemplate(ar, tmpl, tickMS)
			}
			player.ApplyBuff(ar, arena.BuffSpec{
				TemplateID:  482 + state.Energy,
				DurationMS:  WorldBossEnergyDuration,
				HasDuration: true,
				SourceID:    player.ID,
			}, tickMS)
			if state.Energy == WorldBossEnergyMax && prevEnergy < WorldBossEnergyMax {
				ar.EmitPacket(arena.EncodeCooldownChg(WorldBossBeamSkillID, 1, 1, 0, 0))
			}
		}
		if len(prevDrops) != len(state.Drops) {
			kept := make(map[int]bool, len(state.Drops))
			for _, d := range state.Drops {
				kept[d.ID] = true
			}
			for _, d := range prevDrops {
				if !kept[d.ID] {
					ar.QueueSceneUpdate().Removed = append(ar.QueueSceneUpdate().Removed, uint32(d.ID))
				}
			}
		}
		for _, sp := range state.TickSpawns(tickMS) {
			SpawnWorldBossNpc(ar, state, mapData, sp.Point, sp.Summoned, roundHPThousandths, tickMS)
		}
		if state.End.Active && state.End.Due(tickMS) {
			FinishWorldBossArena(ar, state, player, tickMS)
		}
	})
}

// FinishWorldBossArena freezes the World Boss arena and emits S1707 exit packet.
func FinishWorldBossArena(a *arena.Arena, state *WorldBossArenaState, player *arena.TankActor, nowMS int64) {
	if a == nil || state == nil || state.Finished {
		return
	}
	if player != nil {
		wbClearPlayerEnergy(a, state, player, 0, nowMS)
	}
	state.Finished = true
	for _, actor := range a.ActorsInOrder() {
		pos := actor.PositionAt(nowMS)
		actor.Position = geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
		actor.Motion = nil
	}
	var acctID uint32
	if player != nil {
		acctID = uint32(player.ID)
	}
	msgID, body := WorldBossFinishPacket(a.SceneID, acctID)
	a.EmitPacket(arena.Packet{MsgID: msgID, Payload: body})
}

func wbClearPlayerEnergy(a *arena.Arena, state *WorldBossArenaState, player *arena.TankActor, visualID uint32, nowMS int64) {
	replaced := state.Energy >= WorldBossEnergyMax
	state.ClearEnergy()
	if visualID != 0 {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, visualID)
	}
	if player == nil {
		return
	}
	for tmpl := 483; tmpl <= 490; tmpl++ {
		player.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	player.RemoveBuffByTemplate(a, WorldBossBeamBuffID, nowMS)
	if replaced {
		pkt := player.CooldownPacket(a, 1, nowMS)
		a.EmitPacket(arena.EncodeCooldownChg(
			0, 1, 0, 0, 0,
		))
		a.EmitPacket(pkt)
	}
}

func wbIsTargetableEnemy(a *arena.Arena, self, other *arena.TankActor, nowMS int64) bool {
	if other == nil || !other.Alive || other.Camp == self.Camp || !other.InRoom {
		return false
	}
	return !other.IsUntargetable(a, nowMS)
}

func wbFindNearestTarget(a *arena.Arena, self *arena.TankActor, maxRange float64, nowMS int64) *arena.TankActor {
	pos := self.PositionAt(nowMS)
	var best *arena.TankActor
	bestDist := math.Inf(1)
	for _, other := range a.ActorsInOrder() {
		if !wbIsTargetableEnemy(a, self, other, nowMS) {
			continue
		}
		oPos := other.PositionAt(nowMS)
		d := math.Hypot(oPos.X-pos.X, oPos.Y-pos.Y)
		if d <= maxRange && (d < bestDist || (d == bestDist && (best == nil || other.ID < best.ID))) {
			best = other
			bestDist = d
		}
	}
	return best
}

func wbTargetsInRange(a *arena.Arena, self *arena.TankActor, center geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, other := range a.ActorsInOrder() {
		if !wbIsTargetableEnemy(a, self, other, nowMS) {
			continue
		}
		oPos := other.PositionAt(nowMS)
		if math.Hypot(oPos.X-center.X, oPos.Y-center.Y) <= radius {
			out = append(out, other)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func wbStopMotion(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.Motion == nil {
		return
	}
	pos := self.PositionAt(nowMS)
	intPos := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
	self.Position = intPos
	self.Motion = nil
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(intPos.X), int16(intPos.Y)))
}

func wbWalkToward(a *arena.Arena, self *arena.TankActor, goal geometry.IntPoint, nowMS int64) {
	pos := self.PositionAt(nowMS)
	dx := float64(goal.X) - pos.X
	dy := float64(goal.Y) - pos.Y
	dist := math.Hypot(dx, dy)
	if dist < 4 {
		wbStopMotion(a, self, nowMS)
		return
	}
	speed := 150.0
	durMS := int64(pycompat.Round(dist * 1000.0 / speed))
	if durMS <= 0 {
		durMS = 1
	}
	var beginDl, endDl arena.Deadline
	beginDl.Set(nowMS)
	endDl.Set(nowMS + durMS)
	self.Motion = &arena.MotionState{
		Start: pos,
		Dest:  geometry.Point{X: float64(goal.X), Y: float64(goal.Y)},
		Begin: beginDl,
		End:   endDl,
		Speed: speed,
		Kind:  1,
	}
}

func fractionOfDecimal(ctx *pycompat.DecimalContext, base *apd.Decimal, frac string) *apd.Decimal {
	if base == nil {
		return pycompat.DecimalFromInt(0)
	}
	var out apd.Decimal
	_ = ctx.Mul(&out, base, pycompat.MustDecimal(frac))
	return &out
}

func decimalFromThousandths(thou int64) *apd.Decimal {
	var out apd.Decimal
	_ = pycompat.NewDecimalContext().Quo(&out, pycompat.DecimalFromInt(thou), pycompat.DecimalFromInt(1000))
	return &out
}
