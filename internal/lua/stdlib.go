package lua

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf8"

	glua "github.com/yuin/gopher-lua"
)

// RegisterStdlibExtensions installs LuaJIT bit, Lua 5.3 utf8, string.pack/unpack/packsize,
// table.move/pack/unpack, and Luau buffer on L.
func RegisterStdlibExtensions(L *glua.LState) {
	registerBitLib(L)
	registerUTF8Lib(L)
	registerStringPack(L)
	registerTableExtras(L)
	registerBufferLib(L)
}

func toInt32(n float64) int32 {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return int32(int64(n))
}

func toUint32(n float64) uint32 {
	return uint32(toInt32(n))
}

func registerBitLib(L *glua.LState) {
	t := L.NewTable()
	t.RawSetString("tobit", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LNumber(toInt32(float64(L.CheckNumber(1)))))
		return 1
	}))
	t.RawSetString("bnot", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LNumber(^toInt32(float64(L.CheckNumber(1)))))
		return 1
	}))
	t.RawSetString("band", L.NewFunction(func(L *glua.LState) int {
		r := ^uint32(0)
		for i := 1; i <= L.GetTop(); i++ {
			r &= toUint32(float64(L.CheckNumber(i)))
		}
		L.Push(glua.LNumber(int32(r)))
		return 1
	}))
	t.RawSetString("bor", L.NewFunction(func(L *glua.LState) int {
		var r uint32
		for i := 1; i <= L.GetTop(); i++ {
			r |= toUint32(float64(L.CheckNumber(i)))
		}
		L.Push(glua.LNumber(int32(r)))
		return 1
	}))
	t.RawSetString("bxor", L.NewFunction(func(L *glua.LState) int {
		var r uint32
		for i := 1; i <= L.GetTop(); i++ {
			r ^= toUint32(float64(L.CheckNumber(i)))
		}
		L.Push(glua.LNumber(int32(r)))
		return 1
	}))
	t.RawSetString("lshift", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		n := uint(toUint32(float64(L.CheckNumber(2))) & 31)
		L.Push(glua.LNumber(int32(x << n)))
		return 1
	}))
	t.RawSetString("rshift", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		n := uint(toUint32(float64(L.CheckNumber(2))) & 31)
		L.Push(glua.LNumber(int32(x >> n)))
		return 1
	}))
	t.RawSetString("arshift", L.NewFunction(func(L *glua.LState) int {
		x := toInt32(float64(L.CheckNumber(1)))
		n := uint(toUint32(float64(L.CheckNumber(2))) & 31)
		L.Push(glua.LNumber(x >> n))
		return 1
	}))
	t.RawSetString("rol", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		n := int(toUint32(float64(L.CheckNumber(2))) & 31)
		L.Push(glua.LNumber(int32(bits.RotateLeft32(x, n))))
		return 1
	}))
	t.RawSetString("ror", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		n := int(toUint32(float64(L.CheckNumber(2))) & 31)
		L.Push(glua.LNumber(int32(bits.RotateLeft32(x, -n))))
		return 1
	}))
	t.RawSetString("bswap", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		L.Push(glua.LNumber(int32(bits.ReverseBytes32(x))))
		return 1
	}))
	t.RawSetString("tohex", L.NewFunction(func(L *glua.LState) int {
		x := toUint32(float64(L.CheckNumber(1)))
		n := L.OptInt(2, 8)
		upper := false
		if n < 0 {
			upper = true
			n = -n
		}
		if n > 8 {
			n = 8
		}
		s := fmt.Sprintf("%08x", x)
		if upper {
			s = strings.ToUpper(s)
		}
		L.Push(glua.LString(s[8-n:]))
		return 1
	}))
	L.SetGlobal("bit", t)
}

func relPos(pos, l int) int {
	if pos < 0 {
		pos = l + pos + 1
	}
	return pos
}

