// Package wsbridge implements WebSocket session transport and Sixcube wire validation
// ported from Python's html5_bridge.py directly into the Go server.
package wsbridge

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/protocol"
)

// GuardError describes a wire or policy validation failure mapped to a WebSocket close code.
type GuardError struct {
	Code    websocket.StatusCode
	Message string
}

func (e *GuardError) Error() string {
	return e.Message
}

// SessionLookup resolves web login tokens and character ownership for NativeGuard.
type SessionLookup interface {
	TokenOwner(ctx context.Context, token string) (string, error)
	ProfileOwner(ctx context.Context, profileID int64) (string, error)
}

// NativeGuard validates incoming Sixcube bytes per role and enforces state transitions.
type NativeGuard struct {
	role         string
	username     string
	lookup       SessionLookup
	decoder      protocol.StreamDecoder
	roleStarted  bool
	boundSet     bool
	boundProfile int64
	enterSent    bool
	readySent    bool
	syncSent     bool
}

// NewNativeGuard constructs a NativeGuard for role (AUTH|GATE|CHAT) and authenticated username.
func NewNativeGuard(role, username string, lookup SessionLookup) *NativeGuard {
	return &NativeGuard{
		role:     role,
		username: username,
		lookup:   lookup,
	}
}

// BoundProfile returns the profileID bound via C54 and whether binding has occurred.
func (g *NativeGuard) BoundProfile() (int64, bool) {
	return g.boundProfile, g.boundSet
}

// Feed decodes complete Sixcube frames from chunk and validates each frame against role rules.
func (g *NativeGuard) Feed(ctx context.Context, chunk []byte) ([]protocol.Frame, error) {
	frames, err := g.decoder.Feed(chunk)
	if err != nil {
		if errors.Is(err, protocol.ErrStreamOverflow) {
			return nil, &GuardError{Code: websocket.StatusMessageTooBig, Message: err.Error()}
		}
		return nil, &GuardError{Code: websocket.StatusProtocolError, Message: err.Error()}
	}
	for _, f := range frames {
		if err := g.validateFrame(ctx, f.MsgID, f.Payload); err != nil {
			return nil, err
		}
	}
	return frames, nil
}

func (g *NativeGuard) validateFrame(ctx context.Context, mid uint16, body []byte) error {
	if !protocol.IsAllowedMessage(g.role, mid) {
		return &GuardError{
			Code:    websocket.StatusPolicyViolation,
			Message: "Message outside the HTML5 connection role",
		}
	}
	if err := g.validateBody(ctx, mid, body); err != nil {
		var ge *GuardError
		if errors.As(err, &ge) {
			return ge
		}
		// Never disclose an account identifier or credential from input.
		return &GuardError{
			Code:    websocket.StatusPolicyViolation,
			Message: "Invalid native message",
		}
	}
	return nil
}

