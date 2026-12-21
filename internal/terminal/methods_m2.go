package terminal

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/server"
)

// SavedBlockState is the opaque JSON persisted for each terminal block.
type SavedBlockState struct {
	Cwd     string                        `json:"cwd,omitempty"`
	Shell   string                        `json:"shell,omitempty"`
	Env     map[string]string             `json:"env,omitempty"`
	Resumes []restoreSavedResumeRecord    `json:"resumes,omitempty"`
}

type restoreSavedResumeRecord struct {
	Program string   `json:"program,omitempty"`
	Cwd     string   `json:"cwd,omitempty"`
	Command []string `json:"command,omitempty"`
	Trusted bool     `json:"trusted,omitempty"`
	Rule    string   `json:"rule,omitempty"`
}

// ExportState implements server.StatefulBlock.
func (b *Block) ExportState() json.RawMessage {
	b.mu.Lock()
	cwd := b.pwd
	if cwd == "" {
		cwd = b.opts.Cwd
	}
	st := SavedBlockState{
		Cwd:   cwd,
		Shell: b.opts.Shell,
	}
	if len(b.opts.Env) > 0 {
		st.Env = map[string]string{}
		for k, v := range b.opts.Env {
			if s, ok := v.(string); ok {
				st.Env[k] = s
			}
		}
	}
	resStore := b.resumeStore
	b.mu.Unlock()
	if resStore != nil {
		if ch, ok := resStore.Chosen(); ok {
			st.Resumes = []restoreSavedResumeRecord{{
				Program: ch.Program,
				Cwd:     ch.Cwd,
				Command: ch.Command,
				Trusted: ch.Trusted,
				Rule:    ch.Rule,
			}}
		}
	}
	raw, _ := json.Marshal(st)
	return raw
}

// Restore implements server.RestorableCreator.
func (c *Creator) Restore(blockID, flavor string, options, state json.RawMessage) (server.BlockImpl, error) {
	impl, err := c.Create(flavor, options)
	if err != nil {
		return nil, err
	}
	b := impl.(*Block)
	var st SavedBlockState
	if len(state) > 0 {
		_ = json.Unmarshal(state, &st)
	}
	if st.Cwd != "" {
		b.opts.Cwd = st.Cwd
	}
	if st.Shell != "" {
		b.opts.Shell = st.Shell
	}
	if len(st.Env) > 0 && b.opts.Env == nil {
		b.opts.Env = map[string]any{}
		for k, v := range st.Env {
			b.opts.Env[k] = v
		}
	}
	if len(st.Resumes) > 0 {
		r := st.Resumes[0]
		eng := c.trustEngine()
		v := eng.Evaluate(r.Program, r.Command, st.Env)
		b.pendingResume = &pendingResumeLaunch{
			Program: r.Program,
			Cwd:     r.Cwd,
			Command: r.Command,
			Verdict: v,
		}
	}
	return b, nil
}

type pendingResumeLaunch struct {
	Program string
	Cwd     string
	Command []string
	Verdict restore.Verdict
}

func (c *Creator) trustEngine() *restore.Engine {
	if c.Engine != nil {
		return c.Engine
	}
	return restore.NewEngine(true)
}

func (b *Block) methodModes(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	bp := b.bracketedPasteLocked()
	altScreen := false
	if b.term != nil {
		if f, err := b.term.Format("vt", false, false); err == nil {
			s := string(f)
			// Track last explicit alt-screen switch in VT state if present.
			lastOn := max(strings.LastIndex(s, "\x1b[?1049h"), max(strings.LastIndex(s, "\x1b[?1047h"), strings.LastIndex(s, "\x1b[?47h")))
			lastOff := max(strings.LastIndex(s, "\x1b[?1049l"), max(strings.LastIndex(s, "\x1b[?1047l"), strings.LastIndex(s, "\x1b[?47l")))
			if lastOn >= 0 && lastOn > lastOff {
				altScreen = true
			}
		}
	}
	b.mu.Unlock()
	screen := "primary"
	if altScreen {
		screen = "alternate"
	}
	modes := []map[string]any{
		{"name": "bracketed_paste", "number": 2004, "ansi": false, "set": bp, "default": false},
		{"name": "alt_screen_save_cursor_clear_enter", "number": 1049, "ansi": false, "set": altScreen, "default": false},
		{"name": "cursor_visible", "number": 25, "ansi": false, "set": true, "default": true},
	}
	return map[string]any{"screen": screen, "modes": modes}, nil
}

