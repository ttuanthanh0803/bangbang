package gamedata_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/gamedata"
)

func realDataDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "data")
}

func TestLoadRealCatalog(t *testing.T) {
	start := time.Now()
	cat, err := gamedata.Load(realDataDir(t))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Load(realDataDir) failed: %v", err)
	}
	t.Logf("gamedata boot time: %v", elapsed)

	if got := cat.TableCount(); got != 98 {
		t.Fatalf("TableCount() = %d, want 98", got)
	}

	rawExpected, err := os.ReadFile(filepath.Join(realDataDir(t), "gamedata", "xml_expected_counts.json"))
	if err != nil {
		t.Fatalf("read xml_expected_counts.json: %v", err)
	}
	var expected map[string]struct {
		SQLTable string `json:"sql_table"`
		RowCount int    `json:"row_count"`
		SHA256   string `json:"sha256"`
	}
	if err := json.Unmarshal(rawExpected, &expected); err != nil {
		t.Fatalf("parse xml_expected_counts.json: %v", err)
	}
	if len(expected) != 98 {
		t.Fatalf("expected 98 entries in xml_expected_counts.json, got %d", len(expected))
	}

	hashes := cat.ManifestHashes()
	for filename, exp := range expected {
		tbl, ok := cat.Table(filename)
		if !ok {
			t.Fatalf("missing table %s in catalog", filename)
		}
		if tbl.RawRowCount() != exp.RowCount {
			t.Fatalf("%s RawRowCount() = %d, want %d", filename, tbl.RawRowCount(), exp.RowCount)
		}
		if gotHash := hashes["xmlpack/"+filename]; gotHash != exp.SHA256 {
			t.Fatalf("%s manifest sha256 = %s, want %s", filename, gotHash, exp.SHA256)
		}
		wantLen := exp.RowCount
		if filename == "SceneItem_Templet.xml" {
			wantLen++ // World Boss inserts 10200971
		}
		if tbl.Len() != wantLen {
			t.Fatalf("%s Len() = %d, want %d", filename, tbl.Len(), wantLen)
		}
	}

	if got := cat.BattleMapCount(); got != 71 {
		t.Fatalf("BattleMapCount() = %d, want 71", got)
	}
	if raw, ok := cat.BattleMapByID(1); !ok || !json.Valid(raw) {
		t.Fatalf("BattleMapByID(1) missing or invalid JSON")
	}

	for name, raw := range map[string]json.RawMessage{
		"Map101Walls":         cat.Map101Walls(),
		"CosmeticShopCatalog": cat.CosmeticShopCatalog(),
		"SkinEffectMaps":      cat.SkinEffectMaps(),
		"CharacterSeedV1":     cat.CharacterSeedV1(),
		"QuanvuHintClient":    cat.QuanvuHintClient(),
		"WorldBossMap40002":   cat.WorldBossMap40002(),
	} {
		if len(raw) == 0 || !json.Valid(raw) {
			t.Fatalf("%s empty or invalid JSON", name)
		}
	}
	if trailer := cat.GarageTrailer(); len(trailer) < 2 {
		t.Fatalf("GarageTrailer length = %d, want >= 2", len(trailer))
	}
	if frames := cat.LobbyFrames(); len(frames) != 54 {
		t.Fatalf("len(LobbyFrames()) = %d, want 54", len(frames))
	}
	if got := cat.HTTPBootstrapCount(); got != 28 {
		t.Fatalf("HTTPBootstrapCount() = %d, want 28", got)
	}

	starter := cat.StarterProfile()
	if starter.Level != 1 || starter.Avatar != 2801001 || len(starter.Tanks) != 3 {
		t.Fatalf("unexpected starter profile: %+v", starter)
	}
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats(10000001, 1, 0) failed: %v", err)
	}
	if stats["iHp"] != "2325" {
		t.Fatalf("Tank 10000001 lv1 iHp = %q, want 2325", stats["iHp"])
	}

	// Verify World Boss merges (world_boss_data.py).
	wbBuff1, err := cat.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": "10200973"})
	if err != nil {
		t.Fatalf("BuffTemplate 10200973 lookup failed: %v", err)
	}
	if wbBuff1["iAspect"] != "-1" || wbBuff1["iPersistTime"] != "2000" || wbBuff1["nEffectType"] != "36" {
		t.Fatalf("World Boss buff 10200973 mismatch: %v", wbBuff1)
	}
	wbBuff2, err := cat.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": "10200994"})
	if err != nil {
		t.Fatalf("BuffTemplate 10200994 lookup failed: %v", err)
	}
	if wbBuff2["iPersistTime"] != "3530" {
		t.Fatalf("World Boss buff 10200994 iPersistTime = %q, want 3530", wbBuff2["iPersistTime"])
	}
	wbScene, err := cat.TableRow("SceneItem_Templet.xml", map[string]string{"nItemId": "10200971"})
	if err != nil {
		t.Fatalf("SceneItem 10200971 lookup failed: %v", err)
	}
	if wbScene["szCoverSwf"] != "worldboss_blackhole_v60.swf" {
		t.Fatalf("World Boss SceneItem 10200971 szCoverSwf = %q", wbScene["szCoverSwf"])
	}
}

