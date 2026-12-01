package protocol

import "testing"

func decodeSingleRouletteFrame(t *testing.T, raw []byte) Frame {
	t.Helper()
	var dec StreamDecoder
	frames, err := dec.Feed(raw)
	if err != nil || len(frames) != 1 {
		t.Fatalf("StreamDecoder.Feed = (%d frames, %v)", len(frames), err)
	}
	return frames[0]
}

func TestRouletteCodecsRoundtrip(t *testing.T) {
	w161 := NewWriter(5)
	w161.WriteU32(14)
	w161.WriteU8(1)
	rt, batch, err := DecodeRequestRoulette(w161.Bytes())
	if err != nil || rt != 14 || batch != 1 {
		t.Fatalf("DecodeRequestRoulette = (%d, %d, %v)", rt, batch, err)
	}
	wBadBatch := NewWriter(5)
	wBadBatch.WriteU32(14)
	wBadBatch.WriteU8(2)
	if _, _, err := DecodeRequestRoulette(wBadBatch.Bytes()); err == nil {
		t.Fatal("expected error for batch=2")
	}

	w554 := NewWriter(4)
	w554.WriteU32(13)
	if rt, err := DecodeRequestRouletteAwardList(w554.Bytes()); err != nil || rt != 13 {
		t.Fatalf("DecodeRequestRouletteAwardList = (%d, %v)", rt, err)
	}
	if ui, err := DecodeFuncNotifyUI(w554.Bytes()); err != nil || ui != 13 {
		t.Fatalf("DecodeFuncNotifyUI = (%d, %v)", ui, err)
	}

	f1107 := EncodeNotifyRouletteRet(146, 0)
	f := decodeSingleRouletteFrame(t, f1107)
	if f.MsgID != MsgSNotifyRouletteRet {
		t.Fatalf("DecodeFrame S1107 = %+v", f)
	}
	r := NewReader(f.Payload)
	outID, _ := r.ReadU32()
	inID, _ := r.ReadU32()
	if outID != 146 || inID != 0 || r.Remaining() != 0 {
		t.Fatalf("S1107 payload mismatch: out=%d in=%d rem=%d", outID, inID, r.Remaining())
	}

	f1030 := EncodeNotifyRouletteCount(14, 15, 2)
	f = decodeSingleRouletteFrame(t, f1030)
	if f.MsgID != MsgSNotifyRouletteCount {
		t.Fatalf("DecodeFrame S1030 = %+v", f)
	}
	r = NewReader(f.Payload)
	tVal, _ := r.ReadU32()
	cVal, _ := r.ReadU32()
	sVal, _ := r.ReadU32()
	if tVal != 14 || cVal != 15 || sVal != 2 || r.Remaining() != 0 {
		t.Fatalf("S1030 payload mismatch: %d %d %d rem=%d", tVal, cVal, sVal, r.Remaining())
	}

	f1515 := EncodeNotifyRouletteAwardList(13, []RouletteAwardEntry{
		{Name: "PlayerOne", RollID: 176, Count: 1, TimeSec: 1700000000},
	})
	f = decodeSingleRouletteFrame(t, f1515)
	if f.MsgID != MsgSNotifyRouletteAwardList {
		t.Fatalf("DecodeFrame S1515 = %+v", f)
	}
	r = NewReader(f.Payload)
	rt, _ = r.ReadU32()
	n, _ := r.ReadU16()
	name, _ := r.ReadPString()
	rollID, _ := r.ReadU32()
	cnt, _ := r.ReadI32()
	tm, _ := r.ReadU32()
	if rt != 13 || n != 1 || name != "PlayerOne" || rollID != 176 || cnt != 1 || tm != 1700000000 || r.Remaining() != 0 {
		t.Fatalf("S1515 payload mismatch: rt=%d n=%d name=%q roll=%d cnt=%d tm=%d rem=%d", rt, n, name, rollID, cnt, tm, r.Remaining())
	}

	f4223 := EncodeNotifyGlobalRouletteGiftNum(12340)
	f = decodeSingleRouletteFrame(t, f4223)
	if f.MsgID != MsgSNotifyGlobalRouletteGiftNum {
		t.Fatalf("DecodeFrame S4223 = %+v", f)
	}
	r = NewReader(f.Payload)
	gift, _ := r.ReadU32()
	if gift != 12340 || r.Remaining() != 0 {
		t.Fatalf("S4223 payload mismatch: gift=%d rem=%d", gift, r.Remaining())
	}
}
