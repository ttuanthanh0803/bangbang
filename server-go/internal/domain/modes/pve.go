package modes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// =============================================================================
// PvE Catalog (server/domain/modes/pve_catalog.py)
// =============================================================================

var (
	// Chapter1Maps lists the 5 normal-only maps of Chapter 1.
	Chapter1Maps = []int{201, 204, 205, 203, 206}
	// Chapter2Maps lists Chapter 2 maps.
	Chapter2Maps = []int{211, 212, 213, 401, 402, 403}
	// Chapter3Maps lists Chapter 3 maps.
	Chapter3Maps = []int{404, 405, 406, 301, 302, 303}
	// Chapter4Maps lists Chapter 4 maps.
	Chapter4Maps = []int{701, 702, 703, 304, 305, 306}
	// Chapter5Maps lists Chapter 5 maps.
	Chapter5Maps = []int{501, 502, 503, 504, 505, 506}
	// Chapter6Maps lists Chapter 6 maps.
	Chapter6Maps = []int{601, 602, 603, 30101, 30102, 30103}
	// Chapter7Maps lists Chapter 7 maps.
	Chapter7Maps = []int{31201, 31202, 31203, 31301, 31302, 31303}
	// Chapter8Maps lists Chapter 8 maps.
	Chapter8Maps = []int{31401, 31402, 31403, 31501, 31502, 31503}
	// Chapter9Maps lists Chapter 9 maps.
	Chapter9Maps = []int{31601, 31602}

	// PvEMaps lists all 49 canonical solo PvE layouts in unlock order.
	PvEMaps = func() []int {
		all := make([]int, 0, 49)
		all = append(all, Chapter1Maps...)
		all = append(all, Chapter2Maps...)
		all = append(all, Chapter3Maps...)
		all = append(all, Chapter4Maps...)
		all = append(all, Chapter5Maps...)
		all = append(all, Chapter6Maps...)
		all = append(all, Chapter7Maps...)
		all = append(all, Chapter8Maps...)
		all = append(all, Chapter9Maps...)
		return all
	}()

	// HardToNormalMap maps the 44 hero/hard map IDs to their canonical normal layout ID.
	HardToNormalMap = map[int]int{
		5211: 211, 5212: 212, 5213: 213,
		5401: 401, 5402: 402, 5403: 403,
		5404: 404, 5405: 405, 5406: 406,
		5301: 301, 5302: 302, 5303: 303,
		5701: 701, 5702: 702, 5703: 703,
		5304: 304, 5305: 305, 5306: 306,
		5501: 501, 5502: 502, 5503: 503,
		5504: 504, 5505: 505, 5506: 506,
		5601: 601, 5602: 602, 5603: 603,
		31101: 30101, 31102: 30102, 31103: 30103,
		32201: 31201, 32202: 31202, 32203: 31203,
		32301: 31301, 32302: 31302, 32303: 31303,
		32401: 31401, 32402: 31402, 32403: 31403,
		32501: 31501, 32502: 31502, 32503: 31503,
		32601: 31601, 32602: 31602,
	}

	// NormalToHardMap maps canonical normal map IDs to their hard alias.
	NormalToHardMap = func() map[int]int {
		out := make(map[int]int, len(HardToNormalMap))
		for hard, normal := range HardToNormalMap {
			out[normal] = hard
		}
		return out
	}()

	// PvECityIDs maps canonical PvE map IDs to CityTemplate IDs.
	PvECityIDs = map[int]int{
		201: 10100, 204: 10200, 205: 10300, 203: 10400, 206: 10500,
		211: 20100, 212: 20200, 213: 20300, 401: 20400, 402: 20500, 403: 20600,
		404: 30100, 405: 30200, 406: 30300, 301: 30400, 302: 30500, 303: 30600,
		701: 40100, 702: 40200, 703: 40300, 304: 40400, 305: 40500, 306: 40600,
		501: 50100, 502: 50200, 503: 50300, 504: 50400, 505: 50500, 506: 50600,
		601: 60100, 602: 60200, 603: 60300, 30101: 60400, 30102: 60500, 30103: 60600,
		31201: 70100, 31202: 70200, 31203: 70300, 31301: 70400, 31302: 70500, 31303: 70600,
		31401: 80100, 31402: 80200, 31403: 80300, 31501: 80400, 31502: 80500, 31503: 80600,
		31601: 90100, 31602: 90200,
	}

	// PvENames maps canonical PvE map IDs to their Vietnamese display names.
	PvENames = map[int]string{
		201: "Lính đánh thuê gian ác", 204: "Đột kích sấm sét", 205: "Trận chiến quyết liệt",
		203: "Mỏ vàng", 206: "Anh hùng cứu mỹ nhân",
		211: "Thoát khỏi trại giam", 212: "Nhảy vực cầu sinh", 213: "Thoát khỏi miệng hổ",
		401: "Tàu ngầm đáng sợ", 402: "Con đường dũng sĩ", 403: "Nhện đấu Tank Siêu Cấp",
		404: "Truy kích cường địch", 405: "Bảo vệ cầu", 406: "Xe lửa cuồng bạo",
		301: "Cuộc chiến bờ biển", 302: "Phá hủy đạn đạo", 303: "Chiến hạm trọng yếu",
		701: "Sân bay gặp nạn", 702: "Nhà ga phục kích", 703: "Chiến hạm cuồng phong",
		304: "Rừng dã chiến", 305: "Công xưởng tank", 306: "Tank cuồng bạo",
		501: "Người ngoài hành tinh xâm lược", 502: "Giải cứu sinh tử", 503: "Thu hồi trạm không gian",
		504: "Phản công tuyệt địa", 505: "Đại chiến người ngoài hành tinh", 506: "Trận chiến thủ lĩnh",
		601: "Giải cứu nữ vương", 602: "Thu hồi động cơ", 603: "Chiến binh Sith",
		30101: "Người phán quyết", 30102: "Behemoth Tinh Không", 30103: "Bá Tước Dooku",
		31201: "Resident Evil", 31202: "Tìm kiếm bệnh dịch", 31203: "Lính sinh hóa",
		31301: "Thành phố chết", 31302: "Red Bee", 31303: "Sống hay chết",
		31401: "Hoang mạc chết chóc", 31402: "Căn cứ hoang mạc", 31403: "Bình minh đẫm máu",
		31501: "Trở lại thành phố", 31502: "Bóng ma căn cứ", 31503: "Nguồn gốc tận thế",
		31601: "Mê cung kinh hoàng", 31602: "Nữ thần báo thù",
	}

	pveMapIndex = func() map[int]int {
		idx := make(map[int]int, len(PvEMaps))
		for i, m := range PvEMaps {
			idx[m] = i
		}
		return idx
	}()
)

