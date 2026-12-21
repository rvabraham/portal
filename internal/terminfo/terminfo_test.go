package terminfo

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminfoSourceAndCompile(t *testing.T) {
	src := Source()
	if !strings.Contains(src, "xterm-portal|portal|Portal,") {
		t.Fatal("missing xterm-portal header line")
	}
	body := CapabilityBody()
	if !bytes.Contains(body, []byte("Pst=")) {
		t.Fatal("missing Pst capability in xterm-portal capability body")
	}
	if _, err := exec.LookPath("tic"); err == nil {
		dir := t.TempDir()
		if err := Setup(dir); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		defer Remove(dir)
		if !entryExists(dir) {
			t.Fatalf("expected compiled xterm-portal entry in %s", filepath.Join(dir, "x"))
		}
	}
}

func TestSSHGuardInjectionSafe(t *testing.T) {
	out := SSHGuardContent([]string{"good.host", "bad\nProxyCommand evil"})
	if strings.Contains(out, "\nProxyCommand") {
		t.Fatalf("SSH guard allowed newline injection:\n%s", out)
	}
	if !strings.Contains(out, "!good.host") {
		t.Fatalf("SSH guard missing valid host:\n%s", out)
	}
}
