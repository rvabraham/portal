package terminal

import (
	"bytes"
	"testing"

	"github.com/rvabraham/portal/internal/ghostty"
)

const corpusBytes = 100 << 20 // 100 MiB

func makeCorpusChunk() []byte {
	line := []byte("\x1b[32mINFO\x1b[0m 2026-12-21T07:00:00Z service=portal msg=\"processing frame\" bytes=4096 status=ok\r\n")
	var buf bytes.Buffer
	for buf.Len()+len(line) <= 64*1024 {
		buf.Write(line)
	}
	return buf.Bytes()
}

func BenchmarkStandaloneVTWrite100MB(b *testing.B) {
	chunk := makeCorpusChunk()
	iters := corpusBytes / len(chunk)
	b.SetBytes(int64(iters * len(chunk)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		term, err := ghostty.NewTerminal(120, 40, nil)
		if err != nil {
			b.Fatal(err)
		}
		for j := 0; j < iters; j++ {
			term.VTWrite(chunk)
		}
		term.Close()
	}
}

func BenchmarkPortalVTWriteAndRing100MB(b *testing.B) {
	chunk := makeCorpusChunk()
	iters := corpusBytes / len(chunk)
	b.SetBytes(int64(iters * len(chunk)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		term, err := ghostty.NewTerminal(120, 40, nil)
		if err != nil {
			b.Fatal(err)
		}
		ring := newOutputRing(8 << 20)
		for j := 0; j < iters; j++ {
			term.VTWrite(chunk)
			ring.Append(chunk)
		}
		term.Close()
	}
}
