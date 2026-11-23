package modes_test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
)

type m5GoldenVectors struct {
	Death struct {
		Center30       [2]int `json:"center_30"`
		Center40       [2]int `json:"center_40"`
		RoundPacketHex string `json:"round_packet_hex"`
	} `json:"death"`
	Escort struct {
		Speeds [6]int `json:"speeds"`
	} `json:"escort"`
	Occupy struct {
		WireCap1_3s       [5]int32 `json:"wire_cap1_3s"`
		WireCap2Locked_2s [5]int32 `json:"wire_cap2_locked_2s"`
	} `json:"occupy"`
	Base struct {
		RespawnDelays []struct {
			ElapsedMS int64 `json:"elapsed_ms"`
			DelayMS   int64 `json:"delay_ms"`
		} `json:"respawn_delays"`
	} `json:"base"`
	PvECatalog struct {
		Maps                    []int          `json:"maps"`
		HardToNormal            map[int]int    `json:"hard_to_normal"`
		Cities                  map[int]int    `json:"cities"`
		CityRecord201Unlocked0  string         `json:"city_record_201_unlocked_0"`
		CityRecord201Cleared7   string         `json:"city_record_201_cleared_7"`
		CityRecord211Locked     string         `json:"city_record_211_locked"`
		CityRecord211Hard       string         `json:"city_record_211_hard"`
	} `json:"pve_catalog"`
	PvEScoring []struct {
		Name    string `json:"name"`
		Profile struct {
			MapID            int `json:"map_id"`
			RequestedMapID   int `json:"requested_map_id"`
			Difficulty       int `json:"difficulty"`
			HelperPower      int `json:"helper_power"`
			RecommendedPower int `json:"recommended_power"`
			TargetSeconds    int `json:"target_seconds"`
		} `json:"profile"`
		Input struct {
			Won         bool  `json:"won"`
			Damage      int64 `json:"damage"`
			DamageTotal int64 `json:"damage_total"`
			Deaths      int   `json:"deaths"`
			Elapsed     int   `json:"elapsed"`
		} `json:"input"`
		Expected struct {
			Points          int                    `json:"points"`
			EligibleSSS     bool                   `json:"eligible_sss"`
			Grades          [5]int                 `json:"grades"`
			ComponentPoints modes.PvEComponentPoints `json:"component_points"`
		} `json:"expected"`
	} `json:"pve_scoring"`
	WorldBoss struct {
		MapID          int   `json:"map_id"`
		Activity       int   `json:"activity"`
		MaxHP          int64 `json:"max_hp"`
		DurationMS     int64 `json:"duration_ms"`
		IntermissionMS int64 `json:"intermission_ms"`
	} `json:"world_boss"`
}

func loadM5Vectors(t *testing.T) m5GoldenVectors {
	t.Helper()
	path := filepath.Join("..", "..", "..", "testdata", "golden", "m5_modes_pve_vectors.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden vectors: %v", err)
	}
	var v m5GoldenVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal golden vectors: %v", err)
	}
	return v
}