func registerUTF8Lib(L *glua.LState) {
	t := L.NewTable()
	t.RawSetString("charpattern", glua.LString("[\x00-\x7f\xc2-\xf4][\x80-\xbf]*"))
	t.RawSetString("len", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		l := len(s)
		i := relPos(L.OptInt(2, 1), l)
		j := relPos(L.OptInt(3, -1), l)
		if i < 1 {
			i = 1
		}
		if j > l {
			j = l
		}
		if i > j {
			L.Push(glua.LNumber(0))
			return 1
		}
		sub := s[i-1 : j]
		count := 0
		for off := 0; off < len(sub); {
			r, size := utf8.DecodeRuneInString(sub[off:])
			if r == utf8.RuneError && size == 1 {
				L.Push(glua.LNil)
				L.Push(glua.LNumber(i + off))
				return 2
			}
			off += size
			count++
		}
		L.Push(glua.LNumber(count))
		return 1
	}))
	t.RawSetString("char", L.NewFunction(func(L *glua.LState) int {
		var buf strings.Builder
		for i := 1; i <= L.GetTop(); i++ {
			cp := rune(L.CheckInt64(i))
			if !utf8.ValidRune(cp) {
				L.ArgError(i, "value out of range")
				return 0
			}
			buf.WriteRune(cp)
		}
		L.Push(glua.LString(buf.String()))
		return 1
	}))
	t.RawSetString("codepoint", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		l := len(s)
		i := relPos(L.OptInt(2, 1), l)
		j := relPos(L.OptInt(3, i), l)
		if i < 1 || i > l+1 {
			L.ArgError(2, "out of range")
			return 0
		}
		if j > l {
			j = l
		}
		n := 0
		for off := i - 1; off < j; {
			r, size := utf8.DecodeRuneInString(s[off:])
			if r == utf8.RuneError && size == 1 {
				L.RaiseError("invalid UTF-8 code")
				return 0
			}
			L.Push(glua.LNumber(r))
			n++
			off += size
		}
		return n
	}))
	t.RawSetString("codes", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		iter := L.NewFunction(func(L *glua.LState) int {
			str := L.CheckString(1)
			pos := int(L.CheckNumber(2))
			if pos == 0 {
				pos = 1
			} else {
				_, sz := utf8.DecodeRuneInString(str[pos-1:])
				pos += sz
			}
			if pos > len(str) {
				return 0
			}
			r, sz := utf8.DecodeRuneInString(str[pos-1:])
			if r == utf8.RuneError && sz == 1 {
				L.RaiseError("invalid UTF-8 code")
				return 0
			}
			L.Push(glua.LNumber(pos))
			L.Push(glua.LNumber(r))
			return 2
		})
		L.Push(iter)
		L.Push(glua.LString(s))
		L.Push(glua.LNumber(0))
		return 3
	}))
	t.RawSetString("offset", L.NewFunction(func(L *glua.LState) int {
		s := L.CheckString(1)
		n := L.CheckInt(2)
		l := len(s)
		defI := 1
		if n < 0 {
			defI = l + 1
		}
		i := relPos(L.OptInt(3, defI), l) - 1
		if i < 0 || i > l {
			L.ArgError(3, "position out of range")
			return 0
		}
		if n == 0 {
			for i > 0 && (s[i]&0xc0) == 0x80 {
				i--
			}
			L.Push(glua.LNumber(i + 1))
			return 1
		}
		if i < l && (s[i]&0xc0) == 0x80 {
			L.RaiseError("initial position is a continuation byte")
			return 0
		}
		if n > 0 {
			n--
			for n > 0 && i < l {
				_, sz := utf8.DecodeRuneInString(s[i:])
				i += sz
				n--
			}
			if n == 0 {
				L.Push(glua.LNumber(i + 1))
				return 1
			}
			L.Push(glua.LNil)
			return 1
		}
		for n < 0 && i > 0 {
			i--
			for i > 0 && (s[i]&0xc0) == 0x80 {
				i--
			}
			n++
		}
		if n == 0 {
			L.Push(glua.LNumber(i + 1))
			return 1
		}
		L.Push(glua.LNil)
		return 1
	}))
	L.SetGlobal("utf8", t)
}

