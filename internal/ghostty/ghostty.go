// Package ghostty is the only package in Portal that touches the
// libghostty-vt C library (through the go.mitchellh.com/libghostty cgo
// bindings). It pins the library version and ABI, exposes the terminal
// replica operations the terminal block needs, and frames GHOSTSNP
// snapshots for the data channel.
package ghostty

import (
	"encoding/json"
	"fmt"

	"go.mitchellh.com/libghostty"

	"github.com/rvabraham/portal/internal/brand"
)

// LibghosttyVTVersion is the libghostty-vt version this build is pinned
// against (third_party/libghostty-vt/VERSION).
const LibghosttyVTVersion = "1.1.0"

// SnapshotMagic is the wire magic that opens a GHOSTSNP snapshot stream.
var SnapshotMagic = []byte("GHOSTSNP")

// SnapshotFormatVersion is the u16 LE snapshot format version that
// follows the magic (01 00).
var SnapshotFormatVersion = []byte{0x01, 0x00}

// Check verifies the linked libghostty-vt is the pinned version with a
// compatible snapshot ABI. It is called at server startup: a mismatch
// fails the startup rather than corrupting snapshots on the wire.
func Check() error {
	v := libghostty.Version()
	if v != LibghosttyVTVersion {
		return fmt.Errorf("libghostty-vt version mismatch: binary links %s, want %s", v, LibghosttyVTVersion)
	}
	// The ABI JSON carries library_version and the type descriptors the
	// snapshot format depends on; a mismatched ABI cannot round-trip
	// GHOSTSNP snapshots between server and client.
	var abi struct {
		LibraryVersion string `json:"library_version"`
		ABI            struct {
			Version string `json:"version"`
		} `json:"abi"`
	}
	if err := json.Unmarshal([]byte(libghostty.TypeJSON()), &abi); err != nil {
		return fmt.Errorf("parsing libghostty-vt ABI JSON: %w", err)
	}
	if abi.LibraryVersion != LibghosttyVTVersion {
		return fmt.Errorf("libghostty-vt ABI version mismatch: %s, want %s", abi.LibraryVersion, LibghosttyVTVersion)
	}
	return nil
}

// Version returns the linked libghostty-vt version string.
func Version() string { return libghostty.Version() }

// TypeJSON returns the process-lifetime ABI JSON of the linked library.
func TypeJSON() string { return libghostty.TypeJSON() }

// Effects holds the terminal-block callbacks invoked from inside
// libghostty during VT writes. Every callback must return quickly and
// must not write to the terminal it came from.
type Effects struct {
	// WritePty writes a reply the terminal owes the program (query
	// replies, mode reports) to the PTY master, in order.
	WritePty func(data []byte)
	// Title is called on OSC 0/2 title changes; read t.Title().
	Title func()
	// Pwd is called on OSC 7/9/1337 cwd changes; read t.Pwd().
	Pwd func()
	// Bell is called on BEL.
	Bell func()
	// DesktopNotification is called on OSC 9/777.
	DesktopNotification func(title, body string)
	// ProgressReport is called on OSC 9;4.
	ProgressReport func(state string, progress int)
	// ProgramStatus is called on OSC 7501 reports and clears.
	ProgramStatus func(status ProgramStatus)
	// ClipboardWrite is called on OSC 52 writes; return the id the
	// event should carry and whether it fit inline.
	ClipboardWrite func(text string) (id int, bytes int, spooled bool)
}

// ProgramStatus is an OSC 7501 report, decoded by libghostty.
type ProgramStatus struct {
	ID       string
	State    string // idle, working, done, blocked, error, clear
	Kind     string // permission, question, auth (blocked only)
	Progress int    // -1 when absent, else 0..100
	App      string
	Message  string
	Title    string
}

// Terminal wraps a libghostty terminal replica with Portal's effect
// configuration. Not safe for concurrent use: the terminal block
// serializes all access.
type Terminal struct {
	t  *libghostty.Terminal
	fx *Effects
}

