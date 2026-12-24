// Package terminal implements the com.superlogical.terminal block
// creator: a PTY-backed terminal whose output is mirrored into a
// libghostty-vt replica for snapshots, capture and streams.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminfo"
)

// Creator implements server.Creator for com.superlogical.terminal.
type Creator struct {
	StateDir string
	Engine   *restore.Engine
}

func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string        { return brand.CreatorTerminal }
func (c *Creator) Title() string        { return "Terminal" }
func (c *Creator) Description() string { return "A terminal that runs a shell or any other command-line program." }

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{
		Name:        "shell",
		Flavor:      brand.FlavorTerminalShell,
		Title:       "Shell",
		Description: "A terminal that runs the user's shell, or a command you choose.",
		OptionsSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"shell": {"type": "string"},
				"command": {"type": ["null", "array"], "items": {"type": "string"}},
				"args": {"type": ["null", "array"], "items": {"type": "string"}},
				"login": {"type": ["null", "boolean"]},
				"interactive": {"type": "boolean"},
				"cwd": {"type": "string"},
				"path_prepend": {"type": ["null", "array"], "items": {"type": "string"}},
				"env": {"type": "object"},
				"size": {"type": ["null", "object"], "properties": {"columns": {"type": "integer"}, "rows": {"type": "integer"}, "cell_width_px": {"type": ["null", "integer"]}, "cell_height_px": {"type": ["null", "integer"]}}, "required": ["columns", "rows"]},
				"initial_input": {"type": "string"},
				"exit": {"type": ["null", "object"], "properties": {"on_completion": {"type": ["null", "boolean"]}, "quick_exit_threshold_ms": {"type": ["null", "integer"]}}}
			}
		}`),
		UI:   []string{"terminal"},
		Drop: []string{"file", "directory", "text/plain"},
	}}
}

func (c *Creator) API() server.CreatorAPI {
	return server.CreatorAPI{
		Methods: []server.CreatorMethod{
			{Name: "input", Description: "Send text, pastes, and key presses to the terminal in one write.", Invoke: brand.CreatorTerminal + ".input",
				ArgsSchema: json.RawMessage(`{"type":"object","properties":{"parts":{"type":["null","array"],"items":{"type":"object","properties":{"text":{"type":["null","string"]},"paste":{"type":["null","string"]},"key":{"type":["null","string"]}}}}},"required":["parts"]}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"bytes_written":{"type":"integer"}},"required":["bytes_written"]}`)},
			{Name: "write", Description: "Type text into the terminal as if the user had typed it.", Invoke: brand.CreatorTerminal + ".write",
				ArgsSchema: json.RawMessage(`{"type":"object","properties":{"data":{"type":"string"}},"required":["data"]}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"bytes_written":{"type":"integer"}},"required":["bytes_written"]}`)},
			{Name: "resize", Description: "Request a terminal size in columns and rows.", Invoke: brand.CreatorTerminal + ".resize",
				ArgsSchema: json.RawMessage(`{"type":"object","properties":{"columns":{"type":"integer"},"rows":{"type":"integer"},"cell_width_px":{"type":["null","integer"]},"cell_height_px":{"type":["null","integer"]}},"required":["columns","rows"]}`),
				OutSchema:  json.RawMessage(`{"type":"object"}`)},
			{Name: "title", Description: "Get the terminal's title and the process that set it.", Invoke: brand.CreatorTerminal + ".title",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"},"owner":{"type":["null","object"],"properties":{"pid":{"type":"integer"},"name":{"type":"string"}}}},"required":["title"]}`)},
			{Name: "pwd", Description: "Get the working directory that a program in the terminal last reported.", Invoke: brand.CreatorTerminal + ".pwd",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"pwd":{"type":"string"},"owner":{"type":["null","object"],"properties":{"pid":{"type":"integer"},"name":{"type":"string"}}}}}`)},
			{Name: "size", Description: "Get the terminal's size, its owner, and the sizes other clients asked for.", Invoke: brand.CreatorTerminal + ".size",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"columns":{"type":"integer"},"rows":{"type":"integer"},"cell_width_px":{"type":"integer"},"cell_height_px":{"type":"integer"},"owner":{}},"required":["columns","rows","cell_width_px","cell_height_px"]}`)},
			{Name: "format", Description: "Read the terminal's screen and scrollback as text, vt, or html.", Invoke: brand.CreatorTerminal + ".format",
				ArgsSchema: json.RawMessage(`{"type":"object","properties":{"format":{"type":"string"},"unwrap":{"type":"boolean"},"trim":{"type":"boolean"}}}`),
				OutSchema:  json.RawMessage(`{"type":"object","properties":{"data":{"type":"string"},"eof":{"type":"boolean"}},"required":["data","eof"]}`)},
			{Name: "process", Description: "Get information about the terminal's foreground process.", Invoke: brand.CreatorTerminal + ".process",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object"}`)},
			{Name: "clear", Description: "Clear the terminal screen and scrollback.", Invoke: brand.CreatorTerminal + ".clear",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object"}`),
				Action: &server.CreatorActionMeta{
					Title:       "Clear Terminal",
					Description: "Clear the screen and scrollback, keeping the current line.",
					Category:    "Pane",
					Keywords:    "terminal clear screen scrollback erase cmd+k ctrl+l",
				}},
			{Name: "reset", Description: "Reset the terminal state.", Invoke: brand.CreatorTerminal + ".reset",
				ArgsSchema: json.RawMessage(`{"type":"object"}`),
				OutSchema:  json.RawMessage(`{"type":"object"}`),
				Action: &server.CreatorActionMeta{
					Title:       "Reset Terminal",
					Description: "Return the terminal to its starting state and clear the screen and scrollback.",
					Category:    "Pane",
					Keywords:    "terminal reset clear scrollback emulator can ris",
				}},
		},
		Events: map[string]json.RawMessage{
			"title_changed":   json.RawMessage(`{"type":"object"}`),
			"pwd_changed":     json.RawMessage(`{"type":"object"}`),
			"bell":            json.RawMessage(`{"type":"object"}`),
			"size_changed":    json.RawMessage(`{"type":"object"}`),
			"process_changed": json.RawMessage(`{"type":"object"}`),
			"child_exited":    json.RawMessage(`{"type":"object"}`),
		},
	}
}

