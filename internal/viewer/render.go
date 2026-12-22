package viewer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "golang.org/x/image/webp"

	"github.com/rvabraham/portal/sdk/filetype"
)

func (b *block) loadCurrentLocked() {
	b.errBanner = ""
	b.content = nil
	b.lines = nil
	if len(b.items) == 0 || b.index < 0 || b.index >= len(b.items) {
		return
	}
	it := b.items[b.index]

	if len(it.Data) > 0 || it.Kind == "data" {
		mt := it.MIME
		if mt == "" {
			mt = filetype.DetectFromNameAndBytes(it.Name, it.Data)
		}
		sum := sha256.Sum256(it.Data)
		b.content = it.Data
		b.info = fileMeta{
			Name:    it.Name,
			Path:    "(in memory)",
			MIME:    mt,
			Size:    int64(len(it.Data)),
			ModTime: time.Now(),
			SHA256:  hex.EncodeToString(sum[:]),
			InMem:   true,
		}
		b.modeAuto = pickMode(it.Name, mt, it.Data, false)
		b.rebuildViewLocked()
		return
	}

	fi, err := os.Stat(it.Path)
	if err != nil {
		b.errBanner = fmt.Sprintf("cannot read %s: %v", it.Path, err)
		b.info = fileMeta{Name: it.Name, Path: it.Path, MIME: it.MIME}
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
		Name:    filepath.Base(it.Path),
		Path:    it.Path,
		MIME:    mt,
		Size:    fi.Size(),
		Mode:    fi.Mode(),
		ModTime: fi.ModTime(),
		IsDir:   fi.IsDir(),
	}
	if !fi.IsDir() {
		f, oerr := os.Open(it.Path)
		if oerr != nil {
			b.errBanner = fmt.Sprintf("cannot open %s: %v", it.Path, oerr)
			b.info = meta
			return
		}
		defer f.Close()
		data, rerr := io.ReadAll(io.LimitReader(f, maxReadFile))
		if rerr != nil {
			b.errBanner = fmt.Sprintf("cannot read %s: %v", it.Path, rerr)
			b.info = meta
			return
		}
		b.content = data
		sum := sha256.Sum256(data)
		meta.SHA256 = hex.EncodeToString(sum[:])
	}
	b.info = meta
	b.modeAuto = pickMode(meta.Name, meta.MIME, b.content, meta.IsDir)
	b.rebuildViewLocked()
}

func pickMode(name, mime string, data []byte, isDir bool) viewMode {
	if isDir || mime == filetype.DirectoryMIME {
		return modeFolder
	}
	lower := strings.ToLower(name)
	switch {
	case strings.HasPrefix(mime, "image/") && mime != "image/svg+xml":
		return modeImage
	case mime == "application/zip" || mime == "application/x-tar" || mime == "application/gzip" ||
		strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar") ||
		strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return modeArchive
	case mime == "application/json" || strings.HasSuffix(lower, ".json"):
		return modeJSON
	case mime == "text/csv" || strings.HasSuffix(lower, ".csv"):
		return modeCSV
	case mime == "text/tab-separated-values" || strings.HasSuffix(lower, ".tsv"):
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
		b.activeMode = modeInfo
		b.lines = renderInfo(b.info)
		return
	}
	if b.forceHex {
		b.activeMode = modeHex
		b.lines = renderHex(b.content)
		return
	}
	b.activeMode = b.modeAuto
	switch b.modeAuto {
	case modeFolder:
		b.lines = renderFolder(b.info.Path)
	case modeArchive:
		b.lines = renderArchive(b.info.Name, b.info.MIME, b.content)
	case modeJSON:
		b.lines = renderJSON(b.content, b.collapsed)
	case modeCSV:
		delim := ','
		if strings.HasSuffix(strings.ToLower(b.info.Name), ".tsv") || b.info.MIME == "text/tab-separated-values" {
			delim = '\t'
		}
		b.lines = renderCSV(b.content, delim)
	case modeImage:
		maxW := b.cols - 2
		maxH := (b.rows - 6) * 2
		if maxW < 8 {
			maxW = 8
		}
		if maxH < 4 {
			maxH = 4
		}
		b.lines = renderImage(b.info.MIME, b.content, maxW, maxH)
	case modeHex:
		b.lines = renderHex(b.content)
	default:
		b.lines = renderText(b.content)
	}
}

