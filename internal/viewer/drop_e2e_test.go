package viewer_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/transport"
	"github.com/rvabraham/portal/internal/viewer"
)

func TestViewerDropStreamEndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "pvd-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s.sock")

	reg := server.NewRegistry()
	reg.Add(viewer.NewCreator())
	srv := server.New(server.Config{
		Endpoint:  "unix://" + sock,
		Addresses: []string{sock},
		Transport: "unix",
		Admission: "peer_credentials",
		StateDir:  filepath.Join(dir, "state"),
		MaxBlocks: 16,
	}, reg)
	hub := server.NewDataHub(srv)
	router := api.NewRouter(hub)
	srv.SetRouter(router)

	ln, err := transport.ListenUnix(sock, srv, hub)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	defer func() {
		srv.Stop()
		_ = ln.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cc, err := client.Dial(ctx, client.DialOptions{Endpoint: "unix://" + sock})
	if err != nil {
		t.Fatalf("client.Dial: %v", err)
	}
	defer cc.Close()

	var sessResp struct {
		SessionID string `json:"session_id"`
	}
	if err := cc.Call(ctx, "session.create", map[string]any{"label": "drop-test"}, &sessResp); err != nil {
		t.Fatalf("session.create: %v", err)
	}
	if err := cc.Call(ctx, "session.attach", map[string]any{"session_id": sessResp.SessionID}, nil); err != nil {
		t.Fatalf("session.attach: %v", err)
	}

	var blkResp struct {
		BlockID string `json:"block_id"`
	}
	if err := cc.Call(ctx, "session.new_block", map[string]any{
		"session_id": sessResp.SessionID,
		"flavor":     brand.FlavorViewerFile,
	}, &blkResp); err != nil {
		t.Fatalf("session.new_block: %v", err)
	}

	// Call viewer.drop without path or inline data to receive a drop:<uuid> stream ref.
	var dropResp struct {
		Send []viewer.DropSendSpec `json:"send"`
	}
	if err := cc.Call(ctx, brand.CreatorViewer+".drop", map[string]any{
		"session_id": sessResp.SessionID,
		"block_id":   blkResp.BlockID,
		"args": map[string]any{
			"items": []map[string]any{{"kind": "data", "name": "streamed.txt", "mime": "text/plain"}},
		},
	}, &dropResp); err != nil {
		t.Fatalf("viewer.drop: %v", err)
	}
	if len(dropResp.Send) != 1 || !strings.HasPrefix(dropResp.Send[0].Ref, "drop:") {
		t.Fatalf("expected drop ref send spec, got %+v", dropResp)
	}
	dropRef := dropResp.Send[0].Ref

	// Request a rex.data.bytes.v1 ticket for dropRef.
	var dcResp struct {
		Ticket string `json:"ticket"`
	}
	if err := cc.Call(ctx, "data.connect", map[string]any{
		"session_id":  sessResp.SessionID,
		"block_id":    blkResp.BlockID,
		"data_ref_id": dropRef,
		"subprotocol": brand.SubprotocolBytes,
	}, &dcResp); err != nil {
		t.Fatalf("data.connect: %v", err)
	}
	tok, err := protocol.ParseTicket(dcResp.Ticket)
	if err != nil {
		t.Fatalf("parse ticket: %v", err)
	}

	// Dial /data over Unix socket with rex.data.bytes.v1 subprotocol.
	hc := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dctx, "unix", sock)
			},
		},
	}
	dataWS, _, err := websocket.Dial(ctx, "ws://unix"+protocol.DataPath, &websocket.DialOptions{
		HTTPClient:   hc,
		Subprotocols: []string{brand.SubprotocolBytes},
	})
	if err != nil {
		t.Fatalf("dial data WS: %v", err)
	}
	defer dataWS.CloseNow()

	if err := dataWS.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok)); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	if _, _, err := dataWS.Read(ctx); err != nil { // WELCOME
		t.Fatalf("read welcome: %v", err)
	}
	// Stream multi-chunk payload + empty EOF marker.
	if err := dataWS.Write(ctx, websocket.MessageBinary, []byte("CROSS_HOST_STREAM_CHUNK_1\n")); err != nil {
		t.Fatal(err)
	}
	if err := dataWS.Write(ctx, websocket.MessageBinary, []byte("CROSS_HOST_STREAM_CHUNK_2\n")); err != nil {
		t.Fatal(err)
	}
	if err := dataWS.Write(ctx, websocket.MessageBinary, []byte{}); err != nil {
		t.Fatal(err)
	}
	// Expect empty EOF ack from server.
	_, ack, err := dataWS.Read(ctx)
	if err != nil || len(ack) != 0 {
		t.Fatalf("expected empty EOF ack, got len=%d err=%v", len(ack), err)
	}

	// Verify viewer displays the streamed content.
	var capResp struct {
		Content string `json:"content"`
	}
	if err := cc.Call(ctx, brand.CreatorViewer+".capture", map[string]any{
		"session_id": sessResp.SessionID,
		"block_id":   blkResp.BlockID,
		"args":       map[string]any{"format": "text", "trim": true},
	}, &capResp); err != nil {
		t.Fatalf("viewer.capture: %v", err)
	}
	if !strings.Contains(capResp.Content, "CROSS_HOST_STREAM_CHUNK_1") || !strings.Contains(capResp.Content, "CROSS_HOST_STREAM_CHUNK_2") {
		t.Fatalf("expected streamed payload in viewer screen:\n%s", capResp.Content)
	}

	// Pending ref must be cleaned up after completion.
	sess, _ := srv.SessionByID(sessResp.SessionID)
	if srv.BlockDataRef(sess, blkResp.BlockID, dropRef) {
		t.Fatalf("expected pending drop ref %q cleaned up after completion", dropRef)
	}
}
