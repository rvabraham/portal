package viewer

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
)

var (
	csvHeaderStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	csvSepStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
	csvRowNoStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
)

// csvTable maintains a lightweight byte-offset record index so large CSV/TSV
// files (150k+ rows, 10+ MiB) open rapidly and render only the visible viewport.
type csvTable struct {
	delim      rune
	file       *os.File // non-nil when backed by a file on disk
	data       []byte   // non-nil when backed by in-memory bytes
	fileSize   int64
	offsets    []int64 // byte offset of each record start (including header at index 0)
	header     []string
	baseWidths []int
	numCols    int
}

func openCSVFile(path string, delim rune) (*csvTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	offsets, err := indexCSVRecords(f, delim)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	t := &csvTable{
		delim:    delim,
		file:     f,
		fileSize: fi.Size(),
		offsets:  offsets,
	}
	t.initHeaderAndSample()
	return t, nil
}

func openCSVBytes(data []byte, delim rune) (*csvTable, error) {
	offsets, err := indexCSVRecords(bytes.NewReader(data), delim)
	if err != nil {
		return nil, err
	}
	t := &csvTable{
		delim:    delim,
		data:     data,
		fileSize: int64(len(data)),
		offsets:  offsets,
	}
	t.initHeaderAndSample()
	return t, nil
}

func (t *csvTable) Close() {
	if t != nil && t.file != nil {
		_ = t.file.Close()
		t.file = nil
	}
}

func (t *csvTable) rowCount() int {
	if len(t.offsets) <= 1 {
		return 0
	}
	return len(t.offsets) - 1
}

// indexCSVRecords scans r once to find the byte offset of each CSV record while
// respecting RFC 4180 double-quoted fields and embedded newlines.
func indexCSVRecords(r io.Reader, delim rune) ([]int64, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var offsets []int64
	var pos int64
	inQuotes := false
	atRecordStart := true
	hasContent := false

	for {
		b, err := br.ReadByte()
		if err == io.EOF {
			break
		}
		if err != nil {
			return offsets, err
		}
		if atRecordStart {
			if b == '\n' || b == '\r' {
				pos++
				continue
			}
			offsets = append(offsets, pos)
			atRecordStart = false
			hasContent = true
		}
		if b == '"' {
			inQuotes = !inQuotes
		} else if !inQuotes && b == '\n' {
			atRecordStart = true
			hasContent = false
		}
		pos++
	}
	_ = hasContent
	return offsets, nil
}

func (t *csvTable) readRecord(idx int) []string {
	if idx < 0 || idx >= len(t.offsets) {
		return nil
	}
	start := t.offsets[idx]
	var end int64
	if idx+1 < len(t.offsets) {
		end = t.offsets[idx+1]
	} else {
		end = t.fileSize
	}
	length := end - start
	if length <= 0 {
		return nil
	}
	// Cap a single absurdly huge row at 1 MiB to protect memory.
	if length > 1<<20 {
		length = 1 << 20
	}
	var raw []byte
	if t.file != nil {
		raw = make([]byte, length)
		n, _ := t.file.ReadAt(raw, start)
		raw = raw[:n]
	} else {
		e := start + length
		if e > int64(len(t.data)) {
			e = int64(len(t.data))
		}
		raw = t.data[start:e]
	}
	raw = bytes.TrimRight(raw, "\r\n")
	if len(raw) == 0 {
		return nil
	}
	cr := csv.NewReader(bytes.NewReader(raw))
	cr.Comma = t.delim
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	rec, err := cr.Read()
	if err != nil {
		return []string{sanitizeSingleLine(string(raw))}
	}
	for i := range rec {
		rec[i] = sanitizeSingleLine(rec[i])
	}
	return rec
}

func (t *csvTable) initHeaderAndSample() {
	if len(t.offsets) == 0 {
		return
	}
	t.header = t.readRecord(0)
	t.numCols = len(t.header)
	sampleLimit := len(t.offsets)
	if sampleLimit > 65 {
		sampleLimit = 65
	}
	sampleRows := make([][]string, 0, sampleLimit-1)
	for i := 1; i < sampleLimit; i++ {
		rec := t.readRecord(i)
		if len(rec) > t.numCols {
			t.numCols = len(rec)
		}
		sampleRows = append(sampleRows, rec)
	}
	t.baseWidths = make([]int, t.numCols)
	for c, cell := range t.header {
		w := len([]rune(cell))
		if w > 32 {
			w = 32
		}
		t.baseWidths[c] = w
	}
	for _, row := range sampleRows {
		for c, cell := range row {
			w := len([]rune(cell))
			if w > t.baseWidths[c] {
				t.baseWidths[c] = w
			}
			if t.baseWidths[c] > 32 {
				t.baseWidths[c] = 32
			}
		}
	}
}

