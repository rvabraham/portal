//go:build race

package transport_test

import "time"

// Allow extra headroom for -race instrumentation and shared CI runner jitter
// while still catching control RPC latency regressions.
const controlRPCP99Gate = 15 * time.Millisecond