// options is the shell flavor's creation options.
type options struct {
	Shell       string             `json:"shell"`
	Command     []string           `json:"command"`
	Args        []string           `json:"args"`
	Login       *bool              `json:"login"`
	Interactive bool               `json:"interactive"`
	Cwd         string             `json:"cwd"`
	PathPrepend []string           `json:"path_prepend"`
	Env         map[string]any     `json:"env"`
	Size        *sizeOption         `json:"size"`
	InitialInput string            `json:"initial_input"`
	Exit        *exitOption        `json:"exit"`
}

type sizeOption struct {
	Columns     int  `json:"columns"`
	Rows        int  `json:"rows"`
	CellWidthPx  *int `json:"cell_width_px"`
	CellHeightPx *int `json:"cell_height_px"`
}

type exitOption struct {
	OnCompletion        *bool `json:"on_completion"`
	QuickExitThresholdMS *int `json:"quick_exit_threshold_ms"`
}

// Block is one terminal block instance.
type Block struct {
	opts options

	mu      sync.Mutex // serializes replica access and state
	term    *ghostty.Terminal
	master  *os.File
	cmd     *exec.Cmd
	childPid int
	startedAt time.Time

	ring *outputRing

	streams map[*streamConsumer]struct{}

	cols, rows       int
	cellW, cellH     int
	sizeOwner        string // client id; "" = none
	desired          []desiredSize

	title, pwd       string
	titleOwner, pwdOwner processRef

	fgProc   processRef
	fgGen    int

	emit          func(name string, payload any)
	exitedFn      func(exitCode int, err string)
	closeOnce     sync.Once
	closed        bool
	stopCh        chan struct{}
	exitCh        chan struct{}
	pendingEvents []pendingEvent

	blockID         string
	stateDir        string
	engine          *restore.Engine
	oscToken        string
	statusStore     *ProgramStatusStore
	resumeStore     *ProgramResumeStore
	oscScanner      OSCScanner
	bytesRefs       map[string]server.DataProvider
	clipboards      map[int]string
	blobs           map[string]string
	lastClipboardID int
	theme           map[string]any
	pendingResume   *pendingResumeLaunch
}

type pendingEvent struct {
	name    string
	payload any
}

type processRef struct {
	Pid  int    `json:"pid"`
	Name string `json:"name"`
}

