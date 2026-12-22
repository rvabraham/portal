package transport_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
)

func startTestServer(t *testing.T, extraCreators ...server.Creator) (string, *server.Server, *transport.Listener) {
	t.Helper()
	// Use /tmp so the Unix socket path stays well below macOS's 104-byte sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "pt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	reg := server.NewRegistry()
	reg.Add(terminal.NewCreator())
	for _, c := range extraCreators {
		reg.Add(c)
	}
	srv := server.New(server.Config{
		Endpoint:  "unix://" + sock,
		Addresses: []string{sock},
		Transport: "unix",
		Admission: "peer_credentials",
		StateDir:  filepath.Join(dir, "state"),
	}, reg)
	hub := server.NewDataHub(srv)
	srv.SetRouter(api.NewRouter(hub))
	ln, err := transport.ListenUnix(sock, srv, hub)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(func() {
		srv.Stop()
		_ = ln.Close()
	})
	return sock, srv, ln
}

func unixHTTPClient(sock string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
	}
}

func dialRawWS(ctx context.Context, sock, path string, subs []string) (*websocket.Conn, error) {
	return func() (*websocket.Conn, error) {
		ws, _, err := websocket.Dial(ctx, "ws://portal.local"+path, &websocket.DialOptions{
			Subprotocols: subs,
			HTTPClient:   unixHTTPClient(sock),
		})
		return ws, err
	}()
}

func TestControlWireConformance(t *testing.T) {
	sock, _, _ := startTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Socket must be 0600.
	st, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 0600", perm)
	}

	// 1. Missing subprotocol -> close 1002 "protocol error"
	ws, err := dialRawWS(ctx, sock, protocol.ControlPath, nil)
	if err != nil {
		t.Fatalf("dial missing subprotocol: %v", err)
	}
	_, _, rerr := ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseProtocolError) {
		t.Fatalf("missing subprotocol close = %v (%v), want 1002", code, rerr)
	}

	// 2. Request before hello -> close 1002
	ws, err = dialRawWS(ctx, sock, protocol.ControlPath, []string{brand.SubprotocolControl})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"request","id":"1","method":"session.list"}`))
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseProtocolError) {
		t.Fatalf("request-first close = %v (%v), want 1002", code, rerr)
	}

	// 3. Binary message -> close 1003
	ws, err = dialRawWS(ctx, sock, protocol.ControlPath, []string{brand.SubprotocolControl})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, []byte{0x01, 0x02})
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseDataTypeError) {
		t.Fatalf("binary message close = %v (%v), want 1003", code, rerr)
	}

	// 4. Non-UTF-8 text -> close 1007
	ws, err = dialRawWS(ctx, sock, protocol.ControlPath, []string{brand.SubprotocolControl})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageText, []byte{0xff, 0xfe, 0xfd})
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseInvalidPayload) {
		t.Fatalf("non-utf8 close = %v (%v), want 1007", code, rerr)
	}

	// 5. No common API revision -> close 1008 with exact oracle reason
	ws, err = dialRawWS(ctx, sock, protocol.ControlPath, []string{brand.SubprotocolControl})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","client":{"kind":"cli"},"api_min_revision":900}`))
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.ClosePolicyViolation) {
		t.Fatalf("rev999 close = %v (%v), want 1008", code, rerr)
	}
	wantReason := fmt.Sprintf("no common API revision: server speaks 0 to %d, client needs 900 to 999; update the server", brand.APIRevision)
	if !strings.Contains(rerr.Error(), wantReason) {
		t.Fatalf("rev999 reason = %q, want substring %q", rerr.Error(), wantReason)
	}

	// 6. Non-string request id -> close 1002
	ws, err = dialRawWS(ctx, sock, protocol.ControlPath, []string{brand.SubprotocolControl})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"type":"hello","client":{"kind":"cli"},"api_revision":%d}`, brand.APIRevision)))
	_, wdata, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var welcome protocol.Welcome
	if err := json.Unmarshal(wdata, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.Limits.MaxMessageBytes != 1048576 || len(welcome.Client.ReconnectToken) != 22 ||
		len(welcome.Features) != 1 || welcome.Features[0] != "device_policy" ||
		welcome.APIServerRevision != brand.APIRevision {
		t.Fatalf("unexpected welcome: %s", string(wdata))
	}
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"request","id":42,"method":"session.list"}`))
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseProtocolError) {
		t.Fatalf("numeric id close = %v (%v), want 1002", code, rerr)
	}

	// 7. HTTP discovery endpoints
	hc := unixHTTPClient(sock)
	for _, path := range []string{protocol.HelpPath, protocol.LLMSTxtPath, protocol.LLMSHTMLPath} {
		resp, err := hc.Get("http://portal.local" + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body) == 0 {
			t.Fatalf("GET %s: status=%d len=%d", path, resp.StatusCode, len(body))
		}
	}

	// 8. SO_PEERCRED populates principal.uid and kind=local_user
	c, err := client.Dial(ctx, client.DialOptions{Endpoint: "unix://" + sock})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var who struct {
		Principal protocol.Principal `json:"principal"`
	}
	if err := c.Call(ctx, "server.whoami", nil, &who); err != nil {
		t.Fatal(err)
	}
	if who.Principal.Kind != "local_user" || who.Principal.UID == nil || *who.Principal.UID != os.Getuid() {
		t.Fatalf("unexpected principal: %+v", who.Principal)
	}
}

