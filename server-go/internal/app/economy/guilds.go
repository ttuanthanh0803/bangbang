package economy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	GuildCardCreateID     = 2600007
	GuildCardRenameID     = 2600006
	GuildCardRenameTeamID = 2600003
	GuildCardPrice        = 10000
	GuildDonationItem     = 8000002
	GuildGoodsBase        = 400000000

	GuildDonationSilverDailyCoins  = 500_000_000
	GuildDonationSilverDailyPoints = GuildDonationSilverDailyCoins / 100 * 10
	GuildDonationCashDailyPoints   = 10_000
	GuildMaxTeamMembers            = 10

	TeamExtFlagOpenPvE      uint32 = 1 << 0 // TMEF_OPEN_PVE
	TeamExtFlagWillClosePvE uint32 = 1 << 1 // TMEF_WILL_CLOSE_PVE
)

var (
	guildCardIDs   = map[int]bool{GuildCardCreateID: true, GuildCardRenameID: true, GuildCardRenameTeamID: true}
	guildSkillSlot = []int{1, 5, 6, 7, 8}
	guildDeferred  = map[uint16]bool{70: true, 71: true, 673: true, 674: true, 675: true, 676: true}
)

// GuildResult holds the frames for the caller, per-recipient broadcast frames, and any user-facing error.
type guildMsgError string

func (e guildMsgError) Error() string { return string(e) }

// TeamPvEStateUpdate describes a guild team whose PvE open flag or state changed.
type TeamPvEStateUpdate struct {
	TeamID    int64
	Open      bool
	Level     int
	MemberIDs []int64
}

type GuildResult struct {
	CallerFrames   [][]byte
	Events         map[int64][][]byte
	GuildID        int64
	ErrorMsg       string
	TeamPvEUpdates []TeamPvEStateUpdate
}

type guildAccountState struct {
	Learned        map[string]int32    `json:"learned"`
	Slots          map[string][2]int32 `json:"slots"`
	Flags          uint32              `json:"flags"`
	JoinedDay      string              `json:"joined_day"`
	DonationDay    string              `json:"donation_day"`
	SilverDonation int64               `json:"silver_donation"`
	CashDonation   int64               `json:"cash_donation"`
	LastSeen       int64               `json:"last_seen"`
}

type guildTables struct {
	cat    *gamedata.Catalog
	skills map[[2]int]gamedata.Row
	levels map[int]gamedata.Row
	types  map[int]int
}

func loadGuildTables(cat *gamedata.Catalog) (guildTables, error) {
	if cat == nil {
		return guildTables{}, guildMsgError("gamedata catalog unavailable")
	}
	out := guildTables{
		cat:    cat,
		skills: make(map[[2]int]gamedata.Row),
		levels: make(map[int]gamedata.Row),
		types:  make(map[int]int),
	}
	if tbl, ok := cat.Table("GuildSkillTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			gid, _ := strconv.Atoi(r["nGuildSkillId"])
			lvl, _ := strconv.Atoi(r["nLevel"])
			out.skills[[2]int{gid, lvl}] = r
		}
	}
	if tbl, ok := cat.Table("GuildTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			lvl, _ := strconv.Atoi(r["nLevel"])
			out.levels[lvl] = r
		}
	}
	if tbl, ok := cat.Table("SkillTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			id, _ := strconv.Atoi(r["nId"])
			tp, _ := strconv.Atoi(r["nType"])
			out.types[id] = tp
		}
	}
	return out, nil
}

// IsGuildPurchase reports whether a C250 payload targets a guild card or donation item.
func IsGuildPurchase(payload []byte) bool {
	if len(payload) < 8 {
		return false
	}
	r := protocol.NewReader(payload)
	kind, err1 := r.ReadI32()
	goods, err2 := r.ReadU32()
	if err1 != nil || err2 != nil {
		return false
	}
	itemID := int(goods) - GuildGoodsBase
	return kind == 8 || kind == 10 || guildCardIDs[itemID] || itemID == GuildDonationItem
}

func checkGuildName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len([]byte(raw)) > 12 || !utf8.ValidString(raw) {
		return "", guildMsgError("Tên không được trống, tối đa 12 byte UTF-8 và không chứa ký tự điều khiển.")
	}
	for _, r := range raw {
		if r < 32 {
			return "", guildMsgError("Tên không được trống, tối đa 12 byte UTF-8 và không chứa ký tự điều khiển.")
		}
	}
	return trimmed, nil
}

func isValidSkillSlot(slot int) bool {
	for _, s := range guildSkillSlot {
		if s == slot {
			return true
		}
	}
	return false
}

func skillSlotIndex(slot int) int {
	for i, s := range guildSkillSlot {
		if s == slot {
			return i
		}
	}
	return -1
}

func loadGuildAccount(ctx context.Context, q *sqlcdb.Queries, profileID int64, day string) (guildAccountState, error) {
	st := guildAccountState{
		Learned: make(map[string]int32),
		Slots:   make(map[string][2]int32),
	}
	row, err := q.GetGuildAccount(ctx, profileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			st.DonationDay = day
			return st, nil
		}
		return st, err
	}
	_ = json.Unmarshal(row.LearnedJson, &st.Learned)
	_ = json.Unmarshal(row.SlotsJson, &st.Slots)
	if st.Learned == nil {
		st.Learned = make(map[string]int32)
	}
	if st.Slots == nil {
		st.Slots = make(map[string][2]int32)
	}
	st.Flags = uint32(row.Flags)
	st.JoinedDay = row.JoinedDay
	st.DonationDay = row.DonationDay
	st.SilverDonation = row.SilverDonation
	st.CashDonation = row.CashDonation
	st.LastSeen = row.LastSeenSec
	if st.DonationDay != day {
		st.DonationDay = day
		st.SilverDonation = 0
		st.CashDonation = 0
	}
	return st, nil
}

func saveGuildAccount(ctx context.Context, q *sqlcdb.Queries, profileID int64, st guildAccountState) error {
	learnedRaw, err := json.Marshal(st.Learned)
	if err != nil {
		return err
	}
	slotsRaw, err := json.Marshal(st.Slots)
	if err != nil {
		return err
	}
	return q.UpsertGuildAccount(ctx, sqlcdb.UpsertGuildAccountParams{
		ProfileID:      profileID,
		LearnedJson:    learnedRaw,
		SlotsJson:      slotsRaw,
		Flags:          int32(st.Flags),
		JoinedDay:      st.JoinedDay,
		DonationDay:    st.DonationDay,
		SilverDonation: st.SilverDonation,
		CashDonation:   st.CashDonation,
		LastSeenSec:    st.LastSeen,
	})
}

// UpdateGuildLastSeen records last_seen_sec for online/offline kick fee calculation.
func UpdateGuildLastSeen(ctx context.Context, pool *pgxpool.Pool, profileID int64, nowSec int64) {
	if pool == nil || profileID <= 0 {
		return
	}
	_ = sqlcdb.New(pool).UpdateGuildAccountLastSeen(ctx, sqlcdb.UpdateGuildAccountLastSeenParams{
		ProfileID:   profileID,
		LastSeenSec: nowSec,
	})
}

// TeamPvEKeepFee returns the daily Team PvE upkeep cost (iPveKeepFee) for teamLevel.
func TeamPvEKeepFee(cat *gamedata.Catalog, teamLevel int) int64 {
	if teamLevel < 1 {
		teamLevel = 1
	}
	if cat != nil {
		if tbl, ok := cat.Table("TeamTemplate_table.xml"); ok {
			lvlStr := strconv.Itoa(teamLevel)
			for _, r := range tbl.Rows() {
				if r["nLevel"] == lvlStr {
					if fee, err := strconv.ParseInt(r["iPveKeepFee"], 10, 64); err == nil && fee > 0 {
						return fee
					}
				}
			}
		}
	}
	if teamLevel > 9 {
		teamLevel = 9
	}
	return 2000 + int64(teamLevel-1)*250
}

// SyncTeamPvEFlagForDay applies lazy daily reset / upkeep deduction for a team's PvE flag.
func SyncTeamPvEFlagForDay(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	team *sqlcdb.GuildTeam,
	today string,
) (bool, error) {
	if team == nil || today == "" || team.ExtFlag == 0 {
		return false, nil
	}
	if team.PveFlagDay == "" {
		team.PveFlagDay = today
		if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
			ID:         team.ID,
			Coin:       team.Coin,
			ExtFlag:    team.ExtFlag,
			PveFlagDay: team.PveFlagDay,
		}); err != nil {
			return false, err
		}
		return false, nil
	}
	if team.PveFlagDay >= today {
		return false, nil
	}
	flags := uint32(team.ExtFlag)
	if flags&TeamExtFlagWillClosePvE != 0 {
		team.ExtFlag = 0
	} else if flags&TeamExtFlagOpenPvE != 0 {
		fee := TeamPvEKeepFee(cat, int(team.Level))
		if team.Coin >= fee {
			team.Coin -= fee
			team.ExtFlag = int32(TeamExtFlagOpenPvE)
		} else {
			team.ExtFlag = 0
		}
	} else {
		team.ExtFlag = 0
	}
	team.PveFlagDay = today
	if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
		ID:         team.ID,
		Coin:       team.Coin,
		ExtFlag:    team.ExtFlag,
		PveFlagDay: team.PveFlagDay,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// LoadProfileTeamPvEStatus returns the profile's guild team ID, level, and whether team PvE is open for today.
