package transport_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/audio"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/clipboard"
	"github.com/rvabraham/portal/internal/forward"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/onboarding"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tailscale"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
	"github.com/rvabraham/portal/internal/tunnel"
)

func startM4Server(t *testing.T, relayURL string, sink audio.Sink) (string, *server.Server, *pairing.Manager, *tunnel.Creator) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pm4-*")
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
	tunCr := tunnel.NewCreator()
	reg.Add(tunCr)
	if sink != nil {
		reg.Add(audio.NewCreatorWithSink(sink))
	} else {
		reg.Add(audio.NewCreator())
	}

	srv := server.New(server.Config{
		Endpoint:  "unix://" + sock,
		Addresses: []string{sock},
		Transport: "unix",
		Admission: "peer_credentials",
		StateDir:  stateDir,
	}, reg)
	hub := server.NewDataHub(srv)
	router := api.NewRouter(hub)

	hostID, err := pairing.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pairLn := pairing.NewConnListener("pairing")
	pairMgr := pairing.NewManager(hostID, relayURL, func(conn net.Conn, dev pairing.PairedDevice) {
		pairLn.Push(conn)
	})
	tsMgr := tailscale.NewManager(nil, nil)
	router.SetPairingManager(pairMgr)
	router.SetTailscaleManager(tsMgr)
	router.SetClipboardStore(clipboard.NewStore(0, 0))
	srv.SetNetworkStatusProviders(
		func() any { return pairMgr.Status() },
		func() any { return tsMgr.Status() },
	)
	srv.SetRouter(router)

	ln, err := transport.ListenUnix(sock, srv, hub)
	if err != nil {
		t.Fatal(err)
	}
	pListener := transport.NewListener(pairLn, "paired://local", true, srv, hub)
	go func() { _ = ln.Serve() }()
	go func() { _ = pListener.Serve() }()
	t.Cleanup(func() {
		pairMgr.Shutdown()
		tsMgr.Close()
		srv.Stop()
		_ = pairLn.Close()
		_ = ln.Close()
	})
	return sock, srv, pairMgr, tunCr
}

func TestM4TunnelForwardAndSSHAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sock, _, _, tunCr := startM4Server(t, "", nil)
	var agentMu sync.Mutex
	var agentSockets []string
	tunCr.OnSSHAgentSocket = func(blockID, sockPath string, active bool) {
		agentMu.Lock()
		if active {
			agentSockets = append(agentSockets, sockPath)
		}
		agentMu.Unlock()
	}

	c := dialControl(t, sock)
	var sess struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "fwd-test"}, &sess); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sess.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	dialOpts := client.DialOptions{Endpoint: "unix://" + sock}

	// Echo server for -L and -R payload checksum verification.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			cn, aerr := echoLn.Accept()
			if aerr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(cn)
		}
	}()

	payload := bytes.Repeat([]byte("portal-tunnel-checksum-"), 4096) // ~94 KiB
	wantSum := sha256.Sum256(payload)

	// 1. Test -L (local forward -> remote echo server).
	specL, err := forward.ParseSpec("0:" + echoLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	lh, err := forward.StartLocalForward(ctx, c, dialOpts, sess.SessionID, specL, "local-echo")
	if err != nil {
		t.Fatalf("StartLocalForward: %v", err)
	}
	defer lh.Close()

	lconn, err := net.Dial("tcp", lh.Addr)
	if err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() {
		_, werr := lconn.Write(payload)
		_ = lconn.(*net.TCPConn).CloseWrite()
		errCh <- werr
	}()
	gotL, err := io.ReadAll(lconn)
	lconn.Close()
	if err != nil || <-errCh != nil {
		t.Fatalf("-L roundtrip error: %v", err)
	}
	if sha256.Sum256(gotL) != wantSum {
		t.Fatalf("-L SHA-256 mismatch: got %d bytes, want %d bytes", len(gotL), len(payload))
	}

	// 2. Test -R (remote listen -> local echo server).
	specR, err := forward.ParseSpec("0:" + echoLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	rh, err := forward.StartRemoteForward(ctx, c, dialOpts, sess.SessionID, specR, false, "remote-echo")
	if err != nil {
		t.Fatalf("StartRemoteForward: %v", err)
	}
	defer rh.Close()

	rconn, err := net.Dial("tcp", rh.Address)
	if err != nil {
		t.Fatalf("dial -R bound address %q: %v", rh.Address, err)
	}
	go func() {
		_, werr := rconn.Write(payload)
		_ = rconn.(*net.TCPConn).CloseWrite()
		errCh <- werr
	}()
	gotR, err := io.ReadAll(rconn)
	rconn.Close()
	if err != nil || <-errCh != nil {
		t.Fatalf("-R roundtrip error: %v", err)
	}
	if sha256.Sum256(gotR) != wantSum {
		t.Fatalf("-R SHA-256 mismatch: got %d bytes, want %d bytes", len(gotR), len(payload))
	}

	// 3. Test ssh-agent forwarding socket creation and callback.
	// Use a short /tmp path to stay under macOS's 104-byte sun_path limit.
	tmpDir, err := os.MkdirTemp("/tmp", "pt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	fakeAgentSock := filepath.Join(tmpDir, "local-agent.sock")
	agentLn, err := net.Listen("unix", fakeAgentSock)
	if err != nil {
		t.Fatal(err)
	}
	defer agentLn.Close()
	go func() {
		cn, aerr := agentLn.Accept()
		if aerr != nil {
			return
		}
		defer cn.Close()
		_, _ = cn.Write([]byte("SSH-AGENT-OK"))
	}()

	remoteAgentSock := filepath.Join(tmpDir, "remote-agent.sock")
	specA, err := forward.ParseSpec(remoteAgentSock + ":" + fakeAgentSock)
	if err != nil {
		t.Fatal(err)
	}
	ah, err := forward.StartRemoteForward(ctx, c, dialOpts, sess.SessionID, specA, true, "ssh-agent")
	if err != nil {
		t.Fatalf("StartRemoteForward ssh-agent: %v", err)
	}
	defer ah.Close()

	aconn, err := net.Dial("unix", remoteAgentSock)
	if err != nil {
		t.Fatalf("dial remote ssh-agent socket: %v", err)
	}
	defer aconn.Close()
	reply, err := io.ReadAll(aconn)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "SSH-AGENT-OK" {
		t.Fatalf("ssh-agent reply = %q, want SSH-AGENT-OK", reply)
	}
	agentMu.Lock()
	gotAgentCount := len(agentSockets)
	agentMu.Unlock()
	if gotAgentCount != 1 {
		t.Fatalf("expected OnSSHAgentSocket callback once, got %d", gotAgentCount)
	}
}

func TestM4AudioBlocksPCMSubprotocolsAndStatusEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Verify platform probe returns a valid backend name without panicking.
	probe := audio.ProbePlatformAudio()
	if probe.Backend == "" {
		t.Fatalf("ProbePlatformAudio returned empty backend: %+v", probe)
	}

	sink := audio.NewLoopbackSink("Test Loopback Mic/Spkr")
	sock, _, _, _ := startM4Server(t, "", sink)
	c := dialControl(t, sock)

	var sess struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "audio-test"}, &sess); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sess.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}

	// Microphone block streaming rex.data.audio.pcm16k.
	var micBlock struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sess.SessionID,
		"flavor":     brand.FlavorAudioMic,
	}, &micBlock); err != nil {
		t.Fatal(err)
	}

	var st audio.Status
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sess.SessionID,
		"block_id":   micBlock.BlockID,
		"method":     "status",
		"args":       map[string]any{},
	}, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Ready || st.Backend != "pipe_source" || st.Flavor != "microphone" {
		t.Fatalf("unexpected mic status: %+v", st)
	}

	// Stream exact PCM bytes to microphone over rex.data.audio.pcm16k.
	wantPCM := bytes.Repeat([]byte{0x01, 0x02, 0x7f, 0x80}, 1024)
	streamAudio := func(blockID, sub string, send []byte) []byte {
		var resp struct {
			Ticket string `json:"ticket"`
		}
		if err := c.Call(ctx, "data.connect", map[string]any{
			"session_id":  sess.SessionID,
			"block_id":    blockID,
			"data_ref_id": "audio:main",
			"subprotocol": sub,
		}, &resp); err != nil {
			t.Fatalf("data.connect %s: %v", sub, err)
		}
		tok, err := protocol.ParseTicket(resp.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		ws, err := client.DialDataWithOptions(ctx, client.DialOptions{Endpoint: "unix://" + sock}, sub)
		if err != nil {
			t.Fatalf("DialData %s: %v", sub, err)
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok)); err != nil {
			t.Fatal(err)
		}
		_, welcome, err := ws.Read(ctx)
		if err != nil || len(welcome) == 0 || welcome[0] != protocol.DataWelcome {
			t.Fatalf("audio handshake failed: %x %v", welcome, err)
		}
		if len(send) > 0 {
			if err := ws.Write(ctx, websocket.MessageBinary, send); err != nil {
				t.Fatal(err)
			}
			_ = ws.Write(ctx, websocket.MessageBinary, []byte{})
		}
		var out bytes.Buffer
		for {
			_, data, err := ws.Read(ctx)
			if err != nil || len(data) == 0 {
				break
			}
			out.Write(data)
		}
		return out.Bytes()
	}

	_ = streamAudio(micBlock.BlockID, brand.SubprotocolAudioPCM16k, wantPCM)
	time.Sleep(50 * time.Millisecond)
	if !bytes.Equal(sink.Bytes(), wantPCM) {
		t.Fatalf("microphone PCM mismatch: got %d bytes, want %d bytes", len(sink.Bytes()), len(wantPCM))
	}
	if sink.LastSubprotocol() != brand.SubprotocolAudioPCM16k {
		t.Fatalf("last subprotocol = %q, want %q", sink.LastSubprotocol(), brand.SubprotocolAudioPCM16k)
	}

	// Speaker block streaming rex.data.audio.pcm48k.stereo back from LoopbackSink.
	var spkBlock struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sess.SessionID,
		"flavor":     brand.FlavorAudioSpkr,
	}, &spkBlock); err != nil {
		t.Fatal(err)
	}
	gotSpkr := streamAudio(spkBlock.BlockID, brand.SubprotocolAudioPCM48kStereo, nil)
	if !bytes.Equal(gotSpkr, wantPCM) {
		t.Fatalf("speaker PCM48k stereo mismatch: got %d bytes, want %d bytes", len(gotSpkr), len(wantPCM))
	}

	// Confirm status_changed event was delivered on the control channel.
	sawStatusChanged := false
	deadline := time.After(2 * time.Second)
	for !sawStatusChanged {
		select {
		case ev := <-c.Events():
			if strings.Contains(string(ev.Payload), "status_changed") {
				sawStatusChanged = true
			}
		case <-deadline:
			t.Fatal("expected status_changed event for audio block")
		}
	}
}

