package lua

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	glua "github.com/yuin/gopher-lua"
)

const fsDeadline = 250 * time.Millisecond

// ExtrasHooks lets host runtimes (e.g. luablock) connect draw guards and deadlines.
type ExtrasHooks struct {
	InDraw   func() bool
	TimeLeft func() time.Duration
}

// RegisterJSONExtras installs rex.json.null, rex.json.array, and keep_null decoding support.
func RegisterJSONExtras(L *glua.LState, jsonTbl *glua.LTable) {
	jsonTbl.RawSetString("null", NewJSONNull(L))
	jsonTbl.RawSetString("array", L.NewFunction(func(L *glua.LState) int {
		var tbl *glua.LTable
		if L.GetTop() >= 1 && L.Get(1) != glua.LNil {
			tbl = L.CheckTable(1)
		} else {
			tbl = L.NewTable()
		}
		ud := L.NewUserData()
		ud.Value = &jsonArrayWrapper{tbl: tbl}
		L.Push(ud)
		return 1
	}))
	jsonTbl.RawSetString("encode", L.NewFunction(func(L *glua.LState) int {
		indent := false
		if opts := L.OptTable(2, nil); opts != nil {
			indent = glua.LVAsBool(opts.RawGetString("indent"))
		}
		b, err := EncodeJSON(L.Get(1), indent)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(string(b)))
		return 1
	}))
	jsonTbl.RawSetString("decode", L.NewFunction(func(L *glua.LState) int {
		text := L.CheckString(1)
		keepNull := false
		if opts := L.OptTable(2, nil); opts != nil {
			keepNull = glua.LVAsBool(opts.RawGetString("keep_null"))
		}
		v, err := DecodeJSONOpts(L, text, keepNull)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(v)
		return 1
	}))
}

func runWithFSDeadline(fn func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), fsDeadline)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- fn()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("rex.fs: timed out after %s", fsDeadline)
	}
}

