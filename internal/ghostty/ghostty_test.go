package ghostty

import (
	"bytes"
	"strings"
	"testing"
)

func TestCheckAndVersion(t *testing.T) {
	if err := Check(); err != nil {
		t.Fatalf("ghostty.Check() failed: %v", err)
	}
	if v := Version(); v != LibghosttyVTVersion {
		t.Fatalf("Version() = %q, want %q", v, LibghosttyVTVersion)
	}
}

func TestSnapshotRoundTripAndXTVersion(t *testing.T) {
	var replies bytes.Buffer
	term, err := NewTerminal(80, 24, &Effects{
		WritePty: func(data []byte) { replies.Write(data) },
	})
	if err != nil {
		t.Fatalf("NewTerminal: %v", err)
	}
	defer term.Close()

	term.VTWrite([]byte("PORTAL_SNAPSHOT_CHECK\r\n\x1b[>0q"))
	if !strings.Contains(replies.String(), "rex 1.1.0-preview.1") {
		t.Fatalf("XTVERSION reply = %q, want to contain %q", replies.String(), "rex 1.1.0-preview.1")
	}

	snap, err := term.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !SnapshotValid(snap) {
		t.Fatalf("SnapshotValid false; head=%x", snap[:min(len(snap), 16)])
	}
	decoded, err := DecodeSnapshot(snap)
	if err != nil {
		t.Fatalf("DecodeSnapshot: %v", err)
	}
	defer decoded.Close()

	txt, err := decoded.Format("text", false, true)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if !strings.Contains(string(txt), "PORTAL_SNAPSHOT_CHECK") {
		t.Fatalf("decoded snapshot missing text: %q", string(txt))
	}
}

func TestDecodeSnapshotRejectsGarbage(t *testing.T) {
	if SnapshotValid(nil) || SnapshotValid([]byte("GHOST")) || SnapshotValid([]byte("NOPE12345678")) {
		t.Fatal("SnapshotValid accepted invalid input")
	}
	if _, err := DecodeSnapshot([]byte("not a snapshot")); err == nil {
		t.Fatal("DecodeSnapshot accepted garbage")
	}
}

func FuzzSnapshotDecode(f *testing.F) {
	term, err := NewTerminal(80, 24, nil)
	if err == nil {
		term.VTWrite([]byte("hello world\r\n\x1b[32mgreen\x1b[0m\r\n"))
		if snap, serr := term.Snapshot(); serr == nil {
			f.Add(snap)
		}
		term.Close()
	}
	f.Add([]byte{})
	f.Add([]byte("GHOSTSNP\x01\x00"))
	f.Add([]byte("GHOSTSNP\x01\x00\x00\x00\x00\x00"))

	f.Fuzz(func(t *testing.T, data []byte) {
		dec, err := DecodeSnapshot(data)
		if err != nil {
			return
		}
		_, _ = dec.Format("text", false, true)
		dec.Close()
	})
}
