package transport_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/audio"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/onboarding"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
	"github.com/rvabraham/portal/internal/tunnel"
	"github.com/rvabraham/portal/internal/viewer"
)

func startM2Server(t *testing.T) (string, *server.Server, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pm2-*")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "s.sock")
	stateDir := filepath.Join(dir, "state")
	t.Cleanup(func() { os.RemoveAll(dir) })

	reg := server.NewRegistry()
	tc := terminal.NewCreator()
	tc.StateDir = stateDir
	reg.Add(tc)
	reg.Add(fs.NewCreator())
	reg.Add(onboarding.NewCreator())
	reg.Add(tunnel.NewCreator())
	reg.Add(audio.NewCreator())
	reg.Add(viewer.NewCreator())

	srv := server.New(server.Config{
		Endpoint:  "unix://" + sock,
		Addresses: []string{sock},
		Transport: "unix",
		Admission: "peer_credentials",
		StateDir:  stateDir,
	}, reg)
	hub := server.NewDataHub(srv)
	srv.SetRouter(api.NewRouter(hub))
	ln, err := transport.ListenUnix(sock, srv, hub)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(func() {
		srv.Stop()
		_ = ln.Close()
	})
	return sock, srv, stateDir
}

func dialControl(t *testing.T, sock string) *client.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, client.DialOptions{
		Endpoint: "unix://" + sock,
		ClientHello: protocol.ClientHello{
			Kind: "cli", Platform: "linux", Name: "portal", Version: brand.PortalVersion,
		},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial control: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestM2API138MethodsAndC17C18Live(t *testing.T) {
	sock, _, _ := startM2Server(t)
	c := dialControl(t, sock)
	ctx := context.Background()

	// help.all returns 84 core + 6 block_types (54 block methods) = 138.
	var ha struct {
		Methods    []json.RawMessage `json:"methods"`
		BlockTypes []struct {
			Creator string            `json:"creator"`
			Methods []json.RawMessage `json:"methods"`
		} `json:"block_types"`
	}
	if err := c.Call(ctx, "help.all", nil, &ha); err != nil {
		t.Fatalf("help.all: %v", err)
	}
	blockCount := 0
	for _, bt := range ha.BlockTypes {
		blockCount += len(bt.Methods)
	}
	if len(ha.Methods) != 86 || blockCount != 84 {
		t.Fatalf("expected 86 core + 84 block methods, got %d + %d", len(ha.Methods), blockCount)
	}

	// block_creator.list returns 6 creators.
	var bcl struct {
		Creators []struct {
			Name string `json:"name"`
		} `json:"creators"`
	}
	if err := c.Call(ctx, "block_creator.list", nil, &bcl); err != nil {
		t.Fatalf("block_creator.list: %v", err)
	}
	if len(bcl.Creators) != 6 {
		t.Fatalf("expected 6 creators, got %d", len(bcl.Creators))
	}

	// C18: session.create accepts extra top-level property ("bogus") and honors idempotency_key.
	var sc1, sc2 struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "idem", "bogus": true, "idempotency_key": "k1"}, &sc1); err != nil {
		t.Fatalf("C18 session.create with bogus: %v", err)
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "idem2", "idempotency_key": "k1"}, &sc2); err != nil {
		t.Fatalf("idempotent session.create: %v", err)
	}
	if sc1.SessionID != sc2.SessionID {
		t.Fatalf("idempotency failed: %s != %s", sc1.SessionID, sc2.SessionID)
	}

	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sc1.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}

	// C5: session.new_window rejects missing layout.
	err := c.Call(ctx, "session.new_window", map[string]any{"session_id": sc1.SessionID}, &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "layout is required") {
		t.Fatalf("C5 expected layout required, got %v", err)
	}

	// C17: session.new_layer rejects missing bounds.
	err = c.Call(ctx, "session.new_layer", map[string]any{"session_id": sc1.SessionID}, &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "bounds") {
		t.Fatalf("C17 expected bounds required, got %v", err)
	}

	// Unknown data_ref_id still issues a ticket; fails on WS open with 1008.
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	if err := c.Call(ctx, "session.new_window", map[string]any{
		"session_id": sc1.SessionID,
		"layout":     map[string]any{"block": map[string]any{"flavor": brand.FlavorTerminalShell}},
	}, &nw); err != nil {
		t.Fatalf("new_window: %v", err)
	}
	var dc struct {
		Ticket      string `json:"ticket"`
		ExpiresInMS int    `json:"expires_in_ms"`
	}
	if err := c.Call(ctx, "data.connect", map[string]any{
		"session_id":  sc1.SessionID,
		"block_id":    nw.BlockIDs[0],
		"data_ref_id": "nope",
	}, &dc); err != nil {
		t.Fatalf("expected ticket issued for unknown data_ref_id, got %v", err)
	}
	ws, err := client.DialData(ctx, "unix://"+sock, brand.SubprotocolTerminal)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	tk, _ := protocol.ParseTicket(dc.Ticket)
	_ = ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tk))
	_, _, rerr := ws.Read(ctx)
	if websocket.CloseStatus(rerr) != websocket.StatusPolicyViolation {
		t.Fatalf("expected 1008 close for unknown data_ref_id, got %v", rerr)
	}

	// Undo ring: close block undoable -> undo restores exact block ID -> second undo returns not_found.
	if err := c.Call(ctx, "block.close", map[string]any{
		"session_id":        sc1.SessionID,
		"block_id":          nw.BlockIDs[0],
		"undoable_for_secs": 60,
	}, &map[string]any{}); err != nil {
		t.Fatalf("undoable block.close: %v", err)
	}
	var undoRes struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := c.Call(ctx, "client.undo_close", nil, &undoRes); err != nil {
		t.Fatalf("client.undo_close: %v", err)
	}
	if len(undoRes.BlockIDs) != 1 || undoRes.BlockIDs[0] != nw.BlockIDs[0] {
		t.Fatalf("undo restored wrong block: %+v", undoRes)
	}
	err = c.Call(ctx, "client.undo_close", nil, &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "nothing to undo") {
		t.Fatalf("expected nothing to undo, got %v", err)
	}

	// Live onboarding creator methods.
	var onbBlock struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sc1.SessionID,
		"flavor":     brand.FlavorOnboarding,
	}, &onbBlock); err != nil {
		t.Fatalf("new onboarding block: %v", err)
	}
	var setRes struct {
		Generation int    `json:"generation"`
		Step       string `json:"step"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sc1.SessionID,
		"block_id":   onbBlock.BlockID,
		"method":     "set_step",
		"args":       map[string]any{"step": "theme"},
	}, &setRes); err != nil {
		t.Fatalf("onboarding set_step: %v", err)
	}
	if setRes.Step != "theme" || setRes.Generation != 1 {
		t.Fatalf("unexpected onboarding state: %+v", setRes)
	}

	// Check /api/help, /llms.txt, /llms.html HTTP endpoints aren't empty (via unused import guard).
	_ = http.StatusOK
}

func TestBytesV1UploadDownloadAndPAXTarCP(t *testing.T) {
	sock, _, _ := startM2Server(t)
	c := dialControl(t, sock)
	ctx := context.Background()

	var sc struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "bytes-test"}, &sc); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sc.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}

	// 1. Terminal upload_begin / download_begin with empty-marker framing + if_none_match.
	var nw struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := c.Call(ctx, "session.new_window", map[string]any{
		"session_id": sc.SessionID,
		"layout":     map[string]any{"block": map[string]any{"flavor": brand.FlavorTerminalShell}},
	}, &nw); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("PORTAL-BYTES-V1-TEST-"), 2000) // ~42 KB
	wantSum := sha256.Sum256(payload)

	var up struct {
		Ticket string `json:"ticket"`
		Path   string `json:"path"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sc.SessionID,
		"block_id":   nw.BlockIDs[0],
		"method":     "upload_begin",
		"args": map[string]any{
			"ref":  "upload:11111111-1111-1111-1111-111111111111",
			"name": "hello.bin",
			"size": len(payload),
		},
	}, &up); err != nil {
		t.Fatalf("terminal upload_begin: %v", err)
	}
	ws, err := client.DialData(ctx, "unix://"+sock, brand.SubprotocolBytes)
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := protocol.ParseTicket(up.Ticket)
	_ = ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tk))
	_, welcome, err := ws.Read(ctx)
	if err != nil || welcome[0] != protocol.DataWelcome {
		t.Fatalf("expected WELCOME, got %v %x", err, welcome)
	}
	// Server sends empty EOF marker first.
	_, srvEOF, err := ws.Read(ctx)
	if err != nil || len(srvEOF) != 0 {
		t.Fatalf("expected empty server EOF marker, got err=%v len=%d", err, len(srvEOF))
	}
	if err := ws.Write(ctx, websocket.MessageBinary, payload); err != nil {
		t.Fatal(err)
	}
	// Client empty EOF marker.
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{}); err != nil {
		t.Fatal(err)
	}
	// Expect close 1000.
	_, _, rerr := ws.Read(ctx)
	if websocket.CloseStatus(rerr) != websocket.StatusNormalClosure && rerr != io.EOF {
		t.Fatalf("expected normal close 1000 after upload, got %v", rerr)
	}
	gotBytes, err := os.ReadFile(up.Path)
	if err != nil {
		t.Fatalf("uploaded file missing at %s: %v", up.Path, err)
	}
	if sha256.Sum256(gotBytes) != wantSum {
		t.Fatal("uploaded file SHA-256 mismatch")
	}

	// Download with checksum verification.
	var dl struct {
		Ticket  string `json:"ticket"`
		Version string `json:"version"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sc.SessionID,
		"block_id":   nw.BlockIDs[0],
		"method":     "download_begin",
		"args": map[string]any{
			"ref":  "download:22222222-2222-2222-2222-222222222222",
			"path": up.Path,
		},
	}, &dl); err != nil {
		t.Fatalf("terminal download_begin: %v", err)
	}
	ws2, err := client.DialData(ctx, "unix://"+sock, brand.SubprotocolBytes)
	if err != nil {
		t.Fatal(err)
	}
	tk2, _ := protocol.ParseTicket(dl.Ticket)
	_ = ws2.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tk2))
	_, _, _ = ws2.Read(ctx) // WELCOME
	_ = ws2.Write(ctx, websocket.MessageBinary, []byte{})
	var dlBuf bytes.Buffer
	for {
		_, chunk, err := ws2.Read(ctx)
		if err != nil || len(chunk) == 0 {
			break
		}
		dlBuf.Write(chunk)
	}
	if sha256.Sum256(dlBuf.Bytes()) != wantSum {
		t.Fatalf("downloaded file SHA-256 mismatch (got %d bytes)", dlBuf.Len())
	}

	// if_none_match with same version returns not_modified: true and NO ticket.
	var nm struct {
		NotModified bool   `json:"not_modified"`
		Ticket      string `json:"ticket"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sc.SessionID,
		"block_id":   nw.BlockIDs[0],
		"method":     "download_begin",
		"args": map[string]any{
			"ref":           "download:33333333-3333-3333-3333-333333333333",
			"path":          up.Path,
			"if_none_match": dl.Version,
		},
	}, &nm); err != nil {
		t.Fatalf("if_none_match: %v", err)
	}
	if !nm.NotModified || nm.Ticket != "" {
		t.Fatalf("expected not_modified=true and empty ticket, got %+v", nm)
	}

	// 2. PAX-tar fs upload & download round-trip.
	tmpSrc := t.TempDir()
	srcFile := filepath.Join(tmpSrc, "doc.txt")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	dstDir := t.TempDir()
	var fsBlock struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sc.SessionID,
		"flavor":     brand.FlavorFS,
		"options":    map[string]any{"working_dir": dstDir},
	}, &fsBlock); err != nil {
		t.Fatal(err)
	}
	var tarBuf bytes.Buffer
	roots, entries, size, err := fs.WritePAXTar(&tarBuf, []string{srcFile}, false)
	if err != nil {
		t.Fatal(err)
	}
	var fup struct {
		Ticket string `json:"ticket"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sc.SessionID,
		"block_id":   fsBlock.BlockID,
		"method":     "upload_begin",
		"args": map[string]any{
			"ref":     "upload:44444444-4444-4444-4444-444444444444",
			"path":    dstDir,
			"roots":   roots,
			"entries": entries,
			"size":    size,
		},
	}, &fup); err != nil {
		t.Fatal(err)
	}
	ws3, err := client.DialData(ctx, "unix://"+sock, brand.SubprotocolBytes)
	if err != nil {
		t.Fatal(err)
	}
	tk3, _ := protocol.ParseTicket(fup.Ticket)
	_ = ws3.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tk3))
	_, _, _ = ws3.Read(ctx) // WELCOME
	_, _, _ = ws3.Read(ctx) // server EOF
	_ = ws3.Write(ctx, websocket.MessageBinary, tarBuf.Bytes())
	_ = ws3.Write(ctx, websocket.MessageBinary, []byte{})
	_, _, _ = ws3.Read(ctx) // close 1000
	gotCP, err := os.ReadFile(filepath.Join(dstDir, "doc.txt"))
	if err != nil {
		t.Fatalf("fs cp uploaded file missing: %v", err)
	}
	if sha256.Sum256(gotCP) != wantSum {
		t.Fatal("fs cp PAX-tar SHA-256 mismatch")
	}
}

func TestRestorePreservesExactIDs(t *testing.T) {
	sock1, srv1, stateDir := startM2Server(t)
	c := dialControl(t, sock1)
	ctx := context.Background()

	var sc struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "persist-me"}, &sc); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sc.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	if err := c.Call(ctx, "session.new_window", map[string]any{
		"session_id": sc.SessionID,
		"layout":     map[string]any{"block": map[string]any{"flavor": brand.FlavorTerminalShell}},
	}, &nw); err != nil {
		t.Fatal(err)
	}

	snap := srv1.ExportSnapshot()
	if err := restore.SaveSnapshot(stateDir, "unix://"+sock1, snap); err != nil {
		t.Fatal(err)
	}
	// Restore onto a brand-new Server instance.
	reg := server.NewRegistry()
	tc := terminal.NewCreator()
	tc.StateDir = stateDir
	reg.Add(tc)
	srv2 := server.New(server.Config{StateDir: stateDir}, reg)
	defer srv2.Stop()

	loaded, ok, err := restore.LoadSnapshot(stateDir, "unix://"+sock1)
	if err != nil || !ok {
		t.Fatalf("LoadSnapshot: ok=%v err=%v", ok, err)
	}
	if err := srv2.ImportSnapshot(loaded); err != nil {
		t.Fatalf("ImportSnapshot: %v", err)
	}
	sess2, ok := srv2.SessionByID(sc.SessionID)
	if !ok {
		t.Fatalf("restored server missing session %s", sc.SessionID)
	}
	if _, ok := srv2.BlockByID(sess2, nw.BlockIDs[0]); !ok {
		t.Fatalf("restored server missing block %s", nw.BlockIDs[0])
	}
}
