package lua

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	glua "github.com/yuin/gopher-lua"
)

type execResult struct {
	Code     int
	Signal   string
	Stdout   string
	Stderr   string
	TimedOut bool
}

func (r execResult) toTable(L *glua.LState) *glua.LTable {
	t := L.NewTable()
	t.RawSetString("code", glua.LNumber(r.Code))
	if r.Signal != "" {
		t.RawSetString("signal", glua.LString(r.Signal))
	}
	t.RawSetString("stdout", glua.LString(r.Stdout))
	t.RawSetString("stderr", glua.LString(r.Stderr))
	t.RawSetString("timed_out", glua.LBool(r.TimedOut))
	t.RawSetString("ok", glua.LBool(r.Code == 0 && !r.TimedOut))
	return t
}

type procHandle struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	done     chan struct{}
	res      execResult
	timedOut bool
	detached bool
}

func (p *procHandle) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *procHandle) kill(sig syscall.Signal) {
	p.mu.Lock()
	proc := p.cmd.Process
	p.mu.Unlock()
	if proc != nil {
		switch sig {
		case syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGKILL:
			if err := syscall.Kill(-proc.Pid, sig); err == nil {
				return
			}
		}
		_ = proc.Signal(sig)
	}
}

func (p *procHandle) wait(timeout time.Duration) (execResult, bool) {
	if timeout <= 0 {
		<-p.done
		return p.res, true
	}
	select {
	case <-p.done:
		return p.res, true
	case <-time.After(timeout):
		return execResult{}, false
	}
}

func parseArgv(L *glua.LState, idx int) ([]string, error) {
	tbl := L.CheckTable(idx)
	n := tbl.Len()
	if n == 0 {
		return nil, errors.New("rex.exec: argv must be a non-empty list of strings")
	}
	argv := make([]string, n)
	for i := 1; i <= n; i++ {
		s, ok := tbl.RawGetInt(i).(glua.LString)
		if !ok {
			return nil, errors.New("rex.exec: argv elements must be strings")
		}
		argv[i-1] = string(s)
	}
	return argv, nil
}

func parseSignal(lv glua.LValue) syscall.Signal {
	switch v := lv.(type) {
	case *glua.LNilType:
		return syscall.SIGTERM
	case glua.LNumber:
		return syscall.Signal(int(v))
	case glua.LString:
		switch strings.ToUpper(string(v)) {
		case "SIGTERM", "TERM":
			return syscall.SIGTERM
		case "SIGKILL", "KILL":
			return syscall.SIGKILL
		case "SIGINT", "INT":
			return syscall.SIGINT
		case "SIGHUP", "HUP":
			return syscall.SIGHUP
		case "SIGQUIT", "QUIT":
			return syscall.SIGQUIT
		}
		if n, err := strconv.Atoi(string(v)); err == nil {
			return syscall.Signal(n)
		}
	}
	return syscall.SIGTERM
}

type execOpts struct {
	cwd        string
	env        []string
	stdinData  string
	keepStdin  bool
	dropStdout bool
	dropStderr bool
	timeout    time.Duration
	detached   bool
	warnings   []string
}

