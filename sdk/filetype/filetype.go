// Package filetype detects media types from file names and leading bytes and
// matches them against open-claim patterns (exact > type/* > */*).
package filetype

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const sniffBytes = 512

// DirectoryMIME is the media type reported for directories.
const DirectoryMIME = "inode/directory"

// BinaryMIME is the default media type for opaque binary data.
const BinaryMIME = "application/octet-stream"

// TextMIME is the default media type for plain UTF-8 text.
const TextMIME = "text/plain"

// Normalize lowercases a media type and strips any parameters (such as ;charset=utf-8).
func Normalize(mt string) string {
	mt = strings.TrimSpace(strings.ToLower(mt))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	return mt
}

// Match checks whether pattern claims mimeType.
// Returns (specificity, true) where:
//   - exact match ("text/csv") = 3
//   - subtype wildcard ("image/*") = 2
//   - catch-all ("*/*") = 1
//
// Malformed patterns return (0, false).
func Match(pattern, mimeType string) (int, bool) {
	p := Normalize(pattern)
	m := Normalize(mimeType)
	if p == "" || m == "" {
		return 0, false
	}
	ps := strings.Split(p, "/")
	ms := strings.Split(m, "/")
	if len(ps) != 2 || len(ms) != 2 || ps[0] == "" || ps[1] == "" || ms[0] == "" || ms[1] == "" {
		return 0, false
	}
	if p == "*/*" {
		return 1, true
	}
	if ps[1] == "*" {
		if ps[0] == ms[0] {
			return 2, true
		}
		return 0, false
	}
	if p == m {
		return 3, true
	}
	return 0, false
}

var extTable = map[string]string{
	".txt":      "text/plain",
	".log":      "text/plain",
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".csv":      "text/csv",
	".tsv":      "text/tab-separated-values",
	".json":     "application/json",
	".jsonl":    "application/x-ndjson",
	".ndjson":   "application/x-ndjson",
	".yaml":     "application/yaml",
	".yml":      "application/yaml",
	".toml":     "application/toml",
	".xml":      "application/xml",
	".html":     "text/html",
	".htm":      "text/html",
	".css":      "text/css",
	".js":       "text/javascript",
	".mjs":      "text/javascript",
	".cjs":      "text/javascript",
	".ts":       "text/typescript",
	".tsx":      "text/typescript",
	".jsx":      "text/javascript",
	".go":       "text/x-go",
	".py":       "text/x-python",
	".rs":       "text/x-rust",
	".c":        "text/x-c",
	".h":        "text/x-c",
	".cc":       "text/x-c++",
	".cpp":      "text/x-c++",
	".hpp":      "text/x-c++",
	".java":     "text/x-java",
	".swift":    "text/x-swift",
	".sh":       "application/x-sh",
	".bash":     "application/x-sh",
	".zsh":      "application/x-sh",
	".lua":      "text/x-lua",
	".sql":      "application/sql",
	".ini":      "text/plain",
	".cfg":      "text/plain",
	".conf":     "text/plain",
	".env":      "text/plain",
	".svg":      "image/svg+xml",
	".png":      "image/png",
	".jpg":      "image/jpeg",
	".jpeg":     "image/jpeg",
	".gif":      "image/gif",
	".webp":     "image/webp",
	".bmp":      "image/bmp",
	".ico":      "image/x-icon",
	".tiff":     "image/tiff",
	".tif":      "image/tiff",
	".zip":      "application/zip",
	".tar":      "application/x-tar",
	".gz":       "application/gzip",
	".tgz":      "application/gzip",
	".bz2":      "application/x-bzip2",
	".xz":       "application/x-xz",
	".zst":      "application/zstd",
	".pdf":      "application/pdf",
	".wasm":     "application/wasm",
	".mp3":      "audio/mpeg",
	".wav":      "audio/wav",
	".ogg":      "audio/ogg",
	".flac":     "audio/flac",
	".mp4":      "video/mp4",
	".webm":     "video/webm",
	".mov":      "video/quicktime",
}

// DetectFromName guesses a media type strictly from the file name without
// touching the filesystem (safe for cloud-only files).
func DetectFromName(name string) string {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return "application/gzip"
	}
	ext := strings.ToLower(filepath.Ext(lower))
	if ext != "" {
		if mt, ok := extTable[ext]; ok {
			return mt
		}
		if mt := Normalize(mime.TypeByExtension(ext)); mt != "" {
			return mt
		}
	}
	return ""
}

// DetectFromNameAndBytes determines the media type from a file name and its
// leading bytes without touching disk.
func DetectFromNameAndBytes(name string, head []byte) string {
	if len(head) > sniffBytes {
		head = head[:sniffBytes]
	}

	// Trust strong binary magic signatures first when present.
	if mt := sniffMagic(head); mt != "" {
		// Distinguish .zip-based container extensions if known.
		if mt == "application/zip" {
			if byName := DetectFromName(name); byName != "" && byName != BinaryMIME {
				return byName
			}
		}
		return mt
	}

	if byName := DetectFromName(name); byName != "" {
		// Avoid misclassifying binary files with a text extension.
		if strings.HasPrefix(byName, "text/") && containsNUL(head) {
			return BinaryMIME
		}
		return byName
	}

	if len(head) == 0 {
		return TextMIME
	}

	trimmed := bytes.TrimSpace(head)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && !containsNUL(head) && looksUTF8Text(head) {
		return "application/json"
	}

	detected := Normalize(http.DetectContentType(head))
	if detected == BinaryMIME || detected == "" {
		if !containsNUL(head) && looksUTF8Text(head) {
			return TextMIME
		}
		return BinaryMIME
	}
	return detected
}

// Detect stats path and reads up to 512 leading bytes to determine its MIME type.
// Directories return "inode/directory".
func Detect(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return DirectoryMIME, nil
	}
	name := filepath.Base(path)
	if fi.Size() == 0 {
		if mt := DetectFromName(name); mt != "" {
			return mt, nil
		}
		return TextMIME, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, sniffBytes)
	n, rerr := io.ReadFull(f, buf)
	if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
		return "", rerr
	}
	return DetectFromNameAndBytes(name, buf[:n]), nil
}

func sniffMagic(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	case len(b) >= 4 && string(b[:4]) == "%PDF":
		return "application/pdf"
	case len(b) >= 4 && b[0] == 'P' && b[1] == 'K' && (b[2] == 0x03 || b[2] == 0x05 || b[2] == 0x07):
		return "application/zip"
	case len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b:
		return "application/gzip"
	case len(b) >= 262 && string(b[257:262]) == "ustar":
		return "application/x-tar"
	case len(b) >= 4 && string(b[:4]) == "\x00asm":
		return "application/wasm"
	}
	return ""
}

func containsNUL(b []byte) bool {
	return bytes.IndexByte(b, 0) >= 0
}

func looksUTF8Text(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	// Allow a truncated multi-byte rune at the end of the sniff buffer.
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			break
		}
		if i == 3 {
			return false
		}
		b = b[:len(b)-1]
	}
	ctrl := 0
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != 0x1b {
			ctrl++
		}
	}
	return ctrl*10 <= len(b)
}
