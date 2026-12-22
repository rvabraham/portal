package transport_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/terminal"
)

func readVmRSSBytes() (uint64, bool) {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, err := strconv.ParseUint(fields[1], 10, 64)
				if err == nil {
					return kb * 1024, true
				}
			}
		}
	}
	return 0, false
}

func countOpenFDs() (int, bool) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, false
	}
	return len(entries), true
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

// TestScale10kIdleTerminalsRSS proves 10,000 idle libghostty-vt terminal
// replicas stay well below the 2 MiB RSS-per-idle-terminal gate.
func TestScale10kIdleTerminalsRSS(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 10k terminal scale test in -short mode")
	}
	const count = 10_000

	runtime.GC()
	var mBefore runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	rssBefore, hasRSS := readVmRSSBytes()

	terms := make([]*ghostty.Terminal, count)
	t0 := time.Now()
	for i := 0; i < count; i++ {
		term, err := ghostty.NewTerminal(80, 24, &ghostty.Effects{
			WritePty: func([]byte) {},
		})
		if err != nil {
			for j := 0; j < i; j++ {
				terms[j].Close()
			}
			t.Fatalf("NewTerminal(%d): %v", i, err)
		}
		terms[i] = term
	}
	createDur := time.Since(t0)

	runtime.GC()
	var mAfter runtime.MemStats
	runtime.ReadMemStats(&mAfter)
	rssAfter, _ := readVmRSSBytes()

	var heapDelta uint64
	if mAfter.HeapAlloc > mBefore.HeapAlloc {
		heapDelta = mAfter.HeapAlloc - mBefore.HeapAlloc
	}
	var rssDelta uint64
	if hasRSS && rssAfter > rssBefore {
		rssDelta = rssAfter - rssBefore
	}

	perTermHeapKB := float64(heapDelta) / float64(count) / 1024.0
	perTermRSSKB := float64(rssDelta) / float64(count) / 1024.0
	t.Logf("10,000 idle libghostty-vt terminals created in %v: heapDelta=%.2f MiB (%.2f KiB/term), VmRSS before=%.2f MiB after=%.2f MiB delta=%.2f MiB (%.2f KiB/term)",
		createDur,
		float64(heapDelta)/(1024*1024), perTermHeapKB,
		float64(rssBefore)/(1024*1024), float64(rssAfter)/(1024*1024),
		float64(rssDelta)/(1024*1024), perTermRSSKB,
	)

	for i := 0; i < count; i++ {
		terms[i].Close()
	}
	runtime.GC()

	const limitBytes = 2 << 20 // 2 MiB per idle terminal
	if hasRSS && rssDelta > uint64(count)*limitBytes {
		t.Fatalf("idle terminal RSS %.2f KiB/term exceeds 2 MiB limit", perTermRSSKB)
	}
	if heapDelta > uint64(count)*limitBytes {
		t.Fatalf("idle terminal heap %.2f KiB/term exceeds 2 MiB limit", perTermHeapKB)
	}
}

