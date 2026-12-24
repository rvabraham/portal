// Package fs implements the com.superlogical.fs block creator: PAX-tar
// upload_begin and download_begin over rex.data.bytes.v1 with empty-marker
// EOF framing, plus drag/drop schema registration.
package fs

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/fsbrowser"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/sdk/filetype"
)

type Creator struct{}

func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string  { return brand.CreatorFS }
func (c *Creator) Title() string { return "Files" }
func (c *Creator) Description() string {
	return "Browse files and transfer files and directories with the client."
}

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{
		{Name: "fs", Flavor: brand.FlavorFS, Title: "File Transfer", Description: "Transfers files and directories as PAX tar streams over rex.data.bytes.v1."},
		{Name: "browser", Flavor: brand.FlavorFSBrowser, Title: "File Browser", Description: "Interactive file browser.", UI: []string{"terminal"}, Drag: true, Drop: []string{"file", "directory"}},
	}
}

func (c *Creator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(brand.CreatorFS)
	if !ok {
		return api
	}
	var parsed struct {
		Events  map[string]json.RawMessage `json:"events"`
		Methods map[string]struct {
			Description  string                    `json:"description"`
			InputSchema  json.RawMessage           `json:"input_schema"`
			OutputSchema json.RawMessage           `json:"output_schema"`
			Action       *server.CreatorActionMeta `json:"action"`
		} `json:"methods"`
		Keys []server.CreatorKey `json:"keys"`
	}
	if err := json.Unmarshal(cr.API, &parsed); err != nil {
		return api
	}
	for k, v := range parsed.Events {
		api.Events[k] = v
	}
	for name, m := range parsed.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name: name, Description: m.Description, Invoke: brand.CreatorFS + "." + name,
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema, Action: m.Action,
		})
	}
	api.Keys = parsed.Keys
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	if flavor != brand.FlavorFS && flavor != brand.FlavorFSBrowser {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts struct {
		WorkingDir string `json:"working_dir"`
	}
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	wd := resolvePath(opts.WorkingDir, "")
	if wd == "" {
		if h, err := os.UserHomeDir(); err == nil {
			wd = h
		} else {
			wd = "."
		}
	}
	blk := &block{
		workDir:   wd,
		isBrowser: flavor == brand.FlavorFSBrowser,
		transfers: map[string]server.DataProvider{},
	}
	return blk, nil
}

type block struct {
	mu        sync.Mutex
	workDir   string
	isBrowser bool
	browser   *fsbrowser.Browser
	emit      func(name string, payload any)
	exited    func(exitCode int, err string)
	transfers map[string]server.DataProvider
}

func (b *block) currentWorkDir() string {
	b.mu.Lock()
	br := b.browser
	wd := b.workDir
	b.mu.Unlock()
	if br != nil {
		return br.Dir()
	}
	return wd
}