func parseExecOpts(opts *glua.LTable) execOpts {
	var o execOpts
	if opts == nil {
		return o
	}
	clearEnv := false
	if v, ok := opts.RawGetString("clear_env").(glua.LBool); ok && bool(v) {
		clearEnv = true
	}
	envMap := map[string]string{}
	if !clearEnv {
		for _, kv := range os.Environ() {
			if eq := strings.IndexByte(kv, '='); eq > 0 {
				envMap[kv[:eq]] = kv[eq+1:]
			}
		}
	}
	if cwd, ok := opts.RawGetString("cwd").(glua.LString); ok {
		o.cwd = string(cwd)
	}
	if envTbl, ok := opts.RawGetString("env").(*glua.LTable); ok {
		envTbl.ForEach(func(k, v glua.LValue) {
			ks, ok := k.(glua.LString)
			if !ok {
				return
			}
			switch vt := v.(type) {
			case glua.LBool:
				if !bool(vt) {
					delete(envMap, string(ks))
				}
			case glua.LString:
				envMap[string(ks)] = string(vt)
			case glua.LNumber:
				envMap[string(ks)] = vt.String()
			}
		})
	}
	o.env = make([]string, 0, len(envMap))
	for k, v := range envMap {
		o.env = append(o.env, k+"="+v)
	}
	switch s := opts.RawGetString("stdin").(type) {
	case glua.LString:
		o.stdinData = string(s)
	case glua.LBool:
		o.keepStdin = bool(s)
	}
	if v, ok := opts.RawGetString("stdout").(glua.LBool); ok && !bool(v) {
		o.dropStdout = true
	}
	if v, ok := opts.RawGetString("stderr").(glua.LBool); ok && !bool(v) {
		o.dropStderr = true
	}
	if v, ok := opts.RawGetString("detach").(glua.LBool); ok {
		o.detached = bool(v)
	}
	if v, ok := opts.RawGetString("timeout").(glua.LNumber); ok {
		f := float64(v)
		if !math.IsInf(f, 1) && !math.IsNaN(f) && f > 0 {
			o.timeout = time.Duration(f * float64(time.Second))
		}
	}
	opts.ForEach(func(k, _ glua.LValue) {
		ks, ok := k.(glua.LString)
		if !ok {
			return
		}
		switch string(ks) {
		case "cwd", "env", "clear_env", "stdin", "stdout", "stderr", "timeout", "text", "detach":
		default:
			o.warnings = append(o.warnings, "unknown rex.exec option "+string(ks))
		}
	})
	return o
}

func startProcess(argv []string, opts execOpts) (*procHandle, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if opts.cwd != "" {
		cmd.Dir = opts.cwd
	}
	if opts.env != nil {
		cmd.Env = opts.env
	}
	ph := &procHandle{
		cmd:      cmd,
		done:     make(chan struct{}),
		detached: opts.detached,
	}
	if opts.keepStdin {
		pipe, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		ph.stdin = pipe
	} else if opts.stdinData != "" {
		cmd.Stdin = strings.NewReader(opts.stdinData)
	}
	if !opts.dropStdout {
		cmd.Stdout = &ph.stdout
	}
	if !opts.dropStderr {
		cmd.Stderr = &ph.stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var timer *time.Timer
	var killTimer *time.Timer
	var exited bool
	if opts.timeout > 0 {
		timer = time.AfterFunc(opts.timeout, func() {
			ph.mu.Lock()
			if exited {
				ph.mu.Unlock()
				return
			}
			ph.timedOut = true
			ph.mu.Unlock()
			ph.kill(syscall.SIGTERM)
			ph.mu.Lock()
			if !exited {
				killTimer = time.AfterFunc(2*time.Second, func() {
					ph.kill(syscall.SIGKILL)
				})
			}
			ph.mu.Unlock()
		})
	}
	go func() {
		err := cmd.Wait()
		if timer != nil {
			timer.Stop()
		}
		ph.mu.Lock()
		exited = true
		kt := killTimer
		res := execResult{
			Stdout:   ph.stdout.String(),
			Stderr:   ph.stderr.String(),
			TimedOut: ph.timedOut,
		}
		ph.mu.Unlock()
		if kt != nil {
			kt.Stop()
		}
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
					if ws.Signaled() {
						res.Code = -1
						res.Signal = ws.Signal().String()
					} else {
						res.Code = ws.ExitStatus()
					}
				} else {
					res.Code = ee.ExitCode()
				}
			} else {
				res.Code = -1
			}
		}
		ph.res = res
		close(ph.done)
	}()
	return ph, nil
}

func (r *Runtime) execSync(argv []string, opts execOpts) (execResult, error) {
	ph, err := startProcess(argv, opts)
	if err != nil {
		return execResult{}, err
	}
	res, _ := ph.wait(0)
	return res, nil
}