func renderInfo(m fileMeta) []string {
	lines := []string{
		"  File Information",
		"  ──────────────────────────────",
		fmt.Sprintf("  Name:        %s", m.Name),
		fmt.Sprintf("  Path:        %s", m.Path),
		fmt.Sprintf("  MIME:        %s", m.MIME),
		fmt.Sprintf("  Size:        %d bytes (%s)", m.Size, humanSize(m.Size)),
	}
	if !m.InMem {
		lines = append(lines, fmt.Sprintf("  Permissions: %s", m.Mode.String()))
	}
	if !m.ModTime.IsZero() {
		lines = append(lines, fmt.Sprintf("  Modified:    %s", m.ModTime.UTC().Format(time.RFC3339)))
	}
	if m.SHA256 != "" {
		lines = append(lines, fmt.Sprintf("  SHA-256:     %s", m.SHA256))
	}
	return lines
}

func renderText(data []byte) []string {
	if len(data) == 0 {
		return []string{"  (empty file)"}
	}
	raw := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	width := len(fmt.Sprintf("%d", len(raw)))
	out := make([]string, 0, len(raw))
	for i, ln := range raw {
		ln = strings.ReplaceAll(ln, "\t", "    ")
		out = append(out, fmt.Sprintf(" %*d │ %s", width, i+1, ln))
	}
	return out
}

func renderHex(data []byte) []string {
	if len(data) == 0 {
		return []string{"  (empty file)"}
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
		out = append(out, fmt.Sprintf(" %08x  %s |%s|", off, hx.String(), asc.String()))
	}
	if limit < len(data) {
		out = append(out, fmt.Sprintf(" ... (%d more bytes)", len(data)-limit))
	}
	return out
}

func renderJSON(data []byte, collapsed bool) []string {
	if collapsed {
		var obj map[string]json.RawMessage
		if json.Unmarshal(data, &obj) == nil {
			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := []string{" { (collapsed, press 'c' to expand)"}
			for _, k := range keys {
				v := strings.TrimSpace(string(obj[k]))
				if len(v) > 50 {
					v = v[:47] + "..."
				}
				out = append(out, fmt.Sprintf("   %q: %s", k, v))
			}
			out = append(out, " }")
			return out
		}
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		return renderText(data)
	}
	return renderText(buf.Bytes())
}

func renderCSV(data []byte, delim rune) []string {
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 {
		return renderText(data)
	}
	maxCols := 0
	for _, row := range rows {
		if len(row) > maxCols {
			maxCols = len(row)
		}
	}
	widths := make([]int, maxCols)
	for _, row := range rows {
		for c, cell := range row {
			w := len([]rune(cell))
			if w > widths[c] {
				widths[c] = w
			}
			if widths[c] > 32 {
				widths[c] = 32
			}
		}
	}
	formatRow := func(row []string) string {
		var parts []string
		for c := 0; c < maxCols; c++ {
			cell := ""
			if c < len(row) {
				cell = row[c]
			}
			parts = append(parts, padRight(truncate(cell, widths[c]), widths[c]))
		}
		return " " + strings.Join(parts, " │ ")
	}
	var out []string
	out = append(out, formatRow(rows[0]))
	var sep []string
	for _, w := range widths {
		sep = append(sep, strings.Repeat("─", w))
	}
	out = append(out, " "+strings.Join(sep, "─┼─"))
	for _, row := range rows[1:] {
		out = append(out, formatRow(row))
	}
	return out
}

