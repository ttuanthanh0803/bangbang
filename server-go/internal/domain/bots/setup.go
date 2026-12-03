// Package bots implements custom/practice bot setup validation, 91 AI tank descriptors,
// and strict ADR-0008 room-scope isolation (custom setups apply ONLY to practice/custom rooms).
package bots

import (
	"errors"

	"github.com/bangbang/server-go/internal/domain/ranked"
)

const (
	// PolicyLegacy uses the historical combat AI.
	PolicyLegacy = "legacy"
	// PolicyElite uses PRO V3 combat AI.
	PolicyElite = "elite_v1"
)

// RoomScope identifies what kind of match/room is consuming a configuration.
type RoomScope string

const (
	// RoomScopePractice applies to local single-player training/practice rooms.
	RoomScopePractice RoomScope = "practice"
	// RoomScopeCustom applies to user-hosted custom rooms where /api/bots rules are allowed.
	RoomScopeCustom RoomScope = "custom"
	// RoomScopePublicPvP applies to public casual matchmaking rooms (custom /api/bots forbidden).
	RoomScopePublicPvP RoomScope = "public_pvp"
	// RoomScopeRanked applies to ranked rooms (custom /api/bots forbidden; PRO V3 determined by ELO).
	RoomScopeRanked RoomScope = "ranked"
)

// ModeMaps maps valid bot setup mode keys to their BattleMap IDs (matching bot_setup.MODE_MAPS).
var ModeMaps = map[string]int{
	"escort_bomb":      70,
	"death_city":       40,
	"death_mine":       30,
	"base_polar":       169,
	"base_ruins":       14,
	"base_mineral":     12,
	"base_town":        50,
	"pk_mine":          36,
	"pk_fortress":      35,
	"pk_polar":         34,
	"pk_lightning":     21,
	"pk_fastfood":      17,
	"pk_snow":          4,
	"pk_maya":          1,
	"occupy_quicksand": 170,
	"occupy_military":  37,
	"occupy_freight":   10,
	"occupy_tomb":      9,
	"occupy_desert":    7,
	"pk_robo":          19,
	"pk_cow":           20,
	"pk_totem":         18,
	"test":             101,
	"test_desert":      7,
}

// AITankDescriptor holds a native AI bot tank template ID and Vietnamese display name.
type AITankDescriptor struct {
	ID   int
	Name string
}

// aiTanksOrdered preserves the exact insertion order of bot_setup.AI_TANKS (91 tanks).
var aiTanksOrdered = []AITankDescriptor{
	{10000019, "Gundam"}, {10000001, "Iron Man"}, {10000056, "Quan Vũ"}, {10000031, "Captain"},
	{10000065, "Tiên Cá"}, {10000003, "Panda"}, {10000029, "Chopper"}, {10000032, "Teddy Bear"},
	{10000041, "Legolas"}, {10000063, "Thạch Sanh"}, {10000002, "Groot"}, {10000037, "Hồ Lô"},
	{10000073, "Baymax"}, {10000085, "Athena"}, {10000039, "Thor"}, {10000047, "Pikachu"},
	{10000043, "Thánh Gióng"}, {10000069, "Bò Cạp Độc"}, {10000089, "Star Lord"}, {10000034, "Hulk"},
	{10000036, "Ngộ Không"}, {10000046, "Luffy"}, {10000066, "Edwina Knight"}, {10000103, "Ngưu Ma Vương"},
	{10000067, "Triệu Vân"}, {10000075, "Lữ Bố"}, {10000077, "Zoro"}, {10000081, "Kiếm Thần"},
	{10000096, "Kirito"}, {10000099, "Hoa Mộc Lan"}, {10000045, "Bọt Biển"}, {10000074, "Điêu Thuyền"},
	{10000107, "Hikari"}, {10000086, "Cửu Vĩ Hồ"}, {10000106, "Elsa"}, {10000079, "Thủy Tinh"},
	{10000105, "Hỏa Thần"}, {10000112, "Chu Du"}, {10000058, "Medusa"}, {10000088, "Gilgamesh"},
	{10000098, "Tư Mã Ý"}, {10000008, "Spider Man"}, {10000100, "Black Panther"}, {10000078, "Mikasa"},
	{10000110, "Aquaman"}, {10000111, "Tsubasa"}, {10000048, "Sát thủ"}, {10000030, "Dark Knight"},
	{10000071, "Joker"}, {10000114, "Night Wing"}, {10000108, "Shadowblade"}, {10000038, "Ghost Rider"},
	{10000059, "Phượng Hoàng Lửa"}, {10000070, "Deadpool"}, {10000076, "Kaneki - Ghoul"}, {10000051, "Sơn Tinh"},
	{10000042, "Songoku"}, {10000064, "Ichigo"}, {10000062, "Optimus Prime"}, {10000082, "Na Tra"},
	{10000061, "Thiên Thần"}, {10000092, "Hades"}, {10000044, "Naruto"}, {10000093, "Sasuke"},
	{10000049, "Transformer"}, {10000053, "Superman"}, {10000090, "Natsu"}, {10000104, "Falcon"},
	{10000102, "Saitama"}, {10000033, "Pea Shooter"}, {10000101, "Sniper"}, {10000052, "Bí Ngô Vương"},
	{10000060, "Minion"}, {10000095, "Kurumi"}, {10000035, "Pegasus"}, {10000040, "Người Sói"},
	{10000072, "Apocalypse"}, {10000087, "Dương Tiễn"}, {10000050, "Thợ Săn Thời Gian"}, {10000109, "Thạch Thần"},
	{10000083, "Doctor Strange"}, {10000080, "Doraemon"}, {10000054, "Ông già Noel"}, {10000057, "Dracula"},
	{10000091, "Tào Tháo"}, {10000115, "Daredevil"}, {10000084, "Gia Cát Lượng"}, {10000055, "Kakashi"},
	{10000094, "Lạc Long Quân"}, {10000097, "Magneto"}, {10000113, "Nữ Thần Thời Gian"},
}

