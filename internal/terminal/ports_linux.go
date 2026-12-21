//go:build linux

package terminal

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func getPTYInputMode(fd int) (echo, canonical, signals bool, ok bool) {
	ts, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil || ts == nil {
		return true, true, true, false
	}
	return (ts.Lflag & unix.ECHO) != 0,
		(ts.Lflag & unix.ICANON) != 0,
		(ts.Lflag & unix.ISIG) != 0,
		true
}

type procListenSocket struct {
	inode   string
	addr    string
	port    int
	proto   string
}

func scanListeningPortsForPID(rootPID int) (string, []map[string]any) {
	if rootPID <= 0 {
		return "ok", []map[string]any{}
	}
	pids := collectProcessTree(rootPID)
	inodes := map[string]procListenSocket{}
	for _, path := range []struct {
		file  string
		proto string
		v6    bool
	}{
		{"/proc/net/tcp", "tcp", false},
		{"/proc/net/tcp6", "tcp6", true},
	} {
		for _, s := range parseProcNetTCP(path.file, path.proto, path.v6) {
			inodes[s.inode] = s
		}
	}
	if len(inodes) == 0 {
		return "ok", []map[string]any{}
	}

	status := "ok"
	seen := map[string]bool{}
	var out []map[string]any
	for _, pid := range pids {
		fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			status = "partial"
			continue
		}
		pname := procName(pid)
		for _, ent := range entries {
			link, err := os.Readlink(filepath.Join(fdDir, ent.Name()))
			if err != nil {
				continue
			}
			if !strings.HasPrefix(link, "socket:[") || !strings.HasSuffix(link, "]") {
				continue
			}
			inode := link[len("socket:[") : len(link)-1]
			sock, ok := inodes[inode]
			if !ok {
				continue
			}
			key := sock.proto + ":" + sock.addr + ":" + strconv.Itoa(sock.port) + ":" + strconv.Itoa(pid)
			if seen[key] {
				continue
			}
			seen[key] = true
			entry := map[string]any{
				"port":     sock.port,
				"address":  sock.addr,
				"protocol": "tcp",
				"pid":      pid,
			}
			if pname != "" {
				entry["process"] = pname
			}
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		pi, _ := out[i]["port"].(int)
		pj, _ := out[j]["port"].(int)
		if pi != pj {
			return pi < pj
		}
		ai, _ := out[i]["address"].(string)
		aj, _ := out[j]["address"].(string)
		return ai < aj
	})
	if out == nil {
		out = []map[string]any{}
	}
	return status, out
}

func collectProcessTree(root int) []int {
	children := map[int][]int{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []int{root}
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "stat"))
		if err != nil {
			continue
		}
		// Format: pid (comm) state ppid ...
		closeParen := strings.LastIndexByte(string(data), ')')
		if closeParen < 0 || closeParen+2 >= len(data) {
			continue
		}
		fields := strings.Fields(string(data[closeParen+2:]))
		if len(fields) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	var out []int
	seen := map[int]bool{}
	queue := []int{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		out = append(out, cur)
		queue = append(queue, children[cur]...)
	}
	return out
}

func parseProcNetTCP(path, proto string, v6 bool) []procListenSocket {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []procListenSocket
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			continue
		}
		// TCP_LISTEN == 0x0A
		if fields[3] != "0A" {
			continue
		}
		addrPort := strings.SplitN(fields[1], ":", 2)
		if len(addrPort) != 2 {
			continue
		}
		port64, err := strconv.ParseUint(addrPort[1], 16, 16)
		if err != nil {
			continue
		}
		addr := decodeProcIP(addrPort[0], v6)
		out = append(out, procListenSocket{
			inode: fields[9],
			addr:  addr,
			port:  int(port64),
			proto: proto,
		})
	}
	return out
}

func decodeProcIP(hexAddr string, v6 bool) string {
	raw, err := hex.DecodeString(hexAddr)
	if err != nil {
		return hexAddr
	}
	if !v6 && len(raw) == 4 {
		// /proc/net/tcp stores IPv4 in little-endian 32-bit word.
		return net.IPv4(raw[3], raw[2], raw[1], raw[0]).String()
	}
	if v6 && len(raw) == 16 {
		// /proc/net/tcp6 stores four little-endian 32-bit words.
		var ip net.IP = make([]byte, 16)
		for i := 0; i < 16; i += 4 {
			ip[i] = raw[i+3]
			ip[i+1] = raw[i+2]
			ip[i+2] = raw[i+1]
			ip[i+3] = raw[i]
		}
		return ip.String()
	}
	return hexAddr
}