type desiredSize struct {
	ClientID  string    `json:"client_id"`
	Columns   int       `json:"columns"`
	Rows      int       `json:"rows"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Create implements server.Creator.
func (c *Creator) Create(flavor string, optionsJSON json.RawMessage) (server.BlockImpl, error) {
	if flavor != brand.FlavorTerminalShell {
		return nil, fmt.Errorf("unknown flavor %s", flavor)
	}
	b := &Block{
		cols: 80, rows: 24, cellW: 8, cellH: 16,
		ring:        newOutputRing(8 << 20),
		streams:     map[*streamConsumer]struct{}{},
		stopCh:      make(chan struct{}),
		exitCh:      make(chan struct{}),
		stateDir:    c.StateDir,
		engine:      c.trustEngine(),
		oscToken:    newToken(24),
		statusStore: NewProgramStatusStore(),
		bytesRefs:   map[string]server.DataProvider{},
		clipboards:  map[int]string{},
		blobs:       map[string]string{},
	}
	b.resumeStore = NewProgramResumeStore(b.oscToken, b.engine)
	b.oscScanner.OnOSC = func(num int, body string) {
		b.handleCustomOSC(num, body)
	}
	if len(optionsJSON) > 0 {
		if err := json.Unmarshal(optionsJSON, &b.opts); err != nil {
			return nil, fmt.Errorf("invalid terminal options: %w", err)
		}
	}
	if b.opts.Size != nil {
		if b.opts.Size.Columns >= 1 && b.opts.Size.Columns <= 65535 {
			b.cols = b.opts.Size.Columns
		}
		if b.opts.Size.Rows >= 1 && b.opts.Size.Rows <= 65535 {
			b.rows = b.opts.Size.Rows
		}
		if b.opts.Size.CellWidthPx != nil && *b.opts.Size.CellWidthPx >= 1 {
			b.cellW = *b.opts.Size.CellWidthPx
		}
		if b.opts.Size.CellHeightPx != nil && *b.opts.Size.CellHeightPx >= 1 {
			b.cellH = *b.opts.Size.CellHeightPx
		}
	}
	return b, nil
}

func (b *Block) SetEmitter(emit func(name string, payload any)) { b.emit = emit }
func (b *Block) SetExited(fn func(exitCode int, err string))   { b.exitedFn = fn }

func (b *Block) emitf(name string, payload any) {
	if b.emit != nil {
		b.emit(name, payload)
	}
}

// Start opens the PTY, spawns the program, and starts the reader loop.
func (b *Block) Start(ctx context.Context, blockID string) error {
	b.blockID = blockID
	// Resolve the program: command (through a shell) or the shell
	// itself; shell "none" starts command directly.
	login := true
	if b.opts.Login != nil {
		login = *b.opts.Login
	}
	shellPath := b.opts.Shell
	if strings.TrimSpace(shellPath) == "none" && len(b.opts.Command) == 0 {
		return fmt.Errorf("input: validating: shell=none requires command")
	}
	if shellPath == "" {
		shellPath = os.Getenv("SHELL")
		if shellPath == "" {
			shellPath = "/bin/sh"
		}
	}
	home, _ := os.UserHomeDir()

	argv, env := buildSpawnWithToken(shellPath, login, b.opts, blockID, home, b.oscToken)

	master, tty, err := pty.Open()
	if err != nil {
		return fmt.Errorf("openpty: %w", err)
	}
	b.master = master

	ws := unix.Winsize{Col: uint16(b.cols), Row: uint16(b.rows), Xpixel: uint16(b.cols * b.cellW), Ypixel: uint16(b.rows * b.cellH)}
	if err := setWinsize(master, ws); err == nil {
		// pixel sizes visible from the start
	}

	// Replica with effects that write query replies straight back to
	// the PTY and surface events. Callbacks run synchronously inside
	// VTWrite while b.mu is held, so they append to pendingEvents which
	// readLoop flushes after releasing b.mu.
	fx := &ghostty.Effects{
		WritePty: func(data []byte) {
			_, _ = master.Write(data)
		},
		Title: func() {
			b.title = b.term.Title()
			b.titleOwner = b.currentProcessLocked()
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "title_changed",
				payload: map[string]any{
					"title": b.title,
					"owner": b.titleOwner,
				},
			})
		},
		Pwd: func() {
			b.pwd = b.term.Pwd()
			b.pwdOwner = b.currentProcessLocked()
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "pwd_changed",
				payload: map[string]any{
					"pwd":   b.pwd,
					"owner": b.pwdOwner,
				},
			})
		},
		Bell: func() {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name:    "bell",
				payload: map[string]any{},
			})
		},
		DesktopNotification: func(title, body string) {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "desktop_notification",
				payload: map[string]any{
					"title": title,
					"body":  body,
				},
			})
		},
		ProgressReport: func(state string, progress int) {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "progress_report",
				payload: map[string]any{
					"state":    state,
					"progress": progress,
				},
			})
		},
		ProgramStatus: func(st ghostty.ProgramStatus) {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "program_status_changed",
				payload: map[string]any{
					"id":     st.ID,
					"record": programStatusRecord(st, b.currentProcessLocked()),
					"reason": "report",
				},
			})
		},
		ClipboardWrite: func(text string) (int, int, bool) {
			b.lastClipboardID++
			id := b.lastClipboardID
			if b.clipboards == nil {
				b.clipboards = map[int]string{}
			}
			b.clipboards[id] = text
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "clipboard_written",
				payload: map[string]any{
					"text":  text,
					"id":    id,
					"bytes": len(text),
				},
			})
			return id, len(text), false
		},
	}
	term, err := ghostty.NewTerminal(uint16(b.cols), uint16(b.rows), fx)
	if err != nil {
		tty.Close()
		master.Close()
		return fmt.Errorf("terminal replica: %w", err)
	}
	b.term = term
	b.startedAt = time.Now()

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = tty
	cmd.Stdout = tty
	cmd.Stderr = tty
	cmd.Env = env
	cmd.Dir = b.opts.Cwd
	if cmd.Dir == "" {
		cmd.Dir = home
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		tty.Close()
		term.Close()
		master.Close()
		return fmt.Errorf("spawn %v: %w", argv, err)
	}
	tty.Close()
	b.cmd = cmd
	b.childPid = cmd.Process.Pid

	go b.readLoop(master)
	go b.waitLoop(cmd)
	go b.fgLoop(master)

	if b.opts.InitialInput != "" {
		_, _ = master.Write([]byte(b.opts.InitialInput))
	}
	if b.pendingResume != nil && b.pendingResume.Verdict.Trusted && len(b.pendingResume.Verdict.FilteredCommand) > 0 {
		go b.launchTrustedResume(b.pendingResume)
	}
	return nil
}

func (b *Block) handleCustomOSC(num int, body string) {
	switch num {
	case 7501:
		reply, changed, removed := b.statusStore.HandlePayload(body)
		if reply != "" && b.master != nil {
			_, _ = b.master.Write([]byte(reply))
		}
		for _, rec := range changed {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "program_status_changed",
				payload: map[string]any{
					"id":     rec.ID,
					"record": rec,
					"reason": "report",
				},
			})
		}
		for _, id := range removed {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "program_status_removed",
				payload: map[string]any{
					"id":     id,
					"reason": "clear",
				},
			})
		}
	case 7577:
		envMap := map[string]string{}
		for k, v := range b.opts.Env {
			if s, ok := v.(string); ok {
				envMap[k] = s
			}
		}
		if b.resumeStore.HandlePayload(body, envMap) {
			b.pendingEvents = append(b.pendingEvents, pendingEvent{
				name: "program_resume_changed",
				payload: map[string]any{
					"records": b.resumeStore.List(true),
					"reason":  "report",
				},
			})
		}
	}
}

func (b *Block) launchTrustedResume(pr *pendingResumeLaunch) {
	time.Sleep(150 * time.Millisecond)
	cmd := exec.Command(pr.Verdict.FilteredCommand[0], pr.Verdict.FilteredCommand[1:]...)
	_ = cmd
	// Launch safely via a 0600 temp argv file (never shell interpolation).
	f, err := os.CreateTemp("", "portal-resume-*.sh")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	var args []string
	for _, a := range pr.Verdict.FilteredCommand {
		args = append(args, "'"+strings.ReplaceAll(a, "'", `'"'"'`)+"'")
	}
	line := "exec " + strings.Join(args, " ") + "\n"
	_, _ = f.WriteString(line)
	_ = f.Close()
	_ = os.Chmod(f.Name(), 0o600)
	b.writeInput([]byte(". '" + f.Name() + "'\r"))
	time.Sleep(500 * time.Millisecond)
}

