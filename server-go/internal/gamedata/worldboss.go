package gamedata

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const (
	worldBossMapSHA256     = "030a19ca33a817ec503061c457787807c7be6f8de4d360e34be4509eec7f795b"
	worldBossChangesSHA256 = "eb4cc4034c85bc7b743f976d1630a01f4051a89ef82746694af062497617d518"
)

var worldBossTableMapping = map[string]string{
	"BuffTemplate_table.xml": "client_BuffTemplate_table",
	"SceneItem_Templet.xml":  "client_SceneItem_Templet",
}

var worldBossPreimageFields = map[string]struct{}{
	"iAspect":      {},
	"iPersistTime": {},
	"nEffectType":  {},
}

type worldBossFieldDelta struct {
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type worldBossChange struct {
	Table     string                         `json:"table"`
	Key       map[string]string              `json:"key"`
	Operation string                         `json:"operation"`
	Fields    map[string]worldBossFieldDelta `json:"fields"`
}

func loadPinnedWorldBossSidecars(dataDir string) (json.RawMessage, []worldBossChange, error) {
	wbDir := filepath.Join(dataDir, "gamedata", "world_boss")

	mapRaw, err := readPinnedFile(filepath.Join(wbDir, "world_boss_map_40002.json"), worldBossMapSHA256)
	if err != nil {
		return nil, nil, err
	}
	if !json.Valid(mapRaw) {
		return nil, nil, fmt.Errorf("invalid JSON in world_boss_map_40002.json")
	}

	changesRaw, err := readPinnedFile(filepath.Join(wbDir, "world_boss_template_changes.json"), worldBossChangesSHA256)
	if err != nil {
		return nil, nil, err
	}
	var changes []worldBossChange
	if err := json.Unmarshal(changesRaw, &changes); err != nil {
		return nil, nil, fmt.Errorf("parse world_boss_template_changes.json: %w", err)
	}
	return json.RawMessage(mapRaw), changes, nil
}

func readPinnedFile(path, expectedHex string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	actual := hex.EncodeToString(sum[:])
	if actual != expectedHex {
		return nil, fmt.Errorf("world boss sidecar hash mismatch for %s: got %s, want %s", filepath.Base(path), actual, expectedHex)
	}
	return raw, nil
}

func mergeWorldBossRows(filename string, rows []Row, changes []worldBossChange) ([]Row, error) {
	tableName, ok := worldBossTableMapping[filename]
	if !ok {
		return rows, nil
	}

	result := make([]Row, len(rows))
	for i, r := range rows {
		result[i] = r.Clone()
	}

	for _, change := range changes {
		if change.Table != tableName {
			continue
		}
		var matches []int
		for i, r := range result {
			if rowMatchesAll(r, change.Key) {
				matches = append(matches, i)
			}
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("ambiguous world boss template in %s: %v", filename, change.Key)
		}

		if change.Operation == "insert" {
			after := make(Row)
			for field, delta := range change.Fields {
				if delta.After != nil {
					after[field] = *delta.After
				}
			}
			if len(matches) == 1 {
				existing := result[matches[0]]
				for field, val := range after {
					if cur, ok := existing[field]; !ok || cur != val {
						return nil, fmt.Errorf("conflicting world boss scene item in %s: %v", filename, change.Key)
					}
				}
			} else {
				result = append(result, after)
			}
			continue
		}

		if len(matches) == 0 {
			return nil, fmt.Errorf("missing world boss base template in %s: %v", filename, change.Key)
		}
		target := result[matches[0]]
		for field, delta := range change.Fields {
			if _, checkPreimage := worldBossPreimageFields[field]; checkPreimage {
				cur, hasCur := target[field]
				if !matchesOptional(hasCur, cur, delta.Before) && !matchesOptional(hasCur, cur, delta.After) {
					return nil, fmt.Errorf("world boss template preimage mismatch in %s field %s", filename, field)
				}
			}
			if delta.After == nil {
				delete(target, field)
			} else {
				target[field] = *delta.After
			}
		}
	}

	return result, nil
}

func rowMatchesAll(row Row, keys map[string]string) bool {
	for k, want := range keys {
		got, ok := row[k]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func matchesOptional(hasVal bool, val string, expected *string) bool {
	if expected == nil {
		return !hasVal
	}
	return hasVal && val == *expected
}