// ScrollbackBytes is the per-terminal scrollback limit (spec: 64 MiB).
const ScrollbackBytes = 64 << 20

// NewTerminal creates a replica of the given size with Portal's effects.
func NewTerminal(cols, rows uint16, fx *Effects) (*Terminal, error) {
	var fxptr *Effects
	opts := []libghostty.TerminalOption{
		libghostty.WithSize(cols, rows),
		libghostty.WithMaxScrollbackBytes(ScrollbackBytes),
		libghostty.WithTerminfoName("xterm-256color"),
	}
	if fx != nil {
		fxptr = fx
		e := *fx
		opts = append(opts,
			libghostty.WithWritePty(func(_ *libghostty.Terminal, data []byte) {
				if e.WritePty != nil {
					e.WritePty(data)
				}
			}),
			libghostty.WithBell(func(_ *libghostty.Terminal) {
				if e.Bell != nil {
					e.Bell()
				}
			}),
			libghostty.WithTitleChanged(func(_ *libghostty.Terminal) {
				if e.Title != nil {
					e.Title()
				}
			}),
			libghostty.WithPwdChanged(func(_ *libghostty.Terminal) {
				if e.Pwd != nil {
					e.Pwd()
				}
			}),
			libghostty.WithDesktopNotification(func(_ *libghostty.Terminal, n libghostty.TerminalDesktopNotification) {
				if e.DesktopNotification != nil {
					e.DesktopNotification(n.Title, n.Body)
				}
			}),
			libghostty.WithProgressReport(func(_ *libghostty.Terminal, r libghostty.TerminalProgressReport) {
				if e.ProgressReport != nil {
					e.ProgressReport(progressStateName(r.State), int(r.Progress))
				}
			}),
			libghostty.WithProgramStatus(func(_ *libghostty.Terminal, s libghostty.ProgramStatus) {
				if e.ProgramStatus != nil {
					e.ProgramStatus(ProgramStatus{
						ID:       s.ID,
						State:    statusStateName(s.State),
						Kind:     statusKindName(s.Kind),
						Progress: int(s.Progress),
						App:      s.App,
						Message:  s.Message,
						Title:    s.Title,
					})
				}
			}),
			// Terminal identity: the XTVERSION reply reports the Rex
			// parity identity (brand profile), never the Portal name.
			libghostty.WithXtversion(func(_ *libghostty.Terminal) string {
				return brand.XTVersion
			}),
		)
	}
	lt, err := libghostty.NewTerminal(opts...)
	if err != nil {
		return nil, err
	}
	return &Terminal{t: lt, fx: fxptr}, nil
}

// VTWrite feeds raw PTY output into the replica.
func (pt *Terminal) VTWrite(data []byte) { pt.t.VTWrite(data) }

// Resize resizes the replica (and its pixel cell size).
func (pt *Terminal) Resize(cols, rows uint16, cellWidthPx, cellHeightPx uint32) error {
	return pt.t.Resize(cols, rows, cellWidthPx, cellHeightPx)
}

// Close releases the replica.
func (pt *Terminal) Close() { pt.t.Close() }

// Cols returns the terminal width.
func (pt *Terminal) Cols() int { c, _ := pt.t.Cols(); return int(c) }

// Rows returns the terminal height.
func (pt *Terminal) Rows() int { r, _ := pt.t.Rows(); return int(r) }

// Title returns the current OSC 0/2 title.
func (pt *Terminal) Title() string { s, _ := pt.t.Title(); return s }

// Pwd returns the last reported working directory (file:// URL or path).
func (pt *Terminal) Pwd() string { s, _ := pt.t.Pwd(); return s }

// Snapshot encodes the terminal state in the GHOSTSNP wire format
// (libghostty's own snapshot format; the bytes on the wire start with
// the GHOSTSNP magic).
func (pt *Terminal) Snapshot() ([]byte, error) { return pt.t.Snapshot() }