// readLoop reads PTY output: one vt_write per chunk (<= 64 KiB),
// appends to the resume ring, fans out to streams. The reader never
// blocks on a client: slow consumers fall out of the ring.
func (b *Block) readLoop(master *os.File) {
	buf := make([]byte, 64*1024)
	for {
		n, err := master.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			b.mu.Lock()
			if b.closed || b.term == nil {
				b.mu.Unlock()
				return
			}
			b.term.VTWrite(chunk)
			b.oscScanner.Feed(chunk)
			b.ring.Append(chunk)
			// Fan out to live consumers.
			for sc := range b.streams {
				sc.deliverLocked(chunk)
			}
			var pending []pendingEvent
			if len(b.pendingEvents) > 0 {
				pending = b.pendingEvents
				b.pendingEvents = nil
			}
			b.mu.Unlock()
			for _, ev := range pending {
				b.emitf(ev.name, ev.payload)
			}
		}
		if err != nil {
			return
		}
	}
}

// waitLoop reaps the child process.
func (b *Block) waitLoop(cmd *exec.Cmd) {
	err := cmd.Wait()
	close(b.exitCh)
	exitCode := 0
	errMsg := ""
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
			errMsg = err.Error()
		} else {
			exitCode = 1
			errMsg = err.Error()
		}
	}
	b.mu.Lock()
	alreadyClosed := b.closed
	if !alreadyClosed {
		for sc := range b.streams {
			sc.childExitedLocked(exitCode, errMsg)
		}
	}
	b.mu.Unlock()
	if alreadyClosed {
		return
	}
	b.emitf("child_exited", map[string]any{
		"exit_code": exitCode,
		"error":     errMsg,
	})
	if b.exitedFn != nil {
		b.exitedFn(exitCode, errMsg)
	}
}