func (g *NativeGuard) validateBody(ctx context.Context, mid uint16, body []byte) error {
	if g.role == protocol.RoleAUTH {
		if mid == protocol.MsgCVersionCheck {
			r := protocol.NewReader(body)
			for i := 0; i < 3; i++ {
				if _, err := r.ReadU32(); err != nil {
					return err
				}
			}
			if _, err := r.ReadPString(); err != nil {
				return err
			}
			if !bytes.Contains(body, []byte("curVersion")) {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "AUTH version discriminator required"}
			}
			g.roleStarted = true
			return nil
		}
		if !g.roleStarted {
			return &GuardError{Code: websocket.StatusPolicyViolation, Message: "AUTH must start with its version request"}
		}
		r := protocol.NewReader(body)
		if _, err := r.ReadU8(); err != nil {
			return err
		}
		vals := make([]string, 8)
		for i := 0; i < 8; i++ {
			v, err := r.ReadPString()
			if err != nil {
				return err
			}
			vals[i] = v
		}
		if _, err := r.ReadU32(); err != nil {
			return err
		}
		username, token := vals[0], vals[1]
		if subtle.ConstantTimeCompare([]byte(username), []byte(g.username)) != 1 {
			return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Web and native account mismatch"}
		}
		if g.lookup != nil {
			owner, err := g.lookup.TokenOwner(ctx, token)
			if err == nil && owner != "" && subtle.ConstantTimeCompare([]byte(owner), []byte(g.username)) != 1 {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Web and native account mismatch"}
			}
		}
		return nil
	}

	if g.role == protocol.RoleGATE {
		if mid == protocol.MsgCVersionCheck {
			r := protocol.NewReader(body)
			for i := 0; i < 3; i++ {
				if _, err := r.ReadU32(); err != nil {
					return err
				}
			}
			if _, err := r.ReadPString(); err != nil {
				return err
			}
			if bytes.Contains(body, []byte("curVersion")) {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "AUTH discriminator on GATE connection"}
			}
			g.roleStarted = true
			return nil
		}
		if mid == protocol.MsgCPing {
			g.roleStarted = true
			return nil
		}
		if !g.roleStarted {
			return &GuardError{Code: websocket.StatusPolicyViolation, Message: "GATE must start with C52 or C61"}
		}
	}

	if mid == protocol.MsgCBind {
		r := protocol.NewReader(body)
		if _, err := r.ReadU32(); err != nil { // gameToken
			return err
		}
		ident32, err := r.ReadU32()
		if err != nil {
			return err
		}
		ident := int64(ident32)
		if g.lookup != nil {
			owner, err := g.lookup.ProfileOwner(ctx, ident)
			if err != nil || owner == "" || subtle.ConstantTimeCompare([]byte(owner), []byte(g.username)) != 1 {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Character does not belong to the web session"}
			}
		}
		if g.boundSet && g.boundProfile != ident {
			return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Native identity cannot change on this connection"}
		}
		g.boundProfile = ident
		g.boundSet = true
		g.roleStarted = true
		return nil
	}

	if !g.boundSet {
		return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Native account must bind first"}
	}

	if g.role == protocol.RoleCHAT && mid == protocol.MsgCChatHeartbeat {
		if len(body) < 8 || !protocol.AllZeroBytes(body[8:]) {
			return &GuardError{Code: websocket.StatusPolicyViolation, Message: "C60 requires its native u64 clock"}
		}
		return nil
	}

	if g.role == protocol.RoleGATE {
		switch mid {
		case protocol.MsgCEnterWorld:
			g.enterSent = true
			return nil
		case protocol.MsgCClientReady:
			if !g.enterSent {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "C56 must precede C72"}
			}
			g.readySent = true
			return nil
		case protocol.MsgCFinalSync:
			if !g.readySent {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "C72 must precede C165"}
			}
			g.syncSent = true
			return nil
		default:
			if !g.syncSent {
				return &GuardError{Code: websocket.StatusPolicyViolation, Message: "Lobby synchronization must precede room actions"}
			}
			if protocol.IsM8Message(mid) {
				return g.validateM8(mid, body)
			}
			switch mid {
			case 501, 503, 510, 514, 613:
				return validateM4(mid, body)
			default:
				return g.validateM3(mid, body)
			}
		}
	}

	return nil
}

func validateM4(mid uint16, body []byte) error {
	if mid == 613 {
		// AS3 RequestExitBattleEnd has 1-byte m_type (BE_T_PAIR=1, BE_T_BACK=2, BE_T_EXIT_HALL=3) with optional zero-padding.
		// Native HTML5 legacy client sent 0 bytes.
		if len(body) > 1 && !protocol.AllZeroBytes(body[1:]) {
			return errors.New("M4 payload length")
		}
		return nil
	}
	lengths := map[uint16]int{501: 9, 503: 13, 510: 12, 514: 8}
	wantLen, ok := lengths[mid]
	if !ok || len(body) < wantLen || !protocol.AllZeroBytes(body[wantLen:]) {
		return errors.New("M4 payload length")
	}
	r := protocol.NewReader(body)
	var scene uint32
	switch mid {
	case 501:
		if _, err := r.ReadU16(); err != nil {
			return err
		}
		if _, err := r.ReadU16(); err != nil {
			return err
		}
		dir, err := r.ReadU8()
		if err != nil {
			return err
		}
		if dir > 8 {
			return errors.New("C501 direction")
		}
		scene, err = r.ReadU32()
		if err != nil {
			return err
		}
	case 503:
		var err error
		if scene, err = r.ReadU32(); err != nil {
			return err
		}
		if _, err = r.ReadU32(); err != nil {
			return err
		}
		slot, err := r.ReadU8()
		if err != nil {
			return err
		}
		switch slot {
		case 0, 1, 2, 4, 10:
		default:
			return errors.New("C503 outside native tank/Guild inputs")
		}
	default:
		var err error
		if scene, err = r.ReadU32(); err != nil {
			return err
		}
	}
	if scene == 0 {
		return errors.New("scene ID required")
	}
	return nil
}