// TeamPvECity describes a guild team PvE (CITY_HERO) stage and its canonical boss map alias.
type TeamPvECity struct {
	CityID       int
	NormalMapID  int
	HardMapID    int
	MinTeamLevel int
	CanonicalMap int
}

// TeamPvECities lists the three guild team PvE stages from CityTemplate_table.xml.
var TeamPvECities = []TeamPvECity{
	{CityID: 30701, NormalMapID: 13101, HardMapID: 14101, MinTeamLevel: 1, CanonicalMap: 303},
	{CityID: 40701, NormalMapID: 23101, HardMapID: 24101, MinTeamLevel: 2, CanonicalMap: 306},
	{CityID: 50701, NormalMapID: 33101, HardMapID: 34101, MinTeamLevel: 3, CanonicalMap: 506},
}

// TeamPvEMinLevel returns the required guild team level for a CITY_HERO map ID.
func TeamPvEMinLevel(mapID int) (int, bool) {
	for _, tc := range TeamPvECities {
		if mapID == tc.NormalMapID || mapID == tc.HardMapID {
			return tc.MinTeamLevel, true
		}
	}
	return 0, false
}

// ResolvePvERequest returns (canonicalMapID, difficulty) or an error for unsupported maps.
func ResolvePvERequest(mapID int) (int, int, error) {
	if _, ok := pveMapIndex[mapID]; ok {
		return mapID, 0, nil
	}
	if normal, ok := HardToNormalMap[mapID]; ok {
		return normal, 1, nil
	}
	for _, tc := range TeamPvECities {
		if mapID == tc.NormalMapID {
			return tc.CanonicalMap, 0, nil
		}
		if mapID == tc.HardMapID {
			return tc.CanonicalMap, 1, nil
		}
	}
	return 0, 0, fmt.Errorf("unsupported pve map %d", mapID)
}

// ChapterForMap returns the chapter number (1..9) for a canonical PvE map ID, or 0 if unknown.
func ChapterForMap(mapID int) int {
	city, ok := PvECityIDs[mapID]
	if !ok {
		return 0
	}
	return city / 10000
}

// =============================================================================
// PvE Stamina & Progress (pve_stamina.py & pve_progress.py)
// =============================================================================

const (
	PvEBuyThewCost       = 1
	PvEBuyThewGain       = 100
	PvEMaxThew           = 32767
	DefaultPvEThewCost   = 10
	PvERewardSecondPetID = 4300000
)

// PvERewardV3Items lists the V3 item template IDs awarded on PvE win.
var PvERewardV3Items = []int{3700002, 3700002, 3800001, 3800002, 4400001, 4400002, 3900002, 4000001}

// PvEStaminaState tracks a profile's stamina (thew) and tickets.
type PvEStaminaState struct {
	Thew    int
	ThewBuy int
	ThewVIP int
	Tickets int
}

// CheckPvEEntryStamina validates that the player has sufficient stamina for a PvE run.
func CheckPvEEntryStamina(st PvEStaminaState, cost int) error {
	if st.Thew < 0 || st.Thew > PvEMaxThew || st.ThewBuy < 0 || st.ThewBuy > PvEMaxThew || st.ThewVIP < 0 || st.ThewVIP > PvEMaxThew {
		return errors.New("pve stamina out of native bounds")
	}
	if cost < 0 {
		return errors.New("negative stamina cost")
	}
	if st.Thew < cost {
		return fmt.Errorf("insufficient stamina: have %d, need %d", st.Thew, cost)
	}
	return nil
}

// PvEMapProgress tracks clears and best grade for a single PvE stage.
type PvEMapProgress struct {
	Clears    int `json:"clears"`
	BestGrade int `json:"best_grade"`
}

// PvEProgress tracks a profile's overall PvE progression across Chapters 1-9.
type PvEProgress struct {
	Clears           int                    `json:"clears"`
	BestGrade        int                    `json:"best_grade"`
	SecondPetEarned  bool                   `json:"second_pet_earned"`
	SecondPetPending bool                   `json:"second_pet_pending"`
	PendingV3        int                    `json:"pending_v3"`
	Maps             map[int]PvEMapProgress `json:"maps"`
	HardMaps         map[int]PvEMapProgress `json:"hard_maps"`
	LastRun          string                 `json:"last_run"`
}

// MapProgress returns progress for a canonical mapID and difficulty (0=normal, 1=hard).
func (p PvEProgress) MapProgress(mapID, difficulty int) PvEMapProgress {
	if difficulty != 0 {
		if p.HardMaps == nil {
			return PvEMapProgress{}
		}
		return p.HardMaps[mapID]
	}
	if mapID == 201 {
		return PvEMapProgress{Clears: p.Clears, BestGrade: p.BestGrade}
	}
	if p.Maps == nil {
		return PvEMapProgress{}
	}
	return p.Maps[mapID]
}

// IsPvEMapUnlocked reports whether requestedMapID is unlocked under sequential chapter rules.
func IsPvEMapUnlocked(p PvEProgress, requestedMapID int) bool {
	normal, difficulty, err := ResolvePvERequest(requestedMapID)
	if err != nil {
		return false
	}
	if difficulty != 0 {
		return p.MapProgress(normal, 0).Clears > 0
	}
	if normal == 201 {
		return true
	}
	idx, ok := pveMapIndex[normal]
	if !ok || idx == 0 {
		return false
	}
	prev := PvEMaps[idx-1]
	return p.MapProgress(prev, 0).Clears > 0
}

