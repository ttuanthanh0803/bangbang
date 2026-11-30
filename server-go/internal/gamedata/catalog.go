package gamedata

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrTableNotFound indicates the requested XML template table is not in the catalog.
	ErrTableNotFound = errors.New("gamedata table not found")
	// ErrRowNotFound indicates no row matched the requested key criteria.
	ErrRowNotFound = errors.New("gamedata row not found")
	// ErrAmbiguousRow indicates multiple rows matched a non-last-row-wins table query.
	ErrAmbiguousRow = errors.New("ambiguous gamedata row")
)

var lastRowWinsTables = map[string]struct{}{
	"SkillTemplate_table.xml": {},
	"BulletExhibit_table.xml": {},
}

// LobbyFrame represents a captured lobby bootstrap frame.
type LobbyFrame struct {
	Ordinal   int
	MessageID uint16
	Frame     []byte
}

// StarterCurrency defines initial currencies for a newly registered public account.
type StarterCurrency struct {
	Gold    int64 `json:"gold"`
	Silver  int64 `json:"silver"`
	Voucher int64 `json:"voucher"`
}

// StarterTank defines an initial tank granted to a newly registered public account.
type StarterTank struct {
	TankID    int `json:"tank_id"`
	Level     int `json:"level"`
	StthLevel int `json:"stth_level"`
}

// StarterProfile defines the public new-account template loaded from starter_profile.json.
type StarterProfile struct {
	Version        int             `json:"version"`
	Level          int             `json:"level"`
	Sex            int             `json:"sex"`
	VIPLevel       int             `json:"vip_level"`
	Avatar         int             `json:"avatar"`
	DecorateID     int             `json:"decorate_id"`
	InventorySlots int             `json:"inventory_slots"`
	SelectedTankID int             `json:"selected_tank_id"`
	Currency       StarterCurrency `json:"currency"`
	Tanks          []StarterTank   `json:"tanks"`
}

// Catalog holds all static XML tables and exported gamedata in immutable RAM structures.
type Catalog struct {
	manifestHashes      map[string]string
	tables              map[string]*Table
	battleMaps          map[string]json.RawMessage
	map101Walls         json.RawMessage
	cosmeticShopCatalog json.RawMessage
	normalShopCatalog   json.RawMessage
	skinEffectMaps      json.RawMessage
	garageTrailer       []byte
	characterSeedV1     json.RawMessage
	quanvuHintClient    json.RawMessage
	worldBossMap40002   json.RawMessage
	lobbyFrames         []LobbyFrame
	httpBootstrap       map[string][]byte
	starterProfile      StarterProfile
	militaryRanksOnce   sync.Once
	militaryRanks       *MilitaryRankTable
	militaryRanksErr    error
}