func (b *Block) methodPorts(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	pid := b.childPid
	b.mu.Unlock()
	status, ports := scanListeningPortsForPID(pid)
	return map[string]any{
		"status":    status,
		"ports":     ports,
		"processes": []any{},
	}, nil
}

func (b *Block) methodProgramStatus(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	st := b.statusStore
	b.mu.Unlock()
	var list []ProgramStatusEntry
	if st != nil {
		list = st.List()
	}
	if list == nil {
		list = []ProgramStatusEntry{}
	}
	return map[string]any{"records": list}, nil
}

func (b *Block) methodProgramResumeRecords(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	rs := b.resumeStore
	b.mu.Unlock()
	var list []ProgramResumeRecord
	if rs != nil {
		list = rs.List(false)
	}
	if list == nil {
		list = []ProgramResumeRecord{}
	}
	return map[string]any{"records": list}, nil
}

func (b *Block) methodClipboardRead(args json.RawMessage) (any, error) {
	var in struct {
		ID     int `json:"id"`
		Offset int `json:"offset"`
		Limit  int `json:"limit"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if in.Limit <= 0 {
		in.Limit = 256 * 1024
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if in.ID == 0 {
		in.ID = b.lastClipboardID
	}
	data, ok := b.clipboards[in.ID]
	if !ok {
		return nil, server.ErrNotFound(fmt.Sprintf("clipboard entry %d not found", in.ID))
	}
	total := len(data)
	if in.Offset > total {
		in.Offset = total
	}
	end := in.Offset + in.Limit
	eof := false
	if end >= total {
		end = total
		eof = true
	}
	return map[string]any{
		"id":    in.ID,
		"data":  data[in.Offset:end],
		"total": total,
		"eof":   eof,
	}, nil
}

func (b *Block) methodBlobRead(args json.RawMessage) (any, error) {
	var in struct {
		ID     string `json:"id"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, server.ErrBadRequest("input: decoding: " + err.Error())
	}
	if in.Limit <= 0 {
		in.Limit = 256 * 1024
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.blobs[in.ID]
	if !ok {
		return nil, server.ErrNotFound("blob not found: " + in.ID)
	}
	total := len(data)
	if in.Offset > total {
		in.Offset = total
	}
	end := in.Offset + in.Limit
	eof := false
	if end >= total {
		end = total
		eof = true
	}
	return map[string]any{
		"id":    in.ID,
		"data":  data[in.Offset:end],
		"total": total,
		"eof":   eof,
	}, nil
}

func (b *Block) methodSetTheme(args json.RawMessage) (any, error) {
	var theme map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &theme); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
	}
	if theme == nil {
		theme = map[string]any{}
	}
	theme["type"] = "theme"
	b.mu.Lock()
	b.theme = theme
	for sc := range b.streams {
		select {
		case sc.ch <- streamMsg{kind: streamMsgControl, control: theme}:
		default:
		}
	}
	b.mu.Unlock()
	return map[string]any{}, nil
}