func (g *NativeGuard) validateM3(mid uint16, body []byte) error {
	lengths := map[uint16]int{
		215: 13, 509: 4, 512: 4, 552: 4,
		601: 18, 603: 4, 604: 5, 605: 16, 607: 5,
		608: 0, 609: 4, 610: 1, 611: 0, 612: 4, 614: 4, 615: 9,
	}
	r := protocol.NewReader(body)
	if mid == 600 {
		if _, err := r.ReadBytes(10); err != nil {
			return err
		}
		if _, err := r.ReadPString(); err != nil {
			return err
		}
		if r.Remaining() < 4 || !protocol.AllZeroBytes(r.RemainingBytes()[4:]) {
			return errors.New("C600 length")
		}
		return nil
	}
	if mid == 717 {
		if _, err := r.ReadPString(); err != nil {
			return err
		}
		if !protocol.AllZeroBytes(r.RemainingBytes()) {
			return errors.New("C717 trailing bytes")
		}
		return nil
	}
	if mid == 602 {
		if len(body) < 1 {
			return errors.New("C602 length")
		}
	} else {
		wantLen, ok := lengths[mid]
		if !ok || len(body) < wantLen || !protocol.AllZeroBytes(body[wantLen:]) {
			return errors.New("M3 payload length")
		}
	}
	switch mid {
	case 215:
		scene, _ := r.ReadU32()
		tank, _ := r.ReadU32()
		container, _ := r.ReadU32()
		if scene == 0 || tank == 0 || container != 0 {
			return errors.New("C215 scene/tank/container")
		}
	case 610:
		switch body[0] {
		case 1, 2, 9:
		default:
			return errors.New("C610 room type")
		}
	case 602:
		op, _ := r.ReadU8()
		target := uint32(0)
		if len(body) >= 5 {
			target, _ = r.ReadU32()
		}
		switch op {
		case 1, 2, 3, 4, 6, 9, 10, 20, 21, 22, 23, 24, 26:
		default:
			return errors.New("C602 operation")
		}
		switch op {
		case 1, 2, 3, 4, 6, 9, 10, 24:
			if target != 0 && target != 0xFFFFFFFF && int64(target) != g.boundProfile {
				return errors.New("C602 target")
			}
		}
	case 605:
		scene, _ := r.ReadU32()
		account, _ := r.ReadU32()
		_, _ = r.ReadU32()
		loaded, _ := r.ReadU32()
		if (scene == 0 && loaded != 0) || int64(account) != g.boundProfile || loaded > 100 {
			return errors.New("C605 identity/progress")
		}
	case 509, 512, 552, 614:
		scene, _ := r.ReadU32()
		if scene == 0 {
			return errors.New("scene ID required")
		}
	}
	return nil
}

