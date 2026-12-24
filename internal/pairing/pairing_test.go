package pairing

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPairingRelayE2EConfirmConnectAndRevoke(t *testing.T) {
	relay := NewRelayServer()
	relayWS, err := relay.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	relayHTTP := "http://" + relay.Addr()

	// Verify /health endpoint.
	resp, err := http.Get(relayHTTP + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relay /health status = %d", resp.StatusCode)
	}

	hostID, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}

	acceptedCh := make(chan net.Conn, 1)
	mgr := NewManager(hostID, relayWS, func(conn net.Conn, dev PairedDevice) {
		acceptedCh <- conn
	})
	defer mgr.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	openResp, err := mgr.Open(ctx, "host-a")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !strings.HasPrefix(openResp.Link, "portal://pair?") {
		t.Fatalf("unexpected pair link: %q", openResp.Link)
	}

	// Start client pairing and verify matching 6-digit SAS code.
	var mu sync.Mutex
	var clientCode string
	codeReady := make(chan struct{})
	pairDone := make(chan error, 1)
	var parsedLink *PairLink
	go func() {
		pl, perr := ClientPair(ctx, clientID, "laptop-1", openResp.Link, func(code string) {
			mu.Lock()
			clientCode = code
			mu.Unlock()
			close(codeReady)
		})
		parsedLink = pl
		pairDone <- perr
	}()

	select {
	case <-codeReady:
	case perr := <-pairDone:
		t.Fatalf("ClientPair failed before SAS code: %v", perr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for SAS code on client")
	}

	st := mgr.Status()
	if st.Request == nil {
		t.Fatalf("expected pending request on host, got %+v", st)
	}
	mu.Lock()
	gotClientCode := clientCode
	mu.Unlock()
	if len(gotClientCode) != 6 || st.Request.Code != gotClientCode {
		t.Fatalf("SAS mismatch: host=%q client=%q", st.Request.Code, gotClientCode)
	}

	if _, err := mgr.Confirm(st.Request.DeviceID); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if err := <-pairDone; err != nil {
		t.Fatalf("ClientPair: %v", err)
	}

	// Connect over E2E-encrypted forward-secret channel through the blind relay.
	cConn, err := ClientConnect(ctx, clientID, parsedLink)
	if err != nil {
		t.Fatalf("ClientConnect: %v", err)
	}
	defer cConn.Close()

	var sConn net.Conn
	select {
	case sConn = <-acceptedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for accepted host conn")
	}
	defer sConn.Close()

	msg := []byte("top-secret-portal-rpc-payload-0123456789")
	go func() { _, _ = cConn.Write(msg) }()
	buf := make([]byte, len(msg))
	if _, err := sConn.Read(buf); err != nil {
		t.Fatalf("server read encrypted payload: %v", err)
	}
	if !bytes.Equal(buf, msg) {
		t.Fatalf("decrypted payload mismatch: got %q, want %q", buf, msg)
	}

	// Revoke paired device and verify subsequent ClientConnect is refused.
	mgr.Remove(clientID.DeviceID())
	if _, err := ClientConnect(ctx, clientID, parsedLink); err == nil {
		t.Fatal("expected revoked device ClientConnect to fail")
	}

	// Also verify JSON status shape includes state.
	raw, _ := json.Marshal(mgr.Status())
	if !strings.Contains(string(raw), `"state"`) {
		t.Fatalf("unexpected status JSON: %s", raw)
	}
}
