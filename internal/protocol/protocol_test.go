package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
)

func TestDataFramesByteExact(t *testing.T) {
	tok := NewTicket()
	if len(tok.String()) != 22 {
		t.Fatalf("ticket base64url len = %d, want 22", len(tok.String()))
	}
	parsed, err := ParseTicket(tok.String())
	if err != nil || parsed != tok {
		t.Fatalf("ParseTicket roundtrip failed: %v", err)
	}

	// HELLO: 0x01 + 16B ticket (17B)
	hello := EncodeHello(tok)
	if len(hello) != 17 || hello[0] != 0x01 {
		t.Fatalf("bad HELLO frame: %x", hello)
	}
	gotTok, err := DecodeHelloFrame(hello)
	if err != nil || gotTok != tok {
		t.Fatalf("DecodeHelloFrame failed: %v", err)
	}

	// RESUME: 0x02 + 16B token + u64 LE count (25B)
	res := EncodeResume(tok, 0x0102030405060708)
	if len(res) != 25 || res[0] != 0x02 {
		t.Fatalf("bad RESUME frame: %x", res)
	}
	if got := binary.LittleEndian.Uint64(res[17:]); got != 0x0102030405060708 {
		t.Fatalf("RESUME count mismatch: %x", got)
	}
	rf, err := DecodeResumeFrame(res)
	if err != nil || rf.Token != tok || rf.AppliedCount != 0x0102030405060708 {
		t.Fatalf("DecodeResumeFrame failed: %+v %v", rf, err)
	}

	// WELCOME: 0x81 + 16B token + 00 00 00 + u32 LE 60000 + u64 LE nonce (32B)
	nonce := NewChannelNonce()
	if nonce == 0 {
		t.Fatal("NewChannelNonce returned 0")
	}
	welcome := EncodeWelcome(tok, RetentionMS, nonce)
	if len(welcome) != 32 || welcome[0] != 0x81 {
		t.Fatalf("bad WELCOME frame: %x", welcome)
	}
	if !bytes.Equal(welcome[17:20], []byte{0, 0, 0}) {
		t.Fatalf("WELCOME reserved bytes non-zero: %x", welcome[17:20])
	}
	if got := binary.LittleEndian.Uint32(welcome[20:24]); got != 60000 {
		t.Fatalf("WELCOME retention = %d, want 60000", got)
	}
	wf, err := DecodeWelcomeFrame(welcome)
	if err != nil || wf.Token != tok || wf.RetentionMS != 60000 || wf.Nonce != nonce {
		t.Fatalf("DecodeWelcomeFrame failed: %+v %v", wf, err)
	}

	// REJECT codes match oracle wire captures: 8201, 8202, 8203, 8205, 8207
	for reason, wantHex := range map[byte]string{
		RejectUnknownTicket:      "8201",
		RejectDuplicateStream:    "8202",
		RejectOffsetOutsideRing:  "8203",
		RejectMalformedHandshake: "8205",
		RejectWrongSubprotocol:   "8207",
	} {
		got := hex.EncodeToString(EncodeReject(reason))
		if got != wantHex {
			t.Errorf("EncodeReject(%#x) = %s, want %s", reason, got, wantHex)
		}
		dec, err := DecodeRejectFrame(EncodeReject(reason))
		if err != nil || dec != reason {
			t.Errorf("DecodeRejectFrame(%s) failed: %v", got, err)
		}
	}
}

func TestRex1APCFraming(t *testing.T) {
	frame, err := EncodeRex1(42, Rex1Resize{
		Type:         "resize",
		Cols:         120,
		Rows:         40,
		CellWidthPx:  9,
		CellHeightPx: 18,
		Owner:        "client:abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "\x1b_rex1;42;{\"type\":\"resize\",\"cols\":120,\"rows\":40,\"cell_width_px\":9,\"cell_height_px\":18,\"owner\":\"client:abc\"}\x1b\\"
	if string(frame) != want {
		t.Fatalf("rex1 resize frame mismatch:\ngot:  %q\nwant: %q", string(frame), want)
	}
	msg, rest, ok := DecodeRex1(append(frame, "after"...))
	if !ok || msg.Nonce != 42 || msg.Type != "resize" || string(rest) != "after" {
		t.Fatalf("DecodeRex1 unexpected: ok=%v msg=%+v rest=%q", ok, msg, string(rest))
	}
}

func TestMarshalJSONBytesNoEscapeAndOrdered(t *testing.T) {
	type sample struct {
		Type  string `json:"type"`
		Query string `json:"query"`
	}
	b, err := MarshalJSONBytes(sample{Type: "test", Query: "a<b>c&d"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.HasPrefix(s, `{"type":"test","query":"a<b>c&d"}`) {
		t.Fatalf("unexpected JSON: %s", s)
	}
}
