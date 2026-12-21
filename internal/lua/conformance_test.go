package lua

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	glua "github.com/yuin/gopher-lua"
)

func evalLua(t *testing.T, code string) {
	t.Helper()
	L := glua.NewState()
	defer L.Close()
	if err := L.DoString(code); err != nil {
		t.Fatalf("lua error:\n%v\ncode:\n%s", err, code)
	}
}

func evalLuaExpectErr(t *testing.T, code, substr string) {
	t.Helper()
	L := glua.NewState()
	defer L.Close()
	err := L.DoString(code)
	if err == nil {
		t.Fatalf("expected error containing %q, got nil\ncode:\n%s", substr, code)
	}
	if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(substr)) {
		t.Fatalf("expected error containing %q, got: %v\ncode:\n%s", substr, err, code)
	}
}

// TestLua51CoreConformance exercises a broad subset of Lua 5.1 semantics.
func TestLua51CoreConformance(t *testing.T) {
	cases := []struct {
		name string
		code string
	}{
		{
			name: "multi_target_assignment",
			code: `
				local a, b, c = 1, 2, 3
				a, b, c = c, a, b
				assert(a == 3 and b == 1 and c == 2)
				local t = {}
				local i = 1
				i, t[i] = 2, 99
				assert(i == 2 and t[1] == 99 and t[2] == nil)
			`,
		},
		{
			name: "closures_sharing_locals_after_pcall",
			code: `
				local x = 0
				local function inc() x = x + 1 return x end
				local function get() return x end
				local ok, err = pcall(function()
					inc()
					error("boom")
				end)
				assert(not ok and string.find(err, "boom"))
				assert(get() == 1)
				assert(inc() == 2)
			`,
		},
		{
			name: "dead_code_loops",
			code: `
				local n = 0
				while false do n = n + 1 end
				repeat n = n + 1 until true
				for i = 10, 1 do n = n + 1 end
				assert(n == 1)
			`,
		},
		{
			name: "table_constructor_50_plus_before_call",
			code: `
				local function f(...) return select("#", ...) end
				local t = {
					1,2,3,4,5,6,7,8,9,10,
					11,12,13,14,15,16,17,18,19,20,
					21,22,23,24,25,26,27,28,29,30,
					31,32,33,34,35,36,37,38,39,40,
					41,42,43,44,45,46,47,48,49,50,
					51,52,53,54,55, f(10, 20, 30)
				}
				assert(#t == 56 and t[55] == 55 and t[56] == 3)
			`,
		},
		{
			name: "generic_for_loaded_and_next",
			code: `
				local fn = assert(loadstring("local s = 0; for k,v in next, {a=1,b=2,c=3} do s = s + v end; return s"))
				assert(fn() == 6)
			`,
		},
		{
			name: "table_concat_edge_cases",
			code: `
				assert(table.concat({"a", "b", "c"}, 0) == "a0b0c")
				assert(table.concat({"a", "b"}, ",", 3, 2) == "")
				local ok = pcall(table.concat, {"a", nil, "c"}, ",", 1, 3)
				assert(not ok, "missing item must raise")
				local big = {}
				for i = 1, 5000 do big[i] = "x" end
				assert(#table.concat(big) == 5000)
			`,
		},
		{
			name: "string_gsub_edge_cases",
			code: `
				local s, n = string.gsub("aaa", "a", "b", 0)
				assert(s == "aaa" and n == 0)
				s, n = string.gsub("aaa", "a", "b", -5)
				assert(s == "aaa" and n == 0)
				s, n = string.gsub("abc", "b", 42)
				assert(s == "a42c" and n == 1)
				local ok, err = pcall(string.gsub, "abc", "a", { a = {} })
				assert(not ok and string.find(err, "invalid replacement value"))
			`,
		},
		{
			name: "gmatch_leading_caret_literal_and_frontier",
			code: `
				local out = {}
				for m in string.gmatch("^a^b", "^.") do out[#out+1] = m end
				assert(#out == 2 and out[1] == "^a" and out[2] == "^b", "got " .. table.concat(out, ","))
				local it = string.gmatch("foo bar baz", "%a+")
				assert(it() == "foo" and it() == "bar" and it() == "baz" and it() == nil)
				local words = {}
				for w in string.gmatch("the quick brown fox", "%f[%a]%a+%f[%A]") do
					words[#words+1] = w
				end
				assert(table.concat(words, ",") == "the,quick,brown,fox", "frontier got " .. table.concat(words, ","))
			`,
		},
		{
			name: "tonumber_and_numeric_strings",
			code: `
				assert(tonumber("1e2") == 100)
				assert(tonumber("-0x10") == -16)
				assert(tonumber("0x1.8") == 1.5)
				assert(tonumber(" 10\r") == 10)
				assert(tonumber("0x-10") == nil)
				assert(tonumber("1_0.5") == nil)
				assert(tonumber("0b11") == nil)
				assert(tonumber("inf") == nil)
				assert(tonumber("010") == 10)
				assert("010" + 0 == 10)
				assert(0x1p4 == 16)
				local ok, err = pcall(tonumber, "10", 37)
				assert(not ok and string.find(err, "base out of range"))
				local s = 0
				for i = "1", "5", "2" do s = s + i end
				assert(s == 9)
				assert(string.format("%x", "255") == "ff")
			`,
		},
		{
			name: "tonumber_base_past_2_64",
			code: `
				local n1 = tonumber("10000000000000000", 16)
				assert(n1 == 2^64)
				local n2 = tonumber("100000000000000000", 16)
				assert(n2 > 2^64)
			`,
		},
		{
			name: "inf_nan_and_neg_zero_formatting",
			code: `
				local inf = math.huge
				local nan = 0/0
				assert(tostring(inf) == "inf")
				assert(tostring(-inf) == "-inf")
				assert(tostring(nan) == "nan")
				assert(tostring(-0.0) == "-0" or tostring(-0.0) == "-0.0")
				assert(tostring(2^63) == "9.223372036854776e+18")
				assert(string.format("%u", 42) == "42")
				assert(string.format("%x", -1) ~= "")
				assert(string.format("%X", -1) ~= "")
				assert(string.format("%o", -1) ~= "")
				local ok = pcall(string.format, "%d", nan)
				assert(not ok, "%d with NaN must raise")
			`,
		},
		{
			name: "string_byte_find_match_sub_char",
			code: `
				assert(("abc"):byte() == 97)
				local a, b = ("abc"):find("a", 10)
				assert(a == nil and b == nil)
				local packed = {("abc"):match("z")}
				assert(#packed == 0)
				assert(select("#", ("abc"):match("z")) == 1)
				assert(("abc"):sub(-math.huge, 3) == "abc")
				local ok, err = pcall(string.char, 256)
				assert(not ok and string.find(err, "invalid value"))
				local ok2, err2 = pcall(string.char, -1)
				assert(not ok2 and string.find(err2, "invalid value"))
			`,
		},
		{
			name: "table_maxn_and_remove_zero",
			code: `
				assert(table.maxn({[1]=1, [2.5]=2}) == 2.5)
				assert(table.maxn({}) == 0)
				local t = {10, 20, 30}
				assert(table.remove(t, 0) == nil)
				assert(#t == 3)
			`,
		},
		{
			name: "math_huge_and_nan_integer_guards",
			code: `
				local ok, err = pcall(string.rep, "x", math.huge)
				assert(not ok and string.find(err, "too large"))
				local ok2, err2 = pcall(string.sub, "abc", 0/0, 2)
				assert(not ok2 and string.find(err2, "no integer representation"))
			`,
		},
		{
			name: "math_random_and_os_difftime",
			code: `
				math.randomseed(42)
				local a = math.random()
				math.randomseed(42)
				local b = math.random()
				assert(a == b)
				local ok1, e1 = pcall(math.random, 0)
				assert(not ok1 and string.find(e1, "interval is empty"))
				local ok2, e2 = pcall(math.random, 5, 1)
				assert(not ok2 and string.find(e2, "interval is empty"))
				assert(type(os.difftime(100)) == "number")
			`,
		},
		{
			name: "debug_and_and_expr",
			code: `
				assert(debug.getlocal(1, 0) == nil)
				assert(debug.getlocal(1, -1) == nil)
				assert(debug.getinfo(math.huge) == nil)
				local function f() return 5 end
				local x = f() and 1
				assert(x == 1)
			`,
		},
		{
			name: "io_std_close_and_missing_lines",
			code: `
				local r, err = io.stdout:close()
				assert(r == nil and string.find(err, "cannot close standard file"))
				local r2, err2 = io.stderr:close()
				assert(r2 == nil and string.find(err2, "cannot close standard file"))
				local r3, err3 = io.stdin:close()
				assert(r3 == nil and string.find(err3, "cannot close standard file"))
				local ok, lerr = pcall(io.lines, "/nonexistent/portal_lua_test_missing.txt")
				assert(not ok and string.find(lerr, "portal_lua_test_missing.txt"))
			`,
		},
		{
			name: "coroutine_basic_and_status",
			code: `
				local co = coroutine.create(function(x)
					local y = coroutine.yield(x + 1)
					return y * 2
				end)
				assert(coroutine.status(co) == "suspended")
				local ok1, v1 = coroutine.resume(co, 10)
				assert(ok1 and v1 == 11)
				local ok2, v2 = coroutine.resume(co, 7)
				assert(ok2 and v2 == 14)
				assert(coroutine.status(co) == "dead")
			`,
		},
		{
			name: "deep_recursion_stack_overflow",
			code: `
				local function recurse(n)
					return recurse(n + 1) + 1
				end
				local ok, err = pcall(recurse, 0)
				assert(not ok and string.find(err, "stack overflow"), "got: " .. tostring(err))
			`,
		},
		{
			name: "long_arithmetic_expression",
			code: `
				local parts = {}
				for i = 1, 200 do parts[i] = "1" end
				local expr = "return " .. table.concat(parts, " + ")
				local fn = assert(loadstring(expr))
				assert(fn() == 200)
			`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evalLua(t, tc.code)
		})
	}
}