func TestDataRejectCodesAndGhostsnp(t *testing.T) {
	sock, _, _ := startTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 8201 bogus ticket + 1008
	ws, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolTerminal})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(protocol.NewTicket()))
	_, frame, err := ws.Read(ctx)
	if err != nil || hex.EncodeToString(frame) != "8201" {
		t.Fatalf("bogus ticket reply = %x (%v), want 8201", frame, err)
	}
	_, _, rerr := ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.ClosePolicyViolation) {
		t.Fatalf("bogus ticket close = %v (%v), want 1008", code, rerr)
	}

	// 8205 malformed handshake + 1002
	ws, err = dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolTerminal})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, []byte{0x99, 0x00})
	_, frame, err = ws.Read(ctx)
	if err != nil || hex.EncodeToString(frame) != "8205" {
		t.Fatalf("malformed reply = %x (%v), want 8205", frame, err)
	}
	_, _, rerr = ws.Read(ctx)
	if code := websocket.CloseStatus(rerr); code != websocket.StatusCode(protocol.CloseProtocolError) {
		t.Fatalf("malformed close = %v (%v), want 1002", code, rerr)
	}

	// Create session with terminal and test 8207, GHOSTSNP, rex1, 8202
	c, err := client.Dial(ctx, client.DialOptions{
		Endpoint: "unix://" + sock,
		Features: []string{"ghostsnp:1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var created struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{
		"label": "data-test",
		"initial_windows": []map[string]any{{
			"layout": map[string]any{
				"block": map[string]any{
					"flavor":  brand.FlavorTerminalShell,
					"options": map[string]any{"shell": "none", "command": []string{"/bin/sh", "-c", "echo SNAP_OK; sleep 5"}},
				},
			},
		}},
	}, &created); err != nil {
		t.Fatal(err)
	}
	sid := created.SessionID
	bid := created.InitialWindows[0].BlockIDs[0]
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)

	getTicket := func() protocol.Ticket {
		var tr struct {
			Ticket string `json:"ticket"`
		}
		if err := c.Call(ctx, "data.connect", map[string]any{
			"session_id":  sid,
			"block_id":    bid,
			"data_ref_id": "terminal",
			"subprotocol": brand.SubprotocolTerminal,
		}, &tr); err != nil {
			t.Fatal(err)
		}
		tok, err := protocol.ParseTicket(tr.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	// 8207 wrong subprotocol
	tokWrong := getTicket()
	ws, err = dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolBytes})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tokWrong))
	_, frame, err = ws.Read(ctx)
	if err != nil || hex.EncodeToString(frame) != "8207" {
		t.Fatalf("wrong subprotocol reply = %x (%v), want 8207", frame, err)
	}

	// Valid GHOSTSNP + rex1 resize stream
	tok1 := getTicket()
	ws1, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolTerminal})
	if err != nil {
		t.Fatal(err)
	}
	defer ws1.CloseNow()
	_ = ws1.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok1))
	_, wfBytes, err := ws1.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wf, err := protocol.DecodeWelcomeFrame(wfBytes)
	if err != nil || wf.RetentionMS != 60000 || wf.Nonce == 0 {
		t.Fatalf("invalid WELCOME: %+v %v", wf, err)
	}
	_, snap, err := ws1.Read(ctx)
	if err != nil || !ghostty.SnapshotValid(snap) {
		t.Fatalf("expected valid GHOSTSNP snapshot, err=%v len=%d", err, len(snap))
	}
	_, resizeFrame, err := ws1.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	msg, _, ok := protocol.DecodeRex1(resizeFrame)
	if !ok || msg.Nonce != wf.Nonce || msg.Type != "resize" {
		t.Fatalf("expected rex1 resize frame, got %q (ok=%v)", string(resizeFrame), ok)
	}

	// 8202 duplicate stream while ws1 is active
	tok2 := getTicket()
	ws2, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolTerminal})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws2.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok2))
	_, frame, err = ws2.Read(ctx)
	if err != nil || hex.EncodeToString(frame) != "8202" {
		t.Fatalf("duplicate stream reply = %x (%v), want 8202", frame, err)
	}
}

