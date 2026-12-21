package clipboard

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestClipboardChunkedReadTTLAndClear(t *testing.T) {
	st := NewStore(1024*1024, 50*time.Millisecond)
	big := bytes.Repeat([]byte("A"), DefaultChunkSize+123)
	rev, ok := st.Write(big, "text/plain", "cli-1")
	if !ok || rev != 1 {
		t.Fatalf("Write: rev=%d ok=%v", rev, ok)
	}
	var out strings.Builder
	offset := 0
	for {
		r := st.ReadChunk(offset, DefaultChunkSize)
		out.WriteString(r.Data)
		offset += len(r.Data)
		if r.EOF {
			break
		}
	}
	if out.Len() != len(big) {
		t.Fatalf("reassembled len = %d, want %d", out.Len(), len(big))
	}

	// TTL expiration.
	time.Sleep(70 * time.Millisecond)
	r := st.ReadChunk(0, DefaultChunkSize)
	if !r.EOF || r.Data != "" {
		t.Fatalf("expected expired clipboard entry, got %+v", r)
	}

	st.Write([]byte("hello"), "", "cli-1")
	st.Clear()
	if r := st.ReadChunk(0, 64); !r.EOF || r.Data != "" {
		t.Fatalf("expected empty after Clear, got %+v", r)
	}
}