// Load verifies manifest.sha256 and loads all XML tables and static gamedata into RAM.
func Load(dataDir string) (*Catalog, error) {
	hashes, err := VerifyManifest(dataDir)
	if err != nil {
		return nil, err
	}

	wbMap, wbChanges, err := loadPinnedWorldBossSidecars(dataDir)
	if err != nil {
		return nil, err
	}

	tables, err := loadXMLTables(dataDir, wbChanges)
	if err != nil {
		return nil, err
	}

	battleMaps, err := loadBattleMaps(filepath.Join(dataDir, "gamedata", "battle_maps"))
	if err != nil {
		return nil, err
	}

	staticDir := filepath.Join(dataDir, "gamedata", "static")
	map101Walls, err := readValidJSON(filepath.Join(staticDir, "map101_walls.json"))
	if err != nil {
		return nil, err
	}
	cosmeticShop, err := readValidJSON(filepath.Join(staticDir, "cosmetic_shop_catalog.json"))
	if err != nil {
		return nil, err
	}
	normalShop := loadOptionalJSON(
		filepath.Join(staticDir, "normal_shop_catalog.json"),
		filepath.Join(filepath.Dir(dataDir), "server", "data_configs", "normal_shop_catalog.json"),
	)
	skinEffects, err := readValidJSON(filepath.Join(staticDir, "skin_effect_maps.json"))
	if err != nil {
		return nil, err
	}
	garageTrailer, err := loadGarageTrailer(filepath.Join(staticDir, "garage_trailer.json"))
	if err != nil {
		return nil, err
	}
	characterSeed, err := readValidJSON(filepath.Join(staticDir, "character_seed_v1.json"))
	if err != nil {
		return nil, err
	}
	quanvuHint, err := readValidJSON(filepath.Join(staticDir, "quanvu_hint_client.json"))
	if err != nil {
		return nil, err
	}

	lobbyFrames, err := loadLobbyFrames(filepath.Join(dataDir, "gamedata", "lobby_frames.json"))
	if err != nil {
		return nil, err
	}
	httpBootstrap, err := loadHTTPBootstrap(filepath.Join(dataDir, "gamedata", "http_bootstrap.json"))
	if err != nil {
		return nil, err
	}
	starter, err := loadStarterProfile(filepath.Join(dataDir, "gamedata", "starter_profile.json"))
	if err != nil {
		return nil, err
	}

	cat := &Catalog{
		manifestHashes:      hashes,
		tables:              tables,
		battleMaps:          battleMaps,
		map101Walls:         map101Walls,
		cosmeticShopCatalog: cosmeticShop,
		normalShopCatalog:   normalShop,
		skinEffectMaps:      skinEffects,
		garageTrailer:       garageTrailer,
		characterSeedV1:     characterSeed,
		quanvuHintClient:    quanvuHint,
		worldBossMap40002:   wbMap,
		lobbyFrames:         lobbyFrames,
		httpBootstrap:       httpBootstrap,
		starterProfile:      starter,
	}

	if err := cat.validateStarterProfile(); err != nil {
		return nil, err
	}
	// Precompute cumulative MilitaryRank table once at catalog load.
	if _, ok := cat.Table("CrystalAttrTemplate_table.xml"); ok {
		if _, ok := cat.Table("MilitaryRankTemplate_table.xml"); ok {
			_, _ = cat.BuildMilitaryRank(0)
		}
	}
	return cat, nil
}

// NewTableForTest constructs a Catalog with a single synthetic table for unit tests.
func NewTableForTest(filename string, rows []Row) *Catalog {
	cloned := make([]Row, len(rows))
	for i, r := range rows {
		cloned[i] = r.Clone()
	}
	return &Catalog{
		tables: map[string]*Table{
			filename: newTable(filename, len(cloned), cloned),
		},
	}
}

func loadXMLTables(dataDir string, wbChanges []worldBossChange) (map[string]*Table, error) {
	xmlDir := filepath.Join(dataDir, "xmlpack")
	entries, err := os.ReadDir(xmlDir)
	if err != nil {
		return nil, fmt.Errorf("read xmlpack dir: %w", err)
	}

	tables := make(map[string]*Table)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".xml") {
			continue
		}
		filename := entry.Name()
		raw, err := os.ReadFile(filepath.Join(xmlDir, filename))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filename, err)
		}
		rows, err := parseXMLTable(filename, raw)
		if err != nil {
			return nil, err
		}
		rawCount := len(rows)
		merged, err := mergeWorldBossRows(filename, rows, wbChanges)
		if err != nil {
			return nil, err
		}
		tables[filename] = newTable(filename, rawCount, merged)
	}
	if len(tables) == 0 {
		return nil, errors.New("no XML tables found in xmlpack")
	}
	return tables, nil
}

func loadBattleMaps(dir string) (map[string]json.RawMessage, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read battle_maps dir: %w", err)
	}
	out := make(map[string]json.RawMessage)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		raw, err := readValidJSON(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		out[name] = raw
	}
	return out, nil
}

func readValidJSON(path string) (json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid JSON in %s", path)
	}
	return json.RawMessage(raw), nil
}

func loadGarageTrailer(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read garage_trailer: %w", err)
	}
	var hexStr string
	if err := json.Unmarshal(raw, &hexStr); err != nil {
		return nil, fmt.Errorf("decode garage_trailer JSON string: %w", err)
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return nil, fmt.Errorf("decode garage_trailer hex: %w", err)
	}
	if len(decoded) < 2 {
		return nil, fmt.Errorf("garage_trailer too short: %d bytes", len(decoded))
	}
	return decoded, nil
}