func TestM5GoldenParity(t *testing.T) {
	v := loadM5Vectors(t)

	// Death mode
	c30 := modes.DeathCenter(30)
	if c30.X != v.Death.Center30[0] || c30.Y != v.Death.Center30[1] {
		t.Fatalf("DeathCenter(30) = %v, want %v", c30, v.Death.Center30)
	}
	c40 := modes.DeathCenter(40)
	if c40.X != v.Death.Center40[0] || c40.Y != v.Death.Center40[1] {
		t.Fatalf("DeathCenter(40) = %v, want %v", c40, v.Death.Center40)
	}
	ds := modes.InstallDeath(30, 3000)
	ds.RoundNumber = 2
	_, rp := modes.DeathRoundPacket(ds, 1005)
	if hex.EncodeToString(rp) != v.Death.RoundPacketHex {
		t.Fatalf("DeathRoundPacket = %x, want %s", rp, v.Death.RoundPacketHex)
	}

	// Escort mode
	if modes.EscortSpeeds != v.Escort.Speeds {
		t.Fatalf("EscortSpeeds = %v, want %v", modes.EscortSpeeds, v.Escort.Speeds)
	}

	// Occupy mode
	f1 := &modes.FlagState{Index: 0, Camp: 0, Locked: false, CaptureCamp: 1, CaptureMS: 5000}
	f1.CaptureStartedAt.Set(10000)
	w1 := modes.FlagWire(f1, 13000)
	gotW1 := [5]int32{w1.Index, w1.Camp, w1.Locked, w1.Progress, int32(w1.ScoreTime)}
	if gotW1 != v.Occupy.WireCap1_3s {
		t.Fatalf("FlagWire(f1) = %v, want %v", gotW1, v.Occupy.WireCap1_3s)
	}

	f2 := &modes.FlagState{Index: 1, Camp: 2, Locked: true, CaptureCamp: 2, CaptureMS: 5000}
	f2.CaptureStartedAt.Set(10000)
	w2 := modes.FlagWire(f2, 12000)
	gotW2 := [5]int32{w2.Index, w2.Camp, w2.Locked, w2.Progress, int32(w2.ScoreTime)}
	if gotW2 != v.Occupy.WireCap2Locked_2s {
		t.Fatalf("FlagWire(f2) = %v, want %v", gotW2, v.Occupy.WireCap2Locked_2s)
	}

	// Base mode
	for _, tc := range v.Base.RespawnDelays {
		got := modes.BaseRespawnDelayMS(3000, 3000+tc.ElapsedMS)
		if got != tc.DelayMS {
			t.Fatalf("BaseRespawnDelayMS(elapsed=%d) = %d, want %d", tc.ElapsedMS, got, tc.DelayMS)
		}
	}

	// PvE catalog & progress
	if len(modes.PvEMaps) != len(v.PvECatalog.Maps) {
		t.Fatalf("len(PvEMaps) = %d, want %d", len(modes.PvEMaps), len(v.PvECatalog.Maps))
	}
	for i, m := range v.PvECatalog.Maps {
		if modes.PvEMaps[i] != m {
			t.Fatalf("PvEMaps[%d] = %d, want %d", i, modes.PvEMaps[i], m)
		}
	}
	for hard, normal := range v.PvECatalog.HardToNormal {
		c, diff, err := modes.ResolvePvERequest(hard)
		if err != nil || c != normal || diff != 1 {
			t.Fatalf("ResolvePvERequest(%d) = (%d, %d, %v), want (%d, 1, nil)", hard, c, diff, err, normal)
		}
	}
	for m, city := range v.PvECatalog.Cities {
		if modes.PvECityIDs[m] != city {
			t.Fatalf("PvECityIDs[%d] = %d, want %d", m, modes.PvECityIDs[m], city)
		}
	}
	if got := hex.EncodeToString(modes.CityRecordBytes(0, 0, 201, true, 0, 0)); got != v.PvECatalog.CityRecord201Unlocked0 {
		t.Fatalf("CityRecord(201,0,true) = %s, want %s", got, v.PvECatalog.CityRecord201Unlocked0)
	}
	if got := hex.EncodeToString(modes.CityRecordBytes(2, 7, 201, true, 0, 0)); got != v.PvECatalog.CityRecord201Cleared7 {
		t.Fatalf("CityRecord(201,7,true) = %s, want %s", got, v.PvECatalog.CityRecord201Cleared7)
	}
	if got := hex.EncodeToString(modes.CityRecordBytes(0, 0, 211, false, 0, 0)); got != v.PvECatalog.CityRecord211Locked {
		t.Fatalf("CityRecord(211,locked) = %s, want %s", got, v.PvECatalog.CityRecord211Locked)
	}
	if got := hex.EncodeToString(modes.CityRecordBytes(1, 6, 211, true, 1, 7)); got != v.PvECatalog.CityRecord211Hard {
		t.Fatalf("CityRecord(211,hard) = %s, want %s", got, v.PvECatalog.CityRecord211Hard)
	}

	// PvE scoring
	for _, sc := range v.PvEScoring {
		res := modes.EvaluatePvEMetrics(modes.PvEScoringProfile{
			MapID:            sc.Profile.MapID,
			RequestedMapID:   sc.Profile.RequestedMapID,
			Difficulty:       sc.Profile.Difficulty,
			HelperPower:      sc.Profile.HelperPower,
			RecommendedPower: sc.Profile.RecommendedPower,
			TargetSeconds:    sc.Profile.TargetSeconds,
		}, modes.PvEMetricsInput{
			Won:            sc.Input.Won,
			Damage:         sc.Input.Damage,
			DamageTotal:    sc.Input.DamageTotal,
			Deaths:         sc.Input.Deaths,
			ElapsedSeconds: sc.Input.Elapsed,
		})
		if res.Points != sc.Expected.Points ||
			res.EligibleSSS != sc.Expected.EligibleSSS ||
			res.Grades != sc.Expected.Grades ||
			res.ComponentPoints != sc.Expected.ComponentPoints {
			t.Fatalf("scoring case %q: got %+v, want %+v", sc.Name, res, sc.Expected)
		}
	}

	// World Boss constants
	if modes.WorldBossMapID != v.WorldBoss.MapID ||
		modes.WorldBossActivity != v.WorldBoss.Activity ||
		modes.WorldBossMaxHP != v.WorldBoss.MaxHP ||
		modes.WorldBossDurationMS != v.WorldBoss.DurationMS ||
		modes.WorldBossIntermissionMS != v.WorldBoss.IntermissionMS {
		t.Fatalf("WorldBoss constants mismatch")
	}
}

