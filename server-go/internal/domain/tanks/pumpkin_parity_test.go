package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

type pumpkinWaterWallStub struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (w *pumpkinWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return w.rects
}

func setupPumpkinArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pumpkin-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1052, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPump, err := cat.TankStats(10000052, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000052): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pumpkin", TankID: 10000052, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPump, Loadout: loadout, Behavior: tanks.NewBehavior(10000052, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func pumpkinAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		next := fc.Now().UnixMilli() + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Advance(time.Duration(next-fc.Now().UnixMilli()) * time.Millisecond)
		all = append(all, ar.Step(next)...)
	}
	return all
}

func pumpkinCollectCooldowns(pkts []arena.Packet) []arena.CooldownEvent {
	var out []arena.CooldownEvent
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil {
				out = append(out, ev)
			}
		}
	}
	return out
}

func TestPumpkinParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, pump, _ := setupPumpkinArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := pump.Behavior.(*tanks.PumpkinBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected Space cast (start == dest) must not trigger cooldown.
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(pump.Position.X), DY: int16(pump.Position.Y),
	}), now)
	if pump.CooldownEnd(2) != 0 {
		t.Fatalf("expected rejected Space cast not to set cooldown, got %d", pump.CooldownEnd(2))
	}

	// Cast E (slot 1): consumes 1 charge, 8000ms regen with 20% crystal CDR -> 6400ms.
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1, ok := pump.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 1 {
		t.Fatalf("expected slot 1 Charges.Available == 1, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (6400), got %d", cs1.NextCharge.AtMS-now)
	}

	// ShiftAll pause/resume shifts E charge deadline cleanly without losing charge timing.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	now += 5000
	if cs1.NextCharge.AtMS != now+6400 {
		t.Fatalf("expected ShiftAll to shift NextCharge to %d, got %d", now+6400, cs1.NextCharge.AtMS)
	}

	// Step past shifted E recharge (at +6400): Update must emit S1572 for slot 1 even though Step sets ActiveCaster.
	fc.Advance(6400 * time.Millisecond)
	stepPkts := ar.Step(now + 6400)
	now += 6400
	cds := pumpkinCollectCooldowns(stepPkts)
	foundRegen := false
	for _, ev := range cds {
		if ev.Slot == 1 && ev.SkillID == 327201 && ev.Count == 2 && ev.NextChargeMS == 0 {
			foundRegen = true
		}
	}
	if !foundRegen {
		t.Fatalf("expected S1572 slot=1 count=2 when E charge regenerated in Update, got %+v", cds)
	}

	// Cast Space (slot 2): IsReady() during 500ms windup, 30000ms with 20% CDR -> 24000ms.
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	if pump.CooldownEnd(2)-now != 24000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (24000), got %d", pump.CooldownEnd(2)-now)
	}
	if pkt := beh.CooldownPacket(ar, pump, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestPumpkinPassiveTargetRules(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	cat := loadCatalogForTanks(t)
	sPump, err := cat.TankStats(10000052, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000052): %v", err)
	}
	// Second allied Pumpkin with higher ID: only min-ID alive Pumpkin spawns passive ghost.
	pump2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Pumpkin2", TankID: 10000052, TankLevel: 5,
		Camp: 1, Human: false, Position: geometry.IntPoint{X: 420, Y: 612},
		Stats: sPump, Behavior: tanks.NewBehavior(10000052, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(pump2, now)
	zero := pycompat.DecimalFromInt(0)

	countGhosts := func() int {
		n := 0
		for _, act := range ar.ActorsInOrder() {
			if _, isGhost := act.Behavior.(*tanks.PumpkinGhostBehavior); isGhost {
				n++
			}
		}
		return n
	}

	// Summon (IsSummon = true) must NOT trigger passive.
	summon, err := ar.SpawnSummon(enemy, arena.SummonConfig{
		TankID: 10000019, Level: 1, Camp: 2, Position: geometry.IntPoint{X: 515, Y: 612},
		IsNPC: true, Behavior: &arena.BaseBehavior{}, Name: "Summon",
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	summon.CommitHP(ar, zero, pump, false, now)
	ar.Step(now)
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when IsSummon dies, got %d", got)
	}

	// Destructible map object (crate/sandbag: IsMapObject = true, IsMapTurret = false) must NOT trigger passive.
	crate := arena.NewTankActor(arena.TankActorConfig{
		ID: 9001, Name: "Crate", TankID: 10000019, TankLevel: 1, Camp: 0,
		IsNPC: true, IsMapObject: true, NPCTemplateID: 402, Position: geometry.IntPoint{X: 490, Y: 612},
		Stats: gamedata.Row{"iHp": "100"}, Behavior: arena.NewMapObjectBehavior(402, geometry.Rect{}, true),
	})
	ar.AddActor(crate, now+5)
	crate.CommitHP(ar, zero, pump, false, now+5)
	ar.Step(now + 5)
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when crate/sandbag IsMapObject dies, got %d", got)
	}

	// Enemy Turret (IsNPC = true, IsMapObject = true, IsMapTurret = true) has npc_template in Python -> must NOT trigger passive.
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: 9002, Name: "EnemyTurret", TankID: 10000019, TankLevel: 1, Camp: 2,
		IsNPC: true, IsMapObject: true, IsMapTurret: true, NPCTemplateID: 102, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: gamedata.Row{"iHp": "100"}, Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(turret, now+10)
	turret.CommitHP(ar, zero, pump, false, now+10)
	ar.Step(now + 10)
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when enemy turret (npc_template) dies, got %d", got)
	}

	// Enemy PvE/Robo NPC (IsNPC = true, IsMapObject = false) must NOT trigger passive.
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 9003, Name: "RoboNPC", TankID: 10000019, TankLevel: 1, Camp: 2,
		IsNPC: true, NPCTemplateID: 201, Position: geometry.IntPoint{X: 510, Y: 612},
		Stats: gamedata.Row{"iHp": "100"}, Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(npc, now+15)
	npc.CommitHP(ar, zero, pump, false, now+15)
	ar.Step(now + 15)
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when IsNPC dies, got %d", got)
	}

	// Enemy Tank MUST trigger passive (exactly 1 ghost from min-ID allied Pumpkin).
	enemy.CommitHP(ar, zero, pump, false, now+20)
	ar.Step(now + 20)
	if got := countGhosts(); got != 1 {
		t.Fatalf("expected 1 PumpkinGhost total after enemy tank death (only min-ID allied Pumpkin), got %d", got)
	}
	for _, act := range ar.ActorsInOrder() {
		if _, isGhost := act.Behavior.(*tanks.PumpkinGhostBehavior); isGhost {
			if !act.IsNPC || !act.IsSummon {
				t.Fatalf("expected PumpkinGhost to have IsNPC=true and IsSummon=true, got IsNPC=%v IsSummon=%v", act.IsNPC, act.IsSummon)
			}
			if act.OwnerID != pump.ID {
				t.Fatalf("expected ghost owner to be min-ID Pumpkin (%d), got %d", pump.ID, act.OwnerID)
			}
		}
	}
}

