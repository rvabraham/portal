package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPolicyFileRejectsSymlinkAndWorldWritable(t *testing.T) {
	dir := t.TempDir()

	// World-writable policy file must fail closed.
	ww := filepath.Join(dir, "ww.json")
	if err := os.WriteFile(ww, []byte(`{"enabled":true,"allow_network":true}`), 0o666); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(ww, 0o666) // override umask
	p, err := LoadPolicyFile(ww)
	if err == nil {
		t.Fatal("expected error for world-writable policy file")
	}
	if p.AllowNetwork {
		t.Fatal("expected fail-closed policy on world-writable file")
	}

	// Symlink policy file must fail closed.
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{"enabled":true,"allow_network":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p2, err := LoadPolicyFile(link)
	if err == nil {
		t.Fatal("expected error for symlink policy file")
	}
	if p2.AllowNetwork {
		t.Fatal("expected fail-closed policy on symlink file")
	}
}