func registerTableExtras(L *glua.LState) {
	tblMod, ok := L.GetGlobal("table").(*glua.LTable)
	if !ok {
		return
	}
	tblMod.RawSetString("unpack", L.GetGlobal("unpack"))
	tblMod.RawSetString("pack", L.NewFunction(func(L *glua.LState) int {
		n := L.GetTop()
		res := L.NewTable()
		for i := 1; i <= n; i++ {
			res.RawSetInt(i, L.Get(i))
		}
		res.RawSetString("n", glua.LNumber(n))
		L.Push(res)
		return 1
	}))
	tblMod.RawSetString("move", L.NewFunction(func(L *glua.LState) int {
		a1 := L.CheckTable(1)
		f := L.CheckInt(2)
		e := L.CheckInt(3)
		t := L.CheckInt(4)
		a2 := a1
		if L.GetTop() >= 5 && L.Get(5) != glua.LNil {
			a2 = L.CheckTable(5)
		}
		if e >= f {
			n := e - f + 1
			if t > e || t <= f || a2 != a1 {
				for i := 0; i < n; i++ {
					a2.RawSetInt(t+i, a1.RawGetInt(f+i))
				}
			} else {
				for i := n - 1; i >= 0; i-- {
					a2.RawSetInt(t+i, a1.RawGetInt(f+i))
				}
			}
		}
		L.Push(a2)
		return 1
	}))
}

func packNumOption(fmtStr string, idx *int, def int) int {
	start := *idx
	for *idx < len(fmtStr) && fmtStr[*idx] >= '0' && fmtStr[*idx] <= '9' {
		*idx++
	}
	if *idx == start {
		return def
	}
	v, _ := strconv.Atoi(fmtStr[start:*idx])
	return v
}