// RegisterExtras installs rex.fs, rex.profile, rex.lock, rex.text, and rex.time_left.
func RegisterExtras(L *glua.LState, rex *glua.LTable, hooks ExtrasHooks) {
	checkNotDraw := func(L *glua.LState, name string) {
		if hooks.InDraw != nil && hooks.InDraw() {
			L.RaiseError("%s cannot be called inside draw/render", name)
		}
	}

	// rex.fs (250ms deadline cap, blocked in draw/render)
	fsTbl := L.NewTable()
	fsTbl.RawSetString("read", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.read")
		path := L.CheckString(1)
		var data []byte
		err := runWithFSDeadline(func() error {
			var rerr error
			data, rerr = os.ReadFile(path)
			return rerr
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(string(data)))
		return 1
	}))
	fsTbl.RawSetString("write", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.write")
		path := L.CheckString(1)
		content := L.CheckString(2)
		err := runWithFSDeadline(func() error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, []byte(content), 0o644)
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))
	fsTbl.RawSetString("mkdir", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.mkdir")
		path := L.CheckString(1)
		err := runWithFSDeadline(func() error {
			return os.MkdirAll(path, 0o755)
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))
	fsTbl.RawSetString("remove", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.remove")
		path := L.CheckString(1)
		err := runWithFSDeadline(func() error {
			return os.RemoveAll(path)
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))
	fsTbl.RawSetString("rename", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.rename")
		oldPath := L.CheckString(1)
		newPath := L.CheckString(2)
		err := runWithFSDeadline(func() error {
			return os.Rename(oldPath, newPath)
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))
	fsTbl.RawSetString("exists", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.exists")
		path := L.CheckString(1)
		exists := false
		_ = runWithFSDeadline(func() error {
			_, err := os.Stat(path)
			exists = err == nil
			return nil
		})
		L.Push(glua.LBool(exists))
		return 1
	}))
	fsTbl.RawSetString("stat", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.stat")
		path := L.CheckString(1)
		var fi os.FileInfo
		err := runWithFSDeadline(func() error {
			var serr error
			fi, serr = os.Stat(path)
			return serr
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		t := L.NewTable()
		t.RawSetString("name", glua.LString(fi.Name()))
		t.RawSetString("size", glua.LNumber(fi.Size()))
		t.RawSetString("is_dir", glua.LBool(fi.IsDir()))
		t.RawSetString("mtime", glua.LNumber(fi.ModTime().Unix()))
		t.RawSetString("mode", glua.LNumber(fi.Mode().Perm()))
		L.Push(t)
		return 1
	}))
	fsTbl.RawSetString("list", L.NewFunction(func(L *glua.LState) int {
		checkNotDraw(L, "rex.fs.list")
		path := L.OptString(1, ".")
		var entries []os.DirEntry
		err := runWithFSDeadline(func() error {
			var rerr error
			entries, rerr = os.ReadDir(path)
			return rerr
		})
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		out := L.NewTable()
		for i, e := range entries {
			row := L.NewTable()
			row.RawSetString("name", glua.LString(e.Name()))
			row.RawSetString("is_dir", glua.LBool(e.IsDir()))
			out.RawSetInt(i+1, row)
		}
		L.Push(out)
		return 1
	}))
	fsTbl.RawSetString("cwd", L.NewFunction(func(L *glua.LState) int {
		cwd, err := os.Getwd()
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(cwd))
		return 1
	}))
	fsTbl.RawSetString("home", L.NewFunction(func(L *glua.LState) int {
		h, _ := os.UserHomeDir()
		L.Push(glua.LString(h))
		return 1
	}))
	fsTbl.RawSetString("join", L.NewFunction(func(L *glua.LState) int {
		parts := make([]string, 0, L.GetTop())
		for i := 1; i <= L.GetTop(); i++ {
			parts = append(parts, L.CheckString(i))
		}
		L.Push(glua.LString(filepath.Join(parts...)))
		return 1
	}))
	fsTbl.RawSetString("dirname", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LString(filepath.Dir(L.CheckString(1))))
		return 1
	}))
	fsTbl.RawSetString("basename", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LString(filepath.Base(L.CheckString(1))))
		return 1
	}))
	rex.RawSetString("fs", fsTbl)

	// rex.profile
	type profileState struct {
		running  bool
		start    time.Time
		interval time.Duration
	}
	ps := &profileState{}
	profTbl := L.NewTable()
	profTbl.RawSetString("start", L.NewFunction(func(L *glua.LState) int {
		if ps.running {
			L.RaiseError("rex.profile.start: profile already running")
			return 0
		}
		interval := time.Millisecond
		if opts := L.OptTable(1, nil); opts != nil {
			if n, ok := opts.RawGetString("interval").(glua.LNumber); ok {
				sec := float64(n)
				if sec < 0.0001 {
					sec = 0.0001
				}
				interval = time.Duration(sec * float64(time.Second))
			}
		}
		ps.running = true
		ps.start = time.Now()
		ps.interval = interval
		return 0
	}))
	profTbl.RawSetString("stop", L.NewFunction(func(L *glua.LState) int {
		if !ps.running {
			L.Push(glua.LNil)
			return 1
		}
		dur := time.Since(ps.start).Seconds()
		iv := ps.interval.Seconds()
		ps.running = false
		res := L.NewTable()
		res.RawSetString("duration", glua.LNumber(dur))
		res.RawSetString("interval", glua.LNumber(iv))
		res.RawSetString("samples", glua.LNumber(0))
		res.RawSetString("dropped", glua.LNumber(0))
		res.RawSetString("lines", L.NewTable())
		res.RawSetString("functions", L.NewTable())
		mt := L.NewTable()
		mt.RawSetString("__tostring", L.NewFunction(func(L *glua.LState) int {
			L.Push(glua.LString(fmt.Sprintf("0 samples in %.2f s, each for %.1f ms", dur, iv*1000)))
			return 1
		}))
		L.SetMetatable(res, mt)
		L.Push(res)
		return 1
	}))
	rex.RawSetString("profile", profTbl)

	// rex.lock
	var lockMu sync.Mutex
	locks := map[string]bool{}
	lockTbl := L.NewTable()
	lockTbl.RawSetString("try_lock", L.NewFunction(func(L *glua.LState) int {
		key := L.CheckString(1)
		lockMu.Lock()
		defer lockMu.Unlock()
		if locks[key] {
			L.Push(glua.LFalse)
			return 1
		}
		locks[key] = true
		L.Push(glua.LTrue)
		return 1
	}))
	lockTbl.RawSetString("unlock", L.NewFunction(func(L *glua.LState) int {
		key := L.CheckString(1)
		lockMu.Lock()
		delete(locks, key)
		lockMu.Unlock()
		return 0
	}))
	lockTbl.RawSetString("with", L.NewFunction(func(L *glua.LState) int {
		key := L.CheckString(1)
		fn := L.CheckFunction(2)
		lockMu.Lock()
		if locks[key] {
			lockMu.Unlock()
			L.Push(glua.LNil)
			L.Push(glua.LString("locked"))
			return 2
		}
		locks[key] = true
		lockMu.Unlock()
		defer func() {
			lockMu.Lock()
			delete(locks, key)
			lockMu.Unlock()
		}()
		err := L.CallByParam(glua.P{Fn: fn, NRet: 1, Protect: true})
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		return 1
	}))
	rex.RawSetString("lock", lockTbl)

	// rex.text
	textTbl := L.NewTable()
	textTbl.RawSetString("pad", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		width := L.CheckInt(2)
		align := L.OptString(3, "left")
		fill := L.OptString(4, " ")
		if fill == "" {
			fill = " "
		}
		fr, _ := utf8.DecodeRuneInString(fill)
		cur := utf8.RuneCountInString(s)
		if cur >= width {
			L.Push(glua.LString(s))
			return 1
		}
		padCount := width - cur
		switch align {
		case "right":
			L.Push(glua.LString(strings.Repeat(string(fr), padCount) + s))
		case "center":
			left := padCount / 2
			right := padCount - left
			L.Push(glua.LString(strings.Repeat(string(fr), left) + s + strings.Repeat(string(fr), right)))
		default:
			L.Push(glua.LString(s + strings.Repeat(string(fr), padCount)))
		}
		return 1
	}))
	textTbl.RawSetString("truncate", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		width := L.CheckInt(2)
		ellipsis := L.OptString(3, "…")
		runes := []rune(s)
		if len(runes) <= width {
			L.Push(glua.LString(s))
			return 1
		}
		if width <= 0 {
			L.Push(glua.LString(""))
			return 1
		}
		er := []rune(ellipsis)
		if len(er) >= width {
			L.Push(glua.LString(string(er[:width])))
			return 1
		}
		L.Push(glua.LString(string(runes[:width-len(er)]) + ellipsis))
		return 1
	}))
	textTbl.RawSetString("truncate_left", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		width := L.CheckInt(2)
		ellipsis := L.OptString(3, "…")
		runes := []rune(s)
		if len(runes) <= width {
			L.Push(glua.LString(s))
			return 1
		}
		if width <= 0 {
			L.Push(glua.LString(""))
			return 1
		}
		er := []rune(ellipsis)
		if len(er) >= width {
			L.Push(glua.LString(string(er[:width])))
			return 1
		}
		keep := width - len(er)
		L.Push(glua.LString(ellipsis + string(runes[len(runes)-keep:])))
		return 1
	}))
	rex.RawSetString("text", textTbl)

	// rex.time_left
	rex.RawSetString("time_left", L.NewFunction(func(L *glua.LState) int {
		if hooks.TimeLeft == nil {
			L.Push(glua.LNumber(math.Inf(1)))
			return 1
		}
		d := hooks.TimeLeft()
		if d < 0 {
			d = 0
		}
		L.Push(glua.LNumber(d.Seconds()))
		return 1
	}))
}

// SortedKeys returns sorted keys of a string map (helper used by tests/stats).
func SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