func TestPumpkinETrapHealDamageKnockbackStunAndExpiry(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 700, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// 1. Place E trap at (700, 612) where injured ally stands -> ally heals 1.27*iEgAtk and gains 327222 damage immunity.
	ally.HP = pycompat.DecimalFromInt(100)
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	pkts := pumpkinAdvanceTo(ar, fc, now+650)
	now += 650
	if ally.HP.Cmp(pycompat.DecimalFromInt(100)) <= 0 {
		t.Fatalf("expected injured ally on E trap to heal, HP remained %s", ally.HP.String())
	}
	if !ally.HasBuff(327222, now) {
		t.Fatalf("expected ally on E trap to gain 327222 immunity buff")
	}
	// Verify immunity buff 327222 blocks incoming damage.
	allyHP := ally.HP.Text('f')
	enemy.Damage(ar, ally, pycompat.DecimalFromInt(500), arena.DamageOptions{School: "energy"}, now)
	if ally.HP.Text('f') != allyHP {
		t.Fatalf("expected 327222 to block damage, HP changed from %s to %s", allyHP, ally.HP.Text('f'))
	}
	_ = pkts

	// 2. Place E trap near enemy + third enemy to test enemy damage, knockback, and collision stun (327231 + 327232).
	fc.Advance(4000 * time.Millisecond)
	now += 4000
	ar.Step(now)
	enemy2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(enemy2, now)
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemyHPBefore := enemy.HP.Text('f')
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now)
	pumpkinAdvanceTo(ar, fc, now+800)
	now += 800
	if enemy.HP.Text('f') == enemyHPBefore {
		t.Fatalf("expected enemy stepping on E trap to take 2.15*iEgAtk damage")
	}
	if !enemy.HasBuff(327231, now) {
		t.Fatalf("expected pushed enemy colliding with enemy2 to gain 327231 stun")
	}
	if !enemy2.HasBuff(327232, now) {
		t.Fatalf("expected collided enemy2 to gain 327232 stun")
	}

	// 3. Test 45s trap expiration with ShiftAll when nobody triggers it.
	fc.Advance(4000 * time.Millisecond)
	now += 4000
	ar.Step(now)
	enemy.Position = geometry.IntPoint{X: 1200, Y: 612}
	enemy2.Position = geometry.IntPoint{X: 1250, Y: 612}
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 300, DY: 612,
	}), now)
	deployPkts := pumpkinAdvanceTo(ar, fc, now+600)
	now += 600
	var trapID uint32
	for _, p := range deployPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if so, err := arena.DecodeSpawnObject(p.Payload); err == nil && so.TemplateID == 327201 {
				trapID = so.ObjectID
			}
		}
	}
	if trapID == 0 {
		t.Fatalf("expected 327201 trap object to spawn")
	}
	// Pause 5000ms and ShiftAll(5000): trap must NOT expire before shifted 45000ms.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	now += 5000
	preExp := pumpkinAdvanceTo(ar, fc, now+44950)
	now += 44950
	for _, p := range preExp {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, id := range sc.ExpiredBullets {
					if id == trapID {
						t.Fatalf("trap expired prematurely before shifted 45s deadline")
					}
				}
			}
		}
	}
	expPkts := pumpkinAdvanceTo(ar, fc, now+100)
	expired := false
	for _, p := range expPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, id := range sc.ExpiredBullets {
					if id == trapID {
						expired = true
					}
				}
			}
		}
	}
	if !expired {
		t.Fatalf("expected trap %d to expire at shifted 45s deadline", trapID)
	}
}