func renderArchive(name, mime string, data []byte) []string {
	lower := strings.ToLower(name)
	if mime == "application/zip" || strings.HasSuffix(lower, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return []string{"  invalid zip archive: " + err.Error()}
		}
		out := []string{
			fmt.Sprintf("  ZIP Archive (%d entries)", len(zr.File)),
			"  MODE        SIZE      NAME",
			"  ──────────  ────────  ──────────────────────────────",
		}
		for _, f := range zr.File {
			out = append(out, fmt.Sprintf("  %-10s  %8s  %s", f.Mode().String(), humanSize(int64(f.UncompressedSize64)), f.Name))
		}
		return out
	}

	var reader io.Reader = bytes.NewReader(data)
	kind := "TAR"
	if mime == "application/gzip" || strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return []string{"  invalid gzip stream: " + err.Error()}
		}
		defer gz.Close()
		reader = gz
		kind = "TAR.GZ"
	}
	tr := tar.NewReader(reader)
	var rows []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(rows) == 0 {
				return []string{"  (not a tar archive; press 'h' for hex view)"}
			}
			break
		}
		rows = append(rows, fmt.Sprintf("  %-10s  %8s  %s", hdr.FileInfo().Mode().String(), humanSize(hdr.Size), hdr.Name))
	}
	out := []string{
		fmt.Sprintf("  %s Archive (%d entries)", kind, len(rows)),
		"  MODE        SIZE      NAME",
		"  ──────────  ────────  ──────────────────────────────",
	}
	return append(out, rows...)
}

func renderFolder(path string) []string {
	des, err := os.ReadDir(path)
	if err != nil {
		return []string{"  cannot read directory: " + err.Error()}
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
			name:  de.Name(),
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
		fmt.Sprintf("  Directory: %s (%d entries)", path, len(rows)),
		"  MODE        SIZE      MODIFIED    NAME",
		"  ──────────  ────────  ──────────  ──────────────────────────────",
	}
	for _, r := range rows {
		nm := r.name
		sz := humanSize(r.size)
		if r.isDir {
			nm += "/"
			sz = "-"
		}
		out = append(out, fmt.Sprintf("  %-10s  %8s  %s  %s", r.mode.String(), sz, r.mtime.Format("2006-01-02"), nm))
	}
	return out
}

func renderImage(mime string, data []byte, maxW, maxH int) []string {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return append([]string{fmt.Sprintf("  Image decode error (%s): %v", mime, err)}, renderHex(data)...)
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	out := []string{
		fmt.Sprintf("  Image: %dx%d  format=%s  mime=%s  size=%s", srcW, srcH, format, mime, humanSize(int64(len(data)))),
		"",
	}
	if srcW <= 0 || srcH <= 0 {
		return out
	}
	// Fit image into maxW x maxH pixels using truecolor half-block characters (▀).
	tw := maxW
	th := int(float64(srcH) * float64(tw) / float64(srcW))
	if th > maxH {
		th = maxH
		tw = int(float64(srcW) * float64(th) / float64(srcH))
	}
	if tw < 1 {
		tw = 1
	}
	if th < 2 {
		th = 2
	}
	if th%2 != 0 {
		th++
	}
	for y := 0; y < th; y += 2 {
		var line strings.Builder
		line.WriteString("  ")
		for x := 0; x < tw; x++ {
			sx := b.Min.X + (x*srcW)/tw
			syTop := b.Min.Y + (y*srcH)/th
			syBot := b.Min.Y + ((y+1)*srcH)/th
			if syBot >= b.Max.Y {
				syBot = b.Max.Y - 1
			}
			r1, g1, b1, _ := img.At(sx, syTop).RGBA()
			r2, g2, b2, _ := img.At(sx, syBot).RGBA()
			fmt.Fprintf(&line, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8)
		}
		line.WriteString("\x1b[0m")
		out = append(out, line.String())
	}
	return out
}
