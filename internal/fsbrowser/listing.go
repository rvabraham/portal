// Package fsbrowser implements the server-side com.superlogical.fs.browser
// TUI rendered with charm.land/lipgloss/v2 into a libghostty-vt stream
// (rex.data.terminal.v1).
package fsbrowser

import (
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry describes one directory entry displayed by the browser.
type Entry struct {
	Name    string
	Path    string
	IsDir   bool
	IsLink  bool
	Target  string
	Size    int64
	Mode    os.FileMode
	ModTime time.Time
	Hidden  bool
}

// ReadDir reads dir, filters hidden entries unless showHidden is true, and
// sorts directories ahead of files (case-insensitive alphabetical).
func ReadDir(dir string, showHidden bool) ([]Entry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(des))
	for _, de := range des {
		name := de.Name()
		hidden := strings.HasPrefix(name, ".")
		if hidden && !showHidden {
			continue
		}
		full := filepath.Join(dir, name)
		fi, err := os.Lstat(full)
		if err != nil {
			continue
		}
		e := Entry{
			Name:    name,
			Path:    full,
			IsDir:   fi.IsDir(),
			Mode:    fi.Mode(),
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
			Hidden:  hidden,
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			e.IsLink = true
			if tgt, err := os.Readlink(full); err == nil {
				e.Target = tgt
			}
			if tf, err := os.Stat(full); err == nil && tf.IsDir() {
				e.IsDir = true
			}
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

// HumanSize formats a byte count concisely.
func HumanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// Symbol returns a compact ASCII/Unicode glyph for e.
func Symbol(e Entry) string {
	if e.IsLink {
		return "@"
	}
	if e.IsDir {
		return "▸"
	}
	if e.Mode&0o111 != 0 {
		return "*"
	}
	return "·"
}

// GuessMIME returns the bare media type without parameters, or "".
func GuessMIME(name string) string {
	ext := filepath.Ext(name)
	if ext == "" {
		return ""
	}
	mt := mime.TypeByExtension(ext)
	if mt == "" {
		return ""
	}
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = mt[:idx]
	}
	return strings.TrimSpace(mt)
}

// PreviewLines returns up to maxLines short preview lines for a regular text file.
func PreviewLines(path string, maxLines, maxCols int) []string {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	buf = buf[:n]
	// Treat files containing NUL bytes as binary.
	for _, b := range buf {
		if b == 0 {
			return []string{"(binary file)"}
		}
	}
	raw := strings.Split(string(buf), "\n")
	if len(raw) > maxLines {
		raw = raw[:maxLines]
	}
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimRight(l, "\r")
		if maxCols > 0 && len(l) > maxCols {
			l = l[:maxCols-1] + "…"
		}
		out = append(out, l)
	}
	return out
}