func TestPumpkinSpaceWindupInterruptPortalAndGhosts(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	beh := pump.Behavior.(*tanks.PumpkinBehavior)
	now := fc.Now().UnixMilli()

	// 1. Cast Space -> windup locks speed to 0 and OnControl(stun 327302) interrupts and emits S1583.
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() || pump.Speed(ar, now) != 0 {
		t.Fatalf("expected IsReady=true and Speed=0 during Space windup")
	}
	if !pump.Blocked(ar, "attack", now) {
		t.Fatalf("expected Blocked=true during Space windup")
	}
	// Apply harmful stun/silence (327302 from enemy) -> OnControl/Interrupt cancels windup and emits S1583.
	pump.ApplyBuff(ar, arena.BuffSpec{TemplateID: 327302, SourceID: enemy.ID}, now+100)
	// Cleanse stun and verify ready was cleared and S1583 was emitted.
	if beh.IsReady() {
		t.Fatalf("expected Space windup to be interrupted by stun")
	}
	intPkts := ar.FlushPackets()
	hasS1583 := false
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			if ev, err := arena.DecodeInterrupt(p.Payload); err == nil && ev.SkillID == 327301 {
				hasS1583 = true
			}
		}
	}
	if !hasS1583 {
		t.Fatalf("expected S1583 interrupt packet for 327301")
	}

	// 2. Advance past Space CD (30000ms), cast Space toward enemy at x=800, let it explode + spawn portal + 6 ghosts.
	now += 100
	pump.Cleanse(ar, now)
	fc.Advance(30000 * time.Millisecond)
	now += 30000
	ar.Step(now)
	enemy.Position = geometry.IntPoint{X: 800, Y: 612}
	enemyHPBefore := enemy.HP.Text('f')

	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 800, DY: 612,
	}), now)
	// Advance 500ms windup + flight until hit.
	pkts := pumpkinAdvanceTo(ar, fc, now+3000)
	now += 3000
	if enemy.HP.Text('f') == enemyHPBefore {
		t.Fatalf("expected Space portal orb explosion to damage enemy at x=800")
	}
	if !enemy.HasBuff(327302, now) {
		t.Fatalf("expected Space portal orb explosion to apply 327302 stun to enemy")
	}
	var portalID uint32
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if so, err := arena.DecodeSpawnObject(p.Payload); err == nil && so.TemplateID == 327303 {
				portalID = so.ObjectID
			}
		}
	}
	if portalID == 0 {
		t.Fatalf("expected 327303 portal object to spawn on explosion")
	}

	// ShiftAll during portal lifetime and advance 6000ms -> 6 ghosts spawned and portal removed as ExpiredBullets.
	fc.Advance(2000 * time.Millisecond)
	ar.ShiftAll(2000)
	now += 2000
	portalPkts := pumpkinAdvanceTo(ar, fc, now+7000)
	ghostCount := 0
	for _, act := range ar.ActorsInOrder() {
		if _, ok := act.Behavior.(*tanks.PumpkinGhostBehavior); ok {
			ghostCount++
		}
	}
	if ghostCount < 6 {
		t.Fatalf("expected 6 portal ghosts to spawn, got %d", ghostCount)
	}
	portalExpired := false
	for _, p := range portalPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, id := range sc.ExpiredBullets {
					if id == portalID {
						portalExpired = true
					}
				}
			}
		}
	}
	if !portalExpired {
		t.Fatalf("expected portal object %d to be removed as ExpiredBullets after 6 spawns", portalID)
	}
}