// CityRecordBytes encodes a single 18-byte PvE city record.
// Locked stages use flags=0 (clearing ENABLE) so the Flash client grays them out.
func CityRecordBytes(clears, bestGrade, mapID int, unlocked bool, hardClears, hardGrade int) []byte {
	return cityRecordBytesForCityID(PvECityIDs[mapID], clears, bestGrade, unlocked, hardClears, hardGrade)
}

func cityRecordBytesForCityID(cityID, clears, bestGrade int, unlocked bool, hardClears, hardGrade int) []byte {
	flags := uint32(0)
	if unlocked {
		flags = 15
	}
	if clears > 0 {
		flags |= 16
	}
	if hardClears > 0 {
		flags |= 32
	}
	buf := make([]byte, 18)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(cityID))
	binary.LittleEndian.PutUint32(buf[4:8], flags)
	buf[8] = uint8(bestGrade)
	buf[9] = uint8(hardGrade)
	return buf
}

// CityBodyPacket encodes S1303 city unlock/progress packet across all 49 PvE maps.
func CityBodyPacket(p PvEProgress) (uint16, []byte) {
	return encodeCityBodyPacket(p, false, 0, false)
}

// CityBodyPacketWithTeamPvE encodes S1303 across all 49 PvE maps plus the 3 CITY_HERO team PvE nodes.
func CityBodyPacketWithTeamPvE(p PvEProgress, teamPvEOpen bool, teamLevel int) (uint16, []byte) {
	return encodeCityBodyPacket(p, teamPvEOpen, teamLevel, true)
}

func encodeCityBodyPacket(p PvEProgress, teamPvEOpen bool, teamLevel int, includeTeamPvE bool) (uint16, []byte) {
	total := len(PvEMaps)
	if includeTeamPvE {
		total += len(TeamPvECities)
	}
	buf := make([]byte, 2, 2+total*18)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(total))
	for _, m := range PvEMaps {
		norm := p.MapProgress(m, 0)
		if norm.BestGrade > 5 {
			norm.BestGrade = 5
		}
		var hard PvEMapProgress
		if _, hasHard := NormalToHardMap[m]; hasHard {
			hard = p.MapProgress(m, 1)
		}
		rec := CityRecordBytes(norm.Clears, norm.BestGrade, m, IsPvEMapUnlocked(p, m), hard.Clears, hard.BestGrade)
		buf = append(buf, rec...)
	}
	if includeTeamPvE {
		for _, tc := range TeamPvECities {
			unlocked := teamPvEOpen && teamLevel >= tc.MinTeamLevel
			rec := cityRecordBytesForCityID(tc.CityID, 0, 0, unlocked, 0, 0)
			buf = append(buf, rec...)
		}
	}
	return 1303, buf
}

// CapPvEGradesForDifficulty caps Normal-mode PvE grades at S (5); Hard mode allows up to SSS (7).
func CapPvEGradesForDifficulty(grades [5]int, difficulty int) [5]int {
	if difficulty != 0 {
		return grades
	}
	for i := range grades {
		if grades[i] > 5 {
			grades[i] = 5
		}
	}
	return grades
}

// =============================================================================
// PvE Scoring & Grading (pve_scoring.py & pve_rules.py)
// =============================================================================

// PvEScoringPolicy is the M29 frozen scoring policy identifier.
const PvEScoringPolicy = "m29_helper_weighted_v1"

// PvEScoringProfile captures the frozen run parameters used for M29 PvE grading.
type PvEScoringProfile struct {
	MapID            int
	RequestedMapID   int
	Difficulty       int
	HelperPower      int
	RecommendedPower int
	TargetSeconds    int
}

// PvEMetricsInput provides the match outcome values for PvE grading.
type PvEMetricsInput struct {
	Won            bool
	Damage         int64
	DamageTotal    int64
	Deaths         int
	ElapsedSeconds int
}

// PvEComponentPoints breaks down the M29 scoring points.
type PvEComponentPoints struct {
	Helper int `json:"helper"`
	Harm   int `json:"harm"`
	Dead   int `json:"dead"`
	Time   int `json:"time"`
}

// PvEMetricsResult contains the deterministic M29 PvE evaluation output.
type PvEMetricsResult struct {
	Points          int                `json:"points"`
	EligibleSSS     bool               `json:"eligible_sss"`
	Grades          [5]int             `json:"grades"`
	ComponentPoints PvEComponentPoints `json:"component_points"`
}

type gradeThreshold struct {
	limit  int
	grade  int
	points int
}

var (
	helperRules = []gradeThreshold{
		{125, 7, 20}, {100, 6, 18}, {80, 5, 14}, {50, 4, 10}, {0, 3, 5},
	}
	harmRules = []gradeThreshold{
		{85, 5, 35}, {65, 4, 25}, {0, 3, 10},
	}
	deadRules = []gradeThreshold{
		{0, 5, 25}, {1, 4, 12}, {2, 3, 0},
	}
	timeRules = []gradeThreshold{
		{100, 5, 20}, {150, 4, 16}, {200, 3, 8},
	}
	totalRules = [][2]int{
		{90, 7}, {80, 6}, {65, 5}, {50, 4}, {0, 3},
	}
)