func (b *Block) methodListDir(args json.RawMessage) (any, error) {
	var in struct {
		Path         string `json:"path"`
		IncludeFiles bool   `json:"include_files"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	target := in.Path
	b.mu.Lock()
	base := b.pwd
	if base == "" {
		base = b.opts.Cwd
	}
	b.mu.Unlock()
	if target == "" {
		target = base
	}
	if target == "~" {
		target, _ = os.UserHomeDir()
	} else if strings.HasPrefix(target, "~/") {
		h, _ := os.UserHomeDir()
		target = filepath.Join(h, target[2:])
	} else if !filepath.IsAbs(target) && base != "" {
		target = filepath.Join(base, target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, server.ErrNotFound("cannot read directory: " + err.Error())
	}
	var dirs, files []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		} else if in.IncludeFiles {
			files = append(files, e.Name())
		}
	}
	sort.Strings(dirs)
	sort.Strings(files)
	if dirs == nil {
		dirs = []string{}
	}
	if files == nil {
		files = []string{}
	}
	return map[string]any{
		"path":        target,
		"directories": dirs,
		"files":       files,
	}, nil
}

func (b *Block) methodInputMode(_ json.RawMessage) (any, error) {
	b.mu.Lock()
	m := b.master
	b.mu.Unlock()
	if m != nil {
		if echo, canonical, signals, ok := getPTYInputMode(int(m.Fd())); ok {
			return map[string]any{
				"echo":      echo,
				"canonical": canonical,
				"signals":   signals,
			}, nil
		}
	}
	return map[string]any{
		"echo":      true,
		"canonical": true,
		"signals":   true,
	}, nil
}

func (b *Block) methodDrop(args json.RawMessage) (any, error) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if len(in.Paths) > 0 {
		b.writeInput([]byte(strings.Join(in.Paths, " ")))
	}
	return map[string]any{}, nil
}

func (b *Block) methodUploadBegin(ctx context.Context, args json.RawMessage) (any, error) {
	info, _ := server.CallInfoFromContext(ctx)
	var in struct {
		Ref   string `json:"ref"`
		Name  string `json:"name"`
		Size  int64  `json:"size"`
		Batch string `json:"batch"`
		Index int    `json:"index"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, server.ErrBadRequest("input: decoding: " + err.Error())
	}
	if !strings.HasPrefix(in.Ref, "upload:") {
		return nil, server.ErrBadRequest("input: validating: ref must start with upload:")
	}
	if in.Name == "" {
		return nil, server.ErrBadRequest("input: validating: name is required")
	}
	if info.Ticket == nil {
		return nil, server.ErrInternal(errors.New("ticket issuer unavailable"))
	}
	safeName := filepath.Base(in.Name)
	uid := strings.TrimPrefix(in.Ref, "upload:")
	stateDir := b.stateDir
	if stateDir == "" {
		stateDir = os.TempDir()
	}
	hash := restore.InstanceHash(b.blockID)
	destPath := filepath.Join(stateDir, "uploads", hash, b.blockID, uid, safeName)

	p := &termUploadProvider{
		destPath: destPath,
		onComplete: func(path string) {
			b.mu.Lock()
			delete(b.bytesRefs, in.Ref)
			b.mu.Unlock()
			// Type the absolute path into the terminal as if pasted.
			if encoded, err := b.encodePaste([]byte(path)); err == nil {
				b.writeInput(encoded)
			} else {
				b.writeInput([]byte(path))
			}
		},
	}
	b.mu.Lock()
	if b.bytesRefs == nil {
		b.bytesRefs = map[string]server.DataProvider{}
	}
	b.bytesRefs[in.Ref] = p
	b.mu.Unlock()

	ticket, exp, err := info.Ticket(in.Ref, brand.SubprotocolBytes)
	if err != nil {
		b.mu.Lock()
		delete(b.bytesRefs, in.Ref)
		b.mu.Unlock()
		return nil, err
	}
	return map[string]any{
		"ticket":        ticket,
		"expires_in_ms": exp,
		"path":          destPath,
	}, nil
}