// fgLoop polls the foreground process (tcgetpgrp + /proc) and emits
// process_changed when it moves.
func (b *Block) fgLoop(master *os.File) {
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	var last processRef
	var lastGen int
	for {
		select {
		case <-b.stopCh:
			return
		case <-t.C:
			b.mu.Lock()
			if b.closed || b.cmd == nil {
				b.mu.Unlock()
				return
			}
			cur := b.currentProcessLocked()
			if cur != last {
				b.fgGen++
				last = cur
				lastGen = b.fgGen
				gen := lastGen
				proc := cur
				b.mu.Unlock()
				b.emitf("process_changed", map[string]any{
					"generation": gen,
					"foreground": procInfo(proc),
				})
				continue
			}
			b.mu.Unlock()
		}
	}
}

// currentProcess returns the foreground process (unlocked snapshot).
func (b *Block) currentProcess() processRef {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentProcessLocked()
}

func (b *Block) currentProcessLocked() processRef {
	if b.master == nil || b.cmd == nil {
		return processRef{}
	}
	pgrp, err := unix.IoctlGetInt(int(b.master.Fd()), unix.TIOCGPGRP)
	if err != nil {
		return processRef{Pid: b.childPid, Name: filepath.Base(b.cmd.Path)}
	}
	name := procName(pgrp)
	if name == "" {
		return processRef{Pid: pgrp, Name: filepath.Base(b.cmd.Path)}
	}
	return processRef{Pid: pgrp, Name: name}
}

// Close implements BlockImpl.
func (b *Block) Close(reason string) error {
	b.closeOnce.Do(func() {
		close(b.stopCh)
		b.mu.Lock()
		b.closed = true
		master := b.master
		cmd := b.cmd
		for sc := range b.streams {
			sc.stopLocked()
		}
		b.mu.Unlock()
		if master != nil {
			// SIGHUP the session, then SIGKILL only if the process has not exited after 1s.
			if cmd != nil && cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
				go func(pid int, exitCh <-chan struct{}) {
					timer := time.NewTimer(1 * time.Second)
					defer timer.Stop()
					select {
					case <-exitCh:
						return
					case <-timer.C:
						_ = syscall.Kill(-pid, syscall.SIGKILL)
					}
				}(cmd.Process.Pid, b.exitCh)
			}
			master.Close()
		}
		b.mu.Lock()
		if b.term != nil {
			b.term.Close()
			b.term = nil
		}
		if b.ring != nil {
			b.ring.Reset()
		}
		b.mu.Unlock()
	})
	return nil
}

// DataRef implements BlockImpl: the "terminal" ref and any active bytes.v1 upload/download refs.
func (b *Block) DataRef(id string) (server.DataProvider, bool) {
	if id == "terminal" {
		return &terminalStream{b: b}, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.bytesRefs[id]; ok {
		return p, true
	}
	return nil, false
}

// ---- block methods ----

// ErrMethodNotFound marks an unknown block method.
var ErrMethodNotFound = fmt.Errorf("method not found")

// Method implements BlockImpl.
func (b *Block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
	case "write":
		return b.methodWrite(args)
	case "input":
		return b.methodInput(args)
	case "resize":
		return b.methodResize(args)
	case "title":
		return b.methodTitle(args)
	case "pwd":
		return b.methodPwd(args)
	case "size":
		return b.methodSize(args)
	case "format":
		return b.methodFormat(args)
	case "process":
		return b.methodProcess(args)
	case "clear":
		return b.methodClear(args)
	case "reset":
		return b.methodReset(args)
	case "modes":
		return b.methodModes(args)
	case "ports":
		return b.methodPorts(args)
	case "program_status":
		return b.methodProgramStatus(args)
	case "program_resume_records":
		return b.methodProgramResumeRecords(args)
	case "clipboard_read":
		return b.methodClipboardRead(args)
	case "blob_read":
		return b.methodBlobRead(args)
	case "set_theme":
		return b.methodSetTheme(args)
	case "list_dir":
		return b.methodListDir(args)
	case "input_mode":
		return b.methodInputMode(args)
	case "drop":
		return b.methodDrop(args)
	case "upload_begin":
		return b.methodUploadBegin(ctx, args)
	case "download_begin":
		return b.methodDownloadBegin(ctx, args)
	default:
		return nil, ErrMethodNotFound
	}
}

