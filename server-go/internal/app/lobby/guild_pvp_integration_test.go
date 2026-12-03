package lobby_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func loginGateAccount(t *testing.T, ctx context.Context, srvURL, username, password string) wsGateClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	loginBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := client.Post(srvURL+"/api/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatalf("POST /api/login: %v", err)
	}
	_ = resp.Body.Close()

	sessResp, err := client.Post(srvURL+"/api/session", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatalf("POST /api/session: %v", err)
	}
	var sessOut auth.ResponseBody
	if err := json.NewDecoder(sessResp.Body).Decode(&sessOut); err != nil {
		t.Fatal(err)
	}
	_ = sessResp.Body.Close()

	parsedURL, _ := url.Parse(srvURL)
	cookies := jar.Cookies(parsedURL)

	authWS := dialWS(t, ctx, srvURL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480"))
	readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC51(username, sessOut.LoginToken))
	authReplies := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSServerList)
	var gameToken uint32
	var profileID int64
	for _, f := range authReplies {
		if f.MsgID == protocol.MsgSAuthOK {
			r := protocol.NewReader(f.Payload)
			gameToken, _ = r.ReadU32()
			_, _ = r.ReadU32()
			_, _ = r.ReadU32()
			pid32, _ := r.ReadU32()
			profileID = int64(pid32)
		}
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	gateWS := dialWS(t, ctx, srvURL, "GATE", cookies)
	gateDec := &protocol.StreamDecoder{}
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480"))
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSVersionOK)
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID))
	pickFrames := readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSCharPickApproved)
	charUUID, _ := protocol.NewReader(pickFrames[len(pickFrames)-1].Payload).ReadPString()
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, profileID))
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSSettingFlags)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil))
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSGarageList)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil))
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil))
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSPingReply)
	return wsGateClient{profileID: profileID, charUUID: charUUID, ws: gateWS, dec: gateDec}
}

func TestPvPGuildSkillSlot4CastViaWS(t *testing.T) {
	t.Parallel()
	pool, _, _, _, srv, clk := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Register alpha, create guild + research + learned + equipped skills, then reconnect so RoomProfile picks it up.
	alpha0 := connectGateAccount(t, ctx, srv.URL, "guild_pvp_alpha", "password123")
	alphaID := alpha0.profileID
	_ = alpha0.ws.CloseNow()

	q := sqlcdb.New(pool)
	researchJSON, _ := json.Marshal(map[string]int32{
		"1100": 1,
		"1200": 1,
	})
	g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
		Name:            "PvPGuild",
		Level:           2,
		LeaderProfileID: alphaID,
		ResearchJson:    researchJSON,
	})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	team, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID:         g.ID,
		Name:            "Team1",
		LeaderProfileID: alphaID,
		Level:           1,
	})
	if err != nil {
		t.Fatalf("CreateGuildTeam: %v", err)
	}
	if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
		ProfileID: alphaID,
		GuildID:   g.ID,
		TeamID:    team.ID,
	}); err != nil {
		t.Fatalf("UpsertGuildMember: %v", err)
	}
	slotsJSON, _ := json.Marshal(map[string][2]int32{
		"1": {1100, 1},
		"2": {1200, 1},
	})
	learnedJSON, _ := json.Marshal(map[string]int32{
		"1100": 1,
		"1200": 1,
	})
	if err := q.UpsertGuildAccount(ctx, sqlcdb.UpsertGuildAccountParams{
		ProfileID:   alphaID,
		LearnedJson: learnedJSON,
		SlotsJson:   slotsJSON,
		Flags:       6, // slots 1 and 2 unlocked (1<<1 | 1<<2)
	}); err != nil {
		t.Fatalf("UpsertGuildAccount: %v", err)
	}

	alpha := loginGateAccount(t, ctx, srv.URL, "guild_pvp_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()

	beta := connectGateAccount(t, ctx, srv.URL, "guild_pvp_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()

	// 2. Alpha creates a PvP room, Beta joins.
	createFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "alpha-create",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, createFrame); err != nil {
		t.Fatal(err)
	}
	alphaCreateFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var roomCode string
	var roomID uint32
	for _, fr := range alphaCreateFrames {
		if fr.MsgID == protocol.MsgSRoomsV1Reply {
			raw, err := protocol.DecodeRoomsV1Payload(fr.Payload, protocol.RoomsV1MaxReplyBytes)
			if err != nil {
				t.Fatal(err)
			}
			var rep rooms.RoomsV1Reply
			if err := json.Unmarshal(raw, &rep); err != nil {
				t.Fatal(err)
			}
			if rep.OK && rep.Room != nil {
				roomCode = rep.Room.Code
				roomID = rep.Room.RoomID
			}
		}
	}
	if roomCode == "" || roomID == 0 {
		t.Fatal("failed to read room code/id")
	}

	joinFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "join", "request_id": "beta-join", "code": roomCode, "camp": 2,
	})
	if err := beta.ws.Write(ctx, websocket.MessageBinary, joinFrame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	// 3. Beta readies, Alpha starts selection, both lock.
	wReady := protocol.NewWriter(5)
	wReady.WriteU8(2)
	wReady.WriteU32(uint32(beta.profileID))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(uint32(alpha.profileID))
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(roomID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	startA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSStartGame)
	sceneID := binary.LittleEndian.Uint32(startA[len(startA)-1].Payload[0:4])

	// 4. Both send C552 -> barrier opens, receive MsgSBattleScene.
	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleScene)

	// Advance fake clock past pre-match intro countdown so Arena.InputOpen is true.
	clk.(interface{ Advance(time.Duration) }).Advance(5 * time.Second)
	time.Sleep(50 * time.Millisecond)

	// 5. Alpha casts Guild Skill on slot 4 via C503 (MsgCBattleSkill).
	skillPayload := arena.EncodeSkillInput(arena.SkillInput{
		SceneID:  sceneID,
		Slot:     4,
		TargetID: 0,
		DX:       500,
		DY:       600,
	})
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSkill, skillPayload)); err != nil {
		t.Fatal(err)
	}

	// Wait up to 2s for MsgSBattleCooldown (1572) from slot 4 cast.
	castCtx, castCancel := context.WithTimeout(ctx, 2*time.Second)
	defer castCancel()
	frames := readFramesUntil(t, castCtx, alpha.ws, alpha.dec, protocol.MsgSBattleCooldown)
	cdFrame := frames[len(frames)-1]
	cd, err := arena.DecodeCooldown(cdFrame.Payload)
	if err != nil {
		t.Fatalf("DecodeCooldown: %v", err)
	}
	if cd.SkillID != 510101 || cd.Slot != 4 || cd.EndMS == 0 {
		t.Fatalf("unexpected guild skill cooldown: %+v (want SkillID=510101, Slot=4, EndMS>0)", cd)
	}
}