func packBytes(L *glua.LState, fmtStr string, argStart int) ([]byte, error) {
	var buf bytes.Buffer
	var order binary.ByteOrder = binary.LittleEndian
	argIdx := argStart
	for i := 0; i < len(fmtStr); {
		ch := fmtStr[i]
		i++
		switch ch {
		case ' ', '\t':
		case '<', '=':
			order = binary.LittleEndian
		case '>':
			order = binary.BigEndian
		case 'x':
			buf.WriteByte(0)
		case 'b':
			v := int64(L.CheckNumber(argIdx))
			argIdx++
			if v < -128 || v > 127 {
				return nil, fmt.Errorf("integer overflow")
			}
			buf.WriteByte(byte(int8(v)))
		case 'B':
			v := int64(L.CheckNumber(argIdx))
			argIdx++
			if v < 0 || v > 255 {
				return nil, fmt.Errorf("unsigned overflow")
			}
			buf.WriteByte(byte(v))
		case 'h', 'H', 'l', 'L', 'i', 'I', 'j', 'J', 'T':
			signed := ch == 'h' || ch == 'l' || ch == 'i' || ch == 'j'
			defSize := 4
			switch ch {
			case 'h', 'H':
				defSize = 2
			case 'l', 'L', 'j', 'J', 'T':
				defSize = 8
			}
			size := defSize
			if ch == 'i' || ch == 'I' {
				size = packNumOption(fmtStr, &i, 4)
				if size < 1 || size > 16 {
					return nil, fmt.Errorf("integral size (%d) out of limits [1,16]", size)
				}
			}
			f := float64(L.CheckNumber(argIdx))
			argIdx++
			raw := make([]byte, size)
			if signed {
				v := int64(f)
				if size <= 8 {
					minV := -(int64(1) << (uint(size*8) - 1))
					maxV := (int64(1) << (uint(size*8) - 1)) - 1
					if size == 8 {
						minV = math.MinInt64
						maxV = math.MaxInt64
					}
					if v < minV || v > maxV {
						return nil, fmt.Errorf("integer overflow")
					}
				}
				uv := uint64(v)
				for b := 0; b < size; b++ {
					var bv byte
					if b < 8 {
						bv = byte(uv >> (uint(b) * 8))
					} else if v < 0 {
						bv = 0xff
					}
					if order == binary.BigEndian {
						raw[size-1-b] = bv
					} else {
						raw[b] = bv
					}
				}
			} else {
				if f < 0 {
					return nil, fmt.Errorf("unsigned overflow")
				}
				uv := uint64(f)
				if size < 8 && f > float64((uint64(1)<<(uint(size*8)))-1) {
					return nil, fmt.Errorf("unsigned overflow")
				}
				for b := 0; b < size; b++ {
					var bv byte
					if b < 8 {
						bv = byte(uv >> (uint(b) * 8))
					}
					if order == binary.BigEndian {
						raw[size-1-b] = bv
					} else {
						raw[b] = bv
					}
				}
			}
			buf.Write(raw)
		case 'f':
			v := float32(L.CheckNumber(argIdx))
			argIdx++
			var raw [4]byte
			order.PutUint32(raw[:], math.Float32bits(v))
			buf.Write(raw[:])
		case 'd', 'n':
			v := float64(L.CheckNumber(argIdx))
			argIdx++
			var raw [8]byte
			order.PutUint64(raw[:], math.Float64bits(v))
			buf.Write(raw[:])
		case 'c':
			size := packNumOption(fmtStr, &i, 0)
			s := L.CheckString(argIdx)
			argIdx++
			if len(s) > size {
				return nil, fmt.Errorf("string longer than given size")
			}
			buf.WriteString(s)
			for p := len(s); p < size; p++ {
				buf.WriteByte(0)
			}
		case 'z':
			s := L.CheckString(argIdx)
			argIdx++
			if strings.IndexByte(s, 0) >= 0 {
				return nil, fmt.Errorf("string contains zeros")
			}
			buf.WriteString(s)
			buf.WriteByte(0)
		case 's':
			size := packNumOption(fmtStr, &i, 8)
			if size < 1 || size > 16 {
				return nil, fmt.Errorf("integral size (%d) out of limits [1,16]", size)
			}
			s := L.CheckString(argIdx)
			argIdx++
			uv := uint64(len(s))
			raw := make([]byte, size)
			for b := 0; b < size; b++ {
				var bv byte
				if b < 8 {
					bv = byte(uv >> (uint(b) * 8))
				}
				if order == binary.BigEndian {
					raw[size-1-b] = bv
				} else {
					raw[b] = bv
				}
			}
			buf.Write(raw)
			buf.WriteString(s)
		default:
			return nil, fmt.Errorf("invalid format option '%c'", ch)
		}
	}
	return buf.Bytes(), nil
}