// syntheticStream is a deterministic byte-stream block creator used to prove
// zero-byte-loss RESUME across forced WebSocket disconnects.
type syntheticCreator struct {
	mu      sync.Mutex
	streams map[string]*syntheticProvider
}

func newSyntheticCreator() *syntheticCreator {
	return &syntheticCreator{streams: map[string]*syntheticProvider{}}
}

func (c *syntheticCreator) Name() string        { return "test.synthetic" }
func (c *syntheticCreator) Title() string       { return "Synthetic" }
func (c *syntheticCreator) Description() string { return "Deterministic byte stream" }
func (c *syntheticCreator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{Name: "stream", Flavor: "test.synthetic.stream"}}
}
func (c *syntheticCreator) API() server.CreatorAPI { return server.CreatorAPI{} }
func (c *syntheticCreator) Create(_ string, _ json.RawMessage) (server.BlockImpl, error) {
	return &syntheticBlock{creator: c, prov: &syntheticProvider{}}, nil
}

type syntheticBlock struct {
	creator *syntheticCreator
	prov    *syntheticProvider
}

func (b *syntheticBlock) Start(_ context.Context, id string) error {
	b.creator.mu.Lock()
	b.creator.streams[id] = b.prov
	b.creator.mu.Unlock()
	return nil
}
func (b *syntheticBlock) Close(string) error                                         { return nil }
func (b *syntheticBlock) Method(context.Context, string, json.RawMessage) (any, error) { return nil, server.ErrMethodNotFound("x") }
func (b *syntheticBlock) SetEmitter(func(string, any))                               {}
func (b *syntheticBlock) SetExited(func(int, string))                                {}
func (b *syntheticBlock) DataRef(id string) (server.DataProvider, bool) {
	if id != "stream" {
		return nil, false
	}
	return b.prov, true
}

type syntheticProvider struct {
	mu   sync.Mutex
	data []byte
	sink server.DataSink
}

func (p *syntheticProvider) emit(chunk []byte) {
	p.mu.Lock()
	p.data = append(p.data, chunk...)
	sink := p.sink
	p.mu.Unlock()
	if sink != nil {
		_ = sink.WriteRaw(chunk)
	}
}

func (p *syntheticProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if resume {
		if int(resumeOffset) <= len(p.data) {
			tail := make([]byte, len(p.data)-int(resumeOffset))
			copy(tail, p.data[resumeOffset:])
			if len(tail) > 0 {
				if err := sink.WriteRaw(tail); err != nil {
					return nil, err
				}
			}
		}
	}
	p.sink = sink
	return func() {
		p.mu.Lock()
		if p.sink == sink {
			p.sink = nil
		}
		p.mu.Unlock()
	}, nil
}

func (p *syntheticProvider) TotalSent() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return uint64(len(p.data))
}

func (p *syntheticProvider) RingStart() uint64 { return 0 }

