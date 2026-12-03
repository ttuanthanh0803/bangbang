package rooms

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"

	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/protocol"
)

var (
	identRegexp = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	codeRegexp  = regexp.MustCompile(`^[0-9]{6}$`)
)

var actionAllowedFields = map[string]map[string]struct{}{
	"status":      {},
	"subscribe":   {},
	"online":      {},
	"create":      {},
	"join":        {"code": {}, "camp": {}},
	"leave":       {},
	"ready":       {"ready": {}},
	"team":        {"camp": {}, "account_id": {}, "revision": {}},
	"kick":        {"slot": {}, "expected_account_id": {}, "revision": {}},
	"remove_bot":  {"slot": {}, "expected_account_id": {}, "revision": {}},
	"add_bot":     {"camp": {}, "level": {}, "revision": {}},
	"bot_policy":  {"camp": {}, "bot_ai": {}, "revision": {}},
	"invite":      {"account_id": {}, "camp": {}, "revision": {}},
	"accept":      {"invite_id": {}},
	"decline":     {"invite_id": {}},
	"rank_queue":  {},
	"rank_cancel": {},
}

// RoomsV1Request captures one strictly validated C60006 request.
type RoomsV1Request struct {
	V                 int
	RequestID         string
	Action            string
	Code              string
	Camp              *int
	AccountID         *int64
	Revision          *int
	Ready             *bool
	Slot              *int
	ExpectedAccountID *int64
	Level             *int
	BotAI             string
	InviteID          string
	Digest            string
}

// DecodeRoomsV1Request decodes `<H len + UTF-8 JSON`, rejects duplicate keys and unknown fields,
// and validates every rooms-v1 action field matching multiplayer_rooms.py.
func DecodeRoomsV1Request(payload []byte) (RoomsV1Request, error) {
	raw, err := protocol.DecodeRoomsV1Payload(payload, MaxRequestBytes)
	if err != nil {
		return RoomsV1Request{}, err
	}
	obj, err := decodeStrictJSONObject(raw)
	if err != nil {
		return RoomsV1Request{}, err
	}
	vVal, ok := obj["v"]
	vInt, isInt := asStrictInt(vVal)
	if !ok || !isInt || vInt != RoomsV1Version {
		return RoomsV1Request{}, errors.New("invalid rooms-v1 envelope or version")
	}
	action, ok := obj["action"].(string)
	if !ok {
		return RoomsV1Request{}, errors.New("missing rooms-v1 action")
	}
	allowedFields, known := actionAllowedFields[action]
	if !known {
		return RoomsV1Request{}, errors.New("unsupported rooms-v1 action")
	}
	reqID, ok := obj["request_id"].(string)
	if !ok || !identRegexp.MatchString(reqID) {
		return RoomsV1Request{}, errors.New("invalid rooms-v1 request_id")
	}
	for k := range obj {
		if k == "v" || k == "action" || k == "request_id" {
			continue
		}
		if _, allowed := allowedFields[k]; !allowed {
			return RoomsV1Request{}, fmt.Errorf("unexpected field %q for action %s", k, action)
		}
	}

	req := RoomsV1Request{
		V:         int(vInt),
		RequestID: reqID,
		Action:    action,
		Digest:    canonicalDigest(obj),
	}

	if rawCamp, exists := obj["camp"]; exists {
		c, ok := asStrictRange(rawCamp, 1, 2)
		if !ok {
			return RoomsV1Request{}, errors.New("camp must be 1 or 2")
		}
		cv := int(c)
		req.Camp = &cv
	}
	if rawAcct, exists := obj["account_id"]; exists {
		a, ok := asStrictRange(rawAcct, 1, 0xFFFFFFFF)
		if !ok {
			return RoomsV1Request{}, errors.New("invalid account_id")
		}
		req.AccountID = &a
	}
	if rawRev, exists := obj["revision"]; exists {
		rev, ok := asStrictRange(rawRev, 1, 0xFFFFFFFF)
		if !ok {
			return RoomsV1Request{}, errors.New("invalid revision")
		}
		rv := int(rev)
		req.Revision = &rv
	}

	switch action {
	case "join":
		code, ok := obj["code"].(string)
		if !ok || !codeRegexp.MatchString(code) {
			return RoomsV1Request{}, errors.New("room code must contain six digits")
		}
		req.Code = code
	case "ready":
		readyVal, ok := obj["ready"].(bool)
		if !ok {
			return RoomsV1Request{}, errors.New("readiness must be boolean")
		}
		req.Ready = &readyVal
	case "team":
		if req.Camp == nil || req.Revision == nil {
			return RoomsV1Request{}, errors.New("team requires camp and revision")
		}
	case "kick", "remove_bot":
		if req.Revision == nil {
			return RoomsV1Request{}, errors.New("kick/remove_bot requires revision")
		}
		slot, ok := asStrictRange(obj["slot"], 0, 9)
		if !ok {
			return RoomsV1Request{}, errors.New("slot must be 0..9")
		}
		exp, ok := asStrictRange(obj["expected_account_id"], 1, 0xFFFFFFFF)
		if !ok {
			return RoomsV1Request{}, errors.New("expected_account_id required")
		}
		sv := int(slot)
		req.Slot = &sv
		req.ExpectedAccountID = &exp
	case "add_bot":
		if req.Camp == nil || req.Revision == nil {
			return RoomsV1Request{}, errors.New("add_bot requires camp and revision")
		}
		lvl, ok := asStrictRange(obj["level"], 1, 6)
		if !ok {
			return RoomsV1Request{}, errors.New("bot tank level must be 1..6")
		}
		lv := int(lvl)
		req.Level = &lv
	case "bot_policy":
		if req.Camp == nil || req.Revision == nil {
			return RoomsV1Request{}, errors.New("bot_policy requires camp and revision")
		}
		pol, ok := obj["bot_ai"].(string)
		if !ok || (pol != bots.PolicyLegacy && pol != bots.PolicyElite) {
			return RoomsV1Request{}, errors.New("bot_ai must be legacy or elite_v1")
		}
		req.BotAI = pol
	case "invite":
		if req.AccountID == nil {
			return RoomsV1Request{}, errors.New("invitation recipient account_id required")
		}
	case "accept", "decline":
		invID, ok := obj["invite_id"].(string)
		if !ok || !identRegexp.MatchString(invID) {
			return RoomsV1Request{}, errors.New("invite_id required")
		}
		req.InviteID = invID
	}

	return req, nil
}