func TestLastRowWins(t *testing.T) {
	cat, err := gamedata.Load(realDataDir(t))
	if err != nil {
		t.Fatalf("Load(realDataDir) failed: %v", err)
	}

	skill, err := cat.TableRow("SkillTemplate_table.xml", map[string]string{"nId": "611100"})
	if err != nil {
		t.Fatalf("SkillTemplate 611100 failed: %v", err)
	}
	if skill["iBulletEffectId"] != "106001" || skill["szName"] != "金箍棒" {
		t.Fatalf("SkillTemplate last-row-wins mismatch: iBulletEffectId=%q szName=%q", skill["iBulletEffectId"], skill["szName"])
	}

	bullet, err := cat.TableRow("BulletExhibit_table.xml", map[string]string{"nBulletId": "52011"})
	if err != nil {
		t.Fatalf("BulletExhibit 52011 failed: %v", err)
	}
	if bullet["szExplodeFileName"] != "tianqi03_blow.swf" || bullet["iIsRotateBlow"] != "1" {
		t.Fatalf("BulletExhibit last-row-wins mismatch: %v", bullet)
	}
}

func TestAmbiguousRowRejected(t *testing.T) {
	cat := gamedata.NewTableForTest("BuffTemplate_table.xml", []gamedata.Row{
		{"nBuffId": "999", "szBuffName": "first"},
		{"nBuffId": "999", "szBuffName": "second"},
	})
	_, err := cat.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": "999"})
	if !errors.Is(err, gamedata.ErrAmbiguousRow) {
		t.Fatalf("err = %v, want ErrAmbiguousRow", err)
	}
}

func TestImmutability(t *testing.T) {
	cat := gamedata.NewTableForTest("TankBaseTemplate_table.xml", []gamedata.Row{
		{"nTankId": "10000001", "szName": "Iron Man"},
	})
	row1, err := cat.TableRow("TankBaseTemplate_table.xml", map[string]string{"nTankId": "10000001"})
	if err != nil {
		t.Fatalf("TableRow failed: %v", err)
	}
	row1["szName"] = "Mutated"

	row2, err := cat.TableRow("TankBaseTemplate_table.xml", map[string]string{"nTankId": "10000001"})
	if err != nil {
		t.Fatalf("second TableRow failed: %v", err)
	}
	if row2["szName"] != "Iron Man" {
		t.Fatalf("catalog state mutated: got %q, want Iron Man", row2["szName"])
	}
}

func TestManifestTamperDetected(t *testing.T) {
	tmp := t.TempDir()
	gd := filepath.Join(tmp, "gamedata")
	if err := os.MkdirAll(gd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gd, "sample.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Wrong hash on purpose.
	manifest := "0000000000000000000000000000000000000000000000000000000000000000  gamedata/sample.json\n"
	if err := os.WriteFile(filepath.Join(gd, "manifest.sha256"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gamedata.VerifyManifest(tmp); err == nil {
		t.Fatal("expected VerifyManifest to fail on hash mismatch")
	}
}

func TestConcurrentLookups(t *testing.T) {
	cat, err := gamedata.Load(realDataDir(t))
	if err != nil {
		t.Fatalf("Load(realDataDir) failed: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if _, err := cat.TableRow("SkillTemplate_table.xml", map[string]string{"nId": "611100"}); err != nil {
					t.Errorf("concurrent TableRow error: %v", err)
					return
				}
				if _, err := cat.TankStats(10000001, 1, 0); err != nil {
					t.Errorf("concurrent TankStats error: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestCatalogPythonOracleVectors(t *testing.T) {
	cat, err := gamedata.Load(realDataDir(t))
	if err != nil {
		t.Fatalf("Load(realDataDir) failed: %v", err)
	}

	// Oracle from Python combat_data.tank_stats(10000001, 5, 3): 3036 307 140
	st, err := cat.TankStats(10000001, 5, 3)
	if err != nil {
		t.Fatalf("TankStats(10000001, 5, 3): %v", err)
	}
	if st["iHp"] != "3036" || st["iAttack"] != "307" || st["iEgAtk"] != "140" {
		t.Fatalf("TankStats(10000001, 5, 3) = (iHp=%q, iAttack=%q, iEgAtk=%q), want (3036, 307, 140)",
			st["iHp"], st["iAttack"], st["iEgAtk"])
	}

	// Absent XML tags remain absent in Row, while empty tags remain "".
	synth := gamedata.NewTableForTest("SkillTemplate_table.xml", []gamedata.Row{
		{"nId": "1", "szName": "first", "emptyTag": ""},
		{"nId": "1", "szName": "second"},
	})
	got, err := synth.TableRow("SkillTemplate_table.xml", map[string]string{"nId": "1"})
	if err != nil {
		t.Fatalf("synth TableRow: %v", err)
	}
	if got["szName"] != "second" {
		t.Fatalf("last-row-wins szName = %q, want second", got["szName"])
	}
	if _, has := got["emptyTag"]; has {
		t.Fatalf("absent tag should not leak from overwritten row")
	}
}