var validPveMaps = map[uint32]struct{}{
	201: {}, 204: {}, 205: {}, 203: {}, 206: {},
	211: {}, 212: {}, 213: {}, 401: {}, 402: {}, 403: {},
	404: {}, 405: {}, 406: {}, 301: {}, 302: {}, 303: {},
	701: {}, 702: {}, 703: {}, 304: {}, 305: {}, 306: {},
	501: {}, 502: {}, 503: {}, 504: {}, 505: {}, 506: {},
	601: {}, 602: {}, 603: {}, 30101: {}, 30102: {}, 30103: {},
	31201: {}, 31202: {}, 31203: {}, 31301: {}, 31302: {}, 31303: {},
	31401: {}, 31402: {}, 31403: {}, 31501: {}, 31502: {}, 31503: {},
	31601: {}, 31602: {},
	// Hard-mode hero aliases:
	5211: {}, 5212: {}, 5213: {}, 5401: {}, 5402: {}, 5403: {},
	5404: {}, 5405: {}, 5406: {}, 5301: {}, 5302: {}, 5303: {},
	5701: {}, 5702: {}, 5703: {}, 5304: {}, 5305: {}, 5306: {},
	5501: {}, 5502: {}, 5503: {}, 5504: {}, 5505: {}, 5506: {},
	5601: {}, 5602: {}, 5603: {}, 31101: {}, 31102: {}, 31103: {},
	32201: {}, 32202: {}, 32203: {}, 32301: {}, 32302: {}, 32303: {},
	32401: {}, 32402: {}, 32403: {}, 32501: {}, 32502: {}, 32503: {},
	32601: {}, 32602: {},
}

