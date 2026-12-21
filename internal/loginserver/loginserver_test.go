package loginserver

import (
	"context"
	"os"
	"syscall"
	"testing"
)

func TestLoginServerIsolationReloadAndRecorder(t *testing.T) {
	auth := &MockAuthenticator{
		Users: map[string]struct {
			Password string
			UID      int
			GID      int
			HomeDir  string
		}{
			"alice": {Password: "a-pw", UID: 1001, GID: 1001, HomeDir: "/home/alice"},
			"bob":   {Password: "b-pw", UID: 1002, GID: 1002, HomeDir: "/home/bob"},
		},
	}
	accounts := &AccountsFile{
		Rules: []AccountRule{
			{Caller: "cert-alice", Accounts: []string{"alice"}},
			{Caller: "cert-bob", Accounts: []string{"bob"}},
		},
	}
	rec := &MemoryRecorder{}
	ls := New(auth, accounts, rec)
	ctx := context.Background()

	// Cross-account access rejected.
	if _, err := ls.OpenSession(ctx, "cert-alice", "bob", "b-pw"); err == nil {
		t.Fatal("expected cross-account login to be rejected")
	}

	sAlice, err := ls.OpenSession(ctx, "cert-alice", "alice", "a-pw")
	if err != nil {
		t.Fatal(err)
	}
	sBob, err := ls.OpenSession(ctx, "cert-bob", "bob", "b-pw")
	if err != nil {
		t.Fatal(err)
	}

	// Isolation: Bob cannot access Alice's session.
	if _, err := ls.AccessSession(sAlice.ID, 1002); err == nil {
		t.Fatal("expected Bob to be denied access to Alice's session")
	}
	if _, err := ls.AccessSession(sAlice.ID, 1001); err != nil {
		t.Fatalf("expected Alice to access her session: %v", err)
	}

	// Reload revokes Bob's rule and logs him out.
	revoked := ls.ReloadAccounts(&AccountsFile{
		Rules: []AccountRule{{Caller: "cert-alice", Accounts: []string{"alice"}}},
	})
	if len(revoked) != 1 || revoked[0].ID != sBob.ID {
		t.Fatalf("unexpected revoked sessions: %+v", revoked)
	}
	if err := ls.CloseSession(sAlice.ID); err != nil {
		t.Fatal(err)
	}

	snap := rec.Snapshot()
	if len(snap) != 4 {
		t.Fatalf("expected 4 utmp/wtmp records (2 login, 2 logout), got %+v", snap)
	}
}

func TestSCMRightsFDHandoff(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()

	want := "portal-scm-rights-handoff"
	if err := SendFD(fds[0], int(pw.Fd()), []byte("fd-msg")); err != nil {
		pw.Close()
		t.Fatalf("SendFD: %v", err)
	}
	pw.Close()

	gotFD, payload, err := RecvFD(fds[1])
	if err != nil {
		t.Fatalf("RecvFD: %v", err)
	}
	if string(payload) != "fd-msg" {
		t.Fatalf("payload = %q, want fd-msg", payload)
	}
	recvFile := os.NewFile(uintptr(gotFD), "recv-pipe")
	defer recvFile.Close()
	if _, err := recvFile.WriteString(want); err != nil {
		t.Fatalf("write through received FD: %v", err)
	}
	_ = recvFile.Close()

	buf := make([]byte, len(want))
	if _, err := pr.Read(buf); err != nil {
		t.Fatalf("read from pipe: %v", err)
	}
	if string(buf) != want {
		t.Fatalf("got %q, want %q", buf, want)
	}
}