func unpackBytes(L *glua.LState, fmtStr string, data []byte, startOff int) ([]glua.LValue, int, error) {
	var order binary.ByteOrder = binary.LittleEndian
	off := startOff
	var out []glua.LValue
	for i := 0; i < len(fmtStr); {
		ch := fmtStr[i]
		i++
		switch ch {
		case ' ', '\t':
		case '<', '=':
			order = binary.LittleEndian
		case '>':
			order = binary.BigEndian
		case 'x':
			if off+1 > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			off++
		case 'b':
			if off+1 > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			out = append(out, glua.LNumber(int8(data[off])))
			off++
		case 'B':
			if off+1 > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			out = append(out, glua.LNumber(data[off]))
			off++
		case 'h', 'H', 'l', 'L', 'i', 'I', 'j', 'J', 'T':
			signed := ch == 'h' || ch == 'l' || ch == 'i' || ch == 'j'
			defSize := 4
			switch ch {
			case 'h', 'H':
				defSize = 2
			case 'l', 'L', 'j', 'J', 'T':
				defSize = 8
			}
			size := defSize
			if ch == 'i' || ch == 'I' {
				size = packNumOption(fmtStr, &i, 4)
				if size < 1 || size > 16 {
					return nil, 0, fmt.Errorf("integral size (%d) out of limits [1,16]", size)
				}
			}
			if off+size > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			raw := data[off : off+size]
			off += size
			var uv uint64
			for b := 0; b < size && b < 8; b++ {
				var bv byte
				if order == binary.BigEndian {
					bv = raw[size-1-b]
				} else {
					bv = raw[b]
				}
				uv |= uint64(bv) << (uint(b) * 8)
			}
			if signed {
				var sv int64
				if size < 8 && (uv&(uint64(1)<<(uint(size*8)-1))) != 0 {
					sv = int64(uv | (^uint64(0) << (uint(size * 8))))
				} else {
					sv = int64(uv)
				}
				if size >= 8 && (sv > (1<<53) || sv < -(1<<53)) {
					return nil, 0, fmt.Errorf("%d-byte integer does not fit into Lua number", size)
				}
				out = append(out, glua.LNumber(sv))
			} else {
				if size >= 8 && uv > (1<<53) {
					return nil, 0, fmt.Errorf("%d-byte integer does not fit into Lua number", size)
				}
				out = append(out, glua.LNumber(uv))
			}
		case 'f':
			if off+4 > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			bitsV := order.Uint32(data[off : off+4])
			off += 4
			out = append(out, glua.LNumber(math.Float32frombits(bitsV)))
		case 'd', 'n':
			if off+8 > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			bitsV := order.Uint64(data[off : off+8])
			off += 8
			out = append(out, glua.LNumber(math.Float64frombits(bitsV)))
		case 'c':
			size := packNumOption(fmtStr, &i, 0)
			if off+size > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			out = append(out, glua.LString(string(data[off:off+size])))
			off += size
		case 'z':
			idx := bytes.IndexByte(data[off:], 0)
			if idx < 0 {
				return nil, 0, fmt.Errorf("unfinished string for format 'z'")
			}
			out = append(out, glua.LString(string(data[off:off+idx])))
			off += idx + 1
		case 's':
			size := packNumOption(fmtStr, &i, 8)
			if size < 1 || size > 16 {
				return nil, 0, fmt.Errorf("integral size (%d) out of limits [1,16]", size)
			}
			if off+size > len(data) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			raw := data[off : off+size]
			off += size
			var slen uint64
			for b := 0; b < size && b < 8; b++ {
				var bv byte
				if order == binary.BigEndian {
					bv = raw[size-1-b]
				} else {
					bv = raw[b]
				}
				slen |= uint64(bv) << (uint(b) * 8)
			}
			if uint64(off)+slen > uint64(len(data)) {
				return nil, 0, fmt.Errorf("data string too short")
			}
			out = append(out, glua.LString(string(data[off:off+int(slen)])))
			off += int(slen)
		default:
			return nil, 0, fmt.Errorf("invalid format option '%c'", ch)
		}
	}
	return out, off, nil
}

func packSize(fmtStr string) (int, error) {
	total := 0
	for i := 0; i < len(fmtStr); {
		ch := fmtStr[i]
		i++
		switch ch {
		case ' ', '\t', '<', '>', '=':
		case 'x', 'b', 'B':
			total++
		case 'h', 'H':
			total += 2
		case 'f':
			total += 4
		case 'd', 'n', 'l', 'L', 'j', 'J', 'T':
			total += 8
		case 'i', 'I':
			sz := packNumOption(fmtStr, &i, 4)
			if sz < 1 || sz > 16 {
				return 0, fmt.Errorf("integral size (%d) out of limits [1,16]", sz)
			}
			total += sz
		case 'c':
			total += packNumOption(fmtStr, &i, 0)
		case 's', 'z':
			return 0, fmt.Errorf("variable-length format")
		default:
			return 0, fmt.Errorf("invalid format option '%c'", ch)
		}
	}
	return total, nil
}