func (b *Block) methodFormat(args json.RawMessage) (any, error) {
	var a struct {
		Format string `json:"format"`
		Unwrap bool   `json:"unwrap"`
		Trim   bool   `json:"trim"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, fmt.Errorf("input: validating: %v", err)
		}
	}
	data, err := b.Capture(a.Format, a.Unwrap, a.Trim)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": string(data),
		"total":   len(data),
		"eof":     true,
	}, nil
}

func (b *Block) methodProcess(_ json.RawMessage) (any, error) {
	p := b.currentProcess()
	out := map[string]any{}
	if p.Pid != 0 {
		out["foreground"] = procInfo(p)
	}
	b.mu.Lock()
	if b.cmd != nil && b.cmd.Process != nil {
		out["shell_pid"] = b.cmd.Process.Pid
	}
	b.mu.Unlock()
	return out, nil
}

func (b *Block) methodClear(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	if b.term != nil {
		b.term.VTWrite([]byte("\x1b[2J\x1b[3J\x1b[H"))
	}
	b.mu.Unlock()
	return map[string]any{}, nil
}

func (b *Block) methodReset(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	if b.term != nil {
		b.term.VTWrite([]byte("\x1bc"))
	}
	b.mu.Unlock()
	return map[string]any{}, nil
}

type callerCtx struct {
	ClientID string
	Attached bool
}

func (b *Block) methodWrite(args json.RawMessage) (any, error) {
	var a struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("input: validating: %v", err)
	}
	n := b.writeInput([]byte(a.Data))
	return map[string]any{"bytes_written": n}, nil
}

func (b *Block) methodInput(args json.RawMessage) (any, error) {
	var a struct {
		Parts []struct {
			Text  *string `json:"text"`
			Paste *string `json:"paste"`
			Key   *string `json:"key"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("input: validating: %v", err)
	}
	if a.Parts == nil {
		return nil, fmt.Errorf("input: validating: parts is required")
	}
	var out []byte
	for i, p := range a.Parts {
		set := 0
		for _, v := range []*string{p.Text, p.Paste, p.Key} {
			if v != nil {
				set++
			}
		}
		if set != 1 {
			return nil, fmt.Errorf("input: validating: part %d must have exactly one of text, paste, or key", i)
		}
		switch {
		case p.Text != nil:
			out = append(out, *p.Text...)
		case p.Paste != nil:
			enc, err := b.encodePaste([]byte(*p.Paste))
			if err != nil {
				return nil, err
			}
			out = append(out, enc...)
		case p.Key != nil:
			enc, err := b.encodeKey(*p.Key)
			if err != nil {
				return nil, err
			}
			out = append(out, enc...)
		}
	}
	n := b.writeInput(out)
	return map[string]any{"bytes_written": n}, nil
}

// writeInput queues input to the PTY (one write).
func (b *Block) writeInput(data []byte) int {
	b.mu.Lock()
	master := b.master
	b.mu.Unlock()
	if master == nil {
		return 0
	}
	// A terminal that has no master is closing; input is dropped.
	n, _ := master.Write(data)
	return n
}

// encodePaste wraps pastes per the program's bracketed-paste mode.
func (b *Block) encodePaste(data []byte) ([]byte, error) {
	b.mu.Lock()
	bracketed := false
	if b.term != nil {
		// Bracketed paste is mode 2004; the replica tracks it.
		bracketed = b.bracketedPasteLocked()
	}
	b.mu.Unlock()
	if bracketed {
		return append(append([]byte("\x1b[200~"), data...), []byte("\x1b[201~")...), nil
	}
	out := make([]byte, 0, len(data))
	for _, c := range data {
		if c == '\n' {
			out = append(out, '\r')
		} else if c < 0x20 && c != '\t' {
			// Control characters that could act as commands become
			// spaces in unbracketed pastes.
			out = append(out, ' ')
		} else {
			out = append(out, c)
		}
	}
	return out, nil
}

// encodeKey turns key-binding syntax (ctrl+c, enter, shift+left) into
// bytes encoded for the program's current keyboard modes.
func (b *Block) encodeKey(spec string) ([]byte, error) {
	mods, key, text, err := ParseKeyBinding(spec)
	if err != nil {
		return nil, err
	}
	enc, err := ghostty.NewKeyEncoder()
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	b.mu.Lock()
	if b.term != nil {
		_ = enc.SetFromTerminal(b.term.Raw())
	}
	b.mu.Unlock()
	ev, err := ghostty.NewKeyEvent()
	if err != nil {
		return nil, err
	}
	defer ev.Close()
	if err := ev.SetKey(key); err != nil {
		return nil, err
	}
	if err := ev.SetMods(mods); err != nil {
		return nil, err
	}
	if text != "" {
		if err := ev.SetUTF8(text); err != nil {
			return nil, err
		}
	}
	return enc.Encode(ev.Raw())
}

func (b *Block) bracketedPasteLocked() bool {
	if b.term == nil {
		return false
	}
	return b.term.Mode(2004)
}

