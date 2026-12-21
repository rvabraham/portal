package terminal

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/rvabraham/portal/internal/restore"
)

func TestOSC7501QueryAndHierarchy(t *testing.T) {
	store := NewProgramStatusStore()

	// Exact captured query-reply vector.
	reply, _, _ := store.HandlePayload("?")
	want := "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"
	if reply != want {
		t.Fatalf("OSC 7501 query reply mismatch:\ngot:  %q\nwant: %q", reply, want)
	}

	// Root, parent, child reports (base64 msg).
	msgB64 := base64.StdEncoding.EncodeToString([]byte("running tests"))
	store.HandlePayload("state=idle:app=shell")
	store.HandlePayload("id=build:state=working:app=cargo:progress=42")
	store.HandlePayload("id=build/test:state=blocked:kind=permission:msg=" + msgB64)

	// Malformed report must be skipped without disturbing existing records.
	store.HandlePayload("id=build/bad:state=bogus")
	recs := store.List()
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d: %+v", len(recs), recs)
	}
	// Root first, then build, then build/test.
	if recs[0].ID != "" || recs[1].ID != "build" || recs[2].ID != "build/test" {
		t.Fatalf("unexpected sort order: %+v", recs)
	}
	if recs[2].EffectiveApp != "cargo" {
		t.Fatalf("expected effective_app=cargo inherited from build, got %q", recs[2].EffectiveApp)
	}
	if recs[2].Message != "running tests" {
		t.Fatalf("expected decoded base64 message, got %q", recs[2].Message)
	}

	// Targeted clear removes only that ID.
	_, _, removed := store.HandlePayload("state=clear:id=build")
	if len(removed) != 1 || removed[0] != "build" {
		t.Fatalf("expected removed=[build], got %v", removed)
	}
	if len(store.List()) != 2 {
		t.Fatalf("expected 2 records after targeted clear, got %d", len(store.List()))
	}

	// Bare clear removes everything.
	store.HandlePayload("state=clear")
	if len(store.List()) != 0 {
		t.Fatalf("expected 0 records after bare clear, got %d", len(store.List()))
	}
}

func TestOSC7577MACAndReplace(t *testing.T) {
	token := "test-secret-token-123456"
	eng := restore.NewEngine(true)
	store := NewProgramResumeStore(token, eng)

	body1 := `{"command":["sleep","10"],"cwd":"/tmp","pid":101,"program":"sleep","time":"2026-12-21T00:00:00Z"}`
	mac1 := ComputeOSC7577MAC(token, body1)
	raw1 := strings.TrimSuffix(body1, "}") + `,"mac":"` + mac1 + `"}`
	if !store.HandlePayload(raw1, nil) {
		t.Fatal("expected valid OSC 7577 report to be accepted")
	}

	// Wrong MAC must be ignored and leave record 101 intact.
	bad := `{"cwd":"/tmp","pid":101,"program":"evil","command":["evil"],"mac":"deadbeef"}`
	if store.HandlePayload(bad, nil) {
		t.Fatal("expected bad MAC report to be rejected")
	}
	recs := store.List(false)
	if len(recs) != 1 || recs[0].Program != "sleep" {
		t.Fatalf("expected sleep record preserved, got %+v", recs)
	}
	if recs[0].UntrustedReason != "no_rule" {
		t.Fatalf("expected untrusted_reason=no_rule, got %q", recs[0].UntrustedReason)
	}

	// Valid second report from same PID replaces previous record (sleep -> claude).
	body2 := `{"command":["claude","--resume","11111111-2222-3333-4444-555555555555"],"cwd":"/tmp","pid":101,"program":"claude","time":"2026-12-21T00:01:00Z"}`
	mac2 := ComputeOSC7577MAC(token, body2)
	raw2 := strings.TrimSuffix(body2, "}") + `,"mac":"` + mac2 + `"}`
	if !store.HandlePayload(raw2, map[string]string{"CLAUDE_CONFIG_DIR": "/tmp/cfg"}) {
		t.Fatal("expected valid claude report to be accepted")
	}
	recs = store.List(false)
	if len(recs) != 1 || recs[0].Program != "claude" || !recs[0].Trusted || recs[0].Rule != "claude" {
		t.Fatalf("expected trusted claude replacement, got %+v", recs)
	}

	// Event view omits command.
	redacted := store.List(true)
	if len(redacted[0].Command) != 0 {
		t.Fatalf("expected redacted command on event list, got %v", redacted[0].Command)
	}

	// Clear removes record.
	bodyClr := `{"clear":1,"pid":101}`
	macClr := ComputeOSC7577MAC(token, bodyClr)
	rawClr := strings.TrimSuffix(bodyClr, "}") + `,"mac":"` + macClr + `"}`
	if !store.HandlePayload(rawClr, nil) {
		t.Fatal("expected valid clear to succeed")
	}
	if len(store.List(false)) != 0 {
		t.Fatal("expected 0 records after clear")
	}
}

func TestOSCScannerSplitChunks(t *testing.T) {
	var seen []struct {
		num  int
		body string
	}
	sc := OSCScanner{
		OnOSC: func(num int, body string) {
			seen = append(seen, struct {
				num  int
				body string
			}{num, body})
		},
	}
	stream := "hello\x1b]7501;?\x1b\\world\x1b]7577;{\"pid\":1}\x07done"
	// Feed byte-by-byte to prove chunk-boundary safety.
	for i := 0; i < len(stream); i++ {
		sc.Feed([]byte{stream[i]})
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 OSC sequences, got %d: %+v", len(seen), seen)
	}
	if seen[0].num != 7501 || seen[0].body != "?" {
		t.Fatalf("unexpected first OSC: %+v", seen[0])
	}
	if seen[1].num != 7577 || seen[1].body != `{"pid":1}` {
		t.Fatalf("unexpected second OSC: %+v", seen[1])
	}
}
