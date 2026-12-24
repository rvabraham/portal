package transport

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
)

func TestRev67GuestKeyAndDialRoutes(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "srv.sock")
	srv := server.New(server.Config{StateDir: dir, Endpoint: "unix://" + sock}, server.NewRegistry())
	r := api.NewRouter(server.NewDataHub(srv))
	srv.SetRouter(r)
	l, err := ListenUnix(sock, srv, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _ = l.Serve() }()

	// Client speaking over Unix socket.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
		Timeout: 5 * time.Second,
	}

	// Empty name -> 400 bad_request.
	resp, err := client.Get("http://unix/api/pairing/guest?name=")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty name, got %d", resp.StatusCode)
	}

	// Too-long name (>128 bytes) -> 400 bad_request.
	resp, err = client.Get("http://unix/api/pairing/guest?name=" + strings.Repeat("x", 129))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for 129-byte name, got %d", resp.StatusCode)
	}

	// Valid name -> 200 {"device_id":"nodekey:..."}.
	resp, err = client.Get("http://unix/api/pairing/guest?name=peer-a")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	var keyOut struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(body, &keyOut); err != nil {
		t.Fatalf("unmarshal keyOut: %v (%s)", err, body)
	}
	if err := pairing.ValidateNodeKey(keyOut.DeviceID); err != nil {
		t.Fatalf("invalid device_id %q: %v", keyOut.DeviceID, err)
	}

	// Same name returns the same nodekey.
	resp, err = client.Get("http://unix/api/pairing/guest?name=peer-a")
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var keyOut2 struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(body2, &keyOut2)
	if keyOut2.DeviceID != keyOut.DeviceID {
		t.Fatalf("expected stable nodekey for same name: %s vs %s", keyOut.DeviceID, keyOut2.DeviceID)
	}

	// Dial without Rex-Pairing-Address -> 400.
	resp, err = client.Get("http://unix/api/pairing/guest/dial?name=peer-a")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 without address header, got %d", resp.StatusCode)
	}

	// Dial for unknown name -> 404.
	id, err := pairing.LoadOrCreateIdentity(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	addr := pairing.EncodePairingAddress("127.0.0.1:443", id)
	req, _ := http.NewRequest("GET", "http://unix/api/pairing/guest/dial?name=missing", nil)
	req.Header.Set(pairing.PairingAddressHeader, addr)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", pairing.GuestDialUpgradeProto)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown name, got %d", resp.StatusCode)
	}

	// Guest principal is rejected with 403 on /api/control, /api/help, /llms.txt, /llms.html.
	guestCtx := context.WithValue(context.Background(), ctxKeyPrincipal{}, protocol.Principal{
		Kind: "guest", Transport: "pairing", Display: "guest",
	})
	for _, tc := range []struct {
		path string
		fn   func(http.ResponseWriter, *http.Request)
	}{
		{"/api/control", l.handleControl},
		{"/api/help", l.handleHelp},
		{"/llms.txt", l.handleLLMSTxt},
		{"/llms.html", l.handleLLMSHTML},
	} {
		rec := httptest.NewRecorder()
		greq := httptest.NewRequest("GET", "http://unix"+tc.path, nil).WithContext(guestCtx)
		tc.fn(rec, greq)
		if rec.Code != http.StatusForbidden {
			t.Errorf("guest GET %s = %d, want 403", tc.path, rec.Code)
		}
	}
}