func (g *NativeGuard) validateM8(mid uint16, body []byte) error {
	switch mid {
	case 350, 556, 557:
		if !protocol.AllZeroBytes(body) {
			return errors.New("world boss request must have an empty body")
		}
		return nil
	case 559:
		if len(body) < 4 || !protocol.AllZeroBytes(body[4:]) {
			return errors.New("C559 battle mode length")
		}
		return nil
	case 70, 71, 671, 673, 674, 675, 676:
		// Deferred guild branches (guilds.py REQUESTS / DEFERRED):
		// ApplyGuildOp ignores payload and returns the friendly deferred tip frame.
		return nil
	case 60006:
		if _, err := protocol.DecodeRoomsV1Payload(body, protocol.RoomsV1MaxRequestBytes); err != nil {
			return errors.New("invalid C60006 rooms-v1 payload")
		}
		return nil
	case 60000:
		raw, err := protocol.DecodeMailV1Payload(body)
		if err != nil || !json.Valid(raw) {
			return errors.New("invalid C60000 mail-v1 payload")
		}
		return nil
	case 60008:
		raw, err := protocol.DecodeShopV1Payload(body)
		if err != nil || !json.Valid(raw) {
			return errors.New("invalid C60008 shop-v1 payload")
		}
		return nil
	case 60002:
		if len(body) < 1 || body[0] != 1 || !protocol.AllZeroBytes(body[1:]) {
			return errors.New("invalid C60002 world boss meta payload")
		}
		return nil
	case 60004:
		if len(body) >= 2 {
			declared := int(binary.LittleEndian.Uint16(body[:2]))
			if declared > 0 && declared <= 65536 && len(body) >= declared+2 && protocol.AllZeroBytes(body[declared+2:]) && json.Valid(body[2:declared+2]) {
				return nil
			}
		}
		if len(body) > 65536 || !json.Valid(body) {
			return errors.New("invalid M8 JSON extension payload")
		}
		return nil
	}

	r := protocol.NewReader(body)
	readBoard := func() (uint32, error) {
		ident, err := r.ReadU32()
		if err != nil {
			return 0, err
		}
		if ident < 1 || ident > 255 {
			return 0, errors.New("M8 board identifier")
		}
		return ident, nil
	}

	switch mid {
	case 78:
		cnt, err := r.ReadU16()
		if err != nil || cnt != 1 {
			return errors.New("C78 coin vector size")
		}
		coin, err := r.ReadU32()
		if err != nil {
			return err
		}
		amount, err := r.ReadI32()
		if err != nil {
			return err
		}
		if coin < 1 || coin > 6 || amount < 0 {
			return errors.New("C78 coin vector")
		}
	case 161:
		rt, _, err := protocol.DecodeRequestRoulette(body)
		if err != nil || (rt != 13 && rt != 14) {
			return errors.New("M8 roulette request")
		}
		return nil
	case 354, 355:
		if _, err := protocol.DecodeFuncNotifyUI(body); err != nil {
			return errors.New("M8 func notify UI")
		}
		return nil
	case 554:
		rt, err := protocol.DecodeRequestRouletteAwardList(body)
		if err != nil || (rt != 13 && rt != 14) {
			return errors.New("M8 roulette award list")
		}
		return nil
	case 166:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
	case 156, 157, 158, 159:
		slot, err := r.ReadI16()
		if err != nil || slot < 0 || slot >= 135 {
			return errors.New("helper bag slot")
		}
		switch mid {
		case 156:
			mat, err := r.ReadI32()
			if err != nil || mat < 0 || mat >= 135 {
				return errors.New("helper EXP slot")
			}
		case 159:
			other, err := r.ReadI16()
			if err != nil || other < 0 || other >= 135 || other == slot {
				return errors.New("helper transfer slot")
			}
		case 158:
			cnt, err := r.ReadU16()
			if err != nil || cnt > 3 {
				return errors.New("helper material count")
			}
			for i := 0; i < int(cnt); i++ {
				mat, err := r.ReadI16()
				if err != nil || mat < 0 || mat >= 135 {
					return errors.New("helper material slot")
				}
			}
		}
	case 304, 558:
		mapID, err := r.ReadU32()
		if err != nil {
			return err
		}
		if _, ok := validPveMaps[mapID]; !ok {
			return errors.New("unsupported solo PvE map")
		}
	case 200, 203:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
	case 204:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		matMode, err := r.ReadU32()
		if err != nil || matMode != 0 {
			return errors.New("M8 strengthen material mode")
		}
	case 207:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		if _, err := r.ReadString(200, true); err != nil {
			return err
		}
		cont, err := r.ReadU8()
		if err != nil || cont != 0 {
			return errors.New("M8 owned tank container")
		}
	case 210:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		if _, err := r.ReadU32(); err != nil {
			return err
		}
	case 153:
		cont, err := r.ReadU32()
		if err != nil {
			return err
		}
		slot, err := r.ReadI16()
		if err != nil {
			return err
		}
		target, err := r.ReadString(200, true)
		if err != nil {
			return err
		}
		cnt, err := r.ReadI32()
		if err != nil {
			return err
		}
		auto, err := r.ReadU8()
		if err != nil {
			return err
		}
		minSlot := int16(0)
		if cont == 7 {
			minSlot = -1
		}
		if (cont != 4 && cont != 7) || slot < minSlot || target != "" || cnt != 1 || auto != 0 {
			return errors.New("M8 self cosmetic request")
		}
	case 250:
		kind, err := r.ReadI32()
		if err != nil {
			return err
		}
		goods, err := r.ReadU32()
		if err != nil {
			return err
		}
		coin, err := r.ReadU32()
		if err != nil {
			return err
		}
		price, err := r.ReadI32()
		if err != nil {
			return err
		}
		count, err := r.ReadI32()
		if err != nil {
			return err
		}
		entries, err := r.ReadU16()
		if err != nil {
			return err
		}
		limit := int32(1000)
		if kind == 8 && goods == 408000002 && coin == 2 && price == 100 {
			limit = 5_000_000
		}
		if (kind != 1 && kind != 6 && kind != 8 && kind != 11) || goods == 0 || (coin != 1 && coin != 2) || price < 0 || count < 1 || count > limit || entries < 1 || entries > 6 {
			return errors.New("M8 supported purchase shape")
		}
		seen := make(map[uint32]struct{}, entries)
		for i := 0; i < int(entries); i++ {
			cur, err := r.ReadU32()
			if err != nil {
				return err
			}
			amt, err := r.ReadI32()
			if err != nil {
				return err
			}
			if cur < 1 || cur > 6 || amt < 0 {
				return errors.New("M8 coin vector")
			}
			if _, dup := seen[cur]; dup {
				return errors.New("M8 coin vector")
			}
			seen[cur] = struct{}{}
		}
	case 79, 560:
		if _, err := r.ReadU32(); err != nil {
			return err
		}
	case 74:
		if _, err := r.ReadU32(); err != nil {
			return err
		}
		if r.Remaining() > 0 {
			isShow, err := r.ReadU8()
			if err != nil || isShow > 1 {
				return errors.New("M8 stage reap reward")
			}
		}
	case 164:
		if _, err := r.ReadU8(); err != nil {
			return err
		}
		if _, err := r.ReadU32(); err != nil {
			return err
		}
	case 80, 89, 90, 167, 362:
	case 88:
		raw, err := r.ReadString(16384, false)
		if err != nil {
			return err
		}
		var opts map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &opts); err != nil || opts == nil {
			return errors.New("M8 native character options")
		}
		for _, k := range []string{"skillSlot", "keyBoardSet"} {
			if val, exists := opts[k]; exists {
				var arr []any
				if err := json.Unmarshal(val, &arr); err != nil || arr == nil {
					return errors.New("M8 native character options")
				}
			}
		}
	case 423, 652, 657, 660, 666, 667:
	case 424:
		if _, err := readBoard(); err != nil {
			return err
		}
		for i := 0; i < 30; i++ {
			if _, err := r.ReadU32(); err != nil {
				return err
			}
		}
	case 425:
		if _, err := readBoard(); err != nil {
			return err
		}
		name, err := r.ReadString(128, true)
		if err != nil || len([]rune(name)) > 32 || hasControlChar(name) {
			return errors.New("M8 crystal board name")
		}
	case 427:
		if _, err := readBoard(); err != nil {
			return err
		}
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
	case 426:
		kind, err := r.ReadU32()
		if err != nil {
			return err
		}
		cnt, err := r.ReadU16()
		if err != nil || kind != 1 || cnt < 1 || cnt > 1000 {
			return errors.New("M8 crystal sale vector")
		}
		for i := 0; i < int(cnt); i++ {
			if _, err := r.ReadU32(); err != nil {
				return err
			}
		}
	case 430:
		packID, err := r.ReadU32()
		if err != nil || packID < 3 || packID > 6 {
			return errors.New("M8 crystal pack")
		}
	case 155:
		cnt, err := r.ReadU16()
		if err != nil || cnt < 1 || cnt > 100 {
			return errors.New("M8 crystal recipe vector")
		}
		for i := 0; i < int(cnt); i++ {
			if _, err := r.ReadU32(); err != nil {
				return err
			}
			amt, err := r.ReadU32()
			if err != nil || amt < 1 || amt > 999 {
				return errors.New("M8 crystal exchange amount")
			}
		}
		coinCnt, err := r.ReadU16()
		if err != nil || coinCnt > 10 {
			return errors.New("M8 crystal exchange coin count")
		}
		for i := 0; i < int(coinCnt); i++ {
			if _, err := r.ReadU32(); err != nil {
				return err
			}
			val, err := r.ReadI32()
			if err != nil || val < 0 {
				return errors.New("M8 crystal exchange coin value")
			}
		}
	case 75:
		name, err := r.ReadString(96, false)
		if err != nil || strings.TrimSpace(name) == "" {
			return errors.New("M813 character rename")
		}
		sex, err := r.ReadI32()
		if err != nil || sex != 0 {
			return errors.New("M813 character rename")
		}
	case 68, 69, 76, 77:
		loops := 1
		if mid == 69 {
			loops = 2
		}
		for i := 0; i < loops; i++ {
			name, err := r.ReadString(12, false)
			if err != nil || strings.TrimSpace(name) == "" || hasControlChar(name) {
				return errors.New("M8 Guild/team name")
			}
		}
		if mid == 76 {
			teamID, err := r.ReadU32()
			if err != nil || teamID == 0 {
				return errors.New("M8 Guild team")
			}
		}
	case 651:
		a, err1 := r.ReadU32()
		b, err2 := r.ReadU32()
		if err1 != nil || err2 != nil || a == 0 || b == 0 {
			return errors.New("M8 Guild invitation")
		}
	case 653, 654:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		if mid == 654 {
			office, err := r.ReadI32()
			if err != nil || (office != 0 && office != 5 && office != 9 && office != 10) {
				return errors.New("M8 Guild office")
			}
		}
		teamID, err := r.ReadU32()
		if err != nil || teamID == 0 {
			return errors.New("M8 Guild team")
		}
	case 655:
		kind, err1 := r.ReadI32()
		val, err2 := r.ReadI32()
		if err1 != nil || err2 != nil {
			return errors.New("M8 Guild recruitment setting")
		}
		ok := (kind == 1 && val >= 0 && val <= 7) ||
			(kind == 2 && val >= 1 && val <= 100) ||
			(kind == 3 && val >= 0 && val <= 100000)
		if !ok {
			return errors.New("M8 Guild recruitment setting")
		}
	case 664, 665:
		teamID, err := r.ReadU32()
		if err != nil || teamID == 0 {
			return errors.New("M8 Guild team")
		}
	case 668:
		orig, err := r.ReadU32()
		if err != nil || orig == 0 {
			return errors.New("M8 origin team")
		}
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		dst, err := r.ReadU32()
		if err != nil || dst == 0 {
			return errors.New("M8 destination team")
		}
		if _, err := r.ReadString(200, true); err != nil {
			return err
		}
	case 669, 670:
		teamID, err := r.ReadU32()
		if err != nil || teamID == 0 {
			return errors.New("M8 Guild team")
		}
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
	case 778:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		teamID, err := r.ReadU32()
		if err != nil || teamID == 0 {
			return errors.New("M8 Guild team")
		}
	case 656:
		guildID, err := r.ReadU32()
		if err != nil {
			return err
		}
		inviter, err := r.ReadString(200, true)
		if err != nil {
			return err
		}
		fast, err := r.ReadU8()
		if err != nil || guildID == 0 || inviter != "" || (fast != 0 && fast != 1) {
			return errors.New("M8 direct Guild application")
		}
	case 320, 672:
		groupID, err := r.ReadU32()
		if err != nil || groupID == 0 {
			return errors.New("M8 Guild skill group")
		}
	case 321, 322:
		slot, err := r.ReadU32()
		if err != nil || (slot != 1 && slot != 5 && slot != 6 && slot != 7 && slot != 8) {
			return errors.New("M8 Guild skill slot")
		}
		if mid == 322 {
			if _, err := r.ReadU32(); err != nil {
				return err
			}
			if _, err := r.ReadU32(); err != nil {
				return err
			}
		}
	case 661, 662, 663:
		if _, err := r.ReadString(1000, true); err != nil {
			return err
		}
	case 658:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
		teamID, err := r.ReadU32()
		if err != nil || teamID == 0 {
			return errors.New("M8 Guild team")
		}
	case 659:
		if _, err := r.ReadString(200, false); err != nil {
			return err
		}
	case 606:
		if _, err := r.ReadString(256, false); err != nil {
			return err
		}
	case 701, 702:
		if _, err := r.ReadString(256, false); err != nil {
			return err
		}
		relType, err := r.ReadI32()
		if err != nil || (relType != protocol.RelationTypeAttention && relType != protocol.RelationTypeBlack) {
			return errors.New("M8 relation type")
		}
	case 707:
		if _, err := r.ReadU32(); err != nil {
			return err
		}
	case 712:
		if _, err := r.ReadU32(); err != nil {
			return err
		}
		if _, err := r.ReadString(256, false); err != nil {
			return err
		}
	case 750:
		if _, err := r.ReadString(256, false); err != nil {
			return err
		}
		if _, err := r.ReadU8(); err != nil {
			return err
		}
	case 751, 753:
		if _, err := r.ReadString(256, false); err != nil {
			return err
		}
	case 752, 754, 755, 756:
		// Empty payload; trailing AllZeroBytes check enforces zero/empty body.
	default:
		return fmt.Errorf("unreviewed M8 request %d", mid)
	}

	if !protocol.AllZeroBytes(r.RemainingBytes()) {
		return errors.New("M8 payload length")
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