// EvaluatePvEMetrics computes the exact M29 PvE grades matching pve_scoring.metrics.
func EvaluatePvEMetrics(profile PvEScoringProfile, in PvEMetricsInput) PvEMetricsResult {
	totalHP := in.DamageTotal
	if totalHP < 0 {
		totalHP = 0
	}
	damage := in.Damage
	if damage < 0 {
		damage = 0
	}
	if damage > totalHP {
		damage = totalHP
	}

	helperGrade, helperPoints := 3, 0
	if profile.HelperPower > 0 {
		for _, r := range helperRules {
			if profile.HelperPower*100 >= profile.RecommendedPower*r.limit {
				helperGrade, helperPoints = r.grade, r.points
				break
			}
		}
	}

	harmGrade, harmPoints := 3, 10
	for _, r := range harmRules {
		if (totalHP > 0 && damage*100 >= totalHP*int64(r.limit)) || r.limit == 0 {
			harmGrade, harmPoints = r.grade, r.points
			break
		}
	}

	deadGrade, deadPoints := 3, 0
	for i, r := range deadRules {
		if in.Deaths <= r.limit || i == len(deadRules)-1 {
			deadGrade, deadPoints = r.grade, r.points
			break
		}
	}

	timeGrade, timePoints := 3, 0
	for _, r := range timeRules {
		if in.ElapsedSeconds*100 <= profile.TargetSeconds*r.limit {
			timeGrade, timePoints = r.grade, r.points
			break
		}
	}

	points := helperPoints + harmPoints + deadPoints + timePoints
	eligibleSSS := in.Won &&
		totalHP > 0 &&
		damage*100 >= totalHP*85 &&
		in.Deaths <= 0 &&
		in.ElapsedSeconds*100 <= profile.TargetSeconds*150

	totalGrade := 3
	for _, r := range totalRules {
		if points >= r[0] {
			totalGrade = r[1]
			break
		}
	}
	if !eligibleSSS && totalGrade > 6 {
		totalGrade = 6
	}

	var grades [5]int
	outPoints := 0
	if in.Won {
		grades = [5]int{totalGrade, harmGrade, deadGrade, timeGrade, helperGrade}
		outPoints = points
	}

	return PvEMetricsResult{
		Points:      outPoints,
		EligibleSSS: eligibleSSS,
		Grades:      grades,
		ComponentPoints: PvEComponentPoints{
			Helper: helperPoints,
			Harm:   harmPoints,
			Dead:   deadPoints,
			Time:   timePoints,
		},
	}
}

// EvaluateLegacyPvE computes the pre-M29 legacy 5-tuple grades matching pve_rules.evaluation.
func EvaluateLegacyPvE(won bool, elapsed int, damage, damageTotal int64, deaths int) [5]int {
	if !won {
		return [5]int{}
	}
	timeGrade := 3
	for _, pair := range [][2]int{{180, 7}, {300, 6}, {480, 5}, {720, 4}} {
		if elapsed <= pair[0] {
			timeGrade = pair[1]
			break
		}
	}
	if damageTotal <= 0 {
		damageTotal = 1950
	}
	harmGrade := 3
	for _, pair := range [][2]int{{100, 7}, {85, 6}, {65, 5}, {40, 4}} {
		if damage*100 >= damageTotal*int64(pair[0]) {
			harmGrade = pair[1]
			break
		}
	}
	deadIdx := deaths
	if deadIdx < 0 {
		deadIdx = 0
	}
	if deadIdx > 2 {
		deadIdx = 2
	}
	deadGrade := [3]int{7, 5, 3}[deadIdx]
	avg := (timeGrade + harmGrade + deadGrade) / 3
	return [5]int{avg, harmGrade, deadGrade, timeGrade, 0}
}

// =============================================================================
// PvE Chapters 1-9 State, Waves, Bosses, Hazards & NPC Behavior
// =============================================================================

// PvESpawnEntry represents a scheduled NPC wave spawn in a PvE run.
type PvESpawnEntry struct {
	Point      int
	Template   int
	IsBoss     bool
	SpawnDueAt arena.Deadline
}

// PvEState tracks live PvE chapter progression, player lives, scheduled waves, and damage ledger.
type PvEState struct {
	MapID           int
	Chapter         int
	Stage           string
	Triggered       bool
	Lives           int
	Finished        bool
	Winner          int
	Damage          int64
	DamageDec       *apd.Decimal
	DamageTotal     int64
	Stats           [21]int32
	Spawns          []PvESpawnEntry
	OpenDoors       map[int]bool
	BarriersRemoved map[int]bool

	Begin      arena.Deadline
	End        arena.Deadline
	IntroUntil arena.Deadline
}

// InstallPvE initializes a PvEState for mapID at nowMS.
func InstallPvE(mapID int, nowMS int64) *PvEState {
	ready := nowMS + 3000
	ch := ChapterForMap(mapID)
	if ch == 0 {
		ch = 1
	}
	st := &PvEState{
		MapID:           mapID,
		Chapter:         ch,
		Stage:           "ambush",
		Lives:           3,
		OpenDoors:       make(map[int]bool),
		BarriersRemoved: make(map[int]bool),
	}
	st.Begin.Set(ready)
	st.End.Set(ready + 900000)
	st.IntroUntil.Set(ready)
	return st
}

// RegisterDeadlines registers all PvEState deadlines with an Arena registry.
func (p *PvEState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if p == nil || reg == nil {
		return
	}
	reg.Register(&p.Begin, &p.End, &p.IntroUntil)
	for i := range p.Spawns {
		reg.Register(&p.Spawns[i].SpawnDueAt)
	}
}

// ScheduleWave adds a delayed NPC spawn at nowMS + delayMS.
func (p *PvEState) ScheduleWave(point, template int, isBoss bool, delayMS, nowMS int64) {
	entry := PvESpawnEntry{
		Point:    point,
		Template: template,
		IsBoss:   isBoss,
	}
	entry.SpawnDueAt.Set(nowMS + delayMS)
	p.Spawns = append(p.Spawns, entry)
}

// TickPvE advances scheduled wave spawns and returns spawns due at nowMS.
func TickPvE(p *PvEState, nowMS int64) []PvESpawnEntry {
	if p.Finished || nowMS < p.IntroUntil.AtMS {
		return nil
	}
	var due []PvESpawnEntry
	rem := make([]PvESpawnEntry, 0, len(p.Spawns))
	for _, sp := range p.Spawns {
		if sp.SpawnDueAt.Due(nowMS) {
			due = append(due, sp)
		} else {
			rem = append(rem, sp)
		}
	}
	p.Spawns = rem
	return due
}

// OnPvEPlayerDeath decrements lives and returns true if the match is lost (0 lives).
func (p *PvEState) OnPvEPlayerDeath() bool {
	if p.Finished {
		return false
	}
	p.Lives--
	if p.Lives <= 0 {
		p.Lives = 0
		p.Finished = true
		p.Winner = 2
		return true
	}
	return false
}

// PvENpcBehavior implements arena.TankBehavior for PvE mobs and chapter bosses
// using arena.RoboBehavior and registered arena.Deadline timers.
type PvENpcBehavior struct {
	arena.RoboBehavior
	Chapter    int
	IsBoss     bool
	Unscored   bool
	CycleAt    arena.Deadline
	CycleMS    int64 `arena:"non_deadline"`
	Phase      int
	RoutePoint int
	RouteQueue []geometry.IntPoint
}

