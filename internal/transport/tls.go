package transport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"

	"github.com/rvabraham/portal/internal/server"
)

// PQCCurvePreferences orders TLS 1.3 key exchange groups with post-quantum
// hybrid X25519MLKEM768 preferred first.
func PQCCurvePreferences() []tls.CurveID {
	return []tls.CurveID{
		tls.X25519MLKEM768,
		tls.X25519,
		tls.CurveP256,
	}
}

// NewServerTLSConfig builds a TLS 1.3 server config preferring X25519MLKEM768.
func NewServerTLSConfig(certs []tls.Certificate, clientAuth tls.ClientAuthType, clientCAs *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		Certificates:     certs,
		CurvePreferences: PQCCurvePreferences(),
		ClientAuth:       clientAuth,
		ClientCAs:        clientCAs,
	}
}

// LoadServerTLSConfig loads a PEM certificate/key pair into a PQC TLS 1.3 config.
func LoadServerTLSConfig(certFile, keyFile string, clientAuth tls.ClientAuthType, clientCAs *x509.CertPool) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS key pair: %w", err)
	}
	return NewServerTLSConfig([]tls.Certificate{cert}, clientAuth, clientCAs), nil
}

// NewClientTLSConfig builds a TLS 1.3 client config preferring X25519MLKEM768.
func NewClientTLSConfig(rootCAs *x509.CertPool, serverName string, insecureSkipVerify bool) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		CurvePreferences:   PQCCurvePreferences(),
		RootCAs:            rootCAs,
		ServerName:         serverName,
		InsecureSkipVerify: insecureSkipVerify,
	}
}

// GenerateSelfSignedCert creates an ephemeral ECDSA P-256 self-signed TLS
// certificate and returns both the tls.Certificate and its PEM-encoded cert.
func GenerateSelfSignedCert(hosts ...string) (tls.Certificate, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "portal-local",
		},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if h != "" {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	if len(tmpl.IPAddresses) == 0 && len(tmpl.DNSNames) == 0 {
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback}
		tmpl.DNSNames = []string{"localhost"}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tlsCert, certPEM, nil
}

// ListenTLS binds a TLS 1.3 (X25519MLKEM768 preferred) network listener.
func ListenTLS(addr string, tlsCfg *tls.Config, srv *server.Server, hub *server.DataHub) (*Listener, error) {
	if tlsCfg == nil {
		return nil, fmt.Errorf("tls config required")
	}
	cfg := tlsCfg.Clone()
	if cfg.MinVersion < tls.VersionTLS13 {
		cfg.MinVersion = tls.VersionTLS13
	}
	if len(cfg.CurvePreferences) == 0 {
		cfg.CurvePreferences = PQCCurvePreferences()
	}
	ln, err := tls.Listen("tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	l := newListener(ln, "", "https://"+ln.Addr().String(), srv, hub)
	l.isNetwork = true
	return l, nil
}