func LoadProfileTeamPvEStatus(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
) (teamID int64, teamLevel int, open bool, err error) {
	if pool == nil || profileID <= 0 {
		return 0, 0, false, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	today := clk.Now().Format("2006-01-02")
	q := sqlcdb.New(pool)
	mine, mErr := q.GetGuildMemberByProfile(ctx, profileID)
	if mErr != nil {
		if errors.Is(mErr, pgx.ErrNoRows) {
			return 0, 0, false, nil
		}
		return 0, 0, false, mErr
	}
	if mine.TeamID <= 0 {
		return 0, 0, false, nil
	}
	team, tErr := q.GetGuildTeamByID(ctx, mine.TeamID)
	if tErr != nil {
		if errors.Is(tErr, pgx.ErrNoRows) {
			return 0, 0, false, nil
		}
		return 0, 0, false, tErr
	}
	if team.ExtFlag != 0 && (team.PveFlagDay == "" || team.PveFlagDay < today) {
		if txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, tq *sqlcdb.Queries) error {
			lockedTeam, lErr := tq.GetGuildTeamByID(ctx, team.ID)
			if lErr != nil {
				return lErr
			}
			if _, sErr := SyncTeamPvEFlagForDay(ctx, tq, cat, &lockedTeam, today); sErr != nil {
				return sErr
			}
			team = lockedTeam
			return nil
		}); txErr != nil {
			return 0, 0, false, txErr
		}
	}
	return team.ID, int(team.Level), uint32(team.ExtFlag)&TeamExtFlagOpenPvE != 0, nil
}

// BuildGuildSnapshot builds the full Sixcube guild/skill packet snapshot for profileID.
func BuildGuildSnapshot(
	ctx context.Context,
	q *sqlcdb.Queries,
	profileID int64,
	day string,
	onlineProfiles map[int64]bool,
) ([][]byte, error) {
	return BuildGuildSnapshotWithCatalog(ctx, q, nil, profileID, day, onlineProfiles)
}

// BuildGuildSnapshotWithCatalog builds the guild snapshot while applying daily team PvE flag sync using cat.
func BuildGuildSnapshotWithCatalog(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	day string,
	onlineProfiles map[int64]bool,
) ([][]byte, error) {
	acct, err := loadGuildAccount(ctx, q, profileID, day)
	if err != nil {
		return nil, err
	}
	var packets [][]byte

	mine, err := q.GetGuildMemberByProfile(ctx, profileID)
	if err == nil {
		g, err := q.GetGuildByID(ctx, mine.GuildID)
		if err != nil {
			return nil, err
		}
		teams, err := q.ListGuildTeamsByGuild(ctx, g.ID)
		if err != nil {
			return nil, err
		}
		members, err := q.ListGuildMembersByGuild(ctx, g.ID)
		if err != nil {
			return nil, err
		}

		profMap := make(map[int64]sqlcdb.Profile, len(members)+2)
		acctMap := make(map[int64]guildAccountState, len(members)+2)
		loadProfAndAcct := func(pid int64) (sqlcdb.Profile, guildAccountState, error) {
			if pid <= 0 {
				return sqlcdb.Profile{}, guildAccountState{}, nil
			}
			if p, ok := profMap[pid]; ok {
				return p, acctMap[pid], nil
			}
			p, pErr := q.GetProfileByID(ctx, pid)
			if pErr != nil {
				return sqlcdb.Profile{}, guildAccountState{}, pErr
			}
			a, aErr := loadGuildAccount(ctx, q, pid, day)
			if aErr != nil {
				return sqlcdb.Profile{}, guildAccountState{}, aErr
			}
			profMap[pid] = p
			acctMap[pid] = a
			return p, a, nil
		}

		buddies := make([]protocol.GuildBuddyWire, 0, len(members))
		for _, m := range members {
			p, a, lErr := loadProfAndAcct(m.ProfileID)
			if lErr != nil {
				return nil, lErr
			}
			buddies = append(buddies, protocol.GuildBuddyWire{
				ProfileID:  uint32(m.ProfileID),
				CharUUID:   p.CharUuid,
				Name:       p.Name,
				Level:      uint8(p.Level),
				Sex:        uint8(p.Sex),
				Connected:  onlineProfiles[m.ProfileID],
				VIPLevel:   uint8(p.VipLevel),
				LastSeen:   uint32(max(0, a.LastSeen)),
				Avatar:     uint32(p.Avatar),
				DecorateID: uint32(p.DecorateID),
			})
		}
		packets = append(packets, protocol.EncodeGuildBuddyList(buddies))

		leaderProf, _, err := loadProfAndAcct(g.LeaderProfileID)
		if err != nil {
			return nil, err
		}
		viceProf, _, err := loadProfAndAcct(g.ViceProfileID)
		if err != nil {
			return nil, err
		}

		teamWires := make([]protocol.GuildTeamWire, 0, len(teams))
		for i := range teams {
			if _, sErr := SyncTeamPvEFlagForDay(ctx, q, cat, &teams[i], day); sErr != nil {
				return nil, sErr
			}
			t := teams[i]
			tLeader, _, lErr := loadProfAndAcct(t.LeaderProfileID)
			if lErr != nil {
				return nil, lErr
			}
			teamWires = append(teamWires, protocol.GuildTeamWire{
				ID:         uint32(t.ID),
				GuildID:    uint32(t.GuildID),
				Name:       t.Name,
				LeaderUUID: tLeader.CharUuid,
				Created:    uint32(t.CreatedAtSec),
				Level:      uint32(t.Level),
				Coin:       int32(t.Coin),
				Glory:      int32(t.Glory),
				Merit:      int32(t.Merit),
				ExtFlag:    uint32(t.ExtFlag),
			})
		}

		packets = append(packets, protocol.EncodeGuildInfo(protocol.GuildInfoWire{
			ID:         uint32(g.ID),
			Name:       g.Name,
			Level:      uint32(g.Level),
			LeaderUUID: leaderProf.CharUuid,
			ViceUUID:   viceProf.CharUuid,
			Notice:     g.Notice,
			Coin:       int32(g.Coin),
			Created:    uint32(g.CreatedAtSec),
			Settings:   g.Settings,
			MinLevel:   uint32(g.MinLevel),
			MinLadder:  uint32(g.MinLadder),
			Recruit:    g.Recruit,
		}, teamWires, uint32(mine.TeamID)))

		for _, t := range teams {
			var tm []protocol.GuildMemberWire
			for _, m := range members {
				if m.TeamID != t.ID {
					continue
				}
				p, _, _ := loadProfAndAcct(m.ProfileID)
				tm = append(tm, protocol.GuildMemberWire{
					TeamID:      uint32(m.TeamID),
					CharUUID:    p.CharUuid,
					ProfileID:   uint32(m.ProfileID),
					Joined:      uint32(m.JoinedAtSec),
					Transferred: uint32(m.TransferredAtSec),
					Merit:       int32(m.Merit),
					AllMerit:    int32(m.AllMerit),
				})
			}
			packets = append(packets, protocol.EncodeGuildTeamMembers(uint32(g.ID), uint32(t.ID), tm))
		}

		research := make(map[string]int32)
		_ = json.Unmarshal(g.ResearchJson, &research)
		packets = append(packets, protocol.EncodeGuildSkillList(protocol.MsgSGuildResearchList, research, true))

		if profileID == g.LeaderProfileID || profileID == g.ViceProfileID {
			apps, err := q.ListGuildApplicationsByGuild(ctx, g.ID)
			if err != nil {
				return nil, err
			}
			appBuddies := make([]protocol.GuildBuddyWire, 0, len(apps))
			var refs []protocol.GuildApplyRef
			for _, app := range apps {
				p, a, lErr := loadProfAndAcct(app.ProfileID)
				if lErr != nil {
					continue
				}
				appBuddies = append(appBuddies, protocol.GuildBuddyWire{
					ProfileID:  uint32(app.ProfileID),
					CharUUID:   p.CharUuid,
					Name:       p.Name,
					Level:      uint8(p.Level),
					Sex:        uint8(p.Sex),
					Connected:  onlineProfiles[app.ProfileID],
					VIPLevel:   uint8(p.VipLevel),
					LastSeen:   uint32(max(0, a.LastSeen)),
					Avatar:     uint32(p.Avatar),
					DecorateID: uint32(p.DecorateID),
				})
				if app.Inviter != "" {
					refs = append(refs, protocol.GuildApplyRef{
						ProfileID: uint32(app.ProfileID),
						Inviter:   app.Inviter,
					})
				}
			}
			packets = append(packets, protocol.EncodeGuildApplyList(appBuddies, refs))
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	packets = append(packets,
		protocol.EncodeGuildSkillList(protocol.MsgSGuildSkillLearned, acct.Learned, true),
		protocol.EncodeGuildSkillSlots(acct.Slots, acct.Flags),
		protocol.EncodeGuildDailyCounters(acct.JoinedDay == day, int32(acct.SilverDonation), int32(acct.CashDonation)),
	)
	return packets, nil
}

// GetActiveGuildBuild loads the active guild skill group, level, and equipped passive buff IDs for profileID.
func GetActiveGuildBuild(ctx context.Context, q *sqlcdb.Queries, cat *gamedata.Catalog, profileID int64) (int, int, []uint32, error) {
	mine, err := q.GetGuildMemberByProfile(ctx, profileID)
	if err != nil {
		return 0, 0, nil, nil
	}
	gRow, err := q.GetGuildByID(ctx, mine.GuildID)
	if err != nil {
		return 0, 0, nil, nil
	}
	research := make(map[string]int32)
	_ = json.Unmarshal(gRow.ResearchJson, &research)
	st, err := loadGuildAccount(ctx, q, profileID, "")
	if err != nil {
		return 0, 0, nil, err
	}
	group, level := 0, 0
	var buffs []uint32
	keys := make([]string, 0, len(st.Slots))
	for k := range st.Slots {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		slot, sErr := strconv.Atoi(k)
		if sErr != nil || !isValidSkillSlot(slot) || (st.Flags&(1<<uint(slot))) == 0 {
			continue
		}
		v := st.Slots[k]
		g := int(v[0])
		selected := int(v[1])
		if g <= 0 || selected <= 0 {
			continue
		}
		gKey := strconv.Itoa(g)
		lvl := min(selected, int(st.Learned[gKey]), int(research[gKey]))
		if lvl <= 0 {
			continue
		}
		if k == "1" {
			group = g
			level = lvl
			continue
		}
		if cat != nil {
			if row, rErr := cat.TableRowRef("GuildSkillTemplate_table.xml", map[string]string{
				"nGuildSkillId": gKey,
				"nLevel":        strconv.Itoa(lvl),
			}); rErr == nil {
				if buffID, bErr := strconv.Atoi(row["nSkillTpltPvpId"]); bErr == nil && buffID > 0 {
					buffs = append(buffs, uint32(buffID))
				}
			}
		}
	}
	return group, level, buffs, nil
}

// ApplyGuildOp executes any guild opcode atomically in Postgres and returns caller + broadcast frames.
func ApplyGuildOp(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	msgID uint16,
	payload []byte,
	inBattle bool,
	onlineProfiles map[int64]bool,
) GuildResult {
	if clk == nil {
		clk = clock.NewReal()
	}
	if inBattle {
		return guildErr(msgID, "Hãy về sảnh/phòng chờ để thao tác Guild.")
	}
	if guildDeferred[msgID] {
		return guildErr(msgID, "Nhánh này chưa được mở trong bản Guild hiện tại.")
	}
	tables, err := loadGuildTables(cat)
	if err != nil {
		return guildErr(msgID, "Dữ liệu Guild chưa sẵn sàng.")
	}

	now := clk.Now()
	nowSec := now.Unix()
	day := now.Format("2006-01-02")

	var res GuildResult
	res.Events = make(map[int64][][]byte)

	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}

		// Shortcut for snapshot query when not in a guild.
		if msgID == protocol.MsgCGuildQuerySnapshot || msgID == protocol.MsgCGuildView {
			if _, mErr := q.GetGuildMemberByProfile(ctx, profileID); errors.Is(mErr, pgx.ErrNoRows) {
				r := protocol.NewReader(payload)
				if !protocol.AllZeroBytes(r.RemainingBytes()) {
					return guildMsgError("Yêu cầu Guild không hợp lệ.")
				}
				snap, sErr := BuildGuildSnapshotWithCatalog(ctx, q, cat, profileID, day, onlineProfiles)
				if sErr != nil {
					return sErr
				}
				res.CallerFrames = snap
				return nil
			}
		}

		gid, immediate, perUserEvents, err := mutateGuildTx(ctx, q, tables, &profile, msgID, payload, nowSec, day, onlineProfiles)
		if err != nil {
			return err
		}
		res.GuildID = gid

		recipients := map[int64]bool{profileID: true}
		if gid > 0 {
			teams, err := q.ListGuildTeamsByGuild(ctx, gid)
			if err != nil {
				return err
			}
			members, err := q.ListGuildMembersByGuild(ctx, gid)
			if err != nil {
				return err
			}
			var callerTeamID int64
			for _, m := range members {
				if m.ProfileID == profileID {
					callerTeamID = m.TeamID
				}
				if onlineProfiles[m.ProfileID] {
					recipients[m.ProfileID] = true
				}
			}
			for i := range teams {
				changed, sErr := SyncTeamPvEFlagForDay(ctx, q, cat, &teams[i], day)
				if sErr != nil {
					return sErr
				}
				if changed || (msgID == protocol.MsgCGuildChangeTeamPvEFlag && teams[i].ID == callerTeamID) {
					var teamMembers []int64
					for _, m := range members {
						if m.TeamID == teams[i].ID && (m.ProfileID == profileID || onlineProfiles[m.ProfileID]) {
							teamMembers = append(teamMembers, m.ProfileID)
						}
					}
					res.TeamPvEUpdates = append(res.TeamPvEUpdates, TeamPvEStateUpdate{
						TeamID:    teams[i].ID,
						Open:      uint32(teams[i].ExtFlag)&TeamExtFlagOpenPvE != 0,
						Level:     int(teams[i].Level),
						MemberIDs: teamMembers,
					})
				}
			}
		}
		for uid := range perUserEvents {
			recipients[uid] = true
		}

		for uid := range recipients {
			snap, sErr := BuildGuildSnapshotWithCatalog(ctx, q, cat, uid, day, onlineProfiles)
			if sErr != nil {
				return sErr
			}
			var combined [][]byte
			if ev := perUserEvents[uid]; len(ev) > 0 {
				combined = append(combined, ev...)
			}
			combined = append(combined, snap...)
			if uid == profileID {
				res.CallerFrames = append(immediate, combined...)
			} else {
				res.Events[uid] = combined
			}
		}
		return nil
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return guildErr(msgID, "Tên Guild/đội đã có người sử dụng.")
		}
		return guildErr(msgID, err.Error())
	}
	return res
}

