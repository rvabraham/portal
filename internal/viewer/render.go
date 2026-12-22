package viewer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/rvabraham/portal/sdk/filetype"
)

var (
	textLineNoStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
	hexOffStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#7aa2f7"))
	hexAscStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#9ece6a"))
	infoKeyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#7aa2f7")).Bold(true)
	infoDimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
	folderDirStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#6ea8fe")).Bold(true)
)

func (b *block) resetViewResourcesLocked() {
	if b.csvTable != nil {
		b.csvTable.Close()
		b.csvTable = nil
	}
	b.decodedImg = nil
	b.decodedImgFmt = ""
	b.imgErr = ""
	b.archiveStack = nil
}

func (b *block) loadCurrentLocked() {
	b.resetViewResourcesLocked()
	b.errBanner = ""
	b.content = nil
	b.lines = nil
	b.tabMode = tabAuto
	b.showInfo = false
	b.forceHex = false
	b.collapsed = false
	b.scroll = 0
	b.filterQuery = ""
	b.filterMode = false
	b.filterInput = ""

	if len(b.items) == 0 || b.index < 0 || b.index >= len(b.items) {
		return
	}
	it := b.items[b.index]

	// In-memory dropped or streamed item.
	if len(it.Data) > 0 || it.Kind == "data" {
		mt := it.MIME
		if mt == "" {
			mt = filetype.DetectFromNameAndBytes(it.Name, it.Data)
		}
		b.content = it.Data
		b.info = fileMeta{
			Name:    sanitizeSingleLine(it.Name),
			Path:    "(in memory)",
			MIME:    sanitizeSingleLine(mt),
			Size:    int64(len(it.Data)),
			ModTime: time.Now(),
			InMem:   true,
		}
		b.loadPayloadLocked(it.Name, mt, it.Data, false, "")
		return
	}

	fi, err := os.Stat(it.Path)
	if err != nil {
		b.errBanner = sanitizeSingleLine(fmt.Sprintf("cannot read %s: %v", it.Path, err))
		b.info = fileMeta{
			Name: sanitizeSingleLine(it.Name),
			Path: sanitizeSingleLine(it.Path),
			MIME: sanitizeSingleLine(it.MIME),
		}
		return
	}
	mt := it.MIME
	if mt == "" {
		if dmt, derr := filetype.Detect(it.Path); derr == nil {
			mt = dmt
		}
	}
	if fi.IsDir() {
		mt = filetype.DirectoryMIME
	}
	meta := fileMeta{
		Name:     sanitizeSingleLine(filepath.Base(it.Path)),
		Path:     sanitizeSingleLine(it.Path),
		RealPath: it.Path,
		MIME:     sanitizeSingleLine(mt),
		Size:     fi.Size(),
		Mode:     fi.Mode(),
		ModTime:  fi.ModTime(),
		IsDir:    fi.IsDir(),
	}
	b.info = meta

	if fi.IsDir() {
		b.modeAuto = modeFolder
		b.rebuildViewLocked()
		return
	}

	// Stream-index CSV/TSV files directly from disk without capping at 8 MiB.
	if isCSVNameOrMIME(meta.Name, mt) {
		delim := csvDelimiterFor(meta.Name, mt)
		tbl, cerr := openCSVFile(it.Path, delim)
		if cerr == nil && len(tbl.offsets) > 0 {
			b.csvTable = tbl
			b.modeAuto = modeCSV
			b.rebuildViewLocked()
			return
		}
		if tbl != nil {
			tbl.Close()
		}
	}

	f, oerr := os.Open(it.Path)
	if oerr != nil {
		b.errBanner = sanitizeSingleLine(fmt.Sprintf("cannot open %s: %v", it.Path, oerr))
		return
	}
	defer f.Close()

	// Allow archives up to maxArchiveTotalBytes so large valid zips open cleanly.
	limit := int64(maxReadFile)
	if isArchiveNameOrMIME(meta.Name, mt) {
		limit = maxArchiveTotalBytes
	}
	data, rerr := io.ReadAll(io.LimitReader(f, limit))
	if rerr != nil {
		b.errBanner = sanitizeSingleLine(fmt.Sprintf("cannot read %s: %v", it.Path, rerr))
		return
	}
	b.content = data
	b.loadPayloadLocked(meta.Name, mt, data, false, it.Path)
}