func (b *Block) methodDownloadBegin(ctx context.Context, args json.RawMessage) (any, error) {
	info, _ := server.CallInfoFromContext(ctx)
	var in struct {
		Ref         string `json:"ref"`
		Path        string `json:"path"`
		IfNoneMatch string `json:"if_none_match"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, server.ErrBadRequest("input: decoding: " + err.Error())
	}
	if !strings.HasPrefix(in.Ref, "download:") {
		return nil, server.ErrBadRequest("input: validating: ref must start with download:")
	}
	target := in.Path
	b.mu.Lock()
	base := b.pwd
	if base == "" {
		base = b.opts.Cwd
	}
	b.mu.Unlock()
	if !filepath.IsAbs(target) && base != "" {
		target = filepath.Join(base, target)
	}
	fi, err := os.Stat(target)
	if err != nil {
		return nil, server.ErrNotFound("file not found: " + in.Path)
	}
	if fi.IsDir() {
		return nil, server.ErrBadRequest("path is a directory: " + in.Path)
	}
	ver := fileVersionString(fi)
	if in.IfNoneMatch != "" && in.IfNoneMatch == ver {
		return map[string]any{
			"not_modified": true,
			"path":         target,
			"name":         fi.Name(),
			"size":         fi.Size(),
			"modified_at":  fi.ModTime().UTC().Format(time.RFC3339Nano),
			"version":      ver,
		}, nil
	}
	if info.Ticket == nil {
		return nil, server.ErrInternal(errors.New("ticket issuer unavailable"))
	}
	p := &termDownloadProvider{
		filePath: target,
		onDone: func() {
			b.mu.Lock()
			delete(b.bytesRefs, in.Ref)
			b.mu.Unlock()
		},
	}
	b.mu.Lock()
	if b.bytesRefs == nil {
		b.bytesRefs = map[string]server.DataProvider{}
	}
	b.bytesRefs[in.Ref] = p
	b.mu.Unlock()

	ticket, exp, err := info.Ticket(in.Ref, brand.SubprotocolBytes)
	if err != nil {
		b.mu.Lock()
		delete(b.bytesRefs, in.Ref)
		b.mu.Unlock()
		return nil, err
	}
	return map[string]any{
		"ticket":        ticket,
		"expires_in_ms": exp,
		"path":          target,
		"name":          fi.Name(),
		"size":          fi.Size(),
		"modified_at":   fi.ModTime().UTC().Format(time.RFC3339Nano),
		"version":       ver,
	}, nil
}

func fileVersionString(fi os.FileInfo) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%d:%d", fi.Size(), fi.ModTime().UnixNano(), fi.Mode())
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		fmt.Fprintf(h, ":%d", st.Ino)
	}
	sum := h.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

type termUploadProvider struct {
	destPath   string
	onComplete func(path string)
}

func (u *termUploadProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (server.DetachFunc, error) {
	return func() {}, nil
}
func (u *termUploadProvider) TotalSent() uint64 { return 0 }
func (u *termUploadProvider) RingStart() uint64 { return 0 }

func (u *termUploadProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	if err := stream.WriteEOF(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(u.destPath), 0o700); err != nil {
		return err
	}
	tmp := u.destPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, rerr := server.ReadAllBytes(stream, f)
	cerr := f.Close()
	if rerr != nil {
		_ = os.Remove(tmp)
		return rerr
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	if err := os.Rename(tmp, u.destPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if u.onComplete != nil {
		u.onComplete(u.destPath)
	}
	return nil
}

type termDownloadProvider struct {
	filePath string
	onDone   func()
}

func (d *termDownloadProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (server.DetachFunc, error) {
	return func() {}, nil
}
func (d *termDownloadProvider) TotalSent() uint64 { return 0 }
func (d *termDownloadProvider) RingStart() uint64 { return 0 }

func (d *termDownloadProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	defer d.onDone()
	// Wait for client's empty end-of-input marker.
	_, eof, err := stream.ReadChunk()
	if err == nil && !eof {
		_, _ = server.ReadAllBytes(stream, io.Discard)
	}
	f, err := os.Open(d.filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 32*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			if werr := stream.WriteChunk(buf[:n]); werr != nil {
				return werr
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return stream.WriteEOF()
}
