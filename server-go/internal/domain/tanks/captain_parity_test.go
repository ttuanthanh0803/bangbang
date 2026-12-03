package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func captainAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupCaptainArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "captain-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1031, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sCap, err := cat.TankStats(10000031, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000031): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Captain", TankID: 10000031, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCap, Loadout: loadout, Behavior: tanks.NewBehavior(10000031, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 480, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	return ar, fc, p1, p2, p3
}

func TestCaptainSlot0RejectEBoomerangCDRAndShiftAll(t *testing.T) {
	ar, fc, p1, p2, p3 := setupCaptainArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	ar.Step(now)
	if !p1.HasBuff(323101, now) || !p3.HasBuff(323102, now) {
		t.Fatalf("expected spawn buff 323101 and command aura 323102 on ally")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// Cast E (slot 1): slot 1 inter-cast CD=4000ms (exempt from Crystal CDR for charge slot), charge regen=6400ms (20% CDR).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+20)
	cd := p1.CooldownPacket(ar, 1, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 1 || dec.EndMS != uint64(now+20+4000) || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected E cooldown after cast: err=%v dec=%+v (pkts=%d)", err, dec, len(pkts))
	}

	// Outbound + Return boomerang hits p2 and reduces eNextCharge by 1200ms on return hit.
	p2HPBefore := p2.HP.String()
	captainAdvanceTo(ar, fc, now+2000)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected Captain E boomerang to damage p2")
	}

	// ShiftAll (+10000ms) shifts eNextCharge cleanly.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	captainAdvanceTo(ar, fc, fc.Now().UnixMilli()+7000)
	cdAfter := p1.CooldownPacket(ar, 1, fc.Now().UnixMilli())
	decAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if decAfter.Count != 2 {
		t.Fatalf("expected E charges restored to 2 after ShiftAll + regen, got %+v", decAfter)
	}
}

func TestCaptainSpaceCourageAndR(t *testing.T) {
	ar, fc, p1, _, p3 := setupCaptainArena(t, nil)
	now := fc.Now().UnixMilli()

	// R (slot 10) on ally p3 applies 323401/323402 for 1250ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 10, DX: 480, DY: 612,
	}), now+10)
	if !p1.HasBuff(323401, now+10) || !p3.HasBuff(323401, now+10) {
		t.Fatalf("expected R buffs 323401 on Captain and ally")
	}

	// Space (slot 2) ready 500ms -> shield 323301 on allies within 360px.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	captainAdvanceTo(ar, fc, now+520)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(323301, now+520) || !p3.HasBuff(323301, now+520) {
		t.Fatalf("expected Space shield 323301 on allies after 500ms")
	}
}

type captainTestWaterWall struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (w *captainTestWaterWall) WaterWallRects(_ int64) []geometry.Rect {
	return []geometry.Rect{w.rect}
}