func TestM4PairingEndToEndSessionAndClipboard(t *testing.T) {
	relay := pairing.NewRelayServer()
	relayWS, err := relay.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	sock, _, _, _ := startM4Server(t, relayWS, nil)
	hostCtrl := dialControl(t, sock)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Host opens pairing window via server.pairing.open RPC.
	var openResp pairing.OpenResponse
	if err := hostCtrl.Call(ctx, "server.pairing.open", map[string]any{"name": "workstation"}, &openResp); err != nil {
		t.Fatalf("server.pairing.open: %v", err)
	}
	if !strings.HasPrefix(openResp.Link, "portal://pair?") {
		t.Fatalf("bad pair link: %q", openResp.Link)
	}

	clientID, err := pairing.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	codeReady := make(chan string, 1)
	linkCh := make(chan *pairing.PairLink, 1)
	errCh := make(chan error, 1)
	go func() {
		pl, perr := pairing.ClientPair(ctx, clientID, "remote-laptop", openResp.Link, func(code string) {
			codeReady <- code
		})
		linkCh <- pl
		errCh <- perr
	}()

	gotCode := <-codeReady
	var st struct {
		Pairing pairing.Status `json:"pairing"`
	}
	if err := hostCtrl.Call(ctx, "server.status", map[string]any{}, &st); err != nil {
		t.Fatal(err)
	}
	if st.Pairing.Request == nil || st.Pairing.Request.Code != gotCode {
		t.Fatalf("pairing request mismatch: %+v vs code %q", st.Pairing.Request, gotCode)
	}

	// Host confirms via server.pairing.confirm RPC.
	if err := hostCtrl.Call(ctx, "server.pairing.confirm", map[string]any{"device_id": st.Pairing.Request.DeviceID}, &map[string]any{}); err != nil {
		t.Fatalf("server.pairing.confirm: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("ClientPair failed: %v", err)
	}
	pl := <-linkCh

	// Remote client connects over the paired E2E-encrypted relay channel and runs full Portal RPCs.
	remoteClient, err := client.Dial(ctx, client.DialOptions{
		Endpoint: "http://paired.local",
		DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
			return pairing.ClientConnect(dctx, clientID, pl)
		},
		ClientHello: protocol.ClientHello{Kind: "cli", Platform: "linux", Name: "paired-cli", Version: brand.PortalVersion},
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("paired client.Dial: %v", err)
	}
	defer remoteClient.Close()

	var sess struct {
		SessionID string `json:"session_id"`
	}
	if err := remoteClient.Call(ctx, "session.create", map[string]any{"label": "paired-session"}, &sess); err != nil {
		t.Fatalf("paired session.new: %v", err)
	}
	if sess.SessionID == "" {
		t.Fatal("expected non-empty session_id over paired channel")
	}

	// Exercise clipboard.write / clipboard.read across the paired encrypted channel.
	if err := remoteClient.Call(ctx, "clipboard.write", map[string]any{"data": "hello-over-e2e-relay"}, &map[string]any{}); err != nil {
		t.Fatalf("clipboard.write: %v", err)
	}
	var clip struct {
		Data string `json:"data"`
		EOF  bool   `json:"eof"`
	}
	if err := hostCtrl.Call(ctx, "clipboard.read", map[string]any{"offset": 0, "max_bytes": 1024}, &clip); err != nil {
		t.Fatalf("clipboard.read: %v", err)
	}
	if clip.Data != "hello-over-e2e-relay" || !clip.EOF {
		t.Fatalf("clipboard mismatch: %+v", clip)
	}
}

func TestM3CLIPolishBlockNewAndLargeStreamingUpload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sock, _, _, _ := startM4Server(t, "", nil)
	c := dialControl(t, sock)

	var sess struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "m3-polish"}, &sess); err != nil {
		t.Fatal(err)
	}

	// Test `portal block new --session <sid> com.superlogical.fs` via real built binary.
	binPortal := filepath.Join("..", "..", "bin", "portal")
	if _, err := os.Stat(binPortal); err == nil {
		cmd := exec.CommandContext(ctx, binPortal, "-S", sock, "block", "new", "--session", sess.SessionID, brand.CreatorFS)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("portal block new failed: %v\n%s", err, string(out))
		}
		blockID := strings.TrimSpace(string(out))
		if !strings.HasPrefix(blockID, "block:") {
			t.Fatalf("unexpected block_id from `portal block new`: %q", blockID)
		}
	}

	// Verify bare creator name maps to default flavor and large 2 MiB streaming upload SHA-256 matches.
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sess.SessionID}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	var fsBlk struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sess.SessionID,
		"flavor":     brand.CreatorFS,
	}, &fsBlk); err != nil {
		t.Fatalf("session.new_block bare creator: %v", err)
	}

	tmpDir := t.TempDir()
	dst := filepath.Join(tmpDir, "upload-2mb.bin")
	big := bytes.Repeat([]byte(fmt.Sprintf("0123456789abcdef-%d-", 42)), 102400) // ~2 MiB
	wantSum := sha256.Sum256(big)

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	if err := tw.WriteHeader(&tar.Header{
		Name: "upload-2mb.bin",
		Mode: 0o644,
		Size: int64(len(big)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(big); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	ref := "upload:11111111-1111-1111-1111-111111111111"
	var upResp map[string]any
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sess.SessionID,
		"block_id":   fsBlk.BlockID,
		"method":     "upload_begin",
		"args": map[string]any{
			"ref":     ref,
			"path":    tmpDir,
			"roots":   1,
			"entries": 1,
			"size":    int64(len(big)),
		},
	}, &upResp); err != nil {
		t.Fatalf("upload_begin failed: %v", err)
	}

	ws, err := forward.OpenBytesDataStream(ctx, c, client.DialOptions{Endpoint: "unix://" + sock}, sess.SessionID, fsBlk.BlockID, ref)
	if err != nil {
		t.Fatalf("OpenBytesDataStream: %v", err)
	}
	tarBytes := tarBuf.Bytes()
	const chunk = 65536
	for off := 0; off < len(tarBytes); off += chunk {
		end := off + chunk
		if end > len(tarBytes) {
			end = len(tarBytes)
		}
		if err := ws.Write(ctx, websocket.MessageBinary, tarBytes[off:end]); err != nil {
			t.Fatal(err)
		}
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{}); err != nil {
		t.Fatal(err)
	}
	// Read server completion reply until EOF.
	for {
		_, data, rerr := ws.Read(ctx)
		if rerr != nil || len(data) == 0 {
			break
		}
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if sha256.Sum256(got) != wantSum {
		t.Fatalf("2 MiB streaming upload SHA-256 mismatch: got %d bytes, want %d bytes", len(got), len(big))
	}
}