func guildErr(msgID uint16, msg string) GuildResult {
	return GuildResult{
		CallerFrames: [][]byte{protocol.EncodeTip(uint32(msgID), msg)},
		ErrorMsg:     msg,
	}
}

func spendGuildCardTx(ctx context.Context, q *sqlcdb.Queries, profileID int64, tplID int32) ([][]byte, error) {
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		it := &items[i]
		if it.TemplateID == tplID && it.Count > 0 {
			it.Count--
			if it.Count == 0 {
				if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
					ProfileID: profileID,
					Container: it.Container,
					Uuid:      it.Uuid,
				}); err != nil {
					return nil, err
				}
			} else {
				if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
					ProfileID: profileID,
					Container: it.Container,
					Uuid:      it.Uuid,
					Count:     it.Count,
					ExtFlag:   it.ExtFlag,
				}); err != nil {
					return nil, err
				}
			}
			wire := []protocol.InventoryItem{dbItemToWire(*it)}
			return [][]byte{protocol.EncodeFrame(
				protocol.MsgSInventoryList,
				protocol.EncodeInventoryList(uint32(it.Container), wire, 2),
			)}, nil
		}
	}
	return nil, guildMsgError("Bạn chưa có thẻ cần thiết. Hãy mua thẻ trước.")
}

func joinGuildTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	g sqlcdb.Guild,
	target sqlcdb.Profile,
	teamID int64,
	nowSec int64,
	day string,
	merit int64,
) error {
	if _, err := q.GetGuildMemberByProfile(ctx, target.ProfileID); err == nil {
		return guildMsgError("Nhân vật đã ở trong một Guild.")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if int32(target.Level) < g.MinLevel {
		return guildMsgError("Nhân vật chưa đủ cấp vào Guild.")
	}
	if g.MinLadder > 0 {
		return guildMsgError("Nhân vật chưa đạt điều kiện xếp hạng của Guild.")
	}
	t, err := q.GetGuildTeamByID(ctx, teamID)
	if err != nil || t.GuildID != g.ID {
		return guildMsgError("Đội không thuộc Guild này.")
	}
	cnt, err := q.CountGuildMembersByTeam(ctx, teamID)
	if err != nil {
		return err
	}
	if cnt >= GuildMaxTeamMembers {
		return guildMsgError("Đội đã đủ 10 thành viên.")
	}
	acct, err := loadGuildAccount(ctx, q, target.ProfileID, day)
	if err != nil {
		return err
	}
	if acct.JoinedDay == day {
		return guildMsgError("Mỗi ngày chỉ được vào Guild một lần.")
	}
	if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
		ProfileID:        target.ProfileID,
		GuildID:          g.ID,
		TeamID:           teamID,
		JoinedAtSec:      nowSec,
		TransferredAtSec: 0,
		Merit:            merit,
		AllMerit:         merit,
	}); err != nil {
		return err
	}
	if err := q.DeleteGuildRequestsByProfileKind(ctx, sqlcdb.DeleteGuildRequestsByProfileKindParams{
		ProfileID: target.ProfileID,
		Kind:      "application",
	}); err != nil {
		return err
	}
	if err := q.DeleteGuildRequestsByProfileKind(ctx, sqlcdb.DeleteGuildRequestsByProfileKindParams{
		ProfileID: target.ProfileID,
		Kind:      "invite",
	}); err != nil {
		return err
	}
	acct.JoinedDay = day
	return saveGuildAccount(ctx, q, target.ProfileID, acct)
}

func mutateGuildTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	tables guildTables,
	profile *sqlcdb.Profile,
	msgID uint16,
	payload []byte,
	nowSec int64,
	day string,
	onlineProfiles map[int64]bool,
) (int64, [][]byte, map[int64][][]byte, error) {
	r := protocol.NewReader(payload)
	events := make(map[int64][][]byte)

	switch msgID {
	case protocol.MsgCGuildCreate:
		gName, err := r.ReadPString()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		tName, err := r.ReadPString()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if _, err := q.GetGuildMemberByProfile(ctx, profile.ProfileID); err == nil {
			return 0, nil, nil, guildMsgError("Bạn đã ở trong một Guild.")
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, nil, err
		}
		cgName, err := checkGuildName(gName)
		if err != nil {
			return 0, nil, nil, err
		}
		ctName, err := checkGuildName(tName)
		if err != nil {
			return 0, nil, nil, err
		}
		packets, err := spendGuildCardTx(ctx, q, profile.ProfileID, GuildCardCreateID)
		if err != nil {
			return 0, nil, nil, err
		}
		g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
			Name:            cgName,
			Level:           1,
			Coin:            1000,
			LeaderProfileID: profile.ProfileID,
			ViceProfileID:   0,
			CreatedAtSec:    nowSec,
			Settings:        0,
			MinLevel:        1,
			MinLadder:       0,
			ResearchJson:    []byte("{}"),
		})
		if err != nil {
			return 0, nil, nil, err
		}
		t, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
			GuildID:         g.ID,
			Name:            ctName,
			LeaderProfileID: profile.ProfileID,
			CreatedAtSec:    nowSec,
			Level:           1,
			Coin:            1000,
		})
		if err != nil {
			return 0, nil, nil, err
		}
		if err := joinGuildTx(ctx, q, g, *profile, t.ID, nowSec, day, 2000); err != nil {
			return 0, nil, nil, err
		}
		return g.ID, packets, events, nil

	case protocol.MsgCBuyCosmetic:
		return purchaseGuildItemTx(ctx, q, profile, payload, nowSec, day)

	case protocol.MsgCGuildJoinByInvite, protocol.MsgCGuildApply:
		gid32, err := r.ReadU32()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		g, err := q.GetGuildByIDForUpdate(ctx, int64(gid32))
		if err != nil {
			return 0, nil, nil, guildMsgError("Guild không tồn tại hoặc bạn đã có Guild.")
		}
		if _, err := q.GetGuildMemberByProfile(ctx, profile.ProfileID); err == nil {
			return 0, nil, nil, guildMsgError("Guild không tồn tại hoặc bạn đã có Guild.")
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, nil, err
		}
		if msgID == protocol.MsgCGuildJoinByInvite {
			tid32, err := r.ReadU32()
			if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			_, invErr := q.GetGuildRequest(ctx, sqlcdb.GetGuildRequestParams{
				GuildID:   g.ID,
				ProfileID: profile.ProfileID,
				Kind:      "invite",
				TeamID:    int64(tid32),
			})
			hasInvite := invErr == nil
			if !hasInvite && (g.Settings&1) == 0 {
				return 0, nil, nil, guildMsgError("Guild cần duyệt đơn hoặc lời mời hợp lệ.")
			}
			if (g.Settings&2) != 0 && !hasInvite {
				return 0, nil, nil, guildMsgError("Guild đang đóng tuyển thành viên.")
			}
			if err := joinGuildTx(ctx, q, g, *profile, int64(tid32), nowSec, day, 0); err != nil {
				return 0, nil, nil, err
			}
			return g.ID, nil, events, nil
		}
		inviter, err := r.ReadPString()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if _, err := r.ReadU8(); err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if (g.Settings & 2) != 0 {
			return 0, nil, nil, guildMsgError("Guild đang đóng tuyển thành viên.")
		}
		if int32(profile.Level) < g.MinLevel || g.MinLadder > 0 {
			return 0, nil, nil, guildMsgError("Bạn chưa đạt điều kiện tuyển thành viên.")
		}
		if (g.Settings & 1) != 0 {
			teams, err := q.ListGuildTeamsByGuild(ctx, g.ID)
			if err != nil || len(teams) == 0 {
				return 0, nil, nil, guildMsgError("Guild chưa có đội nhận thành viên.")
			}
			bestTeam := teams[0]
			bestCnt := int64(math.MaxInt64)
			for _, t := range teams {
				cnt, _ := q.CountGuildMembersByTeam(ctx, t.ID)
				if cnt < bestCnt {
					bestCnt = cnt
					bestTeam = t
				}
			}
			if err := joinGuildTx(ctx, q, g, *profile, bestTeam.ID, nowSec, day, 0); err != nil {
				return 0, nil, nil, err
			}
			return g.ID, nil, events, nil
		}
		acct, err := loadGuildAccount(ctx, q, profile.ProfileID, day)
		if err != nil {
			return 0, nil, nil, err
		}
		if acct.JoinedDay == day {
			return 0, nil, nil, guildMsgError("Mỗi ngày chỉ được vào Guild một lần.")
		}
		if len(inviter) > 100 {
			inviter = inviter[:100]
		}
		if err := q.UpsertGuildRequest(ctx, sqlcdb.UpsertGuildRequestParams{
			GuildID:   g.ID,
			ProfileID: profile.ProfileID,
			TeamID:    0,
			Kind:      "application",
			Inviter:   inviter,
		}); err != nil {
			return 0, nil, nil, err
		}
		return g.ID, [][]byte{protocol.EncodeTip(uint32(msgID), "Đã gửi đơn xin vào Guild.")}, events, nil
	}

	mine, err := q.GetGuildMemberByProfile(ctx, profile.ProfileID)
	if err != nil {
		return 0, nil, nil, guildMsgError("Bạn chưa tham gia Guild.")
	}
	g, err := q.GetGuildByIDForUpdate(ctx, mine.GuildID)
	if err != nil {
		return 0, nil, nil, guildMsgError("Guild không tồn tại.")
	}
	requireOfficer := func(leaderOnly bool) error {
		if leaderOnly {
			if profile.ProfileID != g.LeaderProfileID {
				return guildMsgError("Bạn không có quyền thực hiện thao tác này.")
			}
			return nil
		}
		if profile.ProfileID != g.LeaderProfileID && profile.ProfileID != g.ViceProfileID {
			return guildMsgError("Bạn không có quyền thực hiện thao tác này.")
		}
		return nil
	}

	switch msgID {
	case protocol.MsgCGuildSkillLearn, protocol.MsgCGuildSkillUnlockSlot, protocol.MsgCGuildSkillEquipSlot:
		nVals := 1
		if msgID == protocol.MsgCGuildSkillEquipSlot {
			nVals = 3
		}
		vals := make([]int, nVals)
		for i := 0; i < nVals; i++ {
			v, err := r.ReadU32()
			if err != nil {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			vals[i] = int(v)
		}
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if err := applyGuildSkillsTx(ctx, q, tables, *profile, &mine, g, msgID, vals, day); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildResearchSkill:
		group, err := r.ReadU32()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		research := make(map[string]int32)
		_ = json.Unmarshal(g.ResearchJson, &research)
		key := strconv.Itoa(int(group))
		nextLvl := int(research[key]) + 1
		row, ok := tables.skills[[2]int{int(group), nextLvl}]
		if !ok {
			return 0, nil, nil, guildMsgError("Guild chưa đủ cấp hoặc kỹ năng đã đạt cấp tối đa.")
		}
		needGuildLvl, _ := strconv.Atoi(row["nNeedGuildLevel"])
		if int(g.Level) < needGuildLvl {
			return 0, nil, nil, guildMsgError("Guild chưa đủ cấp hoặc kỹ năng đã đạt cấp tối đa.")
		}
		cost, _ := strconv.ParseInt(row["nResearchFee"], 10, 64)
		if g.Coin < cost {
			return 0, nil, nil, guildMsgError("Quỹ Guild không đủ để nghiên cứu.")
		}
		g.Coin -= cost
		research[key] = int32(nextLvl)
		g.ResearchJson, _ = json.Marshal(research)
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildCreateTeam:
		tName, err := r.ReadPString()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		ctName, err := checkGuildName(tName)
		if err != nil {
			return 0, nil, nil, err
		}
		teams, err := q.ListGuildTeamsByGuild(ctx, g.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		lvlRow := tables.levels[int(g.Level)]
		maxTeams, _ := strconv.Atoi(lvlRow["nTeamCount"])
		if len(teams) >= maxTeams {
			return 0, nil, nil, guildMsgError("Guild đã đủ số đội theo cấp hiện tại.")
		}
		if g.Coin < 10000 {
			return 0, nil, nil, guildMsgError("Quỹ Guild cần ít nhất 10.000 để tạo đội.")
		}
		if _, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
			GuildID:      g.ID,
			Name:         ctName,
			CreatedAtSec: nowSec,
			Level:        1,
			Coin:         1000,
		}); err != nil {
			return 0, nil, nil, err
		}
		g.Coin -= 1000
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildRename, protocol.MsgCGuildRenameTeam:
		rawName, err := r.ReadPString()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		newName, err := checkGuildName(rawName)
		if err != nil {
			return 0, nil, nil, err
		}
		if msgID == protocol.MsgCGuildRename {
			if err := requireOfficer(true); err != nil {
				return 0, nil, nil, err
			}
			if !protocol.AllZeroBytes(r.RemainingBytes()) {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			pkts, err := spendGuildCardTx(ctx, q, profile.ProfileID, GuildCardRenameID)
			if err != nil {
				return 0, nil, nil, err
			}
			g.Name = newName
			if err := saveGuildTx(ctx, q, g); err != nil {
				return 0, nil, nil, err
			}
			return g.ID, pkts, events, nil
		}
		tid32, err := r.ReadU32()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		t, err := q.GetGuildTeamByID(ctx, int64(tid32))
		if err != nil || t.GuildID != g.ID || t.LeaderProfileID != profile.ProfileID {
			return 0, nil, nil, guildMsgError("Chỉ đội trưởng được đổi tên đội của mình.")
		}
		pkts, err := spendGuildCardTx(ctx, q, profile.ProfileID, GuildCardRenameTeamID)
		if err != nil {
			return 0, nil, nil, err
		}
		t.Name = newName
		if err := saveGuildTeamTx(ctx, q, t); err != nil {
			return 0, nil, nil, err
		}
		return g.ID, pkts, events, nil

	case protocol.MsgCGuildUpgrade:
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		row := tables.levels[int(g.Level)]
		cost, _ := strconv.ParseInt(row["iNextCoin"], 10, 64)
		if cost <= 0 {
			return 0, nil, nil, guildMsgError("Guild đã đạt cấp tối đa.")
		}
		if _, ok := tables.levels[int(g.Level)+1]; !ok {
			return 0, nil, nil, guildMsgError("Guild đã đạt cấp tối đa.")
		}
		if g.Coin < cost {
			return 0, nil, nil, guildMsgError("Quỹ Guild chưa đủ để nâng cấp.")
		}
		g.Coin -= cost
		g.Level++
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildSetChannel, protocol.MsgCGuildSetNotice, protocol.MsgCGuildSetRecruit:
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		text, err := r.ReadPString()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if len([]byte(text)) > 1000 {
			return 0, nil, nil, guildMsgError("Nội dung quá dài hoặc chứa ký tự không hợp lệ.")
		}
		for _, c := range text {
			if c < 32 && c != '\n' && c != '\r' && c != '\t' {
				return 0, nil, nil, guildMsgError("Nội dung quá dài hoặc chứa ký tự không hợp lệ.")
			}
		}
		switch msgID {
		case protocol.MsgCGuildSetChannel:
			g.Channel = text
		case protocol.MsgCGuildSetNotice:
			g.Notice = text
		case protocol.MsgCGuildSetRecruit:
			g.Recruit = text
		}
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildSetConfig:
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		kind, err := r.ReadI32()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		val, err := r.ReadI32()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		switch {
		case kind == 1 && val >= 0 && val <= 7:
			g.Settings = val
		case kind == 2 && val >= 1 && val <= 100:
			g.MinLevel = val
		case kind == 3 && val >= 0 && val <= 100000:
			g.MinLadder = val
		default:
			return 0, nil, nil, guildMsgError("Thiết lập tuyển thành viên không hợp lệ.")
		}
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildLeave, protocol.MsgCGuildKick:
		target := mine
		if msgID == protocol.MsgCGuildKick {
			tName, err := r.ReadPString()
			if err != nil {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			tid32, err := r.ReadU32()
			if err != nil {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			tp, err := q.GetProfileByNameOrUUID(ctx, tName)
			if err != nil {
				return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
			}
			tm, err := q.GetGuildMemberByProfile(ctx, tp.ProfileID)
			if err != nil || tm.GuildID != g.ID || tm.TeamID != int64(tid32) {
				return 0, nil, nil, guildMsgError("Thành viên không thuộc Guild/đội này.")
			}
			target = tm
		}
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		allMembers, err := q.ListGuildMembersByGuild(ctx, g.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		if target.ProfileID == g.LeaderProfileID && len(allMembers) > 1 {
			return 0, nil, nil, guildMsgError("Hãy chuyển chức chủ hội trước khi rời Guild.")
		}
		if msgID == protocol.MsgCGuildKick {
			t, err := q.GetGuildTeamByID(ctx, target.TeamID)
			if err != nil {
				return 0, nil, nil, err
			}
			ownTeam, err := q.GetGuildTeamByID(ctx, mine.TeamID)
			if err != nil {
				return 0, nil, nil, err
			}
			allowed := profile.ProfileID == g.LeaderProfileID ||
				(profile.ProfileID == g.ViceProfileID && target.ProfileID != g.LeaderProfileID) ||
				(ownTeam.LeaderProfileID == profile.ProfileID && mine.TeamID == target.TeamID &&
					target.ProfileID != g.LeaderProfileID && target.ProfileID != g.ViceProfileID)
			if !allowed || target.ProfileID == profile.ProfileID {
				return 0, nil, nil, guildMsgError("Bạn không có quyền đuổi thành viên này.")
			}
			tAcct, _ := loadGuildAccount(ctx, q, target.ProfileID, day)
			last := tAcct.LastSeen
			if last == 0 {
				last = nowSec
			}
			days := int64(0)
			if !onlineProfiles[target.ProfileID] && nowSec > last {
				days = (nowSec - last) / 86400
			}
			var rG, rT int64
			switch {
			case days < 2:
				rG, rT = 30, 70
			case days < 3:
				rG, rT = 20, 40
			case days < 5:
				rG, rT = 10, 20
			case days < 7:
				rG, rT = 5, 10
			default:
				rG, rT = 0, 0
			}
			costG := target.AllMerit * rG / 100
			costT := target.AllMerit * rT / 100
			if g.Coin < costG || t.Coin < costT {
				return 0, nil, nil, guildMsgError("Quỹ Guild hoặc đội không đủ phí đuổi thành viên.")
			}
			g.Coin -= costG
			t.Coin -= costT
			if err := saveGuildTeamTx(ctx, q, t); err != nil {
				return 0, nil, nil, err
			}
		}
		tProf, err := q.GetProfileByID(ctx, target.ProfileID)
		if err != nil {
			return 0, nil, nil, err
		}
		noteID := protocol.MsgSGuildMemberLeft
		if msgID == protocol.MsgCGuildKick {
			noteID = protocol.MsgSGuildMemberKicked
		}
		removedFrame := protocol.EncodeGuildMemberRemoved(noteID, tProf.CharUuid)
		for _, m := range allMembers {
			events[m.ProfileID] = [][]byte{removedFrame}
		}
		if err := q.DeleteGuildMember(ctx, target.ProfileID); err != nil {
			return 0, nil, nil, err
		}
		if g.ViceProfileID == target.ProfileID {
			g.ViceProfileID = 0
		}
		teams, err := q.ListGuildTeamsByGuild(ctx, g.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		for _, t := range teams {
			if t.LeaderProfileID == target.ProfileID {
				t.LeaderProfileID = 0
				if err := saveGuildTeamTx(ctx, q, t); err != nil {
					return 0, nil, nil, err
				}
			}
		}
		remaining, err := q.ListGuildMembersByGuild(ctx, g.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		if len(remaining) == 0 {
			if err := q.DeleteGuild(ctx, g.ID); err != nil {
				return 0, nil, nil, err
			}
			return 0, nil, events, nil
		}
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildSetPost:
		tName, err := r.ReadPString()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		post, err := r.ReadI32()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		tid32, err := r.ReadU32()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		tp, err := q.GetProfileByNameOrUUID(ctx, tName)
		if err != nil {
			return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
		}
		target, err := q.GetGuildMemberByProfile(ctx, tp.ProfileID)
		if err != nil || target.GuildID != g.ID || target.TeamID != int64(tid32) {
			return 0, nil, nil, guildMsgError("Thành viên không thuộc Guild/đội này.")
		}
		t, err := q.GetGuildTeamByID(ctx, int64(tid32))
		if err != nil {
			return 0, nil, nil, err
		}
		if post == 9 || post == 10 || target.ProfileID == g.LeaderProfileID || target.ProfileID == g.ViceProfileID {
			if err := requireOfficer(true); err != nil {
				return 0, nil, nil, err
			}
		} else if profile.ProfileID != g.LeaderProfileID && profile.ProfileID != g.ViceProfileID && profile.ProfileID != t.LeaderProfileID {
			return 0, nil, nil, guildMsgError("Bạn không có quyền thay chức vụ này.")
		}
		switch post {
		case 10:
			if target.ProfileID == profile.ProfileID {
				return 0, nil, nil, guildMsgError("Nhân vật đã là chủ hội.")
			}
			g.LeaderProfileID = target.ProfileID
			if g.ViceProfileID == target.ProfileID {
				g.ViceProfileID = 0
			}
		case 9:
			if target.ProfileID == g.LeaderProfileID {
				return 0, nil, nil, guildMsgError("Không thể đặt chủ hội làm phó hội.")
			}
			g.ViceProfileID = target.ProfileID
		case 5:
			t.LeaderProfileID = target.ProfileID
		case 0:
			if target.ProfileID == g.LeaderProfileID {
				return 0, nil, nil, guildMsgError("Chức vụ không hợp lệ.")
			}
			if g.ViceProfileID == target.ProfileID {
				g.ViceProfileID = 0
			}
			if t.LeaderProfileID == target.ProfileID {
				t.LeaderProfileID = 0
			}
		default:
			return 0, nil, nil, guildMsgError("Chức vụ không hợp lệ.")
		}
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}
		if err := saveGuildTeamTx(ctx, q, t); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildAcceptApply, protocol.MsgCGuildRejectApply:
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		name, err := r.ReadPString()
		if err != nil {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		var tid32 uint32
		if msgID == protocol.MsgCGuildAcceptApply {
			tid32, err = r.ReadU32()
			if err != nil {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
		}
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if msgID == protocol.MsgCGuildRejectApply && name == "" {
			if err := q.DeleteAllGuildApplications(ctx, g.ID); err != nil {
				return 0, nil, nil, err
			}
			break
		}
		if name == "" {
			return 0, nil, nil, guildMsgError("Đơn xin vào Guild không còn tồn tại.")
		}
		tp, err := q.GetProfileByNameOrUUID(ctx, name)
		if err != nil {
			return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
		}
		if _, err := q.GetGuildRequest(ctx, sqlcdb.GetGuildRequestParams{
			GuildID:   g.ID,
			ProfileID: tp.ProfileID,
			Kind:      "application",
			TeamID:    0,
		}); err != nil {
			return 0, nil, nil, guildMsgError("Đơn xin vào Guild không còn tồn tại.")
		}
		if msgID == protocol.MsgCGuildAcceptApply {
			if err := joinGuildTx(ctx, q, g, tp, int64(tid32), nowSec, day, 0); err != nil {
				return 0, nil, nil, err
			}
		} else {
			if err := q.DeleteGuildApplication(ctx, sqlcdb.DeleteGuildApplicationParams{
				GuildID:   g.ID,
				ProfileID: tp.ProfileID,
			}); err != nil {
				return 0, nil, nil, err
			}
		}

	case protocol.MsgCGuildDisbandTeam:
		if err := requireOfficer(false); err != nil {
			return 0, nil, nil, err
		}
		tid32, err := r.ReadU32()
		if err != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		t, err := q.GetGuildTeamByID(ctx, int64(tid32))
		if err != nil || t.GuildID != g.ID {
			return 0, nil, nil, guildMsgError("Đội không thuộc Guild.")
		}
		cnt, err := q.CountGuildMembersByTeam(ctx, t.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		if cnt > 0 {
			return 0, nil, nil, guildMsgError("Hãy chuyển hết thành viên trước khi giải tán đội.")
		}
		teams, err := q.ListGuildTeamsByGuild(ctx, g.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		if len(teams) <= 1 {
			return 0, nil, nil, guildMsgError("Guild phải giữ ít nhất một đội.")
		}
		if err := q.DeleteGuildTeam(ctx, t.ID); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildMoveMember:
		origin, err1 := r.ReadU32()
		firstName, err2 := r.ReadPString()
		destID, err3 := r.ReadU32()
		secondName, err4 := r.ReadPString()
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		fp, err := q.GetProfileByNameOrUUID(ctx, firstName)
		if err != nil {
			return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
		}
		first, err := q.GetGuildMemberByProfile(ctx, fp.ProfileID)
		if err != nil || first.GuildID != g.ID || first.TeamID != int64(origin) {
			return 0, nil, nil, guildMsgError("Thành viên không thuộc Guild/đội này.")
		}
		var other *sqlcdb.GuildMember
		if secondName != "" {
			sp, err := q.GetProfileByNameOrUUID(ctx, secondName)
			if err != nil {
				return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
			}
			om, err := q.GetGuildMemberByProfile(ctx, sp.ProfileID)
			if err != nil || om.GuildID != g.ID || om.TeamID != int64(destID) {
				return 0, nil, nil, guildMsgError("Thành viên không thuộc Guild/đội này.")
			}
			other = &om
		}
		if profile.ProfileID != first.ProfileID || other != nil {
			if err := requireOfficer(false); err != nil {
				return 0, nil, nil, err
			}
		}
		dest, err := q.GetGuildTeamByID(ctx, int64(destID))
		if err != nil {
			return 0, nil, nil, guildMsgError("Đội đích không tồn tại.")
		}
		if err := moveGuildMemberTx(ctx, q, g.ID, first, dest, other, nowSec); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildInviteTeam, protocol.MsgCGuildInvite:
		var tid32 uint32
		var targetName string
		if msgID == protocol.MsgCGuildInviteTeam {
			t, e1 := r.ReadU32()
			n, e2 := r.ReadPString()
			if e1 != nil || e2 != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			tid32, targetName = t, n
		} else {
			n, e1 := r.ReadPString()
			t, e2 := r.ReadU32()
			if e1 != nil || e2 != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			targetName, tid32 = n, t
		}
		t, err := q.GetGuildTeamByID(ctx, int64(tid32))
		if err != nil || t.GuildID != g.ID {
			return 0, nil, nil, guildMsgError("Đội không thuộc Guild.")
		}
		if profile.ProfileID != g.LeaderProfileID && profile.ProfileID != g.ViceProfileID && profile.ProfileID != t.LeaderProfileID && (g.Settings&4) == 0 {
			return 0, nil, nil, guildMsgError("Guild chưa cho thành viên thường mời người.")
		}
		tp, err := q.GetProfileByNameOrUUID(ctx, targetName)
		if err != nil {
			return 0, nil, nil, guildMsgError("Không tìm thấy nhân vật.")
		}
		tm, tmErr := q.GetGuildMemberByProfile(ctx, tp.ProfileID)
		hasMember := tmErr == nil
		if tp.ProfileID == profile.ProfileID ||
			(hasMember && (msgID == protocol.MsgCGuildInvite || tm.GuildID != g.ID)) ||
			(msgID == protocol.MsgCGuildInviteTeam && !hasMember) {
			return 0, nil, nil, guildMsgError("Không thể mời nhân vật này.")
		}
		if err := q.UpsertGuildRequest(ctx, sqlcdb.UpsertGuildRequestParams{
			GuildID:          g.ID,
			ProfileID:        tp.ProfileID,
			TeamID:           t.ID,
			Kind:             "invite",
			StarterProfileID: profile.ProfileID,
		}); err != nil {
			return 0, nil, nil, err
		}
		if msgID == protocol.MsgCGuildInvite {
			events[tp.ProfileID] = [][]byte{
				protocol.EncodeGuildInviteNotify(profile.Name, uint32(g.ID), g.Name, uint32(t.ID), t.Name),
			}
		} else {
			events[tp.ProfileID] = [][]byte{
				protocol.EncodeGuildTeamInviteNotify(profile.CharUuid, tp.CharUuid, uint32(t.ID), t.Name),
			}
		}

	case protocol.MsgCGuildAcceptTeamInvite:
		tid32, err1 := r.ReadU32()
		text, err2 := r.ReadPString()
		if err1 != nil || err2 != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if text != profile.CharUuid {
			return 0, nil, nil, guildMsgError("Chỉ người nhận được chấp nhận lời mời chuyển đội.")
		}
		if _, err := q.GetGuildRequest(ctx, sqlcdb.GetGuildRequestParams{
			GuildID:   g.ID,
			ProfileID: profile.ProfileID,
			Kind:      "invite",
			TeamID:    int64(tid32),
		}); err != nil {
			return 0, nil, nil, guildMsgError("Không có lời mời chuyển đội này.")
		}
		dest, err := q.GetGuildTeamByID(ctx, int64(tid32))
		if err != nil {
			return 0, nil, nil, guildMsgError("Đội đích không tồn tại.")
		}
		if err := moveGuildMemberTx(ctx, q, g.ID, mine, dest, nil, nowSec); err != nil {
			return 0, nil, nil, err
		}
		if err := q.DeleteGuildRequestsByProfileKind(ctx, sqlcdb.DeleteGuildRequestsByProfileKindParams{
			ProfileID: profile.ProfileID,
			Kind:      "invite",
		}); err != nil {
			return 0, nil, nil, err
		}

	case protocol.MsgCGuildQueryApply, protocol.MsgCGuildViewTeam, protocol.MsgCGuildQuerySnapshot, protocol.MsgCGuildView:
		if msgID == protocol.MsgCGuildViewTeam {
			tid32, err := r.ReadU32()
			if err != nil {
				return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
			}
			t, err := q.GetGuildTeamByID(ctx, int64(tid32))
			if err != nil || t.GuildID != g.ID {
				return 0, nil, nil, guildMsgError("Đội không thuộc Guild.")
			}
		}
		if msgID == protocol.MsgCGuildQueryApply {
			if err := requireOfficer(false); err != nil {
				return 0, nil, nil, err
			}
		}
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}

	case protocol.MsgCGuildChangeTeamPvEFlag:
		isOpenByte, err1 := r.ReadU8()
		if err1 != nil || !protocol.AllZeroBytes(r.RemainingBytes()) {
			return 0, nil, nil, guildMsgError("Yêu cầu Guild không hợp lệ.")
		}
		if mine.TeamID <= 0 {
			return 0, nil, nil, guildMsgError("Bạn chưa thuộc đội nào trong Guild.")
		}
		t, err := q.GetGuildTeamByID(ctx, mine.TeamID)
		if err != nil || t.GuildID != g.ID {
			return 0, nil, nil, guildMsgError("Đội không thuộc Guild.")
		}
		if profile.ProfileID != t.LeaderProfileID &&
			profile.ProfileID != g.LeaderProfileID &&
			profile.ProfileID != g.ViceProfileID {
			return 0, nil, nil, guildMsgError("Chỉ đội trưởng hoặc lãnh đạo Quân đoàn mới có quyền bật/tắt phụ bản team.")
		}
		if _, err := SyncTeamPvEFlagForDay(ctx, q, tables.cat, &t, day); err != nil {
			return 0, nil, nil, err
		}
		flags := uint32(t.ExtFlag)
		if isOpenByte != 0 {
			if flags&TeamExtFlagOpenPvE != 0 {
				if flags&TeamExtFlagWillClosePvE != 0 {
					t.ExtFlag = int32(flags &^ TeamExtFlagWillClosePvE)
					t.PveFlagDay = day
					if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
						ID:         t.ID,
						Coin:       t.Coin,
						ExtFlag:    t.ExtFlag,
						PveFlagDay: t.PveFlagDay,
					}); err != nil {
						return 0, nil, nil, err
					}
				}
			} else {
				fee := TeamPvEKeepFee(tables.cat, int(t.Level))
				if t.Coin < fee {
					return 0, nil, nil, guildMsgError(fmt.Sprintf("Quỹ đội không đủ %d xu để mở phụ bản team.", fee))
				}
				t.Coin -= fee
				t.ExtFlag = int32(TeamExtFlagOpenPvE)
				t.PveFlagDay = day
				if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
					ID:         t.ID,
					Coin:       t.Coin,
					ExtFlag:    t.ExtFlag,
					PveFlagDay: t.PveFlagDay,
				}); err != nil {
					return 0, nil, nil, err
				}
			}
		} else {
			if flags&TeamExtFlagOpenPvE != 0 && flags&TeamExtFlagWillClosePvE == 0 {
				t.ExtFlag = int32(flags | TeamExtFlagWillClosePvE)
				t.PveFlagDay = day
				if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
					ID:         t.ID,
					Coin:       t.Coin,
					ExtFlag:    t.ExtFlag,
					PveFlagDay: t.PveFlagDay,
				}); err != nil {
					return 0, nil, nil, err
				}
			}
		}

	default:
		return 0, nil, nil, guildMsgError("Thao tác Guild chưa hỗ trợ.")
	}

	return g.ID, nil, events, nil
}

func saveGuildTx(ctx context.Context, q *sqlcdb.Queries, g sqlcdb.Guild) error {
	return q.UpdateGuild(ctx, sqlcdb.UpdateGuildParams{
		ID:              g.ID,
		Name:            g.Name,
		Level:           g.Level,
		Coin:            g.Coin,
		LeaderProfileID: g.LeaderProfileID,
		ViceProfileID:   g.ViceProfileID,
		Settings:        g.Settings,
		MinLevel:        g.MinLevel,
		MinLadder:       g.MinLadder,
		Notice:          g.Notice,
		Recruit:         g.Recruit,
		Channel:         g.Channel,
		ResearchJson:    g.ResearchJson,
	})
}

func saveGuildTeamTx(ctx context.Context, q *sqlcdb.Queries, t sqlcdb.GuildTeam) error {
	return q.UpdateGuildTeam(ctx, sqlcdb.UpdateGuildTeamParams{
		ID:              t.ID,
		Name:            t.Name,
		LeaderProfileID: t.LeaderProfileID,
		Level:           t.Level,
		Coin:            t.Coin,
		Glory:           t.Glory,
		Merit:           t.Merit,
	})
}

func moveGuildMemberTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	guildID int64,
	first sqlcdb.GuildMember,
	dest sqlcdb.GuildTeam,
	other *sqlcdb.GuildMember,
	nowSec int64,
) error {
	if dest.GuildID != guildID || dest.ID == first.TeamID {
		return guildMsgError("Đội đích không hợp lệ.")
	}
	moving := []*sqlcdb.GuildMember{&first}
	if other != nil {
		moving = append(moving, other)
	} else {
		cnt, err := q.CountGuildMembersByTeam(ctx, dest.ID)
		if err != nil {
			return err
		}
		if cnt >= GuildMaxTeamMembers {
			return guildMsgError("Đội đích đã đầy.")
		}
	}
	for _, m := range moving {
		if m.TransferredAtSec > 0 && nowSec-m.TransferredAtSec < 86400 {
			return guildMsgError("Chưa đủ 1 ngày từ lần chuyển đội trước.")
		}
		t, err := q.GetGuildTeamByID(ctx, m.TeamID)
		if err != nil {
			return err
		}
		if t.LeaderProfileID == m.ProfileID {
			return guildMsgError("Hãy chuyển chức đội trưởng trước khi chuyển đội.")
		}
	}
	origTeam := first.TeamID
	first.TeamID = dest.ID
	if other != nil {
		other.TeamID = origTeam
	}
	for _, m := range moving {
		m.Merit -= m.Merit / 2
		m.TransferredAtSec = nowSec
		if err := q.UpdateGuildMember(ctx, sqlcdb.UpdateGuildMemberParams{
			ProfileID:        m.ProfileID,
			TeamID:           m.TeamID,
			TransferredAtSec: m.TransferredAtSec,
			Merit:            m.Merit,
			AllMerit:         m.AllMerit,
		}); err != nil {
			return err
		}
	}
	return nil
}

func applyGuildSkillsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	tables guildTables,
	profile sqlcdb.Profile,
	mine *sqlcdb.GuildMember,
	g sqlcdb.Guild,
	msgID uint16,
	values []int,
	day string,
) error {
	acct, err := loadGuildAccount(ctx, q, profile.ProfileID, day)
	if err != nil {
		return err
	}
	research := make(map[string]int32)
	_ = json.Unmarshal(g.ResearchJson, &research)

	switch msgID {
	case protocol.MsgCGuildSkillLearn:
		group := values[0]
		key := strconv.Itoa(group)
		nextLvl := int(acct.Learned[key]) + 1
		row, ok := tables.skills[[2]int{group, nextLvl}]
		if !ok || int32(nextLvl) > research[key] {
			return guildMsgError("Guild chưa nghiên cứu cấp kỹ năng này.")
		}
		minCharLvl, _ := strconv.Atoi(row["nCharLevelMin"])
		if int(profile.Level) < minCharLvl {
			return guildMsgError("Nhân vật chưa đủ cấp học kỹ năng.")
		}
		cost, _ := strconv.ParseInt(row["nNeedMerit"], 10, 64)
		if mine.Merit < cost {
			return guildMsgError("Không đủ cống hiến học kỹ năng.")
		}
		mine.Merit -= cost
		acct.Learned[key] = int32(nextLvl)

	case protocol.MsgCGuildSkillUnlockSlot:
		slot := values[0]
		idx := skillSlotIndex(slot)
		if idx < 0 || (acct.Flags&(1<<uint(slot))) != 0 {
			return guildMsgError("Ô kỹ năng không hợp lệ hoặc đã mở.")
		}
		cost := int64(750 * idx * idx)
		if mine.Merit < cost {
			return guildMsgError("Không đủ cống hiến mở ô kỹ năng.")
		}
		mine.Merit -= cost
		acct.Flags |= 1 << uint(slot)

	default: // 322
		slot, group, level := values[0], values[1], values[2]
		if !isValidSkillSlot(slot) || (acct.Flags&(1<<uint(slot))) == 0 {
			return guildMsgError("Ô kỹ năng chưa mở.")
		}
		slotKey := strconv.Itoa(slot)
		if group == 0 && level == 0 {
			delete(acct.Slots, slotKey)
		} else {
			gKey := strconv.Itoa(group)
			learned := int(acct.Learned[gKey])
			resLvl := int(research[gKey])
			maximum := min(learned, resLvl)
			if level < 1 || level > learned || maximum == 0 {
				return guildMsgError("Kỹ năng chưa học hoặc Guild chưa nghiên cứu.")
			}
			if level > maximum {
				level = maximum
			}
			row, ok := tables.skills[[2]int{group, level}]
			if !ok || level < 1 || level > maximum {
				return guildMsgError("Kỹ năng chưa học hoặc vượt cấp Guild đã nghiên cứu.")
			}
			pvpSkillID, _ := strconv.Atoi(row["nSkillTpltPvpId"])
			skillType := tables.types[pvpSkillID]
			isActive := skillType == 1 || skillType == 2
			if (slot == 1) != isActive {
				return guildMsgError("Kỹ năng không đúng loại ô chủ động/bị động.")
			}
			for k, v := range acct.Slots {
				kInt, _ := strconv.Atoi(k)
				if kInt != slot && int(v[0]) == group {
					return guildMsgError("Kỹ năng này đã được xếp ở ô khác.")
				}
			}
			acct.Slots[slotKey] = [2]int32{int32(group), int32(level)}
		}
	}

	if err := q.UpdateGuildMember(ctx, sqlcdb.UpdateGuildMemberParams{
		ProfileID:        mine.ProfileID,
		TeamID:           mine.TeamID,
		TransferredAtSec: mine.TransferredAtSec,
		Merit:            mine.Merit,
		AllMerit:         mine.AllMerit,
	}); err != nil {
		return err
	}
	return saveGuildAccount(ctx, q, profile.ProfileID, acct)
}

func purchaseGuildItemTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	profile *sqlcdb.Profile,
	payload []byte,
	nowSec int64,
	day string,
) (int64, [][]byte, map[int64][][]byte, error) {
	if len(payload) < 22 {
		return 0, nil, nil, guildMsgError("Yêu cầu thanh toán không hợp lệ.")
	}
	r := protocol.NewReader(payload)
	kind, err1 := r.ReadI32()
	goods, err2 := r.ReadU32()
	coin, err3 := r.ReadU32()
	price, err4 := r.ReadI32()
	count, err5 := r.ReadI32()
	n, err6 := r.ReadU16()
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
		return 0, nil, nil, guildMsgError("Yêu cầu thanh toán không hợp lệ.")
	}
	itemID := int(goods) - GuildGoodsBase
	silverDonation := kind == 8 && itemID == GuildDonationItem && coin == 2
	countLimit := int32(100000)
	if silverDonation {
		countLimit = GuildDonationSilverDailyCoins / 100
	}
	if n > 6 || count < 1 || count > countLimit || r.Remaining() < int(n)*8 || !protocol.AllZeroBytes(r.RemainingBytes()[int(n)*8:]) {
		return 0, nil, nil, guildMsgError("Số lượng mua không hợp lệ.")
	}
	paid := make(map[uint32]int32, n)
	for i := 0; i < int(n); i++ {
		k, e1 := r.ReadU32()
		v, e2 := r.ReadI32()
		if e1 != nil || e2 != nil || k < 1 || k > 6 || v < 0 {
			return 0, nil, nil, guildMsgError("Yêu cầu thanh toán không hợp lệ.")
		}
		if _, dup := paid[k]; dup {
			return 0, nil, nil, guildMsgError("Yêu cầu thanh toán không hợp lệ.")
		}
		paid[k] = v
	}
	if len(paid) != int(n) {
		return 0, nil, nil, guildMsgError("Yêu cầu thanh toán không hợp lệ.")
	}

	var expected int32
	var gid int64
	var packets [][]byte

	switch {
	case kind == 1 && guildCardIDs[itemID]:
		expected = GuildCardPrice
		if coin != 2 || count > 9999 {
			return 0, nil, nil, guildMsgError("Thẻ Guild chỉ bán bằng bạc.")
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profile.ProfileID)
		if err != nil {
			return 0, nil, nil, err
		}
		var target *sqlcdb.InventoryItem
		used := make(map[int]bool)
		for i := range items {
			if items[i].Container == 2 {
				used[int(items[i].SlotNo)] = true
				if int(items[i].TemplateID) == itemID && target == nil {
					target = &items[i]
				}
			}
		}
		if target == nil {
			capLimit := int(profile.InventorySlots)
			if capLimit <= 0 {
				capLimit = 90
			}
			slot := -1
			for s := 0; s < capLimit; s++ {
				if !used[s] {
					slot = s
					break
				}
			}
			if slot < 0 {
				return 0, nil, nil, guildMsgError("Túi vật phẩm đã đầy.")
			}
			newIt := sqlcdb.InventoryItem{
				ProfileID:  profile.ProfileID,
				Container:  2,
				Uuid:       fmt.Sprintf("guild-card-%d-%s", itemID, newHex8()),
				TemplateID: int32(itemID),
				Count:      count,
				CreateTime: int32(nowSec),
				SlotNo:     int16(slot),
			}
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  newIt.ProfileID,
				Container:  newIt.Container,
				Uuid:       newIt.Uuid,
				TemplateID: newIt.TemplateID,
				Count:      newIt.Count,
				CreateTime: newIt.CreateTime,
				SlotNo:     newIt.SlotNo,
			}); err != nil {
				return 0, nil, nil, err
			}
			target = &newIt
		} else {
			if target.Count+count > 9999 {
				return 0, nil, nil, guildMsgError("Tối đa 9.999 thẻ mỗi loại.")
			}
			target.Count += count
			if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
				ProfileID: profile.ProfileID,
				Container: target.Container,
				Uuid:      target.Uuid,
				Count:     target.Count,
				ExtFlag:   target.ExtFlag,
			}); err != nil {
				return 0, nil, nil, err
			}
		}
		packets = append(packets, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(2, []protocol.InventoryItem{dbItemToWire(*target)}, 2),
		))

	case kind == 8 && itemID == GuildDonationItem && (coin == 1 || coin == 2):
		mine, err := q.GetGuildMemberByProfile(ctx, profile.ProfileID)
		if err != nil {
			return 0, nil, nil, guildMsgError("Bạn chưa tham gia Guild.")
		}
		g, err := q.GetGuildByIDForUpdate(ctx, mine.GuildID)
		if err != nil {
			return 0, nil, nil, err
		}
		t, err := q.GetGuildTeamByID(ctx, mine.TeamID)
		if err != nil {
			return 0, nil, nil, err
		}
		acct, err := loadGuildAccount(ctx, q, profile.ProfileID, day)
		if err != nil {
			return 0, nil, nil, err
		}
		expected = 1
		cur := &acct.CashDonation
		capPts := int64(GuildDonationCashDailyPoints)
		if coin == 2 {
			expected = 100
			cur = &acct.SilverDonation
			capPts = GuildDonationSilverDailyPoints
		}
		amount := int64(count) * 10
		if *cur < 0 || *cur > math.MaxInt32 {
			return 0, nil, nil, guildMsgError("Bộ đếm đóng góp chưa hợp lệ. Chưa trừ tiền.")
		}
		if *cur+amount > capPts {
			return 0, nil, nil, guildMsgError("Vượt giới hạn đóng góp hôm nay.")
		}
		cumulativeChecks := []struct {
			cur   int64
			add   int64
			label string
		}{
			{mine.Merit, amount, "Cống hiến hiện tại"},
			{mine.AllMerit, amount, "Tổng cống hiến"},
			{g.Coin, int64(count) * 3, "Quỹ Guild"},
			{t.Coin, int64(count) * 7, "Quỹ Team"},
			{t.Merit, amount, "Cống hiến Team"},
		}
		for _, c := range cumulativeChecks {
			if c.cur < 0 || c.cur > math.MaxInt32-c.add {
				return 0, nil, nil, guildMsgError(c.label + " sẽ vượt giới hạn 2.147.483.647 của giao thức. Chưa trừ tiền.")
			}
		}
		*cur += amount
		mine.Merit += amount
		mine.AllMerit += amount
		g.Coin += int64(count) * 3
		t.Coin += int64(count) * 7
		t.Merit += amount
		if err := q.UpdateGuildMember(ctx, sqlcdb.UpdateGuildMemberParams{
			ProfileID:        mine.ProfileID,
			TeamID:           mine.TeamID,
			TransferredAtSec: mine.TransferredAtSec,
			Merit:            mine.Merit,
			AllMerit:         mine.AllMerit,
		}); err != nil {
			return 0, nil, nil, err
		}
		if err := saveGuildTx(ctx, q, g); err != nil {
			return 0, nil, nil, err
		}
		if err := saveGuildTeamTx(ctx, q, t); err != nil {
			return 0, nil, nil, err
		}
		if err := saveGuildAccount(ctx, q, profile.ProfileID, acct); err != nil {
			return 0, nil, nil, err
		}
		gid = g.ID

	default:
		return 0, nil, nil, guildMsgError("Mặt hàng Guild chưa được mở.")
	}

	cost := int64(expected) * int64(count)
	for k, v := range paid {
		if k != coin && v != 0 {
			return 0, nil, nil, guildMsgError("Giá hoặc loại tiền không đúng.")
		}
	}
	if price != expected || int64(paid[coin]) != cost {
		return 0, nil, nil, guildMsgError("Giá hoặc loại tiền không đúng.")
	}
	curName, err := CoinTypeToCurrency(int(coin))
	if err != nil {
		return 0, nil, nil, guildMsgError("Loại tiền không hợp lệ.")
	}
	if err := ApplyCurrencyDeltaTx(
		ctx, q, profile, curName, -cost,
		"guild_purchase", fmt.Sprintf("guild:%d:%d:%s", profile.ProfileID, nowSec, newHex8()),
	); err != nil {
		return 0, nil, nil, guildMsgError("Không đủ tiền.")
	}

	packets = append([][]byte{protocol.EncodeCurrencyUpdate(CurrenciesOf(*profile))}, packets...)
	return gid, packets, make(map[int64][][]byte), nil
}
