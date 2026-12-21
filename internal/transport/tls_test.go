package transport_test

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/auth"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/transport"
)

func TestTLSNegotiatesX25519MLKEM768(t *testing.T) {
	cert, certPEM, err := transport.GenerateSelfSignedCert("127.0.0.1", "localhost")
	if err != nil {
		t.Fatalf("generate cert: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("append cert PEM failed")
	}
	srvTLS := transport.NewServerTLSConfig([]tls.Certificate{cert}, tls.NoClientCert, nil)

	reg := server.NewRegistry()
	srv := server.New(server.Config{
		Transport: "tls",
		Admission: "tls",
	}, reg)
	hub := server.NewDataHub(srv)

	ln, err := transport.ListenTLS("127.0.0.1:0", srvTLS, srv, hub)
	if err != nil {
		t.Fatalf("listen tls: %v", err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(func() {
		srv.Stop()
		_ = ln.Close()
	})

	cliTLS := transport.NewClientTLSConfig(roots, "127.0.0.1", false)
	conn, err := tls.Dial("tcp", ln.Addr(), cliTLS)
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	defer conn.Close()
	state := conn.ConnectionState()
	if state.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3 (0x%x), got 0x%x", tls.VersionTLS13, state.Version)
	}
	if state.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("expected negotiated CurveID X25519MLKEM768 (%v), got %v", tls.X25519MLKEM768, state.CurveID)
	}

	// Verify HTTPS endpoint serves /api/help cleanly over the PQC TLS listener.
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: cliTLS},
	}
	resp, err := client.Get(ln.Endpoint() + "/api/help")
	if err != nil {
		t.Fatalf("GET /api/help over TLS: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if resp.TLS == nil || resp.TLS.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("expected HTTPS response CurveID X25519MLKEM768, got %+v", resp.TLS)
	}

	// Verify fail-closed device policy blocks anonymous WS control on TLS listener.
	ln.SetPolicy(auth.NewEnforcer(auth.DefaultPolicy()))
	ctrlResp, err := client.Get(ln.Endpoint() + "/api/control")
	if err != nil {
		t.Fatalf("GET /api/control over TLS: %v", err)
	}
	defer ctrlResp.Body.Close()
	if ctrlResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden under fail-closed policy, got %d", ctrlResp.StatusCode)
	}
}