// TestRealOSPTYChurnNoLeaks exercises 500 real OS PTY terminal blocks
// (create, write, snapshot, close) concurrently in bounded batches and asserts
// flat RSS, FD count, and goroutine count.
func TestRealOSPTYChurnNoLeaks(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 500 OS PTY churn soak test in -short mode")
	}
	const batches = 50
	const batchSize = 10
	const total = batches * batchSize

	creator := terminal.NewCreator()
	creator.StateDir = t.TempDir()

	// Warm up one batch so lazy runtime/pool allocations settle before baseline.
	runBatch := func() error {
		var wg sync.WaitGroup
		errs := make(chan error, batchSize)
		for i := 0; i < batchSize; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				blk, err := creator.Create("com.superlogical.terminal.shell", []byte(`{"command":["/bin/sh","-c","echo PORTAL_CHURN_OK; sleep 0.05"],"cols":80,"rows":24}`))
				if err != nil {
					errs <- fmt.Errorf("create: %w", err)
					return
				}
				if err := blk.Start(context.Background(), fmt.Sprintf("block:churn-%d", idx)); err != nil {
					_ = blk.Close("error")
					errs <- fmt.Errorf("start: %w", err)
					return
				}
				time.Sleep(15 * time.Millisecond)
				if _, err := blk.Method(context.Background(), "format", []byte(`{"format":"text"}`)); err != nil {
					_ = blk.Close("error")
					errs <- fmt.Errorf("format: %w", err)
					return
				}
				if err := blk.Close("request"); err != nil {
					errs <- fmt.Errorf("close: %w", err)
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			return err
		}
		return nil
	}

	if err := runBatch(); err != nil {
		t.Fatalf("warmup batch: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	runtime.GC()

	goroutinesBefore := runtime.NumGoroutine()
	fdsBefore, hasFDs := countOpenFDs()
	rssBefore, hasRSS := readVmRSSBytes()

	t0 := time.Now()
	for b := 0; b < batches; b++ {
		if err := runBatch(); err != nil {
			t.Fatalf("batch %d: %v", b, err)
		}
	}
	dur := time.Since(t0)

	// Allow async SIGHUP/waitpid reaping goroutines to finish cleanly.
	time.Sleep(250 * time.Millisecond)
	runtime.GC()

	goroutinesAfter := runtime.NumGoroutine()
	fdsAfter, _ := countOpenFDs()
	rssAfter, _ := readVmRSSBytes()

	fdDelta := fdsAfter - fdsBefore
	grDelta := goroutinesAfter - goroutinesBefore
	var rssDeltaMB float64
	if hasRSS && rssAfter > rssBefore {
		rssDeltaMB = float64(rssAfter-rssBefore) / (1024 * 1024)
	}

	t.Logf("500 real OS PTY churn (%d batches x %d) in %v: goroutines %d->%d (delta=%d), FDs %d->%d (delta=%d), VmRSS %.2f->%.2f MiB (delta=+%.2f MiB)",
		batches, batchSize, dur,
		goroutinesBefore, goroutinesAfter, grDelta,
		fdsBefore, fdsAfter, fdDelta,
		float64(rssBefore)/(1024*1024), float64(rssAfter)/(1024*1024), rssDeltaMB,
	)

	if hasFDs && fdDelta > 10 {
		t.Fatalf("FD leak detected after %d PTYs: delta=%d", total, fdDelta)
	}
	if grDelta > 10 {
		t.Fatalf("goroutine leak detected after %d PTYs: delta=%d", total, grDelta)
	}
	if hasRSS && rssDeltaMB > 64.0 {
		t.Fatalf("excessive RSS growth after %d PTYs: +%.2f MiB", total, rssDeltaMB)
	}
}

// TestControlRPCLatencyP99Under5ms measures 1,000 sequential local Unix socket
// control RPC round-trips and asserts p99 < 5 ms (15 ms under -race).
func TestControlRPCLatencyP99Under5ms(t *testing.T) {
	sock, _, _ := startM2Server(t)
	c := dialControl(t, sock)
	defer c.Close()

	const iters = 1000
	ctx := context.Background()

	// Collect garbage from prior tests so a leftover cycle does not skew p99.
	runtime.GC()

	// Warm up connection and JSON encoders.
	for i := 0; i < 20; i++ {
		var out map[string]any
		if err := c.Call(ctx, "server.whoami", map[string]any{}, &out); err != nil {
			t.Fatalf("warmup server.whoami: %v", err)
		}
	}

	latencies := make([]time.Duration, iters)
	for i := 0; i < iters; i++ {
		var out map[string]any
		start := time.Now()
		if err := c.Call(ctx, "server.whoami", map[string]any{}, &out); err != nil {
			t.Fatalf("iter %d server.whoami: %v", i, err)
		}
		latencies[i] = time.Since(start)
	}

	slices.Sort(latencies)
	p50 := percentile(latencies, 0.50)
	p95 := percentile(latencies, 0.95)
	p99 := percentile(latencies, 0.99)
	maxLat := latencies[len(latencies)-1]

	t.Logf("1,000 Unix socket control RPCs (server.whoami): p50=%v p95=%v p99=%v max=%v (gate=%v)",
		p50, p95, p99, maxLat, controlRPCP99Gate)

	if p99 >= controlRPCP99Gate {
		t.Fatalf("control RPC p99=%v exceeds %v gate", p99, controlRPCP99Gate)
	}
}