func registerStringPack(L *glua.LState) {
	strMod, ok := L.GetGlobal("string").(*glua.LTable)
	if !ok {
		return
	}
	strMod.RawSetString("pack", L.NewFunction(func(L *glua.LState) int {
		fmtStr := L.CheckString(1)
		b, err := packBytes(L, fmtStr, 2)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		L.Push(glua.LString(string(b)))
		return 1
	}))
	strMod.RawSetString("unpack", L.NewFunction(func(L *glua.LState) int {
		fmtStr := L.CheckString(1)
		s := L.CheckString(2)
		pos := relPos(L.OptInt(3, 1), len(s))
		if pos < 1 || pos > len(s)+1 {
			L.ArgError(3, "initial position out of string")
			return 0
		}
		vals, off, err := unpackBytes(L, fmtStr, []byte(s), pos-1)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		for _, v := range vals {
			L.Push(v)
		}
		L.Push(glua.LNumber(off + 1))
		return len(vals) + 1
	}))
	strMod.RawSetString("packsize", L.NewFunction(func(L *glua.LState) int {
		sz, err := packSize(L.CheckString(1))
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		L.Push(glua.LNumber(sz))
		return 1
	}))
}

type luaBuffer struct {
	data []byte
}

func checkBuf(L *glua.LState, idx int) *luaBuffer {
	ud := L.CheckUserData(idx)
	b, ok := ud.Value.(*luaBuffer)
	if !ok {
		L.ArgError(idx, "buffer expected")
		return nil
	}
	return b
}

func checkBufRange(L *glua.LState, b *luaBuffer, off, count int) {
	if off < 0 || count < 0 || off+count > len(b.data) {
		L.RaiseError("buffer access out of bounds")
	}
}