func (b *block) loadPayloadLocked(name, mime string, data []byte, isNested bool, realPath string) {
	b.errBanner = ""
	b.decodedImg = nil
	b.decodedImgFmt = ""
	b.imgErr = ""
	if b.csvTable != nil {
		b.csvTable.Close()
		b.csvTable = nil
	}

	if isArchiveNameOrMIME(name, mime) {
		frame, err := openArchive(name, mime, data, len(b.archiveStack))
		if err != nil {
			b.modeAuto = modeArchive
			b.errBanner = sanitizeSingleLine(err.Error())
			b.lines = nil
			return
		}
		b.archiveStack = append(b.archiveStack, frame)
		if len(frame.entries) == 0 {
			b.modeAuto = modeArchive
			b.lines = []string{"  (empty archive)"}
			return
		}
		frame.selected = 0
		b.loadArchiveEntryLocked(frame, 0)
		return
	}

	b.modeAuto = pickMode(name, mime, data, false)
	if b.modeAuto == modeCSV {
		delim := csvDelimiterFor(name, mime)
		if tbl, err := openCSVBytes(data, delim); err == nil && len(tbl.offsets) > 0 {
			b.csvTable = tbl
		}
	}
	if b.modeAuto == modeImage {
		img, format, err := decodeImageOriented(data)
		if err != nil {
			b.imgErr = sanitizeSingleLine(fmt.Sprintf("Image decode error (%s): %v", mime, err))
		} else {
			b.decodedImg = img
			b.decodedImgFmt = format
		}
	}
	if isNested {
		b.info.Name = sanitizeSingleLine(filepath.Base(name))
		b.info.MIME = sanitizeSingleLine(mime)
		b.info.Size = int64(len(data))
		b.info.Path = sanitizeSingleLine(b.breadcrumbPathLocked())
		b.info.SHA256 = ""
		b.info.InMem = true
		b.content = data
	}
	_ = realPath
	b.rebuildViewLocked()
}

func (b *block) loadArchiveEntryLocked(frame *archiveFrame, idx int) {
	if frame == nil || idx < 0 || idx >= len(frame.entries) {
		return
	}
	ent := frame.entries[idx]
	frame.selected = idx
	b.tabMode = tabAuto
	b.forceHex = false
	b.showInfo = false
	b.collapsed = false
	b.scroll = 0
	b.filterQuery = ""
	b.filterMode = false
	b.errBanner = ""
	b.decodedImg = nil
	b.decodedImgFmt = ""
	b.imgErr = ""
	if b.csvTable != nil {
		b.csvTable.Close()
		b.csvTable = nil
	}

	data, err := readArchiveEntry(frame, idx)
	if err != nil {
		b.content = nil
		b.modeAuto = modeArchive
		b.errBanner = sanitizeSingleLine(err.Error())
		b.info.Name = sanitizeSingleLine(filepath.Base(ent.Name))
		b.info.Size = ent.Size
		b.info.Mode = ent.Mode
		b.info.MIME = filetype.DetectFromName(ent.Name)
		b.info.Path = sanitizeSingleLine(b.breadcrumbPathLocked())
		b.info.SHA256 = ""
		b.info.InMem = true
		b.lines = nil
		return
	}

	mt := filetype.DetectFromNameAndBytes(ent.Name, data)
	b.content = data
	b.info = fileMeta{
		Name:   sanitizeSingleLine(filepath.Base(ent.Name)),
		Path:   sanitizeSingleLine(b.breadcrumbPathLocked()),
		MIME:   sanitizeSingleLine(mt),
		Size:   int64(len(data)),
		Mode:   ent.Mode,
		SHA256: "",
		InMem:  true,
	}

	// Don't auto-drill into nested archives when merely browsing siblings;
	// pressing Enter drills in! Show a clean archive listing preview instead.
	if isArchiveNameOrMIME(ent.Name, mt) {
		b.modeAuto = modeArchive
		b.lines = renderArchiveSummary(ent.Name, mt, data)
		return
	}

	b.modeAuto = pickMode(ent.Name, mt, data, false)
	if b.modeAuto == modeCSV {
		delim := csvDelimiterFor(ent.Name, mt)
		if tbl, cerr := openCSVBytes(data, delim); cerr == nil && len(tbl.offsets) > 0 {
			b.csvTable = tbl
		}
	}
	if b.modeAuto == modeImage {
		img, format, ierr := decodeImageOriented(data)
		if ierr != nil {
			b.imgErr = sanitizeSingleLine(fmt.Sprintf("Image decode error (%s): %v", mt, ierr))
		} else {
			b.decodedImg = img
			b.decodedImgFmt = format
		}
	}
	b.rebuildViewLocked()
}

func (b *block) ensureContentLoadedLocked() {
	if len(b.content) > 0 || b.info.InMem || b.info.IsDir || b.info.RealPath == "" {
		return
	}
	f, err := os.Open(b.info.RealPath)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReadFile))
	if err == nil {
		b.content = data
	}
}

