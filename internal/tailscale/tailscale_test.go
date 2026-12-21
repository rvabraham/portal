package tailscale

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestValidateHostname(t *testing.T) {
	valid := []string{"portal", "dev-box-1", "a", strings.Repeat("x", 63)}
	for _, h := range valid {
		if err := ValidateHostname(h); err != nil {
			t.Errorf("ValidateHostname(%q) unexpected error: %v", h, err)
		}
	}
	invalid := []string{"", "-bad", "bad-", "has space", "a.b", strings.Repeat("x", 64)}
	for _, h := range invalid {
		if err := ValidateHostname(h); err == nil {
			t.Errorf("ValidateHostname(%q) expected error", h)
		}
	}
}

func TestLoopbackLifecycleAndTailnetTCPProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var events []Status
	mgr := NewManager(nil, func(s Status) { events = append(events, s) })
	defer mgr.Close()

	if st := mgr.Status(); st.State != "disabled" {
		t.Fatalf("initial state = %q, want disabled", st.State)
	}
	st, err := mgr.Enable(ctx, EnableRequest{Hostname: "m4-node", AllowTailnetMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "needs_login" || st.AuthURL == "" {
		t.Fatalf("after Enable without auth_key: %+v", st)
	}
	st, err = mgr.Login(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "needs_login" || st.AuthURL == "" {
		t.Fatalf("after Login (interactive): %+v", st)
	}
	st, err = mgr.Enable(ctx, EnableRequest{Hostname: "m4-node", AuthKey: "tskey-test", AllowTailnetMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "running" || st.DNSName != "m4-node.loopback.ts.net" {
		t.Fatalf("after Enable with auth_key: %+v", st)
	}
	st, err = mgr.Rename(ctx, "renamed-node")
	if err != nil {
		t.Fatal(err)
	}
	if st.DNSName != "renamed-node.loopback.ts.net" {
		t.Fatalf("after Rename: %+v", st)
	}

	// Verify rex.tailnet.tcp.v1 handshake + bidirectional payload checksum.
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		conn, aerr := upstream.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()

	helperAddr, err := mgr.ListenAddr(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := mgr.DialTailnet(ctx, helperAddr, upstream.Addr().String(), "peer-a.ts.net")
	if err != nil {
		t.Fatalf("DialTailnet: %v", err)
	}
	defer conn.Close()

	payload := bytes.Repeat([]byte("tailnet-rex-tcp-v1-"), 4096)
	wantSum := sha256.Sum256(payload)
	errCh := make(chan error, 1)
	go func() {
		_, werr := conn.Write(payload)
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		errCh <- werr
	}()
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if werr := <-errCh; werr != nil {
		t.Fatal(werr)
	}
	if sha256.Sum256(got) != wantSum {
		t.Fatalf("checksum mismatch: got %d bytes, want %d bytes", len(got), len(payload))
	}

	// Verify invalid protocol header is rejected.
	rawConn, err := net.Dial("tcp", helperAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer rawConn.Close()
	_, _ = rawConn.Write([]byte(`{"protocol":"bad.proto.v0","target":"127.0.0.1:1"}` + "\n"))
	line, err := bufio.NewReader(rawConn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, `"ok":false`) {
		t.Fatalf("expected ok:false for bad protocol, got %q", line)
	}

	if _, err := mgr.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := mgr.Disable(ctx); err != nil || st.State != "disabled" {
		t.Fatalf("Disable: st=%+v err=%v", st, err)
	}
	if len(events) < 5 {
		t.Fatalf("expected >=5 status change callbacks, got %d", len(events))
	}
}

func TestHelperStdioRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	b := NewLoopbackBackend("stdio-host")
	go func() {
		_ = ServeHelper(ctx, c2sR, s2cW, b)
		_ = s2cW.Close()
	}()
	defer func() {
		_ = c2sW.Close()
		_ = b.Close()
	}()

	req := `{"id":1,"method":"enable","params":{"hostname":"rpc-host","auth_key":"tskey-test"}}` + "\n"
	go func() { _, _ = c2sW.Write([]byte(req)) }()
	line, err := bufio.NewReader(s2cR).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read helper reply: %v", err)
	}
	var resp HelperResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("decode helper reply: %v", err)
	}
	if resp.Error != "" {
		t.Fatalf("helper Enable error: %s", resp.Error)
	}
	var st Status
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "running" || st.DNSName != "rpc-host.loopback.ts.net" {
		t.Fatalf("unexpected helper status: %+v", st)
	}
}