func loadLobbyFrames(path string) ([]LobbyFrame, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read lobby_frames: %w", err)
	}
	var records []struct {
		Ordinal   int    `json:"ordinal"`
		MessageID uint16 `json:"message_id"`
		FrameB64  string `json:"frame_b64"`
	}
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("parse lobby_frames: %w", err)
	}
	out := make([]LobbyFrame, len(records))
	for i, rec := range records {
		frame, err := base64.StdEncoding.DecodeString(rec.FrameB64)
		if err != nil {
			return nil, fmt.Errorf("decode lobby_frames[%d]: %w", i, err)
		}
		out[i] = LobbyFrame{
			Ordinal:   rec.Ordinal,
			MessageID: rec.MessageID,
			Frame:     frame,
		}
	}
	return out, nil
}

func loadHTTPBootstrap(path string) (map[string][]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read http_bootstrap: %w", err)
	}
	var records []struct {
		Name       string `json:"name"`
		PayloadB64 string `json:"payload_b64"`
	}
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("parse http_bootstrap: %w", err)
	}
	out := make(map[string][]byte, len(records))
	for _, rec := range records {
		payload, err := base64.StdEncoding.DecodeString(rec.PayloadB64)
		if err != nil {
			return nil, fmt.Errorf("decode http_bootstrap %q: %w", rec.Name, err)
		}
		out[rec.Name] = payload
	}
	return out, nil
}

func loadStarterProfile(path string) (StarterProfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return StarterProfile{}, fmt.Errorf("read starter_profile: %w", err)
	}
	var profile StarterProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return StarterProfile{}, fmt.Errorf("parse starter_profile: %w", err)
	}
	if profile.Level <= 0 || len(profile.Tanks) == 0 {
		return StarterProfile{}, errors.New("starter_profile must have positive level and at least one tank")
	}
	return profile, nil
}

func (c *Catalog) validateStarterProfile() error {
	for _, tank := range c.starterProfile.Tanks {
		tid := strconv.Itoa(tank.TankID)
		lv := strconv.Itoa(tank.Level)
		if _, err := c.TableRowRef("TankBaseTemplate_table.xml", map[string]string{"nTankId": tid}); err != nil {
			return fmt.Errorf("starter tank %d base template invalid: %w", tank.TankID, err)
		}
		if _, err := c.TableRowRef("TankUpTemplate_table.xml", map[string]string{"nTankId": tid, "nLevel": lv}); err != nil {
			return fmt.Errorf("starter tank %d level %d up template invalid: %w", tank.TankID, tank.Level, err)
		}
	}
	return nil
}

// ManifestHashes returns a defensive copy of verified manifest relative paths and SHA256 hex digests.
func (c *Catalog) ManifestHashes() map[string]string {
	return maps.Clone(c.manifestHashes)
}

// TableCount returns the number of loaded XML template tables.
func (c *Catalog) TableCount() int {
	return len(c.tables)
}

