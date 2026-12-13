package srtp

import (
	"bytes"
	"testing"
)

func TestBuildRequestGolden(t *testing.T) {
	frame, err := BuildRequest(Request{Seq: 0x06, Service: ServiceRead, Selector: SelR, Index: 0, Count: 1})
	if err != nil {
		t.Fatalf("BuildRequest: %v", err)
	}
	if len(frame) != HeaderLen {
		t.Fatalf("len=%d want %d", len(frame), HeaderLen)
	}
	checks := map[int]byte{
		0: TypeRequest, 2: 0x06, 9: 0x01, 17: 0x01, 30: 0x06, 31: MsgShort,
		36: 0x10, 37: 0x0e, 40: 0x01, 41: 0x01, 42: ServiceRead, 43: SelR,
	}
	for i, want := range checks {
		if frame[i] != want {
			t.Errorf("byte %d = 0x%02X want 0x%02X", i, frame[i], want)
		}
	}
	// index 0, count 1 little-endian.
	if !bytes.Equal(frame[44:48], []byte{0x00, 0x00, 0x01, 0x00}) {
		t.Errorf("index/count = % X", frame[44:48])
	}
}

func TestRequestReplyRoundTrip(t *testing.T) {
	frame, err := BuildRequest(Request{Seq: 9, Service: ServiceWrite, Selector: SelR, Index: 4, Count: 2, Payload: []byte{0x34, 0x12, 0x2a, 0x00}})
	if err != nil {
		t.Fatal(err)
	}
	req, err := ParseRequest(frame)
	if err != nil {
		t.Fatal(err)
	}
	if req.Seq != 9 || req.Service != ServiceWrite || req.Selector != SelR || req.Index != 4 || req.Count != 2 {
		t.Fatalf("parsed %+v", req)
	}
	if !bytes.Equal(req.Payload[:4], []byte{0x34, 0x12, 0x2a, 0x00}) {
		t.Fatalf("payload % X", req.Payload)
	}

	reply, err := BuildReply(req.Seq, 0, 0, []byte{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 9 || got.Status != 0 || !bytes.Equal(got.Payload[:4], []byte{1, 2, 3, 4}) {
		t.Fatalf("reply %+v", got)
	}
}

func TestInlinePayloadLimit(t *testing.T) {
	if _, err := BuildRequest(Request{Payload: make([]byte, 7)}); err == nil {
		t.Fatal("want error for >6 byte inline payload")
	}
	if _, err := BuildReply(0, 0, 0, make([]byte, 7)); err == nil {
		t.Fatal("want error for >6 byte inline payload")
	}
}

func TestInitAndFrameLen(t *testing.T) {
	if !IsInitFrame(InitFrame()) {
		t.Fatal("InitFrame must be all zero")
	}
	if IsInitFrame([]byte{1, 0, 0}) {
		t.Fatal("short/nonzero frame must not be init")
	}
	frame, _ := BuildRequest(Request{})
	n, err := FrameLen(frame)
	if err != nil || n != HeaderLen {
		t.Fatalf("FrameLen=%d err=%v", n, err)
	}
}

func TestLookupArea(t *testing.T) {
	if a, err := LookupArea("R", true); err != nil || a.Selector != SelR {
		t.Fatalf("R: %+v %v", a, err)
	}
	if a, err := LookupArea("%M", false); err != nil || a.Selector != SelBitM || !a.Bit {
		t.Fatalf("M bit: %+v %v", a, err)
	}
	if a, err := LookupArea("m", true); err != nil || a.Selector != SelByteM {
		t.Fatalf("M byte: %+v %v", a, err)
	}
	if _, err := LookupArea("R", false); err == nil {
		t.Fatal("%R bool must be rejected")
	}
	if _, err := LookupArea("Z", true); err == nil {
		t.Fatal("unknown area must be rejected")
	}
}