// RegisterDeadlines registers PvENpcBehavior deadlines with an Arena registry.
func (b *PvENpcBehavior) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if b == nil || reg == nil {
		return
	}
	reg.Register(&b.NextShot, &b.CycleAt)
}

// Update advances PvE NPC boss/mob phase cycles and delegates auto-attack to RoboBehavior.
func (b *PvENpcBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive {
		return
	}
	if b.IsBoss && b.CycleMS > 0 && b.CycleAt.Due(nowMS) {
		b.Phase++
		b.CycleAt.Set(nowMS + b.CycleMS)
	}
	b.RoboBehavior.Update(a, self, nowMS)
}

// ChapterBossTemplates returns the primary boss NPC templates for each PvE chapter (1-9).
func ChapterBossTemplates() map[int][]int {
	return map[int][]int{
		1: {226, 233, 1120},
		2: {413, 422, 614, 625, 633},
		3: {322, 346, 347, 359, 1430, 1437},
		4: {1331, 1332, 2610, 2641},
		5: {515, 566},
		6: {710, 715, 3110108, 3110211, 3110312},
		7: {3120106, 3120209, 3120309, 3130209, 3130313},
		8: {3140111, 3140209, 3140314, 3150109, 3150208, 3150314},
		9: {3160111, 3160211},
	}
}

// SortedPvEMapIDs returns a sorted copy of all 49 canonical PvE map IDs.
func SortedPvEMapIDs() []int {
	out := make([]int, len(PvEMaps))
	copy(out, PvEMaps)
	sort.Ints(out)
	return out
}

// PvEStarsBreakdown breaks down the 3 PvE star criteria.
type PvEStarsBreakdown struct {
	Stars         int
	TimeCondition bool
	HarmCondition bool
	DeadCondition bool
}

// ComputePvEStars computes 0..3 stars for a PvE run matching Python pve_scoring.py.
func ComputePvEStars(won bool, elapsedSec, targetSec int, damage, totalHP int64, deaths int) PvEStarsBreakdown {
	if !won {
		return PvEStarsBreakdown{}
	}
	timeCond := targetSec <= 0 || int64(elapsedSec)*100 <= int64(targetSec)*150
	harmCond := totalHP <= 0 || damage*100 >= totalHP*85
	deadCond := deaths <= 0
	stars := 0
	if timeCond {
		stars++
	}
	if harmCond {
		stars++
	}
	if deadCond {
		stars++
	}
	return PvEStarsBreakdown{
		Stars:         stars,
		TimeCondition: timeCond,
		HarmCondition: harmCond,
		DeadCondition: deadCond,
	}
}

// CheckAmbushTrigger triggers the Map 201 ambush wave when a player enters [840..1296, 1464..1632].
func (p *PvEState) CheckAmbushTrigger(x, y int, nowMS int64) bool {
	if p.Triggered || p.Finished || p.MapID != 201 {
		return false
	}
	if x >= 840 && x <= 840+456 && y >= 1464 && y <= 1464+168 {
		p.Triggered = true
		p.ScheduleWave(27, 1109, false, 0, nowMS)
		return true
	}
	return false
}

// IsBarrierOpen reports whether barrier/door instance id has been opened.
func (p *PvEState) IsBarrierOpen(id int) bool {
	if p.BarriersRemoved != nil && p.BarriersRemoved[id] {
		return true
	}
	return p.OpenDoors != nil && p.OpenDoors[id]
}

// OnPvENpcDeath handles ambush/boss death transitions and returns opened barrier IDs and match win flag.
func (p *PvEState) OnPvENpcDeath(template, point int, nowMS int64) ([]int, bool) {
	if p.Finished {
		return nil, false
	}
	if p.MapID == 201 && template == 1109 && point == 27 && p.Stage == "ambush" {
		barriers := []int{22, 23, 24}
		if p.BarriersRemoved == nil {
			p.BarriersRemoved = make(map[int]bool)
		}
		for _, id := range barriers {
			p.BarriersRemoved[id] = true
		}
		p.Stage = "boss"
		p.ScheduleWave(10, 1102, false, 1000, nowMS)
		p.ScheduleWave(12, 1102, false, 1000, nowMS)
		p.ScheduleWave(10, 1115, false, 2000, nowMS)
		p.ScheduleWave(12, 1115, false, 2000, nowMS)
		p.ScheduleWave(6, 1120, true, 5000, nowMS)
		return barriers, false
	}
	for _, tpl := range ChapterBossTemplates()[p.Chapter] {
		if tpl == template {
			p.Finished = true
			p.Winner = 1
			return nil, true
		}
	}
	return nil, false
}

// OnPvEPlayerDeathWithPacket decrements lives and builds the S1560 respawn/lives packet.
func (p *PvEState) OnPvEPlayerDeathWithPacket(acctID uint32) ([]byte, bool) {
	lost := p.OnPvEPlayerDeath()
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint32(buf[0:4], acctID)
	buf[4] = 5
	binary.LittleEndian.PutUint32(buf[5:9], uint32(int32(p.Lives)))
	return buf, lost
}

// PvEAwardEntry represents an item reward entry for PvE settlement.
type PvEAwardEntry struct {
	TemplateID int
	Count      int
}

// PvERewardItems returns the item drops for a PvE match.
func PvERewardItems(won, isV3, secondPet bool) []PvEAwardEntry {
	if !won {
		return nil
	}
	if !isV3 {
		return []PvEAwardEntry{
			{TemplateID: 3700002, Count: 2},
			{TemplateID: 3800001, Count: 1},
		}
	}
	items := []PvEAwardEntry{
		{TemplateID: 3700002, Count: 2},
		{TemplateID: 3800001, Count: 1},
		{TemplateID: 3800002, Count: 1},
		{TemplateID: 4400001, Count: 1},
		{TemplateID: 4400002, Count: 1},
		{TemplateID: 3900002, Count: 1},
		{TemplateID: 4000001, Count: 1},
	}
	if secondPet {
		items = append(items, PvEAwardEntry{TemplateID: PvERewardSecondPetID, Count: 1})
	}
	return items
}