// TableNames returns sorted XML filenames in the catalog.
func (c *Catalog) TableNames() []string {
	names := make([]string, 0, len(c.tables))
	for name := range c.tables {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Table looks up a loaded Table by XML filename.
func (c *Catalog) Table(filename string) (*Table, bool) {
	t, ok := c.tables[filename]
	return t, ok
}

// TableRow finds a single matching row by key-value predicates, cloning the result.
// SkillTemplate_table.xml and BulletExhibit_table.xml apply last-row-wins semantics on duplicates;
// all other tables return ErrAmbiguousRow if more than one row matches.
func (c *Catalog) TableRow(filename string, keys map[string]string) (Row, error) {
	row, err := c.TableRowRef(filename, keys)
	if err != nil {
		return nil, err
	}
	return row.Clone(), nil
}

// TableRowRef returns a read-only reference to the matching Row without cloning.
// Callers MUST NOT mutate the returned map; use TableRow when mutation is needed.
func (c *Catalog) TableRowRef(filename string, keys map[string]string) (Row, error) {
	t, ok := c.tables[filename]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrTableNotFound, filename)
	}

	_, allowLastWins := lastRowWinsTables[filename]

	if len(keys) == 1 {
		var firstK, firstV string
		for k, v := range keys {
			firstK, firstV = k, v
		}
		candidates := t.candidates(firstK, firstV)
		var found Row
		count := 0
		for _, r := range candidates {
			if val, has := r[firstK]; has && val == firstV {
				found = r
				count++
				if count > 1 && !allowLastWins {
					return nil, fmt.Errorf("%w: %s %v (%d+ matches)", ErrAmbiguousRow, filename, keys, count)
				}
			}
		}
		if count == 0 {
			return nil, fmt.Errorf("%w: %s %v", ErrRowNotFound, filename, keys)
		}
		return found, nil
	}

	var candidates []Row
	var sortedKeys []string
	if len(keys) == 0 {
		candidates = t.rows
	} else {
		sortedKeys = make([]string, 0, len(keys))
		for k := range keys {
			sortedKeys = append(sortedKeys, k)
		}
		slices.Sort(sortedKeys)
		first := sortedKeys[0]
		candidates = t.candidates(first, keys[first])
	}

	var found Row
	count := 0
	for _, r := range candidates {
		matched := true
		for _, k := range sortedKeys {
			if val, has := r[k]; !has || val != keys[k] {
				matched = false
				break
			}
		}
		if matched {
			found = r
			count++
			if count > 1 && !allowLastWins {
				return nil, fmt.Errorf("%w: %s %v (%d+ matches)", ErrAmbiguousRow, filename, keys, count)
			}
		}
	}

	if count == 0 {
		return nil, fmt.Errorf("%w: %s %v", ErrRowNotFound, filename, keys)
	}
	return found, nil
}

// FindTankCardItem finds the nType=46 Thẻ Tank item corresponding to tankID.
func (c *Catalog) FindTankCardItem(tankID int) (int, string, bool) {
	if c == nil {
		return 0, "", false
	}
	t, ok := c.Table("ItemTemplate_table.xml")
	if !ok {
		return 0, "", false
	}
	candidates := t.candidates("iReuseA", strconv.Itoa(tankID))
	var bestID int
	var bestName string
	for _, r := range candidates {
		if r["nType"] != "46" {
			continue
		}
		iid, err := strconv.Atoi(r["nItemId"])
		if err != nil || iid <= 0 {
			continue
		}
		if bestID == 0 {
			bestID = iid
			bestName = r["szName"]
		} else if (iid >= 2000000 && iid <= 2000099) || (iid >= 2030000 && iid <= 2030099) {
			bestID = iid
			bestName = r["szName"]
			break
		}
	}
	if bestID > 0 {
		return bestID, bestName, true
	}
	return 0, "", false
}

// FindTankShardItem finds the nType=26, nContType=3 Mảnh Tank item corresponding to tankID.
func (c *Catalog) FindTankShardItem(tankID int) (int, string, bool) {
	if c == nil || tankID <= 0 {
		return 0, "", false
	}
	t, ok := c.Table("ItemTemplate_table.xml")
	if !ok {
		return 0, "", false
	}
	candidates := t.candidates("iReuseB", strconv.Itoa(tankID))
	for _, r := range candidates {
		if r["nType"] != "26" || r["nContType"] != "3" {
			continue
		}
		iid, err := strconv.Atoi(r["nItemId"])
		if err != nil || iid <= 0 {
			continue
		}
		return iid, r["szName"], true
	}
	return 0, "", false
}

// TankStats computes base tank stats with optional strengthen bonus, matching combat_data.py::tank_stats.
func (c *Catalog) TankStats(tankID, level, strength int) (Row, error) {
	tid := strconv.Itoa(tankID)
	lv := strconv.Itoa(level)
	stats, err := c.TableRow("TankUpTemplate_table.xml", map[string]string{
		"nTankId": tid,
		"nLevel":  lv,
	})
	if err != nil {
		return nil, err
	}
	if strength == 0 {
		return stats, nil
	}

	row, err := c.TableRowRef("TankStrengthenTemplate_table.xml", map[string]string{
		"nTankId":    tid,
		"nTankLevel": lv,
		"nLevel":     strconv.Itoa(strength),
	})
	if err != nil {
		return nil, err
	}

	bonuses := [][2]string{
		{"iHp", "nHpValue"},
		{"iAttack", "nAttackValue"},
		{"iEgAtk", "nAttackValue"},
	}
	for _, pair := range bonuses {
		baseVal, err := parseIntDefault(stats[pair[0]])
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", pair[0], err)
		}
		bonusVal, err := parseIntDefault(row[pair[1]])
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", pair[1], err)
		}
		stats[pair[0]] = strconv.Itoa(baseVal + bonusVal)
	}
	return stats, nil
}