func (b *block) ensureSHA256Locked() {
	if b.info.SHA256 != "" || b.info.IsDir {
		return
	}
	if len(b.content) > 0 {
		sum := sha256.Sum256(b.content)
		b.info.SHA256 = hex.EncodeToString(sum[:])
		return
	}
	if !b.info.InMem && b.info.RealPath != "" {
		f, err := os.Open(b.info.RealPath)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, io.LimitReader(f, 128*1024*1024)); err == nil {
			b.info.SHA256 = hex.EncodeToString(h.Sum(nil))
		}
	}
}

func isCSVNameOrMIME(name, mime string) bool {
	lower := strings.ToLower(name)
	return mime == "text/csv" || mime == "text/tab-separated-values" ||
		strings.HasSuffix(lower, ".csv") || strings.HasSuffix(lower, ".tsv")
}

func csvDelimiterFor(name, mime string) rune {
	if strings.HasSuffix(strings.ToLower(name), ".tsv") || mime == "text/tab-separated-values" {
		return '\t'
	}
	return ','
}

func pickMode(name, mime string, data []byte, isDir bool) viewMode {
	if isDir || mime == filetype.DirectoryMIME {
		return modeFolder
	}
	lower := strings.ToLower(name)
	switch {
	case strings.HasPrefix(mime, "image/") && mime != "image/svg+xml":
		return modeImage
	case strings.HasSuffix(lower, ".bmp") || strings.HasSuffix(lower, ".tif") || strings.HasSuffix(lower, ".tiff"):
		return modeImage
	case isArchiveNameOrMIME(name, mime):
		return modeArchive
	case mime == "application/json" || strings.HasSuffix(lower, ".json"):
		return modeJSON
	case isCSVNameOrMIME(name, mime):
		return modeCSV
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(trimPartialUTF8(data)) {
		return modeHex
	}
	return modeText
}

func trimPartialUTF8(b []byte) []byte {
	if len(b) > 4096 {
		b = b[:4096]
	}
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

func (b *block) rebuildViewLocked() {
	if b.showInfo {
		b.ensureSHA256Locked()
		b.activeMode = modeInfo
		b.lines = renderInfo(b.info)
		return
	}
	if b.forceHex || b.tabMode == tabHex {
		b.ensureContentLoadedLocked()
		b.activeMode = modeHex
		b.lines = renderHex(b.content)
		return
	}
	if b.tabMode == tabText {
		b.ensureContentLoadedLocked()
		b.activeMode = modeText
		b.lines = renderText(b.content)
		return
	}
	b.activeMode = b.modeAuto
	switch b.modeAuto {
	case modeFolder:
		p := b.info.RealPath
		if p == "" {
			p = b.info.Path
		}
		b.lines = renderFolder(p)
	case modeArchive:
		// If we're showing an archive entry summary (nested archive not drilled into yet),
		// keep b.lines unless empty.
		if len(b.lines) == 0 && b.errBanner == "" {
			b.lines = renderArchiveSummary(b.info.Name, b.info.MIME, b.content)
		}
	case modeJSON:
		b.lines = renderJSON(b.content, b.collapsed)
	case modeCSV:
		// CSV uses streaming viewport rendering in renderLocked().
		if b.csvTable == nil {
			b.lines = renderText(b.content)
		} else {
			b.lines = nil
		}
	case modeImage:
		if b.imgErr != "" {
			b.lines = append([]string{" " + b.imgErr}, renderHex(b.content)...)
		} else {
			b.lines = nil
		}
	case modeHex:
		b.lines = renderHex(b.content)
	default:
		b.lines = renderText(b.content)
	}
}

func renderInfo(m fileMeta) []string {
	lines := []string{
		" " + infoKeyStyle.Render("File Information"),
		" " + infoDimStyle.Render("──────────────────────────────"),
		fmt.Sprintf(" %s %s", infoKeyStyle.Render("Name:       "), sanitizeSingleLine(m.Name)),
		fmt.Sprintf(" %s %s", infoKeyStyle.Render("Path:       "), sanitizeSingleLine(m.Path)),
		fmt.Sprintf(" %s %s", infoKeyStyle.Render("MIME:       "), sanitizeSingleLine(m.MIME)),
		fmt.Sprintf(" %s %d bytes (%s)", infoKeyStyle.Render("Size:       "), m.Size, humanSize(m.Size)),
	}
	if !m.InMem {
		lines = append(lines, fmt.Sprintf(" %s %s", infoKeyStyle.Render("Permissions:"), sanitizeSingleLine(m.Mode.String())))
	}
	if !m.ModTime.IsZero() {
		lines = append(lines, fmt.Sprintf(" %s %s", infoKeyStyle.Render("Modified:   "), m.ModTime.UTC().Format(time.RFC3339)))
	}
	if m.SHA256 != "" {
		lines = append(lines, fmt.Sprintf(" %s %s", infoKeyStyle.Render("SHA-256:    "), sanitizeSingleLine(m.SHA256)))
	}
	return lines
}

func renderText(data []byte) []string {
	if len(data) == 0 {
		return []string{" " + infoDimStyle.Render("(empty file)")}
	}
	sanitized := sanitizeMultiline(data)
	// Strip a single trailing newline so line count matches editors/wc -l.
	sanitized = strings.TrimSuffix(sanitized, "\n")
	raw := strings.Split(sanitized, "\n")
	width := len(fmt.Sprintf("%d", len(raw)))
	out := make([]string, 0, len(raw))
	for i, ln := range raw {
		num := textLineNoStyle.Render(fmt.Sprintf(" %*d", width, i+1))
		out = append(out, num+" "+ln)
	}
	return out
}

func renderHex(data []byte) []string {
	if len(data) == 0 {
		return []string{" " + infoDimStyle.Render("(empty file)")}
	}
	const perLine = 16
	limit := len(data)
	if limit > 64*1024 {
		limit = 64 * 1024
	}
	out := make([]string, 0, (limit+perLine-1)/perLine+1)
	for off := 0; off < limit; off += perLine {
		end := off + perLine
		if end > limit {
			end = limit
		}
		var hx strings.Builder
		var asc strings.Builder
		for i := 0; i < perLine; i++ {
			if i == 8 {
				hx.WriteByte(' ')
			}
			if off+i < end {
				c := data[off+i]
				fmt.Fprintf(&hx, "%02x ", c)
				if c >= 0x20 && c <= 0x7e {
					asc.WriteByte(c)
				} else {
					asc.WriteByte('.')
				}
			} else {
				hx.WriteString("   ")
			}
		}
		out = append(out, fmt.Sprintf(" %s  %s |%s|",
			hexOffStyle.Render(fmt.Sprintf("%08x", off)),
			hx.String(),
			hexAscStyle.Render(asc.String())))
	}
	if limit < len(data) {
		out = append(out, " "+infoDimStyle.Render(fmt.Sprintf("... (%d more bytes)", len(data)-limit)))
	}
	return out
}

func renderArchiveSummary(name, mime string, data []byte) []string {
	frame, err := openArchive(name, mime, data, 0)
	if err != nil {
		return []string{" " + sanitizeSingleLine(err.Error())}
	}
	out := []string{
		fmt.Sprintf(" %s (%d entries — press Enter to open)", sanitizeSingleLine(name), len(frame.entries)),
		" " + infoDimStyle.Render("MODE        SIZE      NAME"),
		" " + infoDimStyle.Render("──────────  ────────  ──────────────────────────────"),
	}
	limit := len(frame.entries)
	if limit > 200 {
		limit = 200
	}
	for i := 0; i < limit; i++ {
		e := frame.entries[i]
		out = append(out, fmt.Sprintf(" %-10s  %8s  %s", e.Mode.String(), humanSize(e.Size), e.Name))
	}
	if limit < len(frame.entries) {
		out = append(out, " "+infoDimStyle.Render(fmt.Sprintf("... (%d more entries)", len(frame.entries)-limit)))
	}
	if frame.truncated && frame.warning != "" {
		out = append(out, " "+frame.warning)
	}
	return out
}

func renderFolder(path string) []string {
	des, err := os.ReadDir(path)
	if err != nil {
		return []string{" cannot read directory: " + sanitizeSingleLine(err.Error())}
	}
	type row struct {
		isDir bool
		name  string
		size  int64
		mode  os.FileMode
		mtime time.Time
	}
	rows := make([]row, 0, len(des))
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		rows = append(rows, row{
			isDir: fi.IsDir(),
			name:  sanitizeSingleLine(de.Name()),
			size:  fi.Size(),
			mode:  fi.Mode(),
			mtime: fi.ModTime(),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].isDir != rows[j].isDir {
			return rows[i].isDir
		}
		return strings.ToLower(rows[i].name) < strings.ToLower(rows[j].name)
	})
	out := []string{
		fmt.Sprintf(" Directory: %s (%d entries)", sanitizeSingleLine(path), len(rows)),
		" " + infoDimStyle.Render("MODE        SIZE      MODIFIED      NAME"),
		" " + infoDimStyle.Render("──────────  ────────  ────────────  ──────────────────────"),
	}
	for _, r := range rows {
		nm := r.name
		sz := humanSize(r.size)
		if r.isDir {
			nm = folderDirStyle.Render(nm + "/")
			sz = "-"
		}
		out = append(out, fmt.Sprintf(" %-10s  %8s  %s  %s", r.mode.String(), sz, r.mtime.Format("Jan _2 15:04"), nm))
	}
	return out
}