func TestPumpkinRVolleyHealWaterBlockCDAndDeathInterrupt(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	now := fc.Now().UnixMilli()

	// Injure Pumpkin so 5% missing-HP heal on 327411 hit is observable.
	pump.HP = pycompat.DecimalFromInt(500)
	enemy.MaxHP = pycompat.DecimalFromInt(100000)
	enemy.HP = pycompat.DecimalFromInt(100000)

	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !pump.HasBuff(327401, now) || !pump.HasBuff(327402, now) {
		t.Fatalf("expected buffs 327401 and 327402 during R volley")
	}
	if !pump.SkillSealed(ar, 10, now) {
		t.Fatalf("expected slot 10 silenced by 327402 during R volley")
	}

	// Step through 10 shots (10 * 500 = 5000ms) + projectile flight time (200ms).
	pkts := pumpkinAdvanceTo(ar, fc, now+5200)
	now += 5200
	if pump.HP.Cmp(pycompat.DecimalFromInt(500)) <= 0 {
		t.Fatalf("expected R volley hits to heal Pumpkin 5%% missing HP, got %s", pump.HP.String())
	}
	if pump.HasBuff(327401, now) || pump.HasBuff(327402, now) {
		t.Fatalf("expected buffs 327401 and 327402 removed after volley ends")
	}
	// Post-volley cooldown should be 10000ms from dueMS (initial+5000 -> initial+15000).
	if pump.CooldownEnd(10) != (now-5200)+5000+10000 {
		t.Fatalf("expected post-volley R cooldown at %d, got %d", (now-5200)+5000+10000, pump.CooldownEnd(10))
	}
	cds := pumpkinCollectCooldowns(pkts)
	foundPostCD := false
	for _, ev := range cds {
		if ev.Slot == 10 && ev.SkillID == 327401 && ev.EndMS == uint64((now-5200)+5000+10000) {
			foundPostCD = true
		}
	}
	if !foundPostCD {
		t.Fatalf("expected S1572 post-volley R cooldown emission, got %+v", cds)
	}

	// Test water wall blocking 327411 projectile.
	fc.Advance(15000 * time.Millisecond)
	now += 15000
	ar.Step(now)
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 99, Name: "Water", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true,
		Position: geometry.IntPoint{X: 480, Y: 612},
		Stats:    gamedata.Row{"iHp": "1000"},
		Behavior: &pumpkinWaterWallStub{rects: []geometry.Rect{{Left: 470, Top: 560, Right: 500, Bottom: 660}}},
	})
	ar.AddActor(wallActor, now)
	enemyBeforeWater := enemy.HP.Text('f')
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	pumpkinAdvanceTo(ar, fc, now+800)
	now += 800
	if enemy.HP.Text('f') != enemyBeforeWater {
		t.Fatalf("expected water wall to block 327411 homing ghosts")
	}

	// Test lethal death during R volley resets R cooldown to now + 10000 and emits S1572.
	pump.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now)
	deathPkts := ar.FlushPackets()
	if pump.CooldownEnd(10) != now+10000 {
		t.Fatalf("expected lethal interrupt during R volley to set R CD to %d, got %d", now+10000, pump.CooldownEnd(10))
	}
	foundDeathCD := false
	for _, ev := range pumpkinCollectCooldowns(deathPkts) {
		if ev.Slot == 10 && ev.SkillID == 327401 && ev.EndMS == uint64(now+10000) {
			foundDeathCD = true
		}
	}
	if !foundDeathCD {
		t.Fatalf("expected S1572 for R slot 10 on lethal interrupt during volley")
	}
}

