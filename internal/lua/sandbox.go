package lua

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// applySandbox enforces Portal's Lua 5.1 sandbox rules (Appendix C §2 & F §2.16):
//   - io.popen and os.execute always raise errors.
//   - package.loadlib and package.cpath are disabled.
//   - require loads only .lua files beside the entry file (no cwd, no LUA_PATH).
//   - In ModeConfig (init.lua): os.exit, dofile(), loadfile(), io.read, io.lines()
//     with no filename, and io.stdin:read raise errors.
//   - In ModeScript (portal do): os.exit(code) terminates the script like rex.stop(code).
func applySandbox(L *glua.LState, mode RunMode, baseDir string, stopFn func(code int)) {
	// Block os.execute everywhere; guard os.exit in config mode.
	if osMod, ok := L.GetGlobal("os").(*glua.LTable); ok {
		osMod.RawSetString("execute", L.NewFunction(func(L *glua.LState) int {
			L.RaiseError("os.execute is disabled; use rex.exec instead")
			return 0
		}))
		if mode == ModeConfig {
			osMod.RawSetString("exit", L.NewFunction(func(L *glua.LState) int {
				L.RaiseError("os.exit is not allowed in init.lua")
				return 0
			}))
		} else {
			osMod.RawSetString("exit", L.NewFunction(func(L *glua.LState) int {
				code := L.OptInt(1, 0)
				if stopFn != nil {
					stopFn(code)
				}
				return 0
			}))
		}
	}

	// Block io.popen everywhere; guard stdin reads in config mode.
	if ioMod, ok := L.GetGlobal("io").(*glua.LTable); ok {
		ioMod.RawSetString("popen", L.NewFunction(func(L *glua.LState) int {
			L.RaiseError("io.popen is disabled; use rex.exec instead")
			return 0
		}))
		if mode == ModeConfig {
			ioMod.RawSetString("read", L.NewFunction(func(L *glua.LState) int {
				L.RaiseError("reading stdin is not allowed in init.lua")
				return 0
			}))
			origLines := ioMod.RawGetString("lines")
			ioMod.RawSetString("lines", L.NewFunction(func(L *glua.LState) int {
				if L.GetTop() == 0 || L.Get(1) == glua.LNil {
					L.RaiseError("reading stdin is not allowed in init.lua")
					return 0
				}
				L.Push(origLines)
				L.Push(L.Get(1))
				L.Call(1, 1)
				return 1
			}))
			if stdin := ioMod.RawGetString("stdin"); stdin != glua.LNil {
				if mt, ok := L.GetMetatable(stdin).(*glua.LTable); ok {
					if idx, ok := mt.RawGetString("__index").(*glua.LTable); ok {
						origRead := idx.RawGetString("read")
						idx.RawSetString("read", L.NewFunction(func(L *glua.LState) int {
							if L.Get(1) == stdin {
								L.RaiseError("reading stdin is not allowed in init.lua")
								return 0
							}
							nargs := L.GetTop()
							L.Push(origRead)
							for i := 1; i <= nargs; i++ {
								L.Push(L.Get(i))
							}
							L.Call(nargs, glua.MultRet)
							return L.GetTop() - nargs
						}))
						origFileLines := idx.RawGetString("lines")
						idx.RawSetString("lines", L.NewFunction(func(L *glua.LState) int {
							if L.Get(1) == stdin {
								L.RaiseError("reading stdin is not allowed in init.lua")
								return 0
							}
							nargs := L.GetTop()
							L.Push(origFileLines)
							for i := 1; i <= nargs; i++ {
								L.Push(L.Get(i))
							}
							L.Call(nargs, glua.MultRet)
							return L.GetTop() - nargs
						}))
					}
				}
			}
		}
	}

	// Guard no-arg dofile() and loadfile() in config mode (would read stdin).
	if mode == ModeConfig {
		origDofile := L.GetGlobal("dofile")
		L.SetGlobal("dofile", L.NewFunction(func(L *glua.LState) int {
			if L.GetTop() == 0 || L.Get(1) == glua.LNil {
				L.RaiseError("dofile() without a filename is not allowed in init.lua")
				return 0
			}
			fn := L.CheckString(1)
			resolved, err := safeScriptPath(baseDir, fn)
			if err != nil {
				L.RaiseError("%s", err.Error())
				return 0
			}
			L.Push(origDofile)
			L.Push(glua.LString(resolved))
			L.Call(1, glua.MultRet)
			return L.GetTop() - 1
		}))
		origLoadfile := L.GetGlobal("loadfile")
		L.SetGlobal("loadfile", L.NewFunction(func(L *glua.LState) int {
			if L.GetTop() == 0 || L.Get(1) == glua.LNil {
				L.RaiseError("loadfile() without a filename is not allowed in init.lua")
				return 0
			}
			fn := L.CheckString(1)
			resolved, err := safeScriptPath(baseDir, fn)
			if err != nil {
				L.Push(glua.LNil)
				L.Push(glua.LString(err.Error()))
				return 2
			}
			L.Push(origLoadfile)
			L.Push(glua.LString(resolved))
			L.Call(1, 2)
			return 2
		}))
	}

	// Lock down package.loadlib, package.cpath, package.path, and require().
	if pkgMod, ok := L.GetGlobal("package").(*glua.LTable); ok {
		pkgMod.RawSetString("loadlib", L.NewFunction(func(L *glua.LState) int {
			L.RaiseError("package.loadlib is disabled")
			return 0
		}))
		pkgMod.RawSetString("cpath", glua.LString(""))
		if baseDir != "" {
			absBase, _ := filepath.Abs(baseDir)
			pkgMod.RawSetString("path", glua.LString(filepath.Join(absBase, "?.lua")))
		} else {
			pkgMod.RawSetString("path", glua.LString(""))
		}
		// Replace loaders with preload + strict baseDir-only Lua loader.
		loaded := L.GetTable(pkgMod, glua.LString("loaded"))
		loaders := L.NewTable()
		loaders.RawSetInt(1, L.NewFunction(func(L *glua.LState) int {
			name := L.CheckString(1)
			if preload, ok := pkgMod.RawGetString("preload").(*glua.LTable); ok {
				if loader := preload.RawGetString(name); loader != glua.LNil {
					L.Push(loader)
					return 1
				}
			}
			L.Push(glua.LString(fmt.Sprintf("\n\tno field package.preload['%s']", name)))
			return 1
		}))
		loaders.RawSetInt(2, L.NewFunction(func(L *glua.LState) int {
			modName := L.CheckString(1)
			if baseDir == "" {
				L.Push(glua.LString("\n\tno config directory for require"))
				return 1
			}
			rel := strings.ReplaceAll(modName, ".", string(filepath.Separator)) + ".lua"
			target, err := safeRequirePath(baseDir, rel)
			if err != nil {
				L.Push(glua.LString("\n\t" + err.Error()))
				return 1
			}
			fn, err := L.LoadFile(target)
			if err != nil {
				if os.IsNotExist(err) {
					L.Push(glua.LString(fmt.Sprintf("\n\tno file '%s'", target)))
					return 1
				}
				L.RaiseError("error loading module '%s' from file '%s':\n\t%s", modName, target, err.Error())
				return 0
			}
			L.Push(fn)
			return 1
		}))
		pkgMod.RawSetString("loaders", loaders)
		L.SetField(L.Get(glua.RegistryIndex), "_LOADERS", loaders)
		_ = loaded
	}
}

func safeRequirePath(baseDir, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("require path %q escapes module directory", rel)
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	if realBase, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = realBase
	}
	cand := filepath.Clean(filepath.Join(absBase, rel))
	if realCand, err := filepath.EvalSymlinks(cand); err == nil {
		cand = realCand
	}
	if !strings.HasPrefix(cand, absBase+string(filepath.Separator)) {
		return "", fmt.Errorf("require path %q escapes module directory", rel)
	}
	return cand, nil
}

func safeScriptPath(baseDir, name string) (string, error) {
	if baseDir == "" {
		return "", fmt.Errorf("cannot load %q without a config directory", name)
	}
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("path %q escapes config directory", name)
	}
	return safeRequirePath(baseDir, name)
}