func parseIntDefault(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.Atoi(s)
}

// BattleMapCount returns the number of loaded battle_map_* definitions.
func (c *Catalog) BattleMapCount() int {
	return len(c.battleMaps)
}

// BattleMapNames returns sorted battle_map_* setting names.
func (c *Catalog) BattleMapNames() []string {
	names := make([]string, 0, len(c.battleMaps))
	for name := range c.battleMaps {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// BattleMap returns a defensive copy of the named battle_map_* JSON payload.
func (c *Catalog) BattleMap(name string) (json.RawMessage, bool) {
	raw, ok := c.battleMaps[name]
	if !ok {
		return nil, false
	}
	return json.RawMessage(bytes.Clone(raw)), true
}

// BattleMapByID returns a defensive copy of battle_map_<id>.
func (c *Catalog) BattleMapByID(id int) (json.RawMessage, bool) {
	return c.BattleMap("battle_map_" + strconv.Itoa(id))
}

// Map101Walls returns a defensive copy of map101_walls JSON.
func (c *Catalog) Map101Walls() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.map101Walls))
}

// CosmeticShopCatalog returns a defensive copy of cosmetic_shop_catalog JSON.
func (c *Catalog) CosmeticShopCatalog() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.cosmeticShopCatalog))
}

// NormalShopCatalog returns a defensive copy of normal_shop_catalog JSON if present.
func (c *Catalog) NormalShopCatalog() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.normalShopCatalog))
}

func loadOptionalJSON(paths ...string) json.RawMessage {
	for _, p := range paths {
		if raw, err := os.ReadFile(p); err == nil && json.Valid(raw) {
			return json.RawMessage(raw)
		}
	}
	return nil
}

// SkinEffectMaps returns a defensive copy of skin_effect_maps JSON.
func (c *Catalog) SkinEffectMaps() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.skinEffectMaps))
}

// GarageTrailer returns a defensive copy of the decoded garage_trailer bytes.
func (c *Catalog) GarageTrailer() []byte {
	return bytes.Clone(c.garageTrailer)
}

// CharacterSeedV1 returns a defensive copy of character_seed_v1 JSON.
func (c *Catalog) CharacterSeedV1() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.characterSeedV1))
}

// QuanvuHintClient returns a defensive copy of quanvu_hint_client JSON.
func (c *Catalog) QuanvuHintClient() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.quanvuHintClient))
}

// WorldBossMap40002 returns a defensive copy of world_boss_map_40002.json.
func (c *Catalog) WorldBossMap40002() json.RawMessage {
	return json.RawMessage(bytes.Clone(c.worldBossMap40002))
}

// LobbyFrames returns defensive copies of all 54 lobby frames.
func (c *Catalog) LobbyFrames() []LobbyFrame {
	out := make([]LobbyFrame, len(c.lobbyFrames))
	for i, lf := range c.lobbyFrames {
		out[i] = LobbyFrame{
			Ordinal:   lf.Ordinal,
			MessageID: lf.MessageID,
			Frame:     bytes.Clone(lf.Frame),
		}
	}
	return out
}

// HTTPBootstrapCount returns the number of loaded HTTP bootstrap responses.
func (c *Catalog) HTTPBootstrapCount() int {
	return len(c.httpBootstrap)
}

// HTTPBootstrap returns a defensive copy of the cached HTTP bootstrap payload for name.
func (c *Catalog) HTTPBootstrap(name string) ([]byte, bool) {
	raw, ok := c.httpBootstrap[name]
	if !ok {
		return nil, false
	}
	return bytes.Clone(raw), true
}

// StarterProfile returns a defensive copy of the new-player starter profile.
func (c *Catalog) StarterProfile() StarterProfile {
	out := c.starterProfile
	out.Tanks = slices.Clone(c.starterProfile.Tanks)
	return out
}
