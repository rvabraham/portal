package viewer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const (
	maxArchiveEntries    = 10000
	maxArchiveDepth      = 5
	maxArchiveEntryBytes = 32 * 1024 * 1024  // 32 MiB max single entry
	maxArchiveTotalBytes = 128 * 1024 * 1024 // 128 MiB max cumulative extraction
	maxCompressionRatio  = 100               // 100:1 bomb guard for entries > 1 MiB
	ratioGuardMinSize    = 1 * 1024 * 1024   // 1 MiB
)

type archiveEntry struct {
	Name        string
	DisplayName string
	Mode        os.FileMode
	Size        int64
	CompSize    int64
	IsDir       bool
	ZIPIndex    int
	TarData     []byte
	TooLarge    bool
}

type archiveFrame struct {
	name       string
	mime       string
	isZip      bool
	zipData    []byte
	entries    []archiveEntry
	selected   int
	scroll     int
	listScroll int
	truncated  bool
	warning    string
}

func isArchiveNameOrMIME(name, mime string) bool {
	lower := strings.ToLower(name)
	return mime == "application/zip" ||
		mime == "application/x-tar" ||
		mime == "application/gzip" ||
		strings.HasSuffix(lower, ".zip") ||
		strings.HasSuffix(lower, ".tar") ||
		strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz")
}

func openArchive(name, mime string, data []byte, depth int) (*archiveFrame, error) {
	if depth >= maxArchiveDepth {
		return nil, fmt.Errorf("archive nesting depth limit (%d) exceeded", maxArchiveDepth)
	}
	lower := strings.ToLower(name)
	if mime == "application/zip" || strings.HasSuffix(lower, ".zip") {
		return openZipArchive(name, mime, data)
	}
	return openTarArchive(name, mime, data)
}

func openZipArchive(name, mime string, data []byte) (*archiveFrame, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	if len(zr.File) > maxArchiveEntries {
		return nil, fmt.Errorf("archive has too many entries (%d > %d)", len(zr.File), maxArchiveEntries)
	}
	var totalDeclared uint64
	entries := make([]archiveEntry, 0, len(zr.File))
	for i, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > maxArchiveTotalBytes {
			return nil, fmt.Errorf("archive entry %q exceeds size limit (%s > %s)",
				sanitizeSingleLine(f.Name), humanSize(int64(f.UncompressedSize64)), humanSize(maxArchiveTotalBytes))
		}
		if err := checkCompressionRatio(f.Name, f.CompressedSize64, f.UncompressedSize64); err != nil {
			return nil, err
		}
		totalDeclared += f.UncompressedSize64
		if totalDeclared > maxArchiveTotalBytes*4 {
			return nil, fmt.Errorf("archive total uncompressed size exceeds safety limit")
		}
		cleanName := sanitizeSingleLine(f.Name)
		entries = append(entries, archiveEntry{
			Name:        cleanName,
			DisplayName: shortArchiveDisplay(cleanName),
			Mode:        f.Mode(),
			Size:        int64(f.UncompressedSize64),
			CompSize:    int64(f.CompressedSize64),
			IsDir:       false,
			ZIPIndex:    i,
			TooLarge:    f.UncompressedSize64 > maxArchiveEntryBytes,
		})
	}
	return &archiveFrame{
		name:    sanitizeSingleLine(name),
		mime:    mime,
		isZip:   true,
		zipData: data,
		entries: entries,
	}, nil
}

func checkCompressionRatio(name string, compSize, uncompSize uint64) error {
	if uncompSize <= ratioGuardMinSize {
		return nil
	}
	if compSize == 0 || uncompSize/compSize > maxCompressionRatio {
		return fmt.Errorf("archive entry %q rejected: compression ratio exceeds %d:1 safety limit",
			sanitizeSingleLine(name), maxCompressionRatio)
	}
	return nil
}