// Foreground returns the terminal foreground color as #rrggbb.
func (pt *Terminal) Foreground() string {
	c, err := pt.t.ColorForegroundDefault()
	if err != nil {
		return ""
	}
	return colorHex(c)
}

// Background returns the terminal background color as #rrggbb.
func (pt *Terminal) Background() string {
	c, err := pt.t.ColorBackgroundDefault()
	if err != nil {
		return "#282c34"
	}
	return colorHex(c)
}

func colorHex(c *libghostty.ColorRGB) string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// SnapshotValid checks that a snapshot stream starts with the GHOSTSNP
// magic and format version.
func SnapshotValid(data []byte) bool {
	if len(data) < len(SnapshotMagic)+2 {
		return false
	}
	if string(data[:len(SnapshotMagic)]) != string(SnapshotMagic) {
		return false
	}
	return data[len(SnapshotMagic)] == SnapshotFormatVersion[0] &&
		data[len(SnapshotMagic)+1] == SnapshotFormatVersion[1]
}

// DecodeSnapshot decodes a GHOSTSNP snapshot back into a live terminal
// replica (used by the conformance suite, portaldev, and fuzz tests).
func DecodeSnapshot(data []byte) (*Terminal, error) {
	if !SnapshotValid(data) {
		return nil, fmt.Errorf("snapshot does not start with GHOSTSNP v1 magic")
	}
	t, err := libghostty.NewSnapshotDecoderBytesCopy(data)
	if err != nil {
		return nil, err
	}
	lt, err := t.Decode()
	if err != nil {
		return nil, err
	}
	return &Terminal{t: lt}, nil
}

// Format renders the terminal (screen + scrollback) as text, VT, or
// HTML. With unwrap, soft-wrapped lines are joined; with trim, trailing
// blank lines are removed.
func (pt *Terminal) Format(format string, unwrap, trim bool) ([]byte, error) {
	var f libghostty.FormatterFormat
	switch format {
	case "text", "":
		f = libghostty.FormatterFormatPlain
	case "vt":
		f = libghostty.FormatterFormatVT
	case "html":
		f = libghostty.FormatterFormatHTML
	default:
		return nil, fmt.Errorf("unknown format %q", format)
	}
	fo, err := libghostty.NewFormatter(pt.t,
		libghostty.WithFormatterFormat(f),
		libghostty.WithFormatterUnwrap(unwrap),
		libghostty.WithFormatterTrim(trim),
	)
	if err != nil {
		return nil, err
	}
	defer fo.Close()
	return fo.Format()
}

func progressStateName(s libghostty.TerminalProgressState) string {
	switch s {
	case libghostty.TerminalProgressStateRemove:
		return "remove"
	case libghostty.TerminalProgressStateSet:
		return "set"
	case libghostty.TerminalProgressStateError:
		return "error"
	case libghostty.TerminalProgressStateIndeterminate:
		return "indeterminate"
	case libghostty.TerminalProgressStatePause:
		return "pause"
	default:
		return "unknown"
	}
}

func statusStateName(s libghostty.ProgramStatusState) string {
	switch s {
	case libghostty.ProgramStatusStateIdle:
		return "idle"
	case libghostty.ProgramStatusStateWorking:
		return "working"
	case libghostty.ProgramStatusStateDone:
		return "done"
	case libghostty.ProgramStatusStateBlocked:
		return "blocked"
	case libghostty.ProgramStatusStateError:
		return "error"
	case libghostty.ProgramStatusStateClear:
		return "clear"
	default:
		return "unknown"
	}
}

func statusKindName(k libghostty.ProgramStatusKind) string {
	switch k {
	case libghostty.ProgramStatusKindPermission:
		return "permission"
	case libghostty.ProgramStatusKindQuestion:
		return "question"
	case libghostty.ProgramStatusKindAuth:
		return "auth"
	default:
		return ""
	}
}

// ValidLabel reports whether s has no control characters (labels may be
// up to 128 characters; callers enforce the length).
func ValidLabel(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
