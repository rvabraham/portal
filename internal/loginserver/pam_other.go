//go:build !linux || !cgo

package loginserver

import (
	"context"
	"errors"
)

// DefaultPAMService is the PAM service name used by Portal's login server.
const DefaultPAMService = "portal-login-server"

// PAMAuthenticator is unavailable on non-Linux or cgo-disabled builds.
type PAMAuthenticator struct {
	Service string
}

// NewPAMAuthenticator returns a placeholder authenticator that reports PAM as
// unsupported on this build target.
func NewPAMAuthenticator(service string) *PAMAuthenticator {
	if service == "" {
		service = DefaultPAMService
	}
	return &PAMAuthenticator{Service: service}
}

// PAMSupported reports whether native PAM authentication is compiled in.
func PAMSupported() bool { return false }

func (p *PAMAuthenticator) Authenticate(_ context.Context, _, _ string) (*AuthResult, error) {
	return nil, errors.New("PAM authentication is only supported on Linux with cgo")
}
