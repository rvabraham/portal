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
	"unicode/utf8"
)

// Entry describes one directory entry displayed by the browser.
type Entry struct {
	Name       string
	Path       string
	IsDir      bool
	IsLink     bool
	LinkBroken bool
	Target     string
	Size       int64
	Mode       os.FileMode
	ModTime    time.Time
	Hidden     bool
}

// FileKind classifies an entry for icon and color styling.
type FileKind int

const (
	KindRegular FileKind = iota
	KindDir
	KindLink
	KindBrokenLink
	KindImage
	KindArchive
	KindDoc
	KindExec
)

// Classify returns the display FileKind of e.
func Classify(e Entry) FileKind {
	if e.IsLink {
		if e.LinkBroken {
			return KindBrokenLink
		}
		return KindLink
	}
	if e.IsDir {
		return KindDir
	}
	ext := strings.ToLower(filepath.Ext(e.Name))
	lower := strings.ToLower(e.Name)
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".tiff", ".tif", ".webp", ".svg", ".ico", ".heic", ".avif":
		return KindImage
	case ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar", ".zst":
		return KindArchive
	case ".docx", ".doc", ".pdf", ".odt", ".rtf", ".xlsx", ".xls", ".pptx", ".ppt", ".pages", ".numbers", ".key":
		return KindDoc
	}
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tar.bz2") || strings.HasSuffix(lower, ".tar.xz") {
		return KindArchive
	}
	if e.Mode&0o111 != 0 {
		return KindExec
	}
	return KindRegular
}

// ReadDir reads dir, filters hidden entries unless showHidden is true, and
// sorts directories ahead of files (case-insensitive alphabetical).
func ReadDir(dir string, showHidden bool) ([]Entry, error) {
	entries, _, err := ReadDirWithHiddenCount(dir, showHidden)
	return entries, err
}

// ReadDirWithHiddenCount reads dir like ReadDir and also returns the total
// count of hidden (dotfile) entries present in dir.
func ReadDirWithHiddenCount(dir string, showHidden bool) ([]Entry, int, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	entries := make([]Entry, 0, len(des))
	hiddenCount := 0
	for _, de := range des {
		name := de.Name()
		hidden := strings.HasPrefix(name, ".")
		if hidden {
			hiddenCount++
			if !showHidden {
				continue
			}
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
			if tf, err := os.Stat(full); err == nil {
				if tf.IsDir() {
					e.IsDir = true
				}
			} else {
				e.LinkBroken = true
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
	return entries, hiddenCount, nil
}

// HumanSize formats a byte count concisely matching Rex's browser (e.g. 453, 3.3k, 1.0M).
func HumanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fk", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d", n)
	}
}

// FormatModTime formats mtime like `ls -l` ("Dec 21 12:46" or "Dec 21  2024").
func FormatModTime(t time.Time) string {
	if t.IsZero() {
		return "            "
	}
	now := time.Now()
	if now.Sub(t) > 180*24*time.Hour || t.Sub(now) > 24*time.Hour {
		return t.Format("Jan _2  2006")
	}
	return t.Format("Jan _2 15:04")
}

// Symbol returns a compact single-width-safe Unicode glyph for e.
func Symbol(e Entry) string {
	switch Classify(e) {
	case KindLink, KindBrokenLink:
		return "@"
	case KindDir:
		return "▸"
	case KindImage:
		return "◈"
	case KindArchive:
		return "▤"
	case KindDoc:
		return "◫"
	case KindExec:
		return "*"
	default:
		return "▪"
	}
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

// sanitizeName neutralizes control bytes in filenames before writing to the VT surface.
func sanitizeName(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b < 0x20 || b == 0x7f {
				sb.WriteString("\uFFFD")
			} else {
				sb.WriteByte(b)
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && sz == 1) || (r >= 0x80 && r <= 0x9f) {
			sb.WriteString("\uFFFD")
			i += sz
			continue
		}
		sb.WriteRune(r)
		i += sz
	}
	return sb.String()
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
		l = sanitizeName(strings.TrimRight(l, "\r"))
		if maxCols > 0 && len([]rune(l)) > maxCols {
			l = string([]rune(l)[:maxCols-1]) + "…"
		}
		out = append(out, l)
	}
	return out
}
