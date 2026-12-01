package arena

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
)

// SkinFighter identifies a combat actor's base tank and equipped cosmetic exterior.
type SkinFighter struct {
	TankID      int
	TankExt     int
	NPCTemplate int
	OwnerID     int
}

// SkinEffectSpec holds presentation-only ID remaps for one skin exterior.
type SkinEffectSpec struct {
	Tank  int
	Skill map[uint32]uint32
	Buff  map[uint32]uint32
	Scene map[uint32]uint32
	NPC   map[uint32]uint32
}

// SkinEffectTable maps skin exterior IDs to their cosmetic ID translation tables.
type SkinEffectTable map[int]SkinEffectSpec

var (
	skinTableCacheMu sync.RWMutex
	skinTableCache   = make(map[*gamedata.Catalog]SkinEffectTable)
)

// ParseSkinEffectMaps decodes skin_effect_maps JSON into a SkinEffectTable.
func ParseSkinEffectMaps(raw json.RawMessage) (SkinEffectTable, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var decoded map[string]struct {
		Tank  int               `json:"tank"`
		Skill map[string]uint32 `json:"skill"`
		Buff  map[string]uint32 `json:"buff"`
		Scene map[string]uint32 `json:"scene"`
		NPC   map[string]uint32 `json:"npc"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	table := make(SkinEffectTable, len(decoded))
	for extStr, spec := range decoded {
		ext, err := strconv.Atoi(extStr)
		if err != nil {
			continue
		}
		table[ext] = SkinEffectSpec{
			Tank:  spec.Tank,
			Skill: parseUint32Map(spec.Skill),
			Buff:  parseUint32Map(spec.Buff),
			Scene: parseUint32Map(spec.Scene),
			NPC:   parseUint32Map(spec.NPC),
		}
	}
	return table, nil
}

func parseUint32Map(src map[string]uint32) map[uint32]uint32 {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[uint32]uint32, len(src))
	for kStr, v := range src {
		k, err := strconv.ParseUint(kStr, 10, 32)
		if err != nil {
			continue
		}
		dst[uint32(k)] = v
	}
	return dst
}

func catalogSkinEffectTable(cat *gamedata.Catalog) SkinEffectTable {
	if cat == nil {
		return nil
	}
	skinTableCacheMu.RLock()
	cached, ok := skinTableCache[cat]
	skinTableCacheMu.RUnlock()
	if ok {
		return cached
	}
	parsed, err := ParseSkinEffectMaps(cat.SkinEffectMaps())
	if err != nil {
		return nil
	}
	if parsed == nil {
		parsed = make(SkinEffectTable)
	}
	// M33 runtime override (skin_catalog_overrides.py:SPIDER_EFFECTS):
	// Spider Man (10000008) skin 10142 remaps normal shot 303100 -> 403100.
	if _, exists := parsed[10142]; !exists {
		parsed[10142] = SkinEffectSpec{
			Tank:  10000008,
			Skill: map[uint32]uint32{303100: 403100},
		}
	}
	skinTableCacheMu.Lock()
	skinTableCache[cat] = parsed
	skinTableCacheMu.Unlock()
	return parsed
}

// PresentPackets applies final native wire presentation matching skin_effects.present_packets:
// team_space_cooldowns, immediate_positions, and translate_packets.
func PresentPackets(packets []Packet, fighters map[int]SkinFighter, a *Arena, viewer *TankActor) []Packet {
	if a != nil {
		packets = TeamSpaceCooldowns(packets, a, viewer)
		packets = ImmediatePositions(packets, a.SceneID)
	}
	return TranslateSkinPackets(packets, fighters, a, viewer)
}

// PresentPacketsWithTable is PresentPackets with an explicit SkinEffectTable.
func PresentPacketsWithTable(packets []Packet, table SkinEffectTable, fighters map[int]SkinFighter, a *Arena, viewer *TankActor) []Packet {
	if a != nil {
		packets = TeamSpaceCooldowns(packets, a, viewer)
		packets = ImmediatePositions(packets, a.SceneID)
	}
	return TranslateSkinPacketsWithTable(packets, table, fighters, a, viewer)
}

// TranslateSkinPackets translates combat skill/buff/scene/npc IDs to cosmetic skin IDs
// using a.Catalog.SkinEffectMaps(), matching skin_effects.translate_packets.
func TranslateSkinPackets(packets []Packet, fighters map[int]SkinFighter, a *Arena, viewer *TankActor) []Packet {
	if len(packets) == 0 || a == nil || a.Catalog == nil {
		return packets
	}
	return TranslateSkinPacketsWithTable(packets, catalogSkinEffectTable(a.Catalog), fighters, a, viewer)
}

// TranslateSkinPacketsWithTable translates combat IDs using the provided SkinEffectTable.
func TranslateSkinPacketsWithTable(packets []Packet, table SkinEffectTable, fighters map[int]SkinFighter, a *Arena, viewer *TankActor) []Packet {
	if len(packets) == 0 || len(table) == 0 || len(fighters) == 0 {
		return packets
	}
	selected := make(map[int]SkinEffectSpec)
	for owner, info := range fighters {
		if info.TankExt == 0 {
			continue
		}
		if spec, ok := table[info.TankExt]; ok && spec.Tank == info.TankID {
			selected[owner] = spec
		}
	}
	if len(selected) == 0 {
		return packets
	}

	ownedNPC := func(ident int, template uint32, owner int) {
		spec, ok := selected[owner]
		if !ok {
			return
		}
		if _, hasNPC := spec.NPC[template]; hasNPC {
			selected[ident] = spec
		}
	}

	if a != nil {
		for _, actor := range a.ActorsInOrder() {
			f, hasF := fighters[actor.ID]
			tmpl := uint32(0)
			owner := actor.OwnerID
			if hasF && f.NPCTemplate != 0 {
				tmpl = uint32(f.NPCTemplate)
			} else if actor.NPCTemplateID != 0 {
				tmpl = uint32(actor.NPCTemplateID)
			} else if actor.OwnerID != 0 {
				tmpl = uint32(actor.TankID)
			}
			if hasF && f.OwnerID != 0 {
				owner = f.OwnerID
			}
			if tmpl != 0 && owner != 0 {
				ownedNPC(actor.ID, tmpl, owner)
			}
		}
	}
	for _, pkt := range packets {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 29 {
			ident := int(binary.LittleEndian.Uint32(pkt.Payload[4:8]))
			template := binary.LittleEndian.Uint32(pkt.Payload[8:12])
			owner := int(binary.LittleEndian.Uint32(pkt.Payload[25:29]))
			ownedNPC(ident, template, owner)
		}
	}

	viewerID := 1
	if viewer != nil {
		viewerID = viewer.ID
	}

	out := make([]Packet, len(packets))
	for i, pkt := range packets {
		out[i] = translateSkinPacket(pkt, selected, viewerID)
	}
	return out
}

func translateSkinPacket(pkt Packet, selected map[int]SkinEffectSpec, viewerID int) Packet {
	body := bytes.Clone(pkt.Payload)
	u32 := func(pos int) uint32 {
		return binary.LittleEndian.Uint32(body[pos : pos+4])
	}
	u16 := func(pos int) uint16 {
		return binary.LittleEndian.Uint16(body[pos : pos+2])
	}
	replace := func(pos int, owner int, kind string) {
		if pos+4 > len(body) {
			return
		}
		spec, ok := selected[owner]
		if !ok {
			return
		}
		var mapping map[uint32]uint32
		switch kind {
		case "skill":
			mapping = spec.Skill
		case "buff":
			mapping = spec.Buff
		case "scene":
			mapping = spec.Scene
		case "npc":
			mapping = spec.NPC
		}
		if len(mapping) == 0 {
			return
		}
		if mapped, found := mapping[u32(pos)]; found {
			binary.LittleEndian.PutUint32(body[pos:pos+4], mapped)
		}
	}
	tank := func(pos int) (int, bool) {
		if pos+24 > len(body) {
			return 0, false
		}
		nameLen := int(u16(pos + 22))
		pos += 24 + nameLen
		if pos+2 > len(body) {
			return 0, false
		}
		count := int(u16(pos))
		pos += 2
		if pos+count*13+20 > len(body) {
			return 0, false
		}
		for i := 0; i < count; i++ {
			replace(pos, int(u32(pos+9)), "buff")
			pos += 13
		}
		return pos + 20, true
	}

	switch pkt.MsgID {
	case protocol.MsgSBattleScene: // 1564
		pos := 0
		sizes := [10]int{12, 22, 22, 8, 8, 8, 4, 4, 4, 8}
		for index, size := range sizes {
			if pos+2 > len(body) {
				return pkt
			}
			count := int(u16(pos))
			pos += 2
			if pos+count*size > len(body) {
				return pkt
			}
			for j := 0; j < count; j++ {
				if index == 1 {
					replace(pos+18, int(u32(pos+4)), "skill")
				} else if index == 2 {
					replace(pos+8, int(u32(pos)), "skill")
				}
				pos += size
			}
		}
		if pos != len(body) {
			return pkt
		}
	case protocol.MsgSBattleBuffAdd: // 1558
		if len(body) < 17 {
			return pkt
		}
		replace(4, int(u32(13)), "buff")
	case protocol.MsgSBattleSpawnObj: // 1556
		if len(body) < 35 {
			return pkt
		}
		owner := int(u32(25))
		template := u32(8)
		kind := "scene"
		if spec, ok := selected[owner]; ok {
			if _, hasNPC := spec.NPC[template]; hasNPC {
				kind = "npc"
			}
		}
		replace(8, owner, kind)
		buffCount := int(u16(33))
		endPos := 35 + 13*buffCount
		if endPos > len(body) {
			return pkt
		}
		for pos := 35; pos < endPos; pos += 13 {
			caster := int(u32(pos + 9))
			// Existing Minion device snapshots put 3000 in casterId;
			// this is its self visual 335321, owned by the summoner.
			if template == 20007 && u32(pos) == 335321 && caster == 3000 {
				caster = owner
			}
			replace(pos, caster, "buff")
		}
	case protocol.MsgSBattleCooldown: // 1572
		if len(body) < 26 {
			return pkt
		}
		replace(0, int(u32(22)), "skill")
	case protocol.MsgSBattleCooldownChg: // 1579
		if len(body) < 4 {
			return pkt
		}
		replace(0, viewerID, "skill")
	case protocol.MsgSBattleInterrupt: // 1583
		if len(body) < 8 {
			return pkt
		}
		replace(4, int(u32(0)), "skill")
	case protocol.MsgSBattleSelfData: // 1550
		if len(body) < 24 {
			return pkt
		}
		owner := int(u32(0))
		pos, ok := tank(0)
		if !ok {
			return pkt
		}
		pos += 4 // fire interval / speed
		if pos+2 > len(body) {
			return pkt
		}
		count := int(u16(pos))
		pos += 2
		if pos+count*22 > len(body) {
			return pkt
		}
		for i := 0; i < count; i++ {
			replace(pos, owner, "skill")
			pos += 22
		}
	case protocol.MsgSBattleOtherList: // 1551
		if len(body) < 2 {
			return pkt
		}
		pos := 2
		count := int(u16(0))
		for i := 0; i < count; i++ {
			var ok bool
			pos, ok = tank(pos)
			if !ok {
				return pkt
			}
		}
	case protocol.MsgSBattleOtherEnter: // 1552
		if _, ok := tank(0); !ok {
			return pkt
		}
	default:
		return pkt
	}

	pkt.Payload = body
	return pkt
}