func TestPumpkinGhostObservableAITauntAndDecayExplosion(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	cat := loadCatalogForTanks(t)
	sWolf, err := cat.TankStats(10000040, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000040): %v", err)
	}
	wolf := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sWolf, Behavior: tanks.NewBehavior(10000040, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(wolf, now)

	// Kill enemy to spawn PumpkinGhost at (520, 612).
	enemy.CommitHP(ar, pycompat.DecimalFromInt(0), pump, false, now)
	ar.Step(now)
	var ghost *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if _, ok := act.Behavior.(*tanks.PumpkinGhostBehavior); ok {
			ghost = act
			break
		}
	}
	if ghost == nil {
		t.Fatalf("expected PumpkinGhost to spawn on enemy death")
	}
	ghostBeh := ghost.Behavior.(*tanks.PumpkinGhostBehavior)
	if mp, ok := ghost.Behavior.(interface{ TauntMobile() bool }); !ok || !mp.TauntMobile() {
		t.Fatalf("expected PumpkinGhostBehavior.TauntMobile() == true")
	}

	// Kill owner Pumpkin too -> Ghost must STILL see Wolf via observable() and attack Wolf!
	pump.CommitHP(ar, pycompat.DecimalFromInt(0), wolf, false, now+10)
	ar.Step(now + 10)
	wolfHPBefore := wolf.HP.Text('f')
	pumpkinAdvanceTo(ar, fc, now+800)
	now += 800
	if wolf.HP.Text('f') == wolfHPBefore || !wolf.HasBuff(327113, now) {
		t.Fatalf("expected Ghost to observe and hit Wolf even with owner dead (hp %s->%s, has327113=%v)", wolfHPBefore, wolf.HP.Text('f'), wolf.HasBuff(327113, now))
	}
	_ = ghostBeh

	// Wolf casts Space taunt (slot 2) at Ghost -> pulls Ghost and triggers TauntAttack.
	ghost.Motion = nil
	ghost.Position = geometry.IntPoint{X: 620, Y: 612}
	wolf.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.HandleInput(wolf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 540, DY: 612,
	}), now)
	pumpkinAdvanceTo(ar, fc, now+800)
	now += 800
	if ghost.Position.X >= 620 {
		t.Fatalf("expected taunted Ghost (TauntMobile) to be pulled toward Wolf, X=%d", ghost.Position.X)
	}

	// Verify 12.5%/s decay and 1.5*iEgAtk death explosion (327121) within 168px.
	ghost.Position = geometry.IntPoint{X: 540, Y: 612}
	wolf.Position = geometry.IntPoint{X: 600, Y: 612}
	wolfBeforeBoom := wolf.HP.Text('f')
	pkts := pumpkinAdvanceTo(ar, fc, now+8500)
	if wolf.HP.Text('f') == wolfBeforeBoom {
		t.Fatalf("expected decaying Ghost death explosion to damage Wolf within 168px")
	}
	has327121 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, sk := range sc.Skills {
					if sk.SkillID == 327121 && sk.Owner == uint32(ghost.ID) {
						has327121 = true
					}
				}
			}
		}
	}
	if !has327121 {
		t.Fatalf("expected SkillEvent 327121 on Ghost death explosion")
	}
}
