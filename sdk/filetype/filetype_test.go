package filetype

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchSpecificity(t *testing.T) {
	tests := []struct {
		pattern string
		mime    string
		wantSp  int
		wantOK  bool
	}{
		{"text/csv", "text/csv", 3, true},
		{"TEXT/CSV", "text/csv; charset=utf-8", 3, true},
		{"text/csv", "text/plain", 0, false},
		{"image/*", "image/png", 2, true},
		{"image/*", "text/plain", 0, false},
		{"*/*", "application/octet-stream", 1, true},
		{"*/*", "inode/directory", 1, true},
		{"badpattern", "text/plain", 0, false},
	}
	for _, tc := range tests {
		sp, ok := Match(tc.pattern, tc.mime)
		if sp != tc.wantSp || ok != tc.wantOK {
			t.Errorf("Match(%q, %q) = (%d, %v), want (%d, %v)", tc.pattern, tc.mime, sp, ok, tc.wantSp, tc.wantOK)
		}
	}
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()

	// Directory -> inode/directory
	if got, err := Detect(dir); err != nil || got != DirectoryMIME {
		t.Fatalf("Detect(dir) = %q, %v; want %q", got, err, DirectoryMIME)
	}

	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"report.csv", []byte("a,b\n1,2\n"), "text/csv"},
		{"data.json", []byte(`{"ok":true}`), "application/json"},
		{"noext-json", []byte(`  {"hello": "world"}`), "application/json"},
		{"notes.txt", []byte("hello world\n"), "text/plain"},
		{"mystery.bin", []byte{0x00, 0x01, 0x02, 0x03}, BinaryMIME},
		{"fake.txt", []byte{0x00, 0x01, 0x02, 0x03}, BinaryMIME},
		{"pic.dat", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}, "image/png"},
		{"anim.dat", []byte("GIF89a\x01\x00\x01\x00"), "image/gif"},
		{"arc.dat", []byte{'P', 'K', 0x03, 0x04, 0, 0}, "application/zip"},
		{"arc.tar.gz", []byte{0x1f, 0x8b, 0x08, 0x00}, "application/gzip"},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := Detect(p)
		if err != nil {
			t.Fatalf("Detect(%s): %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("Detect(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