func TestCaptainAuraInspireRefreshAndAllyFiltering(t *testing.T) {
	ar, fc, p1, _, p3 := setupCaptainArena(t, nil)
	cat := loadCatalogForTanks(t)
	sGun, _ := cat.TankStats(10000019, 5, 0)

	// Allied Robo NPC (IsNPC=true, IsMapObject=false) MUST receive Command Aura & Inspire.
	roboAlly := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "AlliedRobo", TankID: 10000019, TankLevel: 5,
		Camp: 1, IsNPC: true, IsRobo: true,
		Position: geometry.IntPoint{X: 460, Y: 612},
		Stats:    sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Allied MapObject & Totem MUST NOT receive Command Aura or Inspire.
	mapObjAlly := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, Name: "MapObj", TankID: 10000019, TankLevel: 5,
		Camp: 1, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 460, Y: 612},
		Stats:    sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	totemStats := sGun.Clone()
	totemStats["totem"] = "1"
	totemAlly := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, Name: "Totem", TankID: 10000019, TankLevel: 5,
		Camp: 1, IsNPC: true,
		Position: geometry.IntPoint{X: 460, Y: 612},
		Stats:    totemStats, Behavior: tanks.NewBehavior(10000019, cat),
	})

	now := fc.Now().UnixMilli()
	ar.AddActor(roboAlly, now)
	ar.AddActor(mapObjAlly, now)
	ar.AddActor(totemAlly, now)

	ar.Step(now)
	if !roboAlly.HasBuff(323102, now) {
		t.Fatalf("expected allied Robo NPC to receive Command Aura 323102")
	}
	if mapObjAlly.HasBuff(323102, now) || totemAlly.HasBuff(323102, now) {
		t.Fatalf("expected map_object and totem allies to be excluded from Command Aura")
	}

	bAuraBefore, ok := p3.BuffByTemplate(323102, now)
	if !ok {
		t.Fatalf("expected 323102 on p3")
	}
	// Advance 1000ms for command_aura tick -> must reuse InstID and emit S1581 (no S1559).
	pkts := captainAdvanceTo(ar, fc, now+1000)
	bAuraAfter, ok := p3.BuffByTemplate(323102, now+1000)
	if !ok || bAuraAfter.InstID != bAuraBefore.InstID {
		t.Fatalf("expected command_aura refresh to reuse InstID (%d -> %v)", bAuraBefore.InstID, bAuraAfter)
	}
	hasUpdate, hasRemove323102 := false, false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleBuffUpdate {
			if dec, err := arena.DecodeBuffUpdate(p.Payload); err == nil && dec.InstID == bAuraBefore.InstID {
				hasUpdate = true
			}
		}
		if p.MsgID == protocol.MsgSBattleBuffRemove {
			if dec, err := arena.DecodeBuffRemove(p.Payload); err == nil && dec.InstID == bAuraBefore.InstID {
				hasRemove323102 = true
			}
		}
	}
	if !hasUpdate || hasRemove323102 {
		t.Fatalf("expected S1581 buff update without S1559 remove on command_aura refresh (update=%v remove=%v)", hasUpdate, hasRemove323102)
	}

	// Inspire on R cast (slot 10) then E cast (slot 1) must refresh 323121 InstID.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 10, DX: 480, DY: 612,
	}), now+1020)
	inspBefore, ok := p3.BuffByTemplate(323121, now+1020)
	if !ok {
		t.Fatalf("expected inspire 323121 on p3")
	}
	if mapObjAlly.HasBuff(323121, now+1020) || totemAlly.HasBuff(323121, now+1020) {
		t.Fatalf("expected map_object and totem allies excluded from Inspire")
	}
	if !roboAlly.HasBuff(323121, now+1020) {
		t.Fatalf("expected allied Robo NPC to receive Inspire")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+1040)
	inspAfter, ok := p3.BuffByTemplate(323121, now+1040)
	if !ok || inspAfter.InstID != inspBefore.InstID {
		t.Fatalf("expected inspire refresh to reuse InstID (%d -> %v)", inspBefore.InstID, inspAfter)
	}
}

