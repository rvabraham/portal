package ghostty

import (
	"bytes"
	"testing"
	"time"

	"go.mitchellh.com/libghostty"
)

// TestThroughput100MBVTWrite verifies Portal's coarse ghostty.Terminal.VTWrite
// wrapper achieves >= 85% of standalone libghostty-vt throughput on a 100 MB
// realistic ANSI/text stream.
func TestThroughput100MBVTWrite(t *testing.T) {
	const totalBytes = 100 << 20 // 100 MiB
	const chunkSize = 32 << 10   // 32 KiB (matches server PTY read buffer)

	line := []byte("\x1b[32mportal\x1b[0m \x1b[1;36minfo\x1b[0m processed request id=0193f1a2 latency=0.42ms status=200 path=/api/control\r\n")
	chunk := bytes.Repeat(line, (chunkSize/len(line))+1)[:chunkSize]
	iters := totalBytes / chunkSize

	standalone, err := libghostty.NewTerminal(
		libghostty.WithSize(120, 40),
		libghostty.WithMaxScrollbackBytes(ScrollbackBytes),
	)
	if err != nil {
		t.Fatalf("libghostty.NewTerminal: %v", err)
	}
	defer standalone.Close()

	t0 := time.Now()
	for i := 0; i < iters; i++ {
		standalone.VTWrite(chunk)
	}
	standaloneDur := time.Since(t0)

	wrapped, err := NewTerminal(120, 40, &Effects{
		WritePty: func([]byte) {},
		Title:    func() {},
		Pwd:      func() {},
		Bell:     func() {},
	})
	if err != nil {
		t.Fatalf("NewTerminal: %v", err)
	}
	defer wrapped.Close()

	t1 := time.Now()
	for i := 0; i < iters; i++ {
		wrapped.VTWrite(chunk)
	}
	wrappedDur := time.Since(t1)

	mb := float64(iters*chunkSize) / (1024 * 1024)
	standaloneMBS := mb / standaloneDur.Seconds()
	wrappedMBS := mb / wrappedDur.Seconds()
	pct := (wrappedMBS / standaloneMBS) * 100.0

	t.Logf("100 MiB vt_write: standalone=%.1f MiB/s (%v), portal=%.1f MiB/s (%v), ratio=%.1f%%",
		standaloneMBS, standaloneDur, wrappedMBS, wrappedDur, pct)

	if !testing.Short() && pct < 85.0 {
		t.Fatalf("Portal VTWrite throughput %.1f%% of standalone is below 85%% gate", pct)
	}
}
