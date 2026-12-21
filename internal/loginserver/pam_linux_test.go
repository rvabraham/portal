//go:build linux && cgo

package loginserver

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPAMAuthenticatorRejectsInvalidCredentials(t *testing.T) {
	if !PAMSupported() {
		t.Fatal("expected PAMSupported() == true on linux/cgo")
	}
	auth := NewPAMAuthenticator("login")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Empty username fails before PAM conversation.
	if _, err := auth.Authenticate(ctx, "", "irrelevant"); err == nil {
		t.Fatal("expected empty username to fail")
	}

	// Nonexistent user must safely fail without root and never panic.
	_, err := auth.Authenticate(ctx, "portal_nonexistent_user_m8_check", "wrong-password-123")
	if err == nil {
		t.Fatal("expected PAM authentication to reject nonexistent user")
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "pam_") {
		t.Fatalf("expected real libpam error prefix, got: %v", err)
	}

	// Wire through LoginServer as well.
	ls := New(auth, &AccountsFile{
		Rules: []AccountRule{{Caller: "*", Accounts: []string{"*"}}},
	}, &MemoryRecorder{})
	if _, err := ls.OpenSession(ctx, "test-caller", "portal_nonexistent_user_m8_check", "bad-pw"); err == nil {
		t.Fatal("expected LoginServer.OpenSession to reject invalid PAM credentials")
	}
}