func TestCaptainBoomerangGenDedupWaterWallAndAquamanReturnAbsorb(t *testing.T) {
	// 1. Enemy dies and respawns mid-flight -> returning boomerang hits respawned generation.
	ar, fc, p1, p2, _ := setupCaptainArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.Step(now)

	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	p2.Spawn = geometry.IntPoint{X: 700, Y: 612}
	p2.IsNPC = true
	p2.RespawnDelayMS = 100
	p2.HP = pycompat.DecimalFromInt(1)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 924, DY: 612,
	}), now+20)

	// Outbound kills p2 (~447ms) -> p2 respawns at ~547ms with Generation=1 before return boomerang starts at ~820ms.
	captainAdvanceTo(ar, fc, now+700)
	if p2.Generation < 1 || !p2.Alive {
		t.Fatalf("expected p2 to have respawned with Generation>=1, got gen=%d alive=%v", p2.Generation, p2.Alive)
	}
	hpAfterRespawn := p2.HP.String()
	captainAdvanceTo(ar, fc, now+1500)
	if p2.HP.String() == hpAfterRespawn {
		t.Fatalf("expected returning boomerang to hit respawned p2 generation (hp stayed %s)", hpAfterRespawn)
	}

	// 2. Water wall expires outbound 323201 and prevents spawning return 323211.
	ar2, fc2, cap2, enemy2, _ := setupCaptainArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	enemy2.Position = geometry.IntPoint{X: 800, Y: 612}
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 99, Name: "Water", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 600, Y: 612},
		Stats:    enemy2.Stats,
		Behavior: &captainTestWaterWall{rect: geometry.Rect{Left: 580, Top: 560, Right: 640, Bottom: 660}},
	})
	wallActor.UntargetableFlag = true
	ar2.AddActor(wallActor, now2)
	ar2.Step(now2)

	ar2.HandleInput(cap2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 924, DY: 612,
	}), now2+20)
	pkts2 := captainAdvanceTo(ar2, fc2, now2+1600)
	spawnedReturn := false
	expiredOutbound := false
	for _, p := range pkts2 {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				continue
			}
			for _, f := range sc.Fires {
				if f.SkillTemplate == 323211 {
					spawnedReturn = true
				}
			}
			if len(sc.ExpiredBullets) > 0 {
				expiredOutbound = true
			}
		}
	}
	if spawnedReturn || !expiredOutbound || enemy2.HP.String() != enemy2.MaxHP.String() {
		t.Fatalf("expected water wall to expire outbound 323201 without spawning 323211 or hitting enemy behind wall (spawnedReturn=%v expired=%v enemyHP=%s/%s)",
			spawnedReturn, expiredOutbound, enemy2.HP.String(), enemy2.MaxHP.String())
	}

	// 3. Aquaman Q dash (96px absorb) intercepts Captain's returning 323211 (requires Kind="bullet" and pre-loop CheckAbsorbed).
	cat := loadCatalogForTanks(t)
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fc3 := clock.NewFake(time.UnixMilli(1_000_000))
	ar3, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "captain-aqua", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc3,
	})
	sCap, _ := cat.TankStats(10000031, 5, 0)
	sAq, _ := cat.TankStats(10000110, 5, 0)
	cap3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Captain", TankID: 10000031, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCap, Behavior: tanks.NewBehavior(10000031, cat),
	})
	aq3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 525}, // 87px off center line -> within 96px absorb, outside 72px contact!
		Stats: sAq, Behavior: tanks.NewBehavior(10000110, cat),
	})
	now3 := fc3.Now().UnixMilli()
	ar3.AddActor(cap3, now3)
	ar3.AddActor(aq3, now3)
	ar3.Step(now3)

	// Throw E along y=612 -> passes aq3 at y=525 (>72px).
	ar3.HandleInput(cap3.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 924, DY: 612,
	}), now3+20)
	captainAdvanceTo(ar3, fc3, now3+840) // 323211 returning shield now active

	// Trigger Aquaman Q dash stationary-ish at (600, 525) -> (600, 526) to activate dash absorb shield.
	ar3.HandleInput(aq3.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 600, DY: 530,
	}), now3+860)
	pkts3 := captainAdvanceTo(ar3, fc3, now3+1500)
	aqAbsorbed := false
	for _, p := range pkts3 {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(sc.ExpiredBullets) > 0 {
				aqAbsorbed = true
			}
		}
	}
	if !aqAbsorbed || aq3.HP.String() != aq3.MaxHP.String() {
		t.Fatalf("expected Aquaman Q dash to absorb returning 323211 without taking damage (absorbed=%v hp=%s/%s)", aqAbsorbed, aq3.HP.String(), aq3.MaxHP.String())
	}
}