// EncodePvERewardPacket builds S1104 (MsgSSettleAward).
func EncodePvERewardPacket(won, isV3, secondPet bool) (uint16, []byte) {
	items := PvERewardItems(won, isV3, secondPet)
	buf := make([]byte, 28+len(items)*8+13)
	binary.LittleEndian.PutUint32(buf[0:4], 1)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[26:28], uint16(len(items)))
	off := 28
	for _, it := range items {
		binary.LittleEndian.PutUint32(buf[off:off+4], uint32(it.TemplateID))
		binary.LittleEndian.PutUint32(buf[off+4:off+8], uint32(it.Count))
		off += 8
	}
	buf[off+8] = 1
	return 1104, buf
}

// EncodePvESettlementPacket builds S1708 (MsgSBattleSettlement) for PvE.
func EncodePvESettlementPacket(
	sceneID, mapID, elapsed uint32,
	winner, campCount uint8,
	acctID, tankID uint32,
	tankLevel uint8,
	stats [21]int32,
	won bool,
	grades [5]int,
	matchUUID string,
) (uint16, []byte) {
	return EncodePvESettlementPacketWithLives(
		sceneID, mapID, elapsed, winner, campCount, 0, acctID, tankID, tankLevel, stats, won, grades, matchUUID,
	)
}

// EncodePvESettlementPacketWithLives builds S1708 (MsgSBattleSettlement) for PvE including remaining lives.
func EncodePvESettlementPacketWithLives(
	sceneID, mapID, elapsed uint32,
	winner, campCount uint8,
	lives int16,
	acctID, tankID uint32,
	tankLevel uint8,
	stats [21]int32,
	won bool,
	grades [5]int,
	matchUUID string,
) (uint16, []byte) {
	buf := make([]byte, 21+126+41+len(matchUUID))
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], mapID)
	binary.LittleEndian.PutUint32(buf[8:12], elapsed)
	buf[12] = 4
	buf[13] = winner
	buf[14] = 1
	binary.LittleEndian.PutUint16(buf[15:17], uint16(lives))
	binary.LittleEndian.PutUint16(buf[19:21], 1)

	row := buf[21 : 21+126]
	binary.LittleEndian.PutUint32(row[0:4], acctID)
	binary.LittleEndian.PutUint32(row[4:8], tankID)
	binary.LittleEndian.PutUint16(row[8:10], 21)
	for i := 0; i < 21; i++ {
		binary.LittleEndian.PutUint32(row[10+i*4:14+i*4], uint32(stats[i]))
	}
	if won {
		row[107] = 1
	}
	row[110] = tankLevel
	row[111] = campCount
	row[112] = 1
	for i := 0; i < 5; i++ {
		row[121+i] = uint8(grades[i])
	}

	tail := buf[21+126:]
	binary.LittleEndian.PutUint32(tail[2:6], math.Float32bits(1.0))
	binary.LittleEndian.PutUint32(tail[6:10], math.Float32bits(1.0))
	binary.LittleEndian.PutUint16(tail[39:41], uint16(len(matchUUID)))
	copy(tail[41:], matchUUID)
	return 1708, buf
}

// EncodePvEExitEndPacket builds S1707 (MsgSBattleExitEnd).
func EncodePvEExitEndPacket(sceneID, acctID uint32) (uint16, []byte) {
	buf := make([]byte, 20)
	binary.LittleEndian.PutUint32(buf[4:8], sceneID)
	binary.LittleEndian.PutUint32(buf[8:12], acctID)
	binary.LittleEndian.PutUint32(buf[12:16], 1)
	return 1707, buf
}

// CityUpdatePacket builds S1304 (MsgSCityUpdate).
func CityUpdatePacket(p PvEProgress) (uint16, []byte) {
	_, body := CityBodyPacket(p)
	return 1304, body
}

// CityUpdatePacketWithTeamPvE builds S1304 (MsgSCityUpdate) including the 3 CITY_HERO team PvE nodes.
func CityUpdatePacketWithTeamPvE(p PvEProgress, teamPvEOpen bool, teamLevel int) (uint16, []byte) {
	_, body := CityBodyPacketWithTeamPvE(p, teamPvEOpen, teamLevel)
	return 1304, body
}

// PvESettlementReward summarizes calculated currencies, exp, and item drops for a PvE match.
type PvESettlementReward struct {
	Won       bool
	Stars     int
	Gold      int
	Silver    int
	Exp       int
	SecondPet bool
	Items     []PvEAwardEntry
}

// CalculatePvESettlement calculates currency, exp, and item drops for a PvE run.
func CalculatePvESettlement(mapID int, won bool, stars int, isV3 bool, alreadyHasSecondPet bool) PvESettlementReward {
	if !won {
		return PvESettlementReward{}
	}
	ch := ChapterForMap(mapID)
	if ch == 0 {
		ch = 1
	}
	secondPet := isV3 && mapID == 201 && !alreadyHasSecondPet
	return PvESettlementReward{
		Won:       true,
		Stars:     stars,
		Gold:      ch * 10 * max(1, stars),
		Silver:    ch * 100 * max(1, stars),
		Exp:       ch * 50 * max(1, stars),
		SecondPet: secondPet,
		Items:     PvERewardItems(true, isV3, secondPet),
	}
}

// PvEController binds a PvEState and its chapter runtime controller (Ch 1-5 or Ch 6-9)
// to a live arena.Arena with grading_hp_v1, tick, death, map-object, respawn, and match-end hooks.
type PvEController struct {
	State  *PvEState
	Ch1To5 *Chapter1To5Controller
	Ch6To9 *Chapter6To9Controller
	Player *arena.TankActor
}

func toCh69Scripts(in []PvEScript) []PvEScriptCmd {
	if len(in) == 0 {
		return nil
	}
	out := make([]PvEScriptCmd, len(in))
	for i, s := range in {
		out[i] = PvEScriptCmd{
			Kind: s.Kind,
			Arg:  s.Arg,
		}
	}
	return out
}