// viewportLines returns the rendered sticky header + separator + visible data
// rows with dimmed 1-based row numbers.
func (t *csvTable) viewportLines(scroll, bodyRows int, filterQuery string) (lines []string, firstVis, lastVis, total int, clampedScroll int) {
	if t == nil || len(t.offsets) == 0 {
		return []string{"  (empty table)"}, 0, 0, 0, 0
	}
	// Reserve 2 rows for the sticky header and horizontal divider.
	dataBodyRows := bodyRows - 2
	if dataBodyRows < 1 {
		dataBodyRows = 1
	}

	var rowIndices []int
	var filtered bool
	if filterQuery != "" {
		filtered = true
		q := strings.ToLower(filterQuery)
		// Cap full-scan filtering work cleanly while still scanning 150k+ rows quickly.
		for i := 1; i < len(t.offsets); i++ {
			rec := t.readRecord(i)
			for _, cell := range rec {
				if strings.Contains(strings.ToLower(cell), q) {
					rowIndices = append(rowIndices, i)
					break
				}
			}
		}
		total = len(rowIndices)
	} else {
		total = t.rowCount()
	}

	maxScroll := total - dataBodyRows
	if maxScroll < 0 {
		maxScroll = 0
	}
	clampedScroll = scroll
	if clampedScroll < 0 {
		clampedScroll = 0
	}
	if clampedScroll > maxScroll {
		clampedScroll = maxScroll
	}

	end := clampedScroll + dataBodyRows
	if end > total {
		end = total
	}

	// Read only visible records.
	type numberedRow struct {
		num int // 1-based data row number
		rec []string
	}
	visRows := make([]numberedRow, 0, end-clampedScroll)
	widths := make([]int, len(t.baseWidths))
	copy(widths, t.baseWidths)
	numCols := t.numCols

	for pos := clampedScroll; pos < end; pos++ {
		idx := pos + 1
		if filtered {
			idx = rowIndices[pos]
		}
		rec := t.readRecord(idx)
		if len(rec) > numCols {
			numCols = len(rec)
			for len(widths) < numCols {
				widths = append(widths, 0)
			}
		}
		for c, cell := range rec {
			w := len([]rune(cell))
			if w > widths[c] {
				if w > 32 {
					w = 32
				}
				widths[c] = w
			}
		}
		visRows = append(visRows, numberedRow{num: idx, rec: rec})
	}

	// Determine row-number gutter width.
	maxRowNum := total
	if filtered && len(visRows) > 0 {
		maxRowNum = visRows[len(visRows)-1].num
	}
	if maxRowNum < 1 {
		maxRowNum = 1
	}
	rnWidth := len(fmt.Sprintf("%d", maxRowNum))

	formatCells := func(rec []string) string {
		parts := make([]string, numCols)
		for c := 0; c < numCols; c++ {
			cell := ""
			if c < len(rec) {
				cell = rec[c]
			}
			w := widths[c]
			if w < 1 {
				w = 1
			}
			parts[c] = padRight(truncateEnd(cell, w), w)
		}
		return strings.Join(parts, csvSepStyle.Render(" │ "))
	}

	lines = make([]string, 0, len(visRows)+2)
	// Row 0: sticky bold header row.
	hdrPad := strings.Repeat(" ", rnWidth)
	lines = append(lines, fmt.Sprintf(" %s  %s", hdrPad, csvHeaderStyle.Render(formatCells(t.header))))
	// Row 1: divider line under header.
	sepParts := make([]string, numCols)
	for c := 0; c < numCols; c++ {
		w := widths[c]
		if w < 1 {
			w = 1
		}
		sepParts[c] = strings.Repeat("─", w)
	}
	lines = append(lines, " "+csvSepStyle.Render(strings.Repeat("─", rnWidth)+"──"+strings.Join(sepParts, "─┼─")))

	for _, nr := range visRows {
		rn := csvRowNoStyle.Render(fmt.Sprintf("%*d", rnWidth, nr.num))
		lines = append(lines, fmt.Sprintf(" %s  %s", rn, formatCells(nr.rec)))
	}

	if total > 0 && end > clampedScroll {
		firstVis = clampedScroll + 1
		lastVis = end
	}
	return lines, firstVis, lastVis, total, clampedScroll
}
