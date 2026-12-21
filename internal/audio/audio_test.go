package audio

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/rvabraham/portal/internal/brand"
)

func TestProbePlatformAudioAndPipeSourceFallback(t *testing.T) {
	// Default probe must always return a valid backend without panicking.
	res := ProbePlatformAudio()
	if res.Backend == "" {
		t.Fatalf("expected non-empty backend, got %+v", res)
	}

	// Forced pipe_source mode must report Ready=true.
	t.Setenv("PORTAL_AUDIO_BACKEND", "pipe_source")
	res = ProbePlatformAudio()
	if res.Backend != "pipe_source" || !res.Ready {
		t.Fatalf("expected ready pipe_source, got %+v", res)
	}

	// Pipe file fallback writes and reads exact PCM bytes.
	pipeFile := filepath.Join(t.TempDir(), "portal-pcm.raw")
	if err := os.WriteFile(pipeFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORTAL_AUDIO_PIPE", pipeFile)
	sink := newPlatformSink()
	want := []byte{0x01, 0x02, 0x03, 0x04, 0x7f, 0x00}
	if err := sink.WritePCM(brand.SubprotocolAudioMicPCM16k, want); err != nil {
		t.Fatalf("WritePCM: %v", err)
	}
	var got bytes.Buffer
	if err := sink.ReadPCM(context.Background(), brand.SubprotocolAudioMicPCM16k, &got); err != nil {
		t.Fatalf("ReadPCM: %v", err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("PCM mismatch: got %x, want %x", got.Bytes(), want)
	}
}
