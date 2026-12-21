//go:build !linux && !darwin

package terminal

func getPTYInputMode(_ int) (echo, canonical, signals bool, ok bool) {
	return true, true, true, false
}

func scanListeningPortsForPID(_ int) (string, []map[string]any) {
	return "unsupported", []map[string]any{}
}
