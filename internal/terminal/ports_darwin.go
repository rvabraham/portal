//go:build darwin

package terminal

import (
	"context"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func getPTYInputMode(fd int) (echo, canonical, signals bool, ok bool) {
	ts, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil || ts == nil {
		return true, true, true, false
	}
	return (ts.Lflag & unix.ECHO) != 0,
		(ts.Lflag & unix.ICANON) != 0,
		(ts.Lflag & unix.ISIG) != 0,
		true
}

func scanListeningPortsForPID(rootPID int) (string, []map[string]any) {
	if rootPID <= 0 {
		return "ok", []map[string]any{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-p", strconv.Itoa(rootPID), "-iTCP", "-sTCP:LISTEN", "-F", "pcn").Output()
	if err != nil {
		return "ok", []map[string]any{}
	}
	var ports []map[string]any
	var curPID int
	var curCmd string
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
		case 'c':
			curCmd = line[1:]
		case 'n':
			host, portStr, splitErr := net.SplitHostPort(line[1:])
			if splitErr != nil {
				continue
			}
			port, perr := strconv.Atoi(portStr)
			if perr != nil {
				continue
			}
			if host == "*" {
				host = "0.0.0.0"
			}
			entry := map[string]any{
				"port":     port,
				"address":  host,
				"protocol": "tcp",
				"pid":      curPID,
			}
			if curCmd != "" {
				entry["process"] = curCmd
			}
			ports = append(ports, entry)
		}
	}
	if ports == nil {
		ports = []map[string]any{}
	}
	return "ok", ports
}