func TestLua51MalformedNumbers(t *testing.T) {
	malformed := []struct {
		code   string
		substr string
	}{
		{"local x = 10; return x == 10and true", "malformed number"},
		{"return 1or 2", "malformed number"},
		{"local x = 1; if x==1then return 1 end", "malformed number"},
		{"return 10a", "malformed number"},
		{"return 1..2", "malformed number"},
		{"return 1_000", "malformed number"},
		{"return 0x", "malformed number"},
		{"return 0x1p", "malformed number"},
	}
	for _, tc := range malformed {
		t.Run(tc.code, func(t *testing.T) {
			evalLuaExpectErr(t, tc.code, tc.substr)
		})
	}
}

func TestLua51IOSeekAndReadHuge(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	code := fmt.Sprintf(`
		local f = assert(io.open(%q, nil))
		local pos = f:seek(nil, nil)
		assert(pos == 0)
		local rest = f:read(math.huge)
		assert(rest == "hello world", "got: " .. tostring(rest))
		f:close()
		local f2 = assert(io.input(%q))
		assert(f2:read("*l") == "hello world")
		io.input():close()
	`, p, p)
	evalLua(t, code)
}

func TestLua51GsubPerformance(t *testing.T) {
	L := glua.NewState()
	defer L.Close()
	start := time.Now()
	if err := L.DoString(`
		local s = string.rep("a", 100000)
		local out, n = string.gsub(s, "a", "b")
		assert(n == 100000 and #out == 100000)
	`); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	// Allow generous headroom under -race / CI while still catching O(n^2) regressions.
	if elapsed > 2*time.Second {
		t.Fatalf("gsub 100k matches took too long: %v", elapsed)
	}
	t.Logf("gsub 100k matches took %v", elapsed)
}