func registerBufferLib(L *glua.LState) {
	mt := L.NewTable()
	methods := L.NewTable()
	newBuf := func(L *glua.LState, data []byte) *glua.LUserData {
		ud := L.NewUserData()
		ud.Value = &luaBuffer{data: data}
		L.SetMetatable(ud, mt)
		return ud
	}
	mt.RawSetString("__index", methods)
	mt.RawSetString("__len", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LNumber(len(checkBuf(L, 1).data)))
		return 1
	}))

	bufTbl := L.NewTable()
	bufTbl.RawSetString("create", L.NewFunction(func(L *glua.LState) int {
		sz := L.CheckInt(1)
		if sz < 0 {
			L.ArgError(1, "negative buffer size")
			return 0
		}
		L.Push(newBuf(L, make([]byte, sz)))
		return 1
	}))
	bufTbl.RawSetString("fromstring", L.NewFunction(func(L *glua.LState) int {
		L.Push(newBuf(L, []byte(L.CheckString(1))))
		return 1
	}))
	addMethod := func(name string, fn glua.LGFunction) {
		f := L.NewFunction(fn)
		bufTbl.RawSetString(name, f)
		methods.RawSetString(name, f)
	}
	addMethod("tostring", func(L *glua.LState) int {
		L.Push(glua.LString(string(checkBuf(L, 1).data)))
		return 1
	})
	addMethod("len", func(L *glua.LState) int {
		L.Push(glua.LNumber(len(checkBuf(L, 1).data)))
		return 1
	})
	addMethod("readi8", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 1)
		L.Push(glua.LNumber(int8(b.data[off])))
		return 1
	})
	addMethod("readu8", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 1)
		L.Push(glua.LNumber(b.data[off]))
		return 1
	})
	addMethod("readi16", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 2)
		L.Push(glua.LNumber(int16(binary.LittleEndian.Uint16(b.data[off : off+2]))))
		return 1
	})
	addMethod("readu16", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 2)
		L.Push(glua.LNumber(binary.LittleEndian.Uint16(b.data[off : off+2])))
		return 1
	})
	addMethod("readi32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		L.Push(glua.LNumber(int32(binary.LittleEndian.Uint32(b.data[off : off+4]))))
		return 1
	})
	addMethod("readu32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		L.Push(glua.LNumber(binary.LittleEndian.Uint32(b.data[off : off+4])))
		return 1
	})
	addMethod("readf32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		L.Push(glua.LNumber(math.Float32frombits(binary.LittleEndian.Uint32(b.data[off : off+4]))))
		return 1
	})
	addMethod("readf64", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 8)
		L.Push(glua.LNumber(math.Float64frombits(binary.LittleEndian.Uint64(b.data[off : off+8]))))
		return 1
	})
	addMethod("writei8", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 1)
		b.data[off] = byte(int8(L.CheckNumber(3)))
		return 0
	})
	addMethod("writeu8", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 1)
		b.data[off] = byte(int32(L.CheckNumber(3)))
		return 0
	})
	addMethod("writei16", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 2)
		binary.LittleEndian.PutUint16(b.data[off:off+2], uint16(int16(L.CheckNumber(3))))
		return 0
	})
	addMethod("writeu16", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 2)
		binary.LittleEndian.PutUint16(b.data[off:off+2], uint16(int32(L.CheckNumber(3))))
		return 0
	})
	addMethod("writei32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		binary.LittleEndian.PutUint32(b.data[off:off+4], uint32(int32(L.CheckNumber(3))))
		return 0
	})
	addMethod("writeu32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		binary.LittleEndian.PutUint32(b.data[off:off+4], toUint32(float64(L.CheckNumber(3))))
		return 0
	})
	addMethod("writef32", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 4)
		binary.LittleEndian.PutUint32(b.data[off:off+4], math.Float32bits(float32(L.CheckNumber(3))))
		return 0
	})
	addMethod("writef64", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		checkBufRange(L, b, off, 8)
		binary.LittleEndian.PutUint64(b.data[off:off+8], math.Float64bits(float64(L.CheckNumber(3))))
		return 0
	})
	addMethod("readstring", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		count := L.CheckInt(3)
		checkBufRange(L, b, off, count)
		L.Push(glua.LString(string(b.data[off : off+count])))
		return 1
	})
	addMethod("writestring", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		s := L.CheckString(3)
		count := L.OptInt(4, len(s))
		if count > len(s) {
			count = len(s)
		}
		checkBufRange(L, b, off, count)
		copy(b.data[off:off+count], s[:count])
		return 0
	})
	addMethod("fill", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		val := byte(int32(L.CheckNumber(3)))
		count := L.OptInt(4, len(b.data)-off)
		checkBufRange(L, b, off, count)
		for i := off; i < off+count; i++ {
			b.data[i] = val
		}
		return 0
	})
	addMethod("copy", func(L *glua.LState) int {
		dst := checkBuf(L, 1)
		dstOff := L.CheckInt(2)
		src := checkBuf(L, 3)
		srcOff := L.OptInt(4, 0)
		count := L.OptInt(5, len(src.data)-srcOff)
		checkBufRange(L, src, srcOff, count)
		checkBufRange(L, dst, dstOff, count)
		copy(dst.data[dstOff:dstOff+count], src.data[srcOff:srcOff+count])
		return 0
	})
	addMethod("pack", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		fmtStr := L.CheckString(3)
		packed, err := packBytes(L, fmtStr, 4)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		checkBufRange(L, b, off, len(packed))
		copy(b.data[off:off+len(packed)], packed)
		L.Push(glua.LNumber(off + len(packed)))
		return 1
	})
	addMethod("unpack", func(L *glua.LState) int {
		b := checkBuf(L, 1)
		off := L.CheckInt(2)
		fmtStr := L.CheckString(3)
		checkBufRange(L, b, off, 0)
		vals, nextOff, err := unpackBytes(L, fmtStr, b.data, off)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		for _, v := range vals {
			L.Push(v)
		}
		L.Push(glua.LNumber(nextOff))
		return len(vals) + 1
	})
	L.SetGlobal("buffer", bufTbl)
}
