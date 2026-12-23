package lua

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRev65StdlibExtensions(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript})
	defer rt.Close()

	script := `
-- bit
assert(bit.band(bit.rshift(0x12abcd, 16), 0xff) == 0x12)
assert(bit.bnot(0) == -1)
assert(bit.tohex(0xdeadbeef) == "deadbeef")
assert(bit.tohex(0xab, -4) == "00AB")
assert(bit.bswap(0x01020304) == 0x04030201)

-- utf8
assert(utf8.len("héllo") == 5)
local bad, pos = utf8.len("a\255b")
assert(bad == nil and pos == 2)
assert(utf8.char(65, 233) == "Aé")
local p = utf8.offset("héllo", 3)
assert(p == 4)

-- string.pack / unpack / packsize
local data = string.pack(">I2 s1", 258, "ab")
assert(data == "\1\2\2ab")
local id, name, nextpos = string.unpack(">I2 s1", data)
assert(id == 258 and name == "ab" and nextpos == #data + 1)
assert(string.packsize(">I2 f d") == 14)

-- table.move / pack / unpack
local list = { 10, 20, 30 }
table.move(list, 1, #list, 2)
assert(list[1] == 10 and list[2] == 10 and list[3] == 20 and list[4] == 30)
local pk = table.pack("a", nil, "c")
assert(pk.n == 3 and pk[1] == "a" and pk[3] == "c")

-- buffer
local b = buffer.create(12)
b:writeu8(0, 255)
assert(b:readu8(0) == 255)
local np = b:pack(1, ">I2 s1", 513, "hi")
assert(np == 6)
local v1, v2, np2 = b:unpack(1, ">I2 s1")
assert(v1 == 513 and v2 == "hi" and np2 == 6)
assert(#b == 12)
return "ok"
`
	res, err := rt.LoadString(script, "stdlib.lua")
	if err != nil {
		t.Fatalf("stdlib script failed: %v", err)
	}
	if res.String() != "ok" {
		t.Fatalf("expected ok, got %v", res)
	}
}

func TestRev65RexExtrasAndJSONNull(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript})
	defer rt.Close()
	tmp := t.TempDir()
	target := filepath.Join(tmp, "note.txt")

	script := `
-- rex.json null / array / keep_null
local empty_arr = rex.json.encode(rex.json.array({}))
assert(empty_arr == "[]", "got " .. tostring(empty_arr))
local with_null = rex.json.encode({ a = rex.json.null, b = rex.json.array({ 1, rex.json.null, 3 }) })
local dec = rex.json.decode(with_null, { keep_null = true })
assert(dec.a == rex.json.null, "expected null sentinel for a")
assert(dec.b[2] == rex.json.null, "expected null sentinel for b[2]")
assert(dec.b[3] == 3)

-- rex.text
assert(rex.text.pad("hi", 5) == "hi   ")
assert(rex.text.pad("hi", 5, "right", "0") == "000hi")
assert(rex.text.truncate("abcdef", 4, "..") == "ab..")
assert(rex.text.truncate_left("abcdef", 4, "..") == "..ef")

-- rex.lock
assert(rex.lock.try_lock("k1") == true)
assert(rex.lock.try_lock("k1") == false)
rex.lock.unlock("k1")
assert(rex.lock.with("k1", function() return 42 end) == 42)

-- rex.profile
rex.profile.start({ interval = 0.001 })
local p = rex.profile.stop()
assert(p.duration >= 0 and p.interval == 0.001)
assert(tostring(p):find("samples") ~= nil)

-- rex.fs
local f = "` + filepath.ToSlash(target) + `"
assert(rex.fs.write(f, "hello"))
assert(rex.fs.exists(f) == true)
assert(rex.fs.read(f) == "hello")
local st = rex.fs.stat(f)
assert(st.size == 5 and st.is_dir == false)

-- rex.time_left
assert(rex.time_left() > 0)

-- rex.exec.login_path
assert(type(rex.exec.login_path()) == "string")

return "ok"
`
	res, err := rt.LoadString(script, "extras.lua")
	if err != nil {
		t.Fatalf("extras script failed: %v", err)
	}
	if res.String() != "ok" {
		t.Fatalf("expected ok, got %v", res)
	}
}

func TestRev65ExecKillsProcessGroupOnTimeout(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript})
	defer rt.Close()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := `
local r = rex.exec({ "sh", "-c", "sleep 30 & echo $! > ` + filepath.ToSlash(pidFile) + `; wait" }, { timeout = 0.25 })
assert(r.timed_out == true, "expected timeout")
assert(r.ok == false)
return "ok"
`
	start := time.Now()
	if _, err := rt.LoadString(script, "pgkill.lua"); err != nil {
		t.Fatalf("pgkill script failed: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("exec timeout took too long: %s", time.Since(start))
	}
	data, err := os.ReadFile(pidFile)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		t.Fatalf("expected child pid file, err=%v", err)
	}
}