func (r *Runtime) registerExec(rex *glua.LTable) {
	L := r.L
	execTbl := L.NewTable()
	execMT := L.NewTable()
	execMT.RawSetString("__call", L.NewFunction(func(L *glua.LState) int {
		argv, err := parseArgv(L, 2)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		var optsTbl *glua.LTable
		if L.GetTop() >= 3 {
			optsTbl = L.OptTable(3, nil)
		}
		opts := parseExecOpts(optsTbl)
		for _, w := range opts.warnings {
			r.addDiag("warning", w, "")
		}
		res, err := r.execSync(argv, opts)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(res.toTable(L))
		return 1
	}))
	L.SetMetatable(execTbl, execMT)

	execTbl.RawSetString("start", L.NewFunction(func(L *glua.LState) int {
		argv, err := parseArgv(L, 1)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		opts := parseExecOpts(L.OptTable(2, nil))
		for _, w := range opts.warnings {
			r.addDiag("warning", w, "")
		}
		ph, err := startProcess(argv, opts)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		if !ph.detached {
			r.trackProc(ph)
		}
		L.Push(r.wrapProcHandle(ph))
		return 1
	}))

	execTbl.RawSetString("session", L.NewFunction(func(L *glua.LState) int {
		if r.inLoad && r.mode == ModeConfig {
			r.addDiag("warning", "rex.exec.session cannot run at config load time", r.callerSource(L))
			L.Push(glua.LNil)
			L.Push(glua.LString("rex.exec.session cannot run at config load time"))
			return 2
		}
		argv, err := parseArgv(L, 1)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		var optsMap map[string]any
		if tbl := L.OptTable(2, nil); tbl != nil {
			if v, err := ToJSONValue(tbl); err == nil {
				optsMap, _ = v.(map[string]any)
			}
		}
		if r.host != nil {
			if res, err := r.host.ExecSession(context.Background(), r.curCtx.SessionID, argv, optsMap); err != nil {
				L.Push(glua.LNil)
				L.Push(glua.LString(err.Error()))
				return 2
			} else {
				L.Push(FromJSONValue(L, res))
				return 1
			}
		}
		L.Push(glua.LNil)
		L.Push(glua.LString("no session available"))
		return 2
	}))

	execTbl.RawSetString("login_path", L.NewFunction(func(L *glua.LState) int {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, shell, "-l", "-c", `printf %s "$PATH"`)
		out, err := cmd.Output()
		if err != nil || len(out) == 0 {
			L.Push(glua.LString(os.Getenv("PATH")))
			return 1
		}
		L.Push(glua.LString(string(out)))
		return 1
	}))

	rex.RawSetString("exec", execTbl)
}

func (r *Runtime) wrapProcHandle(ph *procHandle) *glua.LUserData {
	L := r.L
	ud := L.NewUserData()
	ud.Value = ph
	mt := L.NewTable()
	methods := map[string]glua.LGFunction{
		"wait": func(L *glua.LState) int {
			var timeout time.Duration
			if L.GetTop() >= 2 && L.Get(2) != glua.LNil {
				sec := float64(L.CheckNumber(2))
				if !math.IsInf(sec, 1) && sec > 0 {
					timeout = time.Duration(sec * float64(time.Second))
				}
			}
			res, ok := ph.wait(timeout)
			if !ok {
				L.Push(glua.LNil)
				L.Push(glua.LString("timeout"))
				return 2
			}
			L.Push(res.toTable(L))
			return 1
		},
		"write": func(L *glua.LState) int {
			data := L.CheckString(2)
			if ph.stdin == nil {
				L.Push(glua.LNil)
				L.Push(glua.LString("stdin is not open"))
				return 2
			}
			if _, err := io.WriteString(ph.stdin, data); err != nil {
				L.Push(glua.LNil)
				L.Push(glua.LString(err.Error()))
				return 2
			}
			L.Push(glua.LTrue)
			return 1
		},
		"close_stdin": func(L *glua.LState) int {
			if ph.stdin != nil {
				_ = ph.stdin.Close()
				ph.stdin = nil
			}
			L.Push(glua.LTrue)
			return 1
		},
		"kill": func(L *glua.LState) int {
			sig := parseSignal(L.Get(2))
			ph.kill(sig)
			L.Push(glua.LTrue)
			return 1
		},
		"running": func(L *glua.LState) int {
			L.Push(glua.LBool(ph.running()))
			return 1
		},
	}
	mt.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		key := L.CheckString(2)
		if key == "pid" {
			if ph.cmd.Process != nil {
				L.Push(glua.LNumber(ph.cmd.Process.Pid))
			} else {
				L.Push(glua.LNil)
			}
			return 1
		}
		if fn, ok := methods[key]; ok {
			L.Push(L.NewFunction(fn))
			return 1
		}
		L.Push(glua.LNil)
		return 1
	}))
	L.SetMetatable(ud, mt)
	return ud
}
