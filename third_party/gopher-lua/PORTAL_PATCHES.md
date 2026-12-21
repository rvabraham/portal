# Portal patches to vendored `gopher-lua` v1.1.2

This directory is a locally patched fork of `github.com/yuin/gopher-lua` v1.1.2
to match Lua 5.1 conformance behavior required by Portal (Appendix F §2.16).
Diff against upstream `v1.1.2` when upgrading.

## Summary of patches
- `parse/lexer.go`: hex float literals (`0x1.8`, `0x1p4`), reject malformed numbers (`10and`, `1or`, `1then`, `10a`, `1..2`, `1_000`, bare `0x`, `0x1p`), stop treating leading `0` as octal.
- `utils.go`: `parseNumber` trims `\r\f\v`, rejects `0b*`/`0o*`/`inf`/`nan`/`_`/`0x-`, parses hex ints and hex floats, treats leading-zero decimals as base 10.
- `value.go`: `LNumber.String()` formats `nan`, `inf`, `-inf`, `-0`, exact integers `< 1e14`, and shortest-roundtrip `%g` (`2^63` -> `9.223372036854776e+18`, `1234567890123` -> `1234567890123`); `LNumber.Format` supports `%u`, C-style unsigned `%x`/`%X`/`%o`, raises on NaN `%d`/`%i`, clamps Inf; `LString.Format` coerces numeric strings for all numeric verbs.
- `baselib.go`: `tonumber` checks base `2..36` (`base out of range`), handles bases consistently past `2^64`, delegates base-nil to `parseNumber`; `unpack` checks `too many results to unpack`.
- `tablelib.go` / `table.go`: `table.concat` uses `strings.Builder` (no Lua stack overflow), accepts numeric separator (`L.CheckString(2)` when non-nil); `table.maxn` scans dict for sparse/fractional positive keys; `table.remove(t, 0)` returns `nil`.
- `stringlib.go`: `string.char` bounds-checks `0..255`; `string.format` supports `%u` and checks `%d`/`%i` NaN before `fmt.Sprintf`; `string.gsub` honors `limit <= 0`, accepts numeric replacements, rejects invalid replacement values, uses linear-time `strings.Builder`; `string.gmatch` stores match state in a closure upvalue so saved iterators work standalone; `string.match` returns single `nil` on mismatch; `string.rep` and `string.sub` handle `math.huge`, `-math.huge`, NaN, and 2 GiB cap.
- `pm/pm.go`: support frontier pattern `%f[set]` and treat leading `^` in `gmatch` as literal.
- `mathlib.go`: `math.huge` set to `+Inf` (was `math.MaxFloat64`); per-`LState` deterministic RNG (`_MATH_RAND` registry userdata) for `math.randomseed`/`math.random`; `math.random` raises `interval is empty` when `n < 1` or `max < min`.
- `compile.go`: multi-target assignment (`a, b, c = c, a, b` and `f, a.d = f, d`) evaluates RHS into temp registers before moving locals and only pops `reg` when `valuerk == reg`; generic `for` initializes all 3 hidden loop slots (`for k,v in next, {...}`).
- `vm.go`: `OP_FORPREP` coerces numeric strings for init/limit/step; `callGFunction` rejects yields across C/Go-call boundaries (`pcall`) and outside coroutines.
- `oslib.go`: `os.difftime` accepts optional second argument (defaults to 0).
- `debuglib.go`: `debug.getinfo(math.huge)` returns `nil`; `debug.getlocal` with index `<= 0` returns `nil`.
- `iolib.go`: closing `io.stdin`/`io.stdout`/`io.stderr` returns `nil, "cannot close standard file"`; `file:read(math.huge)` reads to EOF; `file:seek` and `io.open` treat `nil` optional arguments as defaults; `io.lines(name)` raises an error naming the missing file.
