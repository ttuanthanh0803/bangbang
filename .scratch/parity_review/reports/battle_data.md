# Parity review: battle_data

- Python: `server/domain/battle/combat_data.py`
- Go: `server-go/internal/gamedata/catalog.go`, `server-go/internal/gamedata/xml.go`, `server-go/internal/gamedata/manifest.go`, `server-go/internal/gamedata/worldboss.go`
- Date: 2026-11-24
- Status: verified

## Findings

No logic bugs or Python-Go parity discrepancies found in `battle_data` (`server/domain/battle/combat_data.py` ↔ `server-go/internal/gamedata/{catalog.go,xml.go,manifest.go,worldboss.go}`).

- **Layer 1 (Entry & Wire):** `xml.go` (`parseXMLTable`, `parseXMLEntry`, `readElementText`) preserves `<entry>` XML order, omits absent XML tags from `Row`, and retains empty tags as `""`, matching `storage.py::template_rows` (SQLite `NULL` omitted, empty string preserved). `manifest.go` (`VerifyManifest`) validates relative paths and SHA-256 digests for all packaged assets. `catalog.go` (`Load`) validates all JSON bundles and decodes `garage_trailer`, `lobby_frames`, and `http_bootstrap`.
- **Layer 2 (Contract & Dispatch):** `Catalog.TableRow` sorts predicate keys, uses the alphabetically first key's lazy index (`Table.candidates`), enforces `lastRowWinsTables` (`SkillTemplate_table.xml`, `BulletExhibit_table.xml`) vs `ErrAmbiguousRow` on all other tables, and returns `Row.Clone()` so callers cannot mutate catalog state. `Catalog.TankStats` matches `combat_data.py::tank_stats` exactly (base `TankUpTemplate_table.xml` + single `TankStrengthenTemplate_table.xml` row when `strength != 0`, adding `nHpValue`→`iHp`, `nAttackValue`→`iAttack`/`iEgAtk` with `0` default for missing/empty fields).
- **Layer 3 (State & Timing):** Immutable `Catalog` and `Table` with thread-safe `sync.Map` lazy per-field indexes (`Table.candidates`). `worldboss.go` (`loadPinnedWorldBossSidecars`, `mergeWorldBossRows`) matches `world_boss_data.py` byte-for-byte on SHA-256 pins, table mappings (`BuffTemplate_table.xml`, `SceneItem_Templet.xml`), preimage checks (`iAspect`, `iPersistTime`, `nEffectType`), `insert` conflict checks, and `update` null-deletion semantics.
- **Layer 4 (Outbound & Wiring):** `Catalog.TableRow` and `Catalog.TankStats` are actively wired across `internal/app/battle`, `internal/app/economy`, `internal/domain/arena`, `internal/domain/bots`, `internal/domain/tanks`, and `internal/transport/httpserver`. Python's `active_buff_effect_types` is handled in Go by resolving `nEffectType` via `Catalog.TableRow("BuffTemplate_table.xml", ...)` on buff application/query in `internal/domain/arena/actor.go`.

## Function map

| Python (`combat_data.py` / `world_boss_data.py`) | Go (`internal/gamedata/`) | Parity Status |
|---|---|---|
| `_TableRows.candidates` | `Table.candidates` (`xml.go`) | Exact match (lazy per-field index, XML order) |
| `_rows` / `preload` | `Load` / `loadXMLTables` (`catalog.go`) | Exact match (eagerly loads all 98 XML tables + sidecars) |
| `table_row` / `_matching_row` | `Catalog.TableRow` (`catalog.go`) | Exact match (last-row-wins on `SkillTemplate`/`BulletExhibit`, `ErrAmbiguousRow` otherwise, cloned `Row`) |
| `tank_stats` | `Catalog.TankStats` (`catalog.go`) | Exact match (`TankUpTemplate` + `TankStrengthenTemplate` bonuses) |
| `active_buff_effect_types` | Handled via `Catalog.TableRow("BuffTemplate_table.xml", ...)` in `arena/actor.go` | Equivalent (no missing behavior) |
| `world_boss_data.merge_rows` | `mergeWorldBossRows` (`worldboss.go`) | Exact match (pinned SHA-256s, preimage checks, insert/update) |

## Cross-package callers/callees audit

- **Callers:** `internal/app/battle/{manager.go,shared.go,pve_worldboss.go}`, `internal/domain/bots/loadouts.go`, `internal/domain/arena/actor.go`, `internal/app/economy/*`, `internal/transport/httpserver/social_admin.go`.
- **Callees:** Standard library (`encoding/xml`, `encoding/json`, `crypto/sha256`, `sync`, `os`, `path/filepath`). No dead code or un-wired post-processors.

## Python-oracle verification

- `TestLoadRealCatalog`: Verifies all 98 XML tables against `xml_expected_counts.json` (row counts + SHA-256s), World Boss merge counts and field values (`BuffTemplate_table.xml` 10200973/10200994, `SceneItem_Templet.xml` 10200971), 71 battle maps, static JSONs, 54 lobby frames, 28 HTTP bootstrap payloads, and `TankStats(10000001, 1, 0)`.
- `TestLastRowWins`: Verifies last-row-wins semantics on real `SkillTemplate_table.xml` (`nId=611100`) and `BulletExhibit_table.xml` (`nBulletId=52011`).
- `TestAmbiguousRowRejected`: Verifies `ErrAmbiguousRow` on duplicate keys in non-last-row-wins tables.
- `TestImmutability` & `TestConcurrentLookups`: Verifies defensive cloning and concurrent `sync.Map` index safety.
- `TestCatalogPythonOracleVectors`: Verifies `TankStats(10000001, 5, 3)` (`iHp=3036`, `iAttack=307`, `iEgAtk=140`) against Python oracle and verifies absent vs empty XML tag semantics.

## Tests added / run

- Ran `cd server-go && go test -v ./internal/gamedata/...`: 7/7 tests passed (`2.617s`). No files modified (read-only audit).