func TestValidateNoUnregisteredTimeFieldsOnAllM5Structs(t *testing.T) {
	ds := modes.InstallDeath(40, 3000)
	ds.Vents = append(ds.Vents, modes.DeathVent{ID: 1})

	es := modes.InstallEscort([]*modes.BombCartState{
		modes.NewBombCart(1, 1, geometry.IntPoint{X: 100, Y: 100}, []geometry.IntPoint{{X: 100, Y: 100}, {X: 500, Y: 100}}),
	})

	os := modes.InstallOccupy([]*modes.FlagState{
		{Index: 0, Position: geometry.IntPoint{X: 200, Y: 200}, CaptureMS: 5000, Score: 10},
	}, 3000)

	bs := modes.InstallBase(3000, []modes.BaseWaveState{
		{WaveIndex: 0, Camp: 1, BeginSeconds: 10, IntervalSeconds: 30},
	}, []*modes.BaseTurretState{
		{ID: 1, Camp: 1, IsBase: true, Alive: true},
	})

	ms := modes.InstallMaya(3000, 3000, 1)
	qs := modes.InstallQuicksand([]*modes.TornadoState{{ID: 1}})
	ls := &modes.LightningState{
		EnergyTowers:   []*modes.EnergyTowerState{{ID: 1, Camp: 1}},
		ElectricTowers: []*modes.ElectricTowerState{{ID: 2, Camp: 1}},
	}
	fs := &modes.FastfoodState{
		Mascots: []*modes.MascotState{{ID: 1, Camp: 1, HealIntervalMS: 10000}},
	}
	cs := &modes.CowState{
		Cows: []*modes.CowObjective{{ID: 1, Camp: 1}},
	}
	ts := &modes.TotemState{
		Totems: []*modes.TotemObjective{{ID: 1, Camp: 1}},
	}
	ps := modes.InstallPortals(35, []*modes.PortalState{
		{Index: 1, CooldownMS: 5000, Destinations: []int{2}},
	})
	pve := modes.InstallPvE(201, 0)
	pve.ScheduleWave(27, 1109, false, 1000, 3000)
	npc := &modes.PvENpcBehavior{Chapter: 1, CycleMS: 5000}
	wbArena := modes.InstallWorldBossArena(1, 1800000, 0)
	wbRound := modes.NewWorldBossRound(1, 1000)
	wbContrib := modes.WorldBossContribution{RoundID: 1, ProfileID: 100, Damage: 5000}

	targets := []any{ds, es, os, bs, ms, qs, ls, fs, cs, ts, ps, pve, npc, wbArena, wbRound, wbContrib}
	for i, target := range targets {
		if err := arena.ValidateNoUnregisteredTimeFields(target); err != nil {
			t.Fatalf("target[%d] (%T) failed ValidateNoUnregisteredTimeFields: %v", i, target, err)
		}
	}

	// Verify DeadlineRegistry shifts M5 deadlines cleanly on pause/resume.
	reg := arena.NewDeadlineRegistry()
	ds.RegisterDeadlines(reg)
	es.RegisterDeadlines(reg)
	os.RegisterDeadlines(reg)
	bs.RegisterDeadlines(reg)
	ms.RegisterDeadlines(reg)
	qs.RegisterDeadlines(reg)
	ls.RegisterDeadlines(reg)
	fs.RegisterDeadlines(reg)
	cs.RegisterDeadlines(reg)
	ts.RegisterDeadlines(reg)
	ps.RegisterDeadlines(reg)
	pve.RegisterDeadlines(reg)
	npc.RegisterDeadlines(reg)
	wbArena.RegisterDeadlines(reg)

	before := ds.End.AtMS
	reg.ShiftAll(5000)
	if ds.End.AtMS != before+5000 {
		t.Fatalf("ShiftAll did not shift DeathState.End: got %d, want %d", ds.End.AtMS, before+5000)
	}
}