// EncodeRoomsV1Reply encodes reply into a MsgSRoomsV1Reply (60007) Sixcube wire frame.
func EncodeRoomsV1Reply(reply RoomsV1Reply) ([]byte, error) {
	return protocol.EncodeRoomsV1Frame(protocol.MsgSRoomsV1Reply, reply)
}

func decodeStrictJSONObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := parseStrictValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after rooms-v1 JSON")
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("rooms-v1 request must be a JSON object")
	}
	return obj, nil
}

func parseStrictValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := tok.(type) {
	case json.Delim:
		switch d {
		case '{':
			m := make(map[string]any)
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, errors.New("expected string key")
				}
				if _, dup := m[key]; dup {
					return nil, fmt.Errorf("duplicate rooms-v1 JSON key %q", key)
				}
				v, err := parseStrictValue(dec)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, errors.New("unterminated JSON object")
			}
			return m, nil
		case '[':
			var arr []any
			for dec.More() {
				v, err := parseStrictValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, errors.New("unterminated JSON array")
			}
			return arr, nil
		}
	case json.Number:
		return d, nil
	default:
		return d, nil
	}
	return nil, errors.New("unexpected JSON token")
}

func asStrictInt(v any) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := num.String()
	for _, r := range s {
		if r == '.' || r == 'e' || r == 'E' {
			return 0, false
		}
	}
	n, err := num.Int64()
	if err != nil {
		return 0, false
	}
	return n, true
}

func asStrictRange(v any, low, high int64) (int64, bool) {
	n, ok := asStrictInt(v)
	if !ok {
		return 0, false
	}
	return n, n >= low && n <= high
}

func canonicalDigest(obj map[string]any) string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		b, _ := json.Marshal(obj[k])
		_, _ = fmt.Fprintf(h, "%s=%s;", k, b)
	}
	return hex.EncodeToString(h.Sum(nil))
}