func (b *Block) methodResize(args json.RawMessage) (any, error) {
	var a struct {
		Columns     int  `json:"columns"`
		Rows        int  `json:"rows"`
		CellWidthPx  *int `json:"cell_width_px"`
		CellHeightPx *int `json:"cell_height_px"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("input: validating: %v", err)
	}
	if a.Columns < 1 || a.Columns > 65535 || a.Rows < 1 || a.Rows > 65535 {
		return nil, fmt.Errorf("input: validating: columns and rows must be between 1 and 65535")
	}
	if (a.CellWidthPx == nil) != (a.CellHeightPx == nil) {
		return nil, fmt.Errorf("input: validating: send cell_width_px together with cell_height_px")
	}
	b.applyResize(a.Columns, a.Rows, a.CellWidthPx, a.CellHeightPx, "", "")
	return map[string]any{}, nil
}

// applyResize resizes the terminal. Owner gating (desired sizes) is
// enforced by the API layer for client callers; internal callers pass
// through.
func (b *Block) applyResize(cols, rows int, cw, ch *int, ownerClient string, callerClient string) {
	b.mu.Lock()
	b.cols, b.rows = cols, rows
	if cw != nil && *cw >= 1 {
		b.cellW = *cw
	}
	if ch != nil && *ch >= 1 {
		b.cellH = *ch
	}
	if ownerClient != "" {
		b.sizeOwner = ownerClient
	}
	if b.term != nil {
		_ = b.term.Resize(uint16(cols), uint16(rows), uint32(b.cellW), uint32(b.cellH))
	}
	if b.master != nil {
		ws := unix.Winsize{Col: uint16(cols), Row: uint16(rows), Xpixel: uint16(cols * b.cellW), Ypixel: uint16(rows * b.cellH)}
		_ = setWinsize(b.master, ws)
	}
	cols2, rows2, cw2, ch2 := b.cols, b.rows, b.cellW, b.cellH
	// Notify streams: they send a rex1 resize frame to each consumer.
	for sc := range b.streams {
		sc.resizeLocked(cols2, rows2, cw2, ch2, b.sizeOwner)
	}
	b.mu.Unlock()
	b.emitf("size_changed", map[string]any{
		"columns":       cols2,
		"rows":          rows2,
		"cell_width_px": cw2,
		"cell_height_px": ch2,
		"owner":         b.sizeOwner,
	})
}

// SetSizeOwner records which client owns the terminal size (ownership
// is granted by the core's own_block and by creating clients).
func (b *Block) SetSizeOwner(clientID string) {
	b.mu.Lock()
	b.sizeOwner = clientID
	b.mu.Unlock()
}

// RecordDesired stores a non-owner's requested size.
func (b *Block) RecordDesired(clientID string, cols, rows int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.desired {
		if b.desired[i].ClientID == clientID {
			b.desired[i] = desiredSize{ClientID: clientID, Columns: cols, Rows: rows, UpdatedAt: time.Now().UTC()}
			return
		}
	}
	b.desired = append(b.desired, desiredSize{ClientID: clientID, Columns: cols, Rows: rows, UpdatedAt: time.Now().UTC()})
}

func (b *Block) methodTitle(args json.RawMessage) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]any{"title": b.title}
	if b.title != "" && b.titleOwner.Pid != 0 {
		out["owner"] = b.titleOwner
	}
	return out, nil
}

func (b *Block) methodPwd(args json.RawMessage) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pwd == "" {
		return map[string]any{}, nil
	}
	out := map[string]any{"pwd": b.pwd}
	if b.pwdOwner.Pid != 0 {
		out["owner"] = b.pwdOwner
	}
	return out, nil
}

func (b *Block) methodSize(args json.RawMessage) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]any{
		"columns":       b.cols,
		"rows":          b.rows,
		"cell_width_px": b.cellW,
		"cell_height_px": b.cellH,
	}
	if b.sizeOwner != "" {
		out["owner"] = b.sizeOwner
	} else {
		out["owner"] = nil
	}
	if len(b.desired) > 0 {
		// newest first
		d := make([]desiredSize, len(b.desired))
		copy(d, b.desired)
		for i := len(d) - 1; i >= 0; i-- {
			out["desired"] = d
			break
		}
	}
	return out, nil
}

// Capture formats the terminal (screen + scrollback).
func (b *Block) Capture(format string, unwrap, trim bool) ([]byte, error) {
	b.mu.Lock()
	term := b.term
	b.mu.Unlock()
	if term == nil {
		return nil, fmt.Errorf("terminal not started")
	}
	return term.Format(format, unwrap, trim)
}

// Snapshot returns a GHOSTSNP snapshot of the current state.
func (b *Block) Snapshot() ([]byte, error) {
	b.mu.Lock()
	term := b.term
	b.mu.Unlock()
	if term == nil {
		return nil, fmt.Errorf("terminal not started")
	}
	return term.Snapshot()
}

// VTReplay renders the terminal as VT sequences any emulator can
// consume (used for clients that did not advertise ghostsnp:1).
func (b *Block) VTReplay() ([]byte, error) {
	return b.Capture("vt", false, false)
}

func programStatusRecord(st ghostty.ProgramStatus, owner processRef) map[string]any {
	rec := map[string]any{
		"state":        st.State,
		"effective_app": st.App,
		"updated_at":   time.Now().UTC().Format(time.RFC3339Nano),
		"owner":        owner,
	}
	if st.Progress >= 0 {
		rec["progress"] = st.Progress
	}
	if st.App != "" {
		rec["app"] = st.App
	}
	if st.Message != "" {
		rec["msg"] = st.Message
	}
	if st.Title != "" {
		rec["title"] = st.Title
	}
	if st.ID != "" {
		rec["id"] = st.ID
	}
	return rec
}

func procName(pid int) string {
	if pid <= 0 {
		return ""
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(b), "\n")
}

func procInfo(p processRef) map[string]any {
	if p.Pid == 0 {
		return nil
	}
	home, _ := os.UserHomeDir()
	info := map[string]any{
		"pid":      p.Pid,
		"user_id":  os.Getuid(),
		"user":     os.Getenv("USER"),
		"name":     p.Name,
	}
	if path, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", p.Pid)); err == nil {
		info["path"] = path
		info["invoked_path"] = path
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.Pid)); err == nil && len(b) > 0 {
		parts := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
		if len(parts) > 0 {
			info["argv0"] = parts[0]
		}
	}
	if cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", p.Pid)); err == nil {
		info["cwd"] = cwd
	}
	_ = home
	return info
}

// buildSpawn computes argv and the terminal environment (§4.3.4).
func buildSpawn(shellPath string, login bool, opts options, blockID, home string) ([]string, []string) {
	return buildSpawnWithToken(shellPath, login, opts, blockID, home, newToken(24))
}

func buildSpawnWithToken(shellPath string, login bool, opts options, blockID, home, oscToken string) ([]string, []string) {
	interactive := opts.Interactive
	shellNone := strings.TrimSpace(opts.Shell) == "none"
	var argv []string
	switch {
	case len(opts.Command) > 0 && !shellNone:
		// The command runs through the shell's login environment.
		argv = shellWrap(shellPath, login, interactive, opts.Command)
	case len(opts.Command) > 0 && shellNone:
		argv = opts.Command
	case len(opts.Args) > 0:
		argv = append([]string{shellPath}, opts.Args...)
	default:
		if login {
			argv = []string{shellPath, "-l"}
		} else {
			argv = []string{shellPath}
		}
		if interactive {
			// An interactive non-login shell: drop -l.
			argv = []string{shellPath}
		}
	}

	// Environment: the server's, with the terminal's additions.
	env := os.Environ()
	setEnv := func(k, v string) {
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = k + "=" + v
				return
			}
		}
		env = append(env, k+"="+v)
	}
	delEnv := func(k string) {
		out := env[:0]
		for _, e := range env {
			if !strings.HasPrefix(e, k+"=") {
				out = append(out, e)
			}
		}
		env = out
	}
	// Options env: string sets, number sets decimal text, null/false
	// removes.
	for k, v := range opts.Env {
		switch t := v.(type) {
		case string:
			setEnv(k, t)
		case float64:
			setEnv(k, strconv.FormatFloat(t, 'f', -1, 64))
		case bool:
			if !t {
				delEnv(k)
			}
		case nil:
			delEnv(k)
		}
	}
	if len(opts.PathPrepend) > 0 {
		cur := os.Getenv("PATH")
		setEnv("PATH", strings.Join(append(append([]string{}, opts.PathPrepend...), cur), ":"))
	}

	// Variables other terminals set are removed (TMUX etc).
	for _, k := range []string{"TMUX", "STY", "WEZTERM_PANE", "KITTY_WINDOW_ID"} {
		delEnv(k)
	}

	// The terminal identity and Rex-visible env (parity profile).
	bin, _ := os.Executable()
	setEnv("COLORTERM", "truecolor")
	setEnv(brand.EnvOSC7577Token, oscToken)
	setEnv(brand.EnvMain, bin)
	setEnv(brand.EnvBinDir, filepath.Dir(bin))
	setEnv(brand.EnvBlock, blockID)
	setEnv("SHELL", shellPath)
	termVal := "xterm-256color"
	if terminfo.IsInstalled() {
		termVal = brand.TerminfoName
	}
	setEnv("TERM", termVal)
	setEnv("TERM_PROGRAM", brand.TermProgram)
	setEnv("TERM_PROGRAM_VERSION", brand.TermProgramVersion)
	setEnv("PWD", opts.Cwd)

	return argv, env
}

// shellWrap builds the shell invocation for a command.
func shellWrap(shellPath string, login, interactive bool, command []string) []string {
	// sh -l -i [-c ...] runs startup files then the command.
	argv := []string{shellPath}
	if login {
		argv = append(argv, "-l")
	}
	if interactive {
		argv = append(argv, "-i")
	}
	if len(command) == 1 {
		return append(argv, "-c", command[0])
	}
	argv = append(argv, "-c", `exec "$@"`, shellPath)
	return append(argv, command...)
}

func setWinsize(f *os.File, ws unix.Winsize) error {
	return unix.IoctlSetWinsize(int(f.Fd()), unix.TIOCSWINSZ, &ws)
}

func newToken(n int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	b := make([]byte, n)
	for i, v := range raw {
		b[i] = alphabet[v&63]
	}
	return string(b)
}