func TestMapModesAndWorldBossDomainBehavior(t *testing.T) {
	// Death mode best-of-3
	ds := modes.InstallDeath(30, 3000)
	actors := []modes.MapModeActor{
		{ID: 1, Camp: 1, HP: 500, MaxHP: 1000, Alive: true},
		{ID: 2, Camp: 2, HP: 0, MaxHP: 1000, Alive: false},
	}
	ended, _ := modes.CheckDeathRound(ds, actors, 10000)
	if !ended || ds.RoundWinner != 1 || ds.Scores[1] != 1 {
		t.Fatalf("unexpected Death round 1 result: ended=%v winner=%d scores=%v", ended, ds.RoundWinner, ds.Scores)
	}
	reset, finished := modes.TransitionDeathRound(ds, 15000)
	if !reset || finished || ds.RoundNumber != 2 {
		t.Fatalf("expected round 2 reset, got reset=%v finished=%v round=%d", reset, finished, ds.RoundNumber)
	}
	ds.Scores[1] = 2
	ds.RoundPhase = "result"
	ds.RoundResetAt.Set(20000)
	_, finished = modes.TransitionDeathRound(ds, 20000)
	if !finished || ds.Winner != 1 {
		t.Fatalf("expected Death match finish with camp 1 winner, got finished=%v winner=%d", finished, ds.Winner)
	}

	// Occupy 3-flag double bonus & 1000-score win
	flags := []*modes.FlagState{
		{Index: 0, Position: geometry.IntPoint{X: 100, Y: 100}, CaptureMS: 2000, Score: 50},
		{Index: 1, Position: geometry.IntPoint{X: 300, Y: 100}, CaptureMS: 2000, Score: 50},
		{Index: 2, Position: geometry.IntPoint{X: 500, Y: 100}, CaptureMS: 2000, Score: 50},
	}
	occ := modes.InstallOccupy(flags, 0)
	for _, f := range flags {
		f.Camp = 1
		f.ScoreDueAt.Set(3000)
	}
	ev, won := modes.TickOccupy(occ, nil, 3000)
	if won || len(ev) != 3 || occ.Scores[1] != 300 {
		t.Fatalf("expected 300 score with 3-flag double bonus, got scores=%v ev=%v", occ.Scores, ev)
	}

	// Base turret unlock chain
	base := modes.InstallBase(0, nil, []*modes.BaseTurretState{
		{ID: 10, Camp: 2, Alive: true},
		{ID: 20, Camp: 2, IsBase: true, UnlockedBy: []int{10}, Alive: true},
	})
	if !base.IsTurretLocked(20) {
		t.Fatal("base 20 should be locked while turret 10 is alive")
	}
	base.OnBaseDestroyed(10)
	if base.IsTurretLocked(20) {
		t.Fatal("base 20 should unlock once turret 10 is destroyed")
	}
	if !base.OnBaseDestroyed(20) || !base.Finished || base.Winner != 1 {
		t.Fatal("destroying camp 2 base should finish match for camp 1")
	}

	// World Boss contribution ranking
	ranked := modes.RankWorldBossContributions([]modes.WorldBossContribution{
		{ProfileID: 2, Damage: 5000, AttainedMS: 200},
		{ProfileID: 1, Damage: 5000, AttainedMS: 200},
		{ProfileID: 3, Damage: 9000, AttainedMS: 300},
	})
	if ranked[0].ProfileID != 3 || ranked[1].ProfileID != 1 || ranked[2].ProfileID != 2 {
		t.Fatalf("unexpected World Boss ranking order: %+v", ranked)
	}
}
