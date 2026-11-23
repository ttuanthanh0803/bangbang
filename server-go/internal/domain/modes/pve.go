package modes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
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

// ResolvePvERequest returns (canonicalMapID, difficulty) or an error for unsupported maps.
func ResolvePvERequest(mapID int) (int, int, error) {
	if _, ok := pveMapIndex[mapID]; ok {
		return mapID, 0, nil
	}
	if normal, ok := HardToNormalMap[mapID]; ok {
		return normal, 1, nil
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

// CityRecordBytes encodes a single 16-byte PvE city record matching pve_progress.city_record.
func CityRecordBytes(clears, bestGrade, mapID int, unlocked bool, hardClears, hardGrade int) []byte {
	flags := uint32(7)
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
	binary.LittleEndian.PutUint32(buf[0:4], uint32(PvECityIDs[mapID]))
	binary.LittleEndian.PutUint32(buf[4:8], flags)
	buf[8] = uint8(bestGrade)
	buf[9] = uint8(hardGrade)
	return buf
}

// CityBodyPacket encodes S1303 city unlock/progress packet across all 49 PvE maps.
func CityBodyPacket(p PvEProgress) (uint16, []byte) {
	buf := make([]byte, 2, 2+len(PvEMaps)*18)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(PvEMaps)))
	for _, m := range PvEMaps {
		norm := p.MapProgress(m, 0)
		var hard PvEMapProgress
		if _, hasHard := NormalToHardMap[m]; hasHard {
			hard = p.MapProgress(m, 1)
		}
		rec := CityRecordBytes(norm.Clears, norm.BestGrade, m, IsPvEMapUnlocked(p, m), hard.Clears, hard.BestGrade)
		buf = append(buf, rec...)
	}
	return 1303, buf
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
	Points          int                  `json:"points"`
	EligibleSSS     bool                 `json:"eligible_sss"`
	Grades          [5]int               `json:"grades"`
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
	MapID       int
	Chapter     int
	Stage       string
	Triggered   bool
	Lives       int
	Finished    bool
	Winner      int
	Damage      int64
	DamageTotal int64
	Spawns      []PvESpawnEntry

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
		MapID:   mapID,
		Chapter: ch,
		Stage:   "ambush",
		Lives:   3,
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
		1: {1120, 1121},
		2: {1201, 1202, 1203},
		3: {1301, 1302},
		4: {1401, 1402},
		5: {1501, 1502},
		6: {1601, 1602, 1603},
		7: {1701, 1702},
		8: {1801, 1802},
		9: {1901, 1902},
	}
}

// SortedPvEMapIDs returns a sorted copy of all 49 canonical PvE map IDs.
func SortedPvEMapIDs() []int {
	out := make([]int, len(PvEMaps))
	copy(out, PvEMaps)
	sort.Ints(out)
	return out
}