// Setup mirrors the persisted JSON schema for /api/bots/get and /api/bots/save.
type Setup struct {
	Mode              string `json:"mode"`
	Allies            []int  `json:"allies"`
	Enemies           []int  `json:"enemies"`
	QuanVuExecuteHint bool   `json:"quanvu_execute_hint"`
	BotGuild          bool   `json:"bot_guild"`
	BotCrystals       bool   `json:"bot_crystals"`
	BotMilitary       bool   `json:"bot_military"`
	BotAI             string `json:"bot_ai"`
	BotAIAllies       string `json:"bot_ai_allies"`
	BotAIEnemies      string `json:"bot_ai_enemies"`
}

// AITankNames returns the ordered display list of all 91 AI tank names.
func AITankNames() []string {
	out := make([]string, len(aiTanksOrdered))
	for i, entry := range aiTanksOrdered {
		out[i] = entry.Name
	}
	return out
}

// AITanks returns a copy of all 91 AI tank descriptors in deterministic order.
func AITanks() []AITankDescriptor {
	out := make([]AITankDescriptor, len(aiTanksOrdered))
	copy(out, aiTanksOrdered)
	return out
}

// ValidatePolicy ensures value is "legacy" or "elite_v1".
func ValidatePolicy(value string) (string, error) {
	if value != PolicyLegacy && value != PolicyElite {
		return "", errors.New("AI bot phải là Bot gốc hoặc Bot V3")
	}
	return value, nil
}

// DefaultSetup returns the standard pk_robo 5v5 level-5 legacy setup.
func DefaultSetup() Setup {
	return Setup{
		Mode:              "pk_robo",
		Allies:            []int{5, 5, 5, 5},
		Enemies:           []int{5, 5, 5, 5, 5},
		QuanVuExecuteHint: false,
		BotGuild:          false,
		BotCrystals:       false,
		BotMilitary:       false,
		BotAI:             PolicyLegacy,
		BotAIAllies:       PolicyLegacy,
		BotAIEnemies:      PolicyLegacy,
	}
}

// ValidateSetup normalizes and validates a Setup payload matching bot_setup.validate_setup.
func ValidateSetup(in Setup) (Setup, error) {
	if _, ok := ModeMaps[in.Mode]; !ok {
		return Setup{}, errors.New("chọn Chiếm cờ Việt Dã/Cổ Mộ/Trung Tâm Vận Chuyển/Quân Khu Tử Thần/Vùng Cát Lún, PK Băng Thiên Tuyết Địa, PK Maya, PK Robo, PK Dắt bò, PK Vật Tổ hoặc phòng thử tank")
	}
	if len(in.Allies) > 4 || len(in.Enemies) > 5 {
		return Setup{}, errors.New("mỗi bot cần cấp tank từ 1 đến 6; tối đa 5 xe mỗi phe")
	}
	for _, lvl := range in.Allies {
		if lvl < 1 || lvl > 6 {
			return Setup{}, errors.New("mỗi bot cần cấp tank từ 1 đến 6; tối đa 5 xe mỗi phe")
		}
	}
	for _, lvl := range in.Enemies {
		if lvl < 1 || lvl > 6 {
			return Setup{}, errors.New("mỗi bot cần cấp tank từ 1 đến 6; tối đa 5 xe mỗi phe")
		}
	}
	aiPolicy := in.BotAI
	if aiPolicy == "" {
		aiPolicy = PolicyLegacy
	}
	if _, err := ValidatePolicy(aiPolicy); err != nil {
		return Setup{}, err
	}
	aiAllies := in.BotAIAllies
	if aiAllies == "" {
		aiAllies = aiPolicy
	}
	if _, err := ValidatePolicy(aiAllies); err != nil {
		return Setup{}, err
	}
	aiEnemies := in.BotAIEnemies
	if aiEnemies == "" {
		aiEnemies = aiPolicy
	}
	if _, err := ValidatePolicy(aiEnemies); err != nil {
		return Setup{}, err
	}

	out := Setup{
		Mode:              in.Mode,
		Allies:            append([]int{}, in.Allies...),
		Enemies:           append([]int{}, in.Enemies...),
		QuanVuExecuteHint: in.QuanVuExecuteHint,
		BotGuild:          in.BotGuild,
		BotCrystals:       in.BotCrystals,
		BotMilitary:       in.BotMilitary,
		BotAI:             aiPolicy,
		BotAIAllies:       aiAllies,
		BotAIEnemies:      aiEnemies,
	}
	if out.Mode == "test_desert" {
		out.Allies = []int{}
		out.Enemies = []int{6, 6, 6, 6, 6}
	}
	return out, nil
}

// EffectiveRoomSetup enforces ADR-0008 scoping: custom setups saved via /api/bots/save
// apply ONLY to practice or custom rooms and NEVER affect Ranked or Public PvP rooms.
func EffectiveRoomSetup(scope RoomScope, ownerRating int, saved Setup) Setup {
	switch scope {
	case RoomScopePractice, RoomScopeCustom:
		valid, err := ValidateSetup(saved)
		if err == nil {
			return valid
		}
		return DefaultSetup()
	case RoomScopeRanked:
		policy := ranked.AIPolicyForRating(ownerRating)
		base := DefaultSetup()
		base.BotAI = policy
		base.BotAIAllies = policy
		base.BotAIEnemies = policy
		return base
	default:
		return DefaultSetup()
	}
}
