package pairing

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRelayRejectsHostHijackWithOwnedToken(t *testing.T) {
	relay := NewRelayServer()
	url, err := relay.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ownerOpts := &websocket.DialOptions{
		HTTPHeader: http.Header{"X-Relay-Host-Token": []string{"owner-secret-token"}},
	}
	ownerWS, _, err := websocket.Dial(ctx, url+"/relay/host?server=test-host-1", ownerOpts)
	if err != nil {
		t.Fatalf("owner dial failed: %v", err)
	}
	defer ownerWS.Close(websocket.StatusNormalClosure, "")

	hijackOpts := &websocket.DialOptions{
		HTTPHeader: http.Header{"X-Relay-Host-Token": []string{"wrong-token"}},
	}
	ws, resp, err := websocket.Dial(ctx, url+"/relay/host?server=test-host-1", hijackOpts)
	if err == nil {
		_ = ws.Close(websocket.StatusNormalClosure, "")
		t.Fatal("expected relay to reject hijacking host slot with wrong token")
	}
	if resp == nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict, got resp=%v err=%v", resp, err)
	}
}