// AttachPvEArena wires full PvE chapter mechanics (Chapters 1-9), grading_hp_v1 ledger,
// and Arena lifecycle hooks onto a live arena.Arena.
func AttachPvEArena(
	a *arena.Arena,
	state *PvEState,
	requestedMapID int,
	player *arena.TankActor,
	balanceCfg *PvEBalanceConfig,
	nowMS int64,
) (*PvEController, error) {
	if a == nil || state == nil {
		return nil, errors.New("arena and PvEState are required")
	}
	reqID := requestedMapID
	if reqID <= 0 {
		reqID = state.MapID
	}
	canonical, diff, err := ResolvePvERequest(reqID)
	if err != nil {
		canonical = state.MapID
		diff = 0
	}
	var profile *PvEBalanceProfile
	if a.Catalog != nil {
		if p, pErr := ProfileForRoom(a.Catalog, canonical, diff, reqID, balanceCfg); pErr == nil {
			profile = p
		}
	}
	state.RegisterDeadlines(a.Deadlines)
	if state.IntroUntil.Active {
		a.SetIntroUntil(state.IntroUntil.AtMS)
	}
	ctrl := &PvEController{
		State:  state,
		Player: player,
	}
	var map201Data *PvEMapData
	if canonical == 201 {
		map201Data = LoadPvEMapData(a.Catalog, 201)
		total := pycompat.DecimalFromInt(0)
		for _, tpl := range []int{1109, 1102, 1115, 1102, 1115, 1120} {
			if hp, hpErr := PvEHPFor(a.DecCtx, a.Catalog, profile, tpl, 0); hpErr == nil && hp != nil {
				total = pveDecAdd(a.DecCtx, total, hp)
			}
		}
		if ceilTotal, cErr := a.DecCtx.CeilInt64(total); cErr == nil && ceilTotal > 0 {
			state.DamageTotal = ceilTotal
		}
	} else if state.Chapter <= 5 {
		ch15 := NewChapter1To5Controller(a, state, profile)
		ch15.RegisterDeadlines(a.Deadlines)
		ctrl.Ch1To5 = ch15
	} else {
		md := LoadPvEMapData(a.Catalog, canonical)
		rules := make([]PvESpawnRule, len(md.PvESpawns))
		for i, sp := range md.PvESpawns {
			rules[i] = PvESpawnRule{
				Index:     i,
				MapID:     canonical,
				Point:     sp.Point,
				Wave:      sp.Wave,
				Delay:     sp.Delay,
				Interval:  sp.Interval,
				Repeat:    sp.Repeat,
				Camp:      sp.Camp,
				Logic:     sp.Logic,
				Position:  geometry.IntPoint{X: sp.Position[0], Y: sp.Position[1]},
				Templates: sp.Templates,
			}
		}
		zones := make([]PvEZoneDef, len(md.PvEZones))
		for i, z := range md.PvEZones {
			zones[i] = PvEZoneDef{
				Fields:  z.Fields,
				Scripts: toCh69Scripts(z.Scripts),
			}
		}
		waves := make([]PvEWaveDef, len(md.PvEWaves))
		for i, w := range md.PvEWaves {
			waves[i] = PvEWaveDef{
				Wave:    w.Fields,
				Scripts: toCh69Scripts(w.Scripts),
			}
		}
		var npcObjs []PvENPCObjectDef
		for _, n := range md.NPCs {
			if len(n.PvEScripts) > 0 {
				npcObjs = append(npcObjs, PvENPCObjectDef{
					Instance: n.Instance,
					Scripts:  toCh69Scripts(n.PvEScripts),
				})
			}
		}
		localProf := DefaultPvELocalProfile(canonical)
		ch69 := NewChapter6To9Controller(canonical, localProf, rules, zones, waves, npcObjs, Chapter6To9Callbacks{
			SpawnNPC: func(ar *arena.Arena, rec PvESpawnRule, tpl int, pos geometry.IntPoint, camp int, loop bool, remaining int, unscored bool, tNow int64) *arena.TankActor {
				if ar == nil {
					return nil
				}
				beh, stats, _ := NewFullPvENpcBehavior(ar, nil, tpl, rec.Point, rec.Index, remaining, rec.Logic, camp, loop, unscored)
				if stats == nil {
					stats, _ = PvENpcStats(ar.DecCtx, ar.Catalog, profile, canonical, tpl)
				}
				npc := arena.NewTankActor(arena.TankActorConfig{
					ID:             int(ar.NewObjectID(arena.ObjectTypeRobo)),
					Name:           fmt.Sprintf("NPC-%d", tpl),
					TankID:         10000019,
					Camp:           camp,
					IsNPC:          true,
					NPCTemplateID:  tpl,
					Position:       pos,
					RespawnDelayMS: -1,
					Stats:          stats,
					Behavior:       beh,
				})
				npc.InRoom = true
				ar.AddActor(npc, tNow)
				return npc
			},
			OnWin: func(_ *arena.Arena, damageTotal *apd.Decimal, _ int64) {
				if damageTotal != nil && a.DecCtx != nil {
					if ceilTotal, cErr := a.DecCtx.CeilInt64(damageTotal); cErr == nil && ceilTotal > 0 {
						state.DamageTotal = ceilTotal
					}
				}
				state.Finished = true
				state.Winner = 1
			},
		})
		ch69.Initialize(a, func(tpl int) *apd.Decimal {
			hp, _ := PvEHPFor(a.DecCtx, a.Catalog, profile, canonical, tpl)
			return hp
		})
		if ch69.DamageTotal != nil && a.DecCtx != nil {
			if ceilTotal, cErr := a.DecCtx.CeilInt64(ch69.DamageTotal); cErr == nil && ceilTotal > 0 {
				state.DamageTotal = ceilTotal
			}
		}
		ch69.RegisterDeadlines(a.Deadlines)
		ctrl.Ch6To9 = ch69
	}

	a.SetHPHook(func(ar *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, _ int64) {
		if state.Finished || target == nil || beforeHP == nil || target.HP == nil {
			return
		}
		if beforeHP.Cmp(target.HP) <= 0 {
			return
		}
		var diff apd.Decimal
		if err := ar.DecCtx.Sub(&diff, beforeHP, target.HP); err != nil || diff.Sign() <= 0 {
			return
		}
		lossFloat, err := strconv.ParseFloat(diff.Text('f'), 64)
		if err != nil {
			return
		}
		if player != nil && target.ID == player.ID {
			state.Stats[StatDamageTaken] += int32(pycompat.Round(lossFloat))
		}
		if !target.IsNPC || target.IsMapObject {
			return
		}
		if player != nil && target.Camp == player.Camp {
			return
		}
		if beh, ok := target.Behavior.(*FullPvENpcBehavior); ok && beh.PvEUnscored {
			return
		}
		if player != nil {
			if src == nil || src.Camp == target.Camp || (src.ID != player.ID && src.OwnerID != player.ID) {
				return
			}
		}
		if state.DamageDec == nil {
			state.DamageDec = pycompat.DecimalFromInt(0)
		}
		state.DamageDec = pveDecAdd(ar.DecCtx, state.DamageDec, &diff)
		if totFloat, err := strconv.ParseFloat(state.DamageDec.Text('f'), 64); err == nil {
			state.Damage = int64(pycompat.Round(totFloat))
			state.Stats[StatDamageDealt] = int32(state.Damage)
		}
	})
	a.SetTickHook(func(ar *arena.Arena, tNow int64) {
		due := TickPvE(state, tNow)
		if state.IntroUntil.Active && tNow < state.IntroUntil.AtMS {
			return
		}
		if ctrl.Ch1To5 != nil {
			ctrl.Ch1To5.Tick(ar, tNow)
		} else if ctrl.Ch6To9 != nil {
			ctrl.Ch6To9.Tick(ar, tNow)
		} else if canonical == 201 && !state.Finished {
			if player != nil && player.Alive && !player.InStasis(tNow) && !state.Triggered {
				pPos := player.PositionAt(tNow)
				if state.CheckAmbushTrigger(int(pPos.X), int(pPos.Y), tNow) {
					due = append(due, TickPvE(state, tNow)...)
				}
			}
			for _, sp := range due {
				var spawnPos geometry.IntPoint
				var logic int
				if map201Data != nil {
					for _, r := range map201Data.PvESpawns {
						if r.Point == sp.Point {
							spawnPos = geometry.IntPoint{X: r.Position[0], Y: r.Position[1]}
							logic = r.Logic
							break
						}
					}
				}
				beh, stats, _ := NewFullPvENpcBehavior(ar, nil, sp.Template, sp.Point, -1, 0, logic, 0, false, false)
				if stats == nil {
					stats, _ = PvENpcStats(ar.DecCtx, ar.Catalog, profile, canonical, sp.Template)
				}
				npc := arena.NewTankActor(arena.TankActorConfig{
					ID:             int(ar.NewObjectID(arena.ObjectTypeRobo)),
					Name:           fmt.Sprintf("NPC-%d", sp.Template),
					TankID:         10000019,
					TankLevel:      1,
					Camp:           0,
					IsNPC:          true,
					NPCTemplateID:  sp.Template,
					Position:       spawnPos,
					RespawnDelayMS: -1,
					Stats:          stats,
					Behavior:       beh,
				})
				npc.InRoom = true
				ar.AddActor(npc, tNow)
			}
		}
	})
	a.SetDeathHook(func(ar *arena.Arena, victim, _ *arena.TankActor, tNow int64) {
		if victim == nil {
			return
		}
		if player != nil && victim.ID == player.ID {
			state.Stats[StatDeaths]++
			pkt, lost := state.OnPvEPlayerDeathWithPacket(uint32(player.AcctID))
			ar.EmitPacket(arena.Packet{MsgID: 1560, Payload: pkt})
			if ctrl.Ch1To5 != nil {
				ctrl.Ch1To5.OnPlayerDeath(ar, victim, tNow)
			}
			if lost {
				state.Finished = true
				state.Winner = 2
			}
			return
		}
		if victim.IsNPC {
			if !victim.IsMapObject && (player == nil || victim.Camp != player.Camp) {
				state.Stats[StatTotalKills]++
			}
			if ctrl.Ch1To5 != nil {
				ctrl.Ch1To5.OnNPCDeath(ar, victim, tNow)
			} else if ctrl.Ch6To9 != nil {
				ctrl.Ch6To9.OnNPCDeath(ar, victim, tNow)
			} else {
				tpl := victim.NPCTemplateID
				if tpl == 0 {
					tpl = victim.TankID
				}
				point := 0
				if beh, ok := victim.Behavior.(*FullPvENpcBehavior); ok {
					point = beh.Point
					if beh.TemplateID > 0 {
						tpl = beh.TemplateID
					}
				}
				barriers, _ := state.OnPvENpcDeath(tpl, point, tNow)
				if len(barriers) > 0 {
					changed := false
					for _, inst := range barriers {
						if obj, ok := ar.Actor((3 << 26) | inst); ok && obj.Alive {
							obj.HP = pycompat.DecimalFromInt(0)
							obj.Alive = false
							ar.QueueSceneUpdate().Removed = append(ar.QueueSceneUpdate().Removed, uint32(obj.ID))
							changed = true
						}
					}
					if changed {
						arena.RebuildMapGeometry(ar)
					}
				}
			}
		}
	})
	a.SetMapObjectDeathHook(func(ar *arena.Arena, obj, _ *arena.TankActor, tNow int64) {
		if obj == nil {
			return
		}
		if ctrl.Ch1To5 != nil {
			ctrl.Ch1To5.OnObjectDestroyed(ar, obj, tNow)
		} else if ctrl.Ch6To9 != nil {
			ctrl.Ch6To9.OnObjectDestroyed(ar, obj.ID, tNow)
		}
	})
	a.SetRespawnHook(func(ar *arena.Arena, actor *arena.TankActor, _ int64) {
		if player != nil && actor != nil && actor.ID == player.ID && ctrl.Ch1To5 != nil {
			actor.Position = ctrl.Ch1To5.RespawnPosition(ar)
		}
	})
	a.SetMatchEndHook(func(_ *arena.Arena, tNow int64) (int, bool) {
		if state.Finished {
			return state.Winner, true
		}
		if state.End.Active && state.End.Due(tNow) {
			state.Finished = true
			state.Winner = 2
			return 2, true
		}
		return 0, false
	})
	_ = pycompat.Round(0)
	return ctrl, nil
}