func (b *block) Start(ctx context.Context, blockID string) error {
	if !b.isBrowser {
		return nil
	}
	b.mu.Lock()
	emit := b.emit
	exited := b.exited
	b.mu.Unlock()
	var closeFn func()
	if exited != nil {
		closeFn = func() { exited(0, "") }
	}
	br, err := fsbrowser.New(fsbrowser.Options{
		Dir:     b.workDir,
		EmitFn:  emit,
		CloseFn: closeFn,
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.browser = br
	b.mu.Unlock()
	return nil
}

func (b *block) Close(reason string) error {
	b.mu.Lock()
	br := b.browser
	b.browser = nil
	b.mu.Unlock()
	if br != nil {
		br.Close()
	}
	return nil
}

func (b *block) SetEmitter(emit func(name string, payload any)) {
	b.mu.Lock()
	b.emit = emit
	br := b.browser
	b.mu.Unlock()
	if br != nil {
		br.SetEmitter(emit)
	}
}

func (b *block) SetExited(fn func(exitCode int, err string)) {
	b.mu.Lock()
	b.exited = fn
	br := b.browser
	b.mu.Unlock()
	if br != nil && fn != nil {
		br.SetCloseFn(func() { fn(0, "") })
	}
}

func (b *block) openItemsFunc(ctx context.Context, info server.CallInfo) func(items []fsbrowser.Entry, index int) error {
	if info.OpenItems == nil {
		return nil
	}
	return func(entries []fsbrowser.Entry, index int) error {
		openItems := make([]server.OpenItem, len(entries))
		for i, ent := range entries {
			kind := "file"
			if ent.IsDir {
				kind = "directory"
			}
			it := server.OpenItem{
				Kind: kind,
				Name: ent.Name,
				Path: ent.Path,
			}
			if !ent.IsDir {
				sz := ent.Size
				it.Size = &sz
				if mt := filetype.DetectFromName(ent.Name); mt != "" {
					it.MIME = mt
				}
			}
			openItems[i] = it
		}
		_, err := info.OpenItems(ctx, server.OpenItemsRequest{
			Items:   openItems,
			Index:   index,
			Opener:  info.BlockID,
			OwnerID: info.ClientID,
		})
		return err
	}
}

func (b *block) DataRef(id string) (server.DataProvider, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "terminal" && b.browser != nil {
		return b.browser, true
	}
	p, ok := b.transfers[id]
	return p, ok
}

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	info, _ := server.CallInfoFromContext(ctx)
	switch name {
	case "upload_begin":
		var in struct {
			Ref     string `json:"ref"`
			Path    string `json:"path"`
			Roots   int    `json:"roots"`
			Entries int    `json:"entries"`
			Size    int64  `json:"size"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if !strings.HasPrefix(in.Ref, "upload:") {
			return nil, server.ErrBadRequest("input: validating: ref must start with upload:")
		}
		if in.Roots < 1 {
			return nil, server.ErrBadRequest("input: validating: roots must be at least 1")
		}
		dst := resolvePath(in.Path, b.currentWorkDir())
		absDst, err := filepath.Abs(dst)
		if err != nil {
			return nil, server.ErrBadRequest("invalid path: " + err.Error())
		}
		p := &uploadProvider{
			destPath:    absDst,
			destIsDir:   strings.HasSuffix(in.Path, "/") || isExistingDir(absDst),
			expectRoots: in.Roots,
			onDone: func() {
				b.mu.Lock()
				delete(b.transfers, in.Ref)
				br := b.browser
				b.mu.Unlock()
				if br != nil {
					br.Refresh()
				}
			},
		}
		b.mu.Lock()
		b.transfers[in.Ref] = p
		b.mu.Unlock()
		if info.Ticket == nil {
			return nil, server.ErrInternal(errors.New("ticket issuer unavailable"))
		}
		ticket, exp, err := info.Ticket(in.Ref, brand.SubprotocolBytes)
		if err != nil {
			b.mu.Lock()
			delete(b.transfers, in.Ref)
			b.mu.Unlock()
			return nil, err
		}
		return map[string]any{
			"ticket":        ticket,
			"expires_in_ms": exp,
			"path":          absDst,
		}, nil

	case "download_begin":
		var in struct {
			Ref       string   `json:"ref"`
			Paths     []string `json:"paths"`
			Recursive bool     `json:"recursive"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if !strings.HasPrefix(in.Ref, "download:") {
			return nil, server.ErrBadRequest("input: validating: ref must start with download:")
		}
		if len(in.Paths) == 0 {
			return nil, server.ErrBadRequest("input: validating: paths is required")
		}
		var matches []string
		for _, pat := range in.Paths {
			resolved := resolvePath(pat, b.currentWorkDir())
			if strings.ContainsAny(pat, "*?[") {
				ms, err := filepath.Glob(resolved)
				if err != nil || len(ms) == 0 {
					return nil, server.ErrNotFound("no match for " + pat)
				}
				matches = append(matches, ms...)
			} else {
				if _, err := os.Lstat(resolved); err != nil {
					return nil, server.ErrNotFound("not found: " + pat)
				}
				matches = append(matches, resolved)
			}
		}
		var entries int
		var totalSize int64
		for _, m := range matches {
			fi, err := os.Lstat(m)
			if err != nil {
				return nil, server.ErrNotFound("stat failed: " + m)
			}
			if fi.IsDir() {
				if !in.Recursive {
					return nil, server.ErrBadRequest("directory requires recursive: " + m)
				}
				_ = filepath.WalkDir(m, func(p string, d fs.DirEntry, werr error) error {
					if werr != nil {
						return werr
					}
					entries++
					if d.Type().IsRegular() {
						if dfi, err := d.Info(); err == nil {
							totalSize += dfi.Size()
						}
					}
					return nil
				})
			} else {
				entries++
				if fi.Mode().IsRegular() {
					totalSize += fi.Size()
				}
			}
		}
		p := &downloadProvider{
			roots:     matches,
			recursive: in.Recursive,
			onDone: func() {
				b.mu.Lock()
				delete(b.transfers, in.Ref)
				b.mu.Unlock()
			},
		}
		b.mu.Lock()
		b.transfers[in.Ref] = p
		b.mu.Unlock()
		if info.Ticket == nil {
			return nil, server.ErrInternal(errors.New("ticket issuer unavailable"))
		}
		ticket, exp, err := info.Ticket(in.Ref, brand.SubprotocolBytes)
		if err != nil {
			b.mu.Lock()
			delete(b.transfers, in.Ref)
			b.mu.Unlock()
			return nil, err
		}
		return map[string]any{
			"ticket":        ticket,
			"expires_in_ms": exp,
			"roots":         len(matches),
			"entries":       entries,
			"size":          totalSize,
		}, nil

	case "selected":
		b.mu.Lock()
		br := b.browser
		isBrowser := b.isBrowser
		b.mu.Unlock()
		if !isBrowser || br == nil {
			return nil, server.ErrNotSupported("selected is only supported on browser flavor")
		}
		ent, ok := br.Selected()
		if !ok {
			return map[string]any{}, nil
		}
		item := selectedEntryItem(ent)
		return map[string]any{"items": []map[string]any{item}}, nil

	case "drag":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			return map[string]any{}, nil
		}
		var in struct {
			At *struct {
				X int `json:"x"`
				Y int `json:"y"`
			} `json:"at"`
		}
		_ = json.Unmarshal(args, &in)
		x, y := 0, 0
		if in.At != nil {
			x, y = in.At.X, in.At.Y
		}
		items := br.Drag(x, y)
		if len(items) == 0 {
			return map[string]any{}, nil
		}
		return map[string]any{"items": items}, nil

	case "drop":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			return map[string]any{}, nil
		}
		var in struct {
			Items []fsbrowser.DragItem `json:"items"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sends, err := br.Drop(in.Items)
		if err != nil {
			return nil, err
		}
		if len(sends) == 0 {
			return map[string]any{}, nil
		}
		return map[string]any{"send": sends}, nil

	case "capture", "format":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			if name == "format" {
				return map[string]any{"content": ""}, nil
			}
			return nil, server.ErrNotFound("unknown method: capture")
		}
		var in struct {
			Format string `json:"format"`
			Unwrap bool   `json:"unwrap"`
			Trim   bool   `json:"trim"`
		}
		_ = json.Unmarshal(args, &in)
		raw, err := br.Capture(in.Format, in.Unwrap, in.Trim)
		if err != nil {
			return nil, err
		}
		return map[string]any{"content": string(raw)}, nil

	case "input":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			return nil, server.ErrNotFound("unknown method: input")
		}
		var in struct {
			Data  string `json:"data"`
			Text  string `json:"text"`
			Paste bool   `json:"paste"`
		}
		_ = json.Unmarshal(args, &in)
		s := in.Data
		if s == "" {
			s = in.Text
		}
		br.HandleInputWithOpen(s, b.openItemsFunc(ctx, info))
		return map[string]any{}, nil

	case "send_key":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			return nil, server.ErrNotFound("unknown method: send_key")
		}
		var in struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(args, &in)
		br.HandleKeyWithOpen(in.Key, b.openItemsFunc(ctx, info))
		return map[string]any{}, nil

	case "resize":
		b.mu.Lock()
		br := b.browser
		b.mu.Unlock()
		if br == nil {
			return nil, server.ErrNotFound("unknown method: resize")
		}
		var in struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		_ = json.Unmarshal(args, &in)
		if err := br.Resize(in.Cols, in.Rows); err != nil {
			return nil, err
		}
		return map[string]any{}, nil

	default:
		if res, handled, err := b.handleRev65BrowserMethod(ctx, info, name, args); handled {
			return res, err
		}
		return nil, server.ErrNotFound("unknown method: " + name)
	}
}

type uploadProvider struct {
	destPath    string
	destIsDir   bool
	expectRoots int
	onDone      func()
}

func (u *uploadProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (server.DetachFunc, error) {
	return func() {}, nil
}
func (u *uploadProvider) TotalSent() uint64 { return 0 }
func (u *uploadProvider) RingStart() uint64 { return 0 }

func (u *uploadProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	defer u.onDone()
	// Server has nothing to send first; emit empty marker immediately (per oracle proxy trace).
	if err := stream.WriteEOF(); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	readErrCh := make(chan error, 1)
	go func() {
		_, err := server.ReadAllBytes(stream, pw)
		_ = pw.CloseWithError(err)
		readErrCh <- err
	}()
	extractErr := extractPAXTar(pr, u.destPath, u.destIsDir, u.expectRoots)
	_ = pr.Close()
	readErr := <-readErrCh
	if readErr != nil {
		return readErr
	}
	return extractErr
}

func extractPAXTar(r io.Reader, destPath string, destIsDir bool, expectRoots int) error {
	tr := tar.NewReader(r)
	stageDir := ""
	baseDir := destPath
	if !destIsDir {
		baseDir = filepath.Dir(destPath)
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(baseDir, ".portal-cp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	var rootNames []string
	rootSeen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(hdr.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("unsafe tar entry path: %q", hdr.Name)
		}
		top := strings.SplitN(clean, string(filepath.Separator), 2)[0]
		if !rootSeen[top] {
			rootSeen[top] = true
			rootNames = append(rootNames, top)
		}
		target := filepath.Join(stageDir, clean)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, fs.FileMode(hdr.Mode)&0o777); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
	if !destIsDir {
		if len(rootNames) != 1 {
			return fmt.Errorf("expected 1 root entry for file destination, got %d", len(rootNames))
		}
		return os.Rename(filepath.Join(stageDir, rootNames[0]), destPath)
	}
	for _, rn := range rootNames {
		dst := filepath.Join(destPath, rn)
		_ = os.RemoveAll(dst)
		if err := os.Rename(filepath.Join(stageDir, rn), dst); err != nil {
			return err
		}
	}
	return nil
}

type downloadProvider struct {
	roots     []string
	recursive bool
	onDone    func()
}

func (d *downloadProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (server.DetachFunc, error) {
	return func() {}, nil
}
func (d *downloadProvider) TotalSent() uint64 { return 0 }
func (d *downloadProvider) RingStart() uint64 { return 0 }

func (d *downloadProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	defer d.onDone()
	// Wait for client's empty end-of-input marker (per oracle proxy trace).
	if _, eof, err := stream.ReadChunk(); err != nil || !eof {
		// Drain if any stray bytes arrived before EOF.
		if err == nil && !eof {
			_, _ = server.ReadAllBytes(stream, io.Discard)
		}
	}
	sw := &bytesStreamWriter{s: stream}
	tw := tar.NewWriter(sw)
	for _, root := range d.roots {
		if err := writePathToTar(tw, root, d.recursive); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return stream.WriteEOF()
}

type bytesStreamWriter struct {
	s server.BytesStream
}

func (w *bytesStreamWriter) Write(p []byte) (int, error) {
	if err := w.s.WriteChunk(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func writePathToTar(tw *tar.Writer, root string, recursive bool) error {
	rootBase := filepath.Base(root)
	parent := filepath.Dir(root)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(parent, p)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = rootBase
		}
		rel = filepath.ToSlash(rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		var link string
		if fi.Mode()&os.ModeSymlink != 0 {
			link, _ = os.Readlink(p)
		}
		hdr, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		hdr.Name = rel
		hdr.Format = tar.FormatPAX
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(tw, f)
			_ = f.Close()
			if cerr != nil {
				return cerr
			}
		}
		if fi.IsDir() && !recursive {
			return filepath.SkipDir
		}
		return nil
	})
}

func selectedEntryItem(ent fsbrowser.Entry) map[string]any {
	kind := "file"
	switch {
	case ent.IsLink:
		kind = "link"
	case ent.IsDir:
		kind = "directory"
	case ent.Mode&os.ModeType != 0:
		kind = "other"
	}
	item := map[string]any{
		"kind": kind,
		"name": ent.Name,
		"path": ent.Path,
	}
	if kind == "other" {
		return item
	}
	// Resolve link target metadata without triggering cloud downloads.
	targetPath := ent.Path
	targetDir := ent.IsDir
	targetSize := ent.Size
	targetMod := ent.ModTime
	if ent.IsLink {
		if fi, err := os.Stat(ent.Path); err == nil {
			targetDir = fi.IsDir()
			targetSize = fi.Size()
			targetMod = fi.ModTime()
			if rp, rerr := filepath.EvalSymlinks(ent.Path); rerr == nil {
				targetPath = rp
			}
		} else {
			if mt := filetype.DetectFromName(ent.Name); mt != "" {
				item["mime"] = mt
			}
			return item
		}
	}
	if targetDir {
		item["mime"] = filetype.DirectoryMIME
	} else {
		if mt := detectLocalOrNameMIME(targetPath, ent.Name); mt != "" {
			item["mime"] = mt
		}
		item["size"] = targetSize
	}
	if !targetMod.IsZero() {
		item["modified_at"] = targetMod.UTC().Format(time.RFC3339)
	}
	return item
}

func detectLocalOrNameMIME(path, name string) string {
	// Always prefer name-only if the file cannot be read cleanly.
	if mt, err := filetype.Detect(path); err == nil && mt != "" {
		return mt
	}
	return filetype.DetectFromName(name)
}

func resolvePath(p, base string) string {
	if p == "" {
		return base
	}
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	if filepath.IsAbs(p) {
		return p
	}
	if base != "" {
		return filepath.Join(base, p)
	}
	return p
}

func isExistingDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// WritePAXTar streams the given local file/directory paths as a PAX-format tar to w.
func WritePAXTar(w io.Writer, paths []string, recursive bool) (roots, entries int, size int64, err error) {
	roots = len(paths)
	tw := tar.NewWriter(w)
	for _, p := range paths {
		if err := filepath.WalkDir(p, func(cur string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			entries++
			if d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					size += fi.Size()
				}
			}
			if d.IsDir() && !recursive {
				return filepath.SkipDir
			}
			return nil
		}); err != nil {
			return 0, 0, 0, err
		}
		if err := writePathToTar(tw, p, recursive); err != nil {
			return 0, 0, 0, err
		}
	}
	if err := tw.Close(); err != nil {
		return 0, 0, 0, err
	}
	return roots, entries, size, nil
}

// ExtractPAXTar extracts a PAX tar stream from r into destPath.
func ExtractPAXTar(r io.Reader, destPath string, destIsDir bool, expectRoots int) error {
	return extractPAXTar(r, destPath, destIsDir, expectRoots)
}