func openTarArchive(name, mime string, data []byte) (*archiveFrame, error) {
	lower := strings.ToLower(name)
	var r io.Reader = bytes.NewReader(data)
	var gz *gzip.Reader
	if mime == "application/gzip" || strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
		var err error
		gz, err = gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("invalid gzip stream: %w", err)
		}
		defer gz.Close()
		r = io.LimitReader(gz, maxArchiveTotalBytes+1)
	} else {
		r = io.LimitReader(r, maxArchiveTotalBytes+1)
	}

	tr := tar.NewReader(r)
	var entries []archiveEntry
	var totalRead int64
	truncated := false
	warning := ""

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if len(entries) == 0 {
				return nil, fmt.Errorf("truncated or invalid archive: %w", err)
			}
			truncated = true
			warning = fmt.Sprintf("archive truncated: %s", sanitizeSingleLine(err.Error()))
			break
		}
		if len(entries) >= maxArchiveEntries {
			return nil, fmt.Errorf("archive has too many entries (> %d)", maxArchiveEntries)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		cleanName := sanitizeSingleLine(hdr.Name)
		ent := archiveEntry{
			Name:        cleanName,
			DisplayName: shortArchiveDisplay(cleanName),
			Mode:        hdr.FileInfo().Mode(),
			Size:        hdr.Size,
		}
		if hdr.Size > maxArchiveEntryBytes {
			ent.TooLarge = true
			entries = append(entries, ent)
			continue
		}
		if totalRead >= maxArchiveTotalBytes {
			ent.TooLarge = true
			entries = append(entries, ent)
			continue
		}
		rem := maxArchiveTotalBytes - totalRead
		limit := int64(maxArchiveEntryBytes)
		if rem < limit {
			limit = rem
		}
		buf, rerr := io.ReadAll(io.LimitReader(tr, limit+1))
		if int64(len(buf)) > maxArchiveEntryBytes {
			return nil, fmt.Errorf("archive entry %q exceeds %s safety limit", cleanName, humanSize(maxArchiveEntryBytes))
		}
		if int64(len(buf)) > rem {
			ent.TooLarge = true
			truncated = true
			warning = "archive total uncompressed size limit reached"
			entries = append(entries, ent)
			break
		}
		totalRead += int64(len(buf))
		ent.TarData = buf
		if rerr != nil {
			truncated = true
			warning = fmt.Sprintf("entry %s truncated: %s", cleanName, sanitizeSingleLine(rerr.Error()))
			entries = append(entries, ent)
			break
		}
		entries = append(entries, ent)
	}

	return &archiveFrame{
		name:      sanitizeSingleLine(name),
		mime:      mime,
		isZip:     false,
		entries:   entries,
		truncated: truncated,
		warning:   warning,
	}, nil
}

// readArchiveEntry safely extracts one entry's bytes without touching disk,
// enforcing per-entry size and compression ratio limits.
func readArchiveEntry(frame *archiveFrame, idx int) ([]byte, error) {
	if frame == nil || idx < 0 || idx >= len(frame.entries) {
		return nil, errors.New("archive entry index out of range")
	}
	ent := frame.entries[idx]
	if ent.TooLarge {
		return nil, fmt.Errorf("entry %q exceeds %s safety limit", ent.Name, humanSize(maxArchiveEntryBytes))
	}
	if !frame.isZip {
		return ent.TarData, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(frame.zipData), int64(len(frame.zipData)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	if ent.ZIPIndex < 0 || ent.ZIPIndex >= len(zr.File) {
		return nil, errors.New("zip entry index out of range")
	}
	f := zr.File[ent.ZIPIndex]
	if err := checkCompressionRatio(f.Name, f.CompressedSize64, f.UncompressedSize64); err != nil {
		return nil, err
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("cannot open zip entry %q: %w", ent.Name, err)
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, maxArchiveEntryBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read zip entry %q: %w", ent.Name, err)
	}
	if len(data) > maxArchiveEntryBytes {
		return nil, fmt.Errorf("entry %q decompressed past %s limit (zip bomb guard)", ent.Name, humanSize(maxArchiveEntryBytes))
	}
	if f.CompressedSize64 > 0 && len(data) > ratioGuardMinSize && uint64(len(data))/f.CompressedSize64 > maxCompressionRatio {
		return nil, fmt.Errorf("entry %q compression ratio exceeds %d:1 safety limit", ent.Name, maxCompressionRatio)
	}
	return data, nil
}

// shortArchiveDisplay formats nested archive paths concisely, preserving the
// trailing directory/filename like "...a/cities.csv" or "...ed/inner.zip".
func shortArchiveDisplay(name string) string {
	clean := path.Clean(strings.ReplaceAll(name, "\\", "/"))
	clean = strings.TrimPrefix(clean, "./")
	return clean
}