func TestCaptainSpaceInterruptDecayDeathRespawnGuildAndBorrowed(t *testing.T) {
	ar, fc, p1, p2, p3 := setupCaptainArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.Step(now)

	// 1. Space windup interrupted by stun -> clears IsReady(), sets 10000ms CD, emits S1583, no shield at +500ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 323202, SourceID: p2.ID}, now+100)
	pkts := ar.FlushPackets()
	gotInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			if dec, err := arena.DecodeInterrupt(p.Payload); err == nil && dec.SkillID == 323301 {
				gotInterrupt = true
			}
		}
	}
	if !gotInterrupt || p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+100+10000 {
		t.Fatalf("expected Space interrupt at +100ms (gotInterrupt=%v cd2=%d)", gotInterrupt, p1.CooldownEnd(2))
	}
	captainAdvanceTo(ar, fc, now+600)
	if p1.HasBuff(323301, now+600) || p3.HasBuff(323301, now+600) {
		t.Fatalf("interrupted Space must not grant shield at +500ms")
	}

	// 2. Full Space decay + cleanup when expired.
	tStart := now + 10200
	captainAdvanceTo(ar, fc, tStart)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), tStart)
	captainAdvanceTo(ar, fc, tStart+500)
	shInit := p1.ActiveShieldCeil(tStart + 500)
	if shInit <= 0 || !p1.HasBuff(323302, tStart+500) || !p1.HasBuff(323303, tStart+500) {
		t.Fatalf("expected active 323301 shield and dependent buffs at +500ms")
	}
	captainAdvanceTo(ar, fc, tStart+1000)
	shDecayed := p1.ActiveShieldCeil(tStart + 1000)
	if shDecayed >= shInit || shDecayed <= 0 {
		t.Fatalf("expected shield to decay after 500ms (%d -> %d)", shInit, shDecayed)
	}
	captainAdvanceTo(ar, fc, tStart+5500)
	if p1.ActiveShieldCeil(tStart+5500) != 0 || p1.HasBuff(323302, tStart+5500) || p1.HasBuff(323303, tStart+5500) {
		t.Fatalf("expected expired Courage shield and dependent buffs to clear at +5500ms")
	}

	// 3. Guild 3300 ENextChargeReducer reduces eNextCharge by 10000ms.
	tE := tStart + 5600
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), tE)
	red, ok := p1.Behavior.(arena.ENextChargeReducer)
	if !ok {
		t.Fatalf("expected CaptainBehavior to implement arena.ENextChargeReducer")
	}
	red.ReduceENextCharge(ar, p1, 10_000, tE+100)
	p1.Update(ar, tE+100)
	decE, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, tE+100).Payload)
	if decE.Count != 2 {
		t.Fatalf("expected ReduceENextCharge(10000) + Update to refill E to 2 charges, got %+v", decE)
	}

	// 4. Death & Respawn restarts command_aura cleanly.
	p1.RespawnDelayMS = 200
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, tE+200)
	captainAdvanceTo(ar, fc, tE+450)
	if !p1.Alive || !p1.HasBuff(323101, tE+450) || !p3.HasBuff(323102, tE+450) {
		t.Fatalf("expected Captain respawn to restore 323101 and restart command_aura")
	}

	// 5. Borrowed mode (SetBorrowedMode(true)) disables _inspire and slot 1 Charges overwrite.
	cat := loadCatalogForTanks(t)
	beh := tanks.NewBehavior(10000031, cat)
	bb, ok := beh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected CaptainBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 10, Name: "Host", TankID: 10000055, TankLevel: 5, Camp: 1,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: p1.Stats, Behavior: &arena.BaseBehavior{},
	})
	host.SetCooldown(1, 330201, 0)
	ar.AddActor(host, tE+500)
	p3.RemoveBuffByTemplate(ar, 323121, tE+500)
	ar.FlushPackets()
	acted := beh.Cast(ar, host, arena.CastRequest{
		Slot:  1,
		Start: geometry.IntPoint{X: 444, Y: 612},
		Dest:  geometry.IntPoint{X: 700, Y: 612},
	}, tE+500)
	if !acted {
		t.Fatalf("expected borrowed Captain E Cast to succeed")
	}
	if p3.HasBuff(323121, tE+500) {
		t.Fatalf("borrowed Captain E must NOT trigger _inspire on allies")
	}
	if cs, okCS := host.Cooldowns.Get(1); okCS && cs.Charges != nil {
		t.Fatalf("borrowed Captain E must NOT overwrite host Cooldowns[1].Charges")
	}
}