func (p *syntheticProvider) waitAttached(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		attached := p.sink != nil
		p.mu.Unlock()
		if attached {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for synthetic provider attach", timeout)
}

func (p *syntheticProvider) waitDetached(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		detached := p.sink == nil
		p.mu.Unlock()
		if detached {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for synthetic provider detach", timeout)
}

func TestForcedDisconnectResumeZeroByteLoss(t *testing.T) {
	synth := newSyntheticCreator()
	sock, _, _ := startTestServer(t, synth)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := client.Dial(ctx, client.DialOptions{Endpoint: "unix://" + sock})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var created struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{
		"label": "resume-test",
		"initial_windows": []map[string]any{{
			"layout": map[string]any{"block": map[string]any{"flavor": "test.synthetic.stream"}},
		}},
	}, &created); err != nil {
		t.Fatal(err)
	}
	sid := created.SessionID
	bid := created.InitialWindows[0].BlockIDs[0]
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}

	var tr struct {
		Ticket string `json:"ticket"`
	}
	if err := c.Call(ctx, "data.connect", map[string]any{
		"session_id":  sid,
		"block_id":    bid,
		"data_ref_id": "stream",
		"subprotocol": brand.SubprotocolBytes,
	}, &tr); err != nil {
		t.Fatal(err)
	}
	tok, _ := protocol.ParseTicket(tr.Ticket)

	ws1, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolBytes})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws1.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok))
	_, wfBytes, err := ws1.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wf1, err := protocol.DecodeWelcomeFrame(wfBytes)
	if err != nil {
		t.Fatal(err)
	}

	prov := synth.streams[bid]
	// The server sends WELCOME before calling provider.Attach; wait so Phase 1
	// does not emit before the sink is wired up.
	prov.waitAttached(t, 2*time.Second)
	var expected bytes.Buffer
	var received bytes.Buffer

	// Phase 1: send 100 lines while connected.
	for i := 0; i < 100; i++ {
		line := []byte(fmt.Sprintf("LINE-%04d\n", i))
		expected.Write(line)
		prov.emit(line)
		_, chunk, err := ws1.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		received.Write(chunk)
	}
	applied := uint64(received.Len())

	// Forced abrupt disconnect.
	_ = ws1.CloseNow()
	prov.waitDetached(t, 2*time.Second)

	// Phase 2: emit 200 lines while disconnected.
	for i := 100; i < 300; i++ {
		line := []byte(fmt.Sprintf("LINE-%04d\n", i))
		expected.Write(line)
		prov.emit(line)
	}

	// RESUME with count > sent must reject with 8205.
	wsBad, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolBytes})
	if err != nil {
		t.Fatal(err)
	}
	_ = wsBad.Write(ctx, websocket.MessageBinary, protocol.EncodeResume(wf1.Token, uint64(expected.Len())+999))
	_, badReply, err := wsBad.Read(ctx)
	if err != nil || hex.EncodeToString(badReply) != "8205" {
		t.Fatalf("count>sent reply = %x (%v), want 8205", badReply, err)
	}
	_ = wsBad.CloseNow()

	// RESUME with exact applied byte count.
	ws2, err := dialRawWS(ctx, sock, protocol.DataPath, []string{brand.SubprotocolBytes})
	if err != nil {
		t.Fatal(err)
	}
	defer ws2.CloseNow()
	_ = ws2.Write(ctx, websocket.MessageBinary, protocol.EncodeResume(wf1.Token, applied))
	_, wfBytes2, err := ws2.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wf2, err := protocol.DecodeWelcomeFrame(wfBytes2)
	if err != nil {
		t.Fatal(err)
	}
	if wf2.Nonce != wf1.Nonce {
		t.Fatalf("RESUME changed channel nonce: %d -> %d", wf1.Nonce, wf2.Nonce)
	}
	if wf2.Token == wf1.Token {
		t.Fatal("RESUME did not rotate resume token")
	}

	// Read replayed tail (lines 100..299).
	for received.Len() < expected.Len() {
		_, chunk, err := ws2.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		received.Write(chunk)
	}
	prov.waitAttached(t, 2*time.Second)

	// Phase 3: send 50 more live lines after resume.
	for i := 300; i < 350; i++ {
		line := []byte(fmt.Sprintf("LINE-%04d\n", i))
		expected.Write(line)
		prov.emit(line)
		_, chunk, err := ws2.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		received.Write(chunk)
	}

	wantHash := sha256.Sum256(expected.Bytes())
	gotHash := sha256.Sum256(received.Bytes())
	if wantHash != gotHash {
		t.Fatalf("RESUME stream mismatch: got %d bytes (%x), want %d bytes (%x)",
			received.Len(), gotHash, expected.Len(), wantHash)
	}
}
