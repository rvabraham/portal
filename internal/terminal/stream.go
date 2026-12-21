package terminal

import (
	"fmt"
	"sync"

	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
)

// outputRing is a fixed-capacity circular buffer of recent stream bytes
// indexed by absolute byte offset from the start of the terminal's output.
// It is not safe for concurrent use without the caller holding Block.mu.
type outputRing struct {
	buf   []byte
	cap   int
	head  int    // write cursor in buf
	size  int    // valid bytes currently stored (<= cap)
	total uint64 // total bytes ever appended
}

func newOutputRing(capacity int) *outputRing {
	// Allocate lazily on first output so idle terminals do not reserve 8 MiB each.
	return &outputRing{
		cap: capacity,
	}
}

func (r *outputRing) ensureCap(needed int) {
	if needed <= len(r.buf) || len(r.buf) >= r.cap {
		return
	}
	newCap := len(r.buf)
	if newCap == 0 {
		newCap = 4096
	}
	for newCap < needed && newCap < r.cap {
		newCap *= 2
	}
	if newCap > r.cap {
		newCap = r.cap
	}
	next := make([]byte, newCap)
	if r.size > 0 {
		curCap := len(r.buf)
		oldest := (r.head - r.size + curCap) % curCap
		n := copy(next, r.buf[oldest:])
		if n < r.size {
			copy(next[n:], r.buf[0:r.size-n])
		}
		r.head = r.size
	} else {
		r.head = 0
	}
	r.buf = next
}

// Reset releases the backing ring buffer while preserving offsets.
func (r *outputRing) Reset() {
	r.buf = nil
	r.head = 0
	r.size = 0
}

// Append writes data into the ring, overwriting the oldest bytes when full.
func (r *outputRing) Append(data []byte) {
	if len(data) == 0 || r.cap <= 0 {
		return
	}
	if len(data) >= r.cap {
		if len(r.buf) < r.cap {
			r.buf = make([]byte, r.cap)
		}
		copy(r.buf, data[len(data)-r.cap:])
		r.head = 0
		r.size = r.cap
		r.total += uint64(len(data))
		return
	}
	r.ensureCap(r.size + len(data))
	curCap := len(r.buf)
	n := copy(r.buf[r.head:], data)
	if n < len(data) {
		copy(r.buf[0:], data[n:])
	}
	r.head = (r.head + len(data)) % curCap
	r.size += len(data)
	if r.size > curCap {
		r.size = curCap
	}
	r.total += uint64(len(data))
}

// Total returns the total number of bytes appended (the next absolute offset).
func (r *outputRing) Total() uint64 { return r.total }

// Start returns the absolute offset of the oldest retained byte.
func (r *outputRing) Start() uint64 { return r.total - uint64(r.size) }

// ReadFrom returns a copy of all retained bytes starting at absOffset.
// It returns ok=false if absOffset is older than Start or ahead of Total.
func (r *outputRing) ReadFrom(absOffset uint64) ([]byte, bool) {
	start := r.Start()
	if absOffset < start || absOffset > r.total {
		return nil, false
	}
	want := int(r.total - absOffset)
	if want == 0 {
		return nil, true
	}
	curCap := len(r.buf)
	if curCap == 0 {
		return nil, false
	}
	out := make([]byte, want)
	oldest := (r.head - r.size + curCap) % curCap
	off := (oldest + int(absOffset-start)) % curCap
	n := copy(out, r.buf[off:])
	if n < want {
		copy(out[n:], r.buf[0:])
	}
	return out, true
}

// streamMsg is one queued item for a streamConsumer writer goroutine.
type streamMsg struct {
	kind    streamMsgKind
	raw     []byte
	control any
}

type streamMsgKind uint8

const (
	streamMsgRaw streamMsgKind = iota
	streamMsgControl
)

// streamConsumer buffers outgoing data/control frames for one attached
// WebSocket so readLoop never blocks on a slow client.
type streamConsumer struct {
	sink   server.DataSink
	owner  *Block
	ch     chan streamMsg
	stopCh chan struct{}
	once   sync.Once
}

func newStreamConsumer(b *Block, sink server.DataSink) *streamConsumer {
	sc := &streamConsumer{
		sink:   sink,
		owner:  b,
		ch:     make(chan streamMsg, 256),
		stopCh: make(chan struct{}),
	}
	go sc.run()
	return sc
}

func (sc *streamConsumer) run() {
	for {
		select {
		case <-sc.stopCh:
			return
		case msg := <-sc.ch:
			var err error
			switch msg.kind {
			case streamMsgRaw:
				data := msg.raw
				for len(data) > 0 {
					n := len(data)
					if n > protocol.MaxStreamMessage {
						n = protocol.MaxStreamMessage
					}
					if err = sc.sink.WriteRaw(data[:n]); err != nil {
						break
					}
					data = data[n:]
				}
			case streamMsgControl:
				err = sc.sink.WriteControl(msg.control)
			}
			if err != nil {
				sc.stop()
				return
			}
		}
	}
}

// deliverLocked enqueues raw stream bytes without blocking readLoop.
// Caller must hold sc.owner.mu.
func (sc *streamConsumer) deliverLocked(chunk []byte) {
	select {
	case sc.ch <- streamMsg{kind: streamMsgRaw, raw: chunk}:
	default:
		sc.stopLocked()
	}
}

// resizeLocked enqueues a rex1 resize frame. Caller must hold sc.owner.mu.
func (sc *streamConsumer) resizeLocked(cols, rows, cellW, cellH int, owner string) {
	msg := protocol.Rex1Resize{
		Type:         "resize",
		Cols:         cols,
		Rows:         rows,
		CellWidthPx:  cellW,
		CellHeightPx: cellH,
		Owner:        owner,
	}
	select {
	case sc.ch <- streamMsg{kind: streamMsgControl, control: msg}:
	default:
		sc.stopLocked()
	}
}

// childExitedLocked enqueues a rex1 child_exited frame. Caller must hold sc.owner.mu.
func (sc *streamConsumer) childExitedLocked(exitCode int, _ string) {
	msg := protocol.Rex1ChildExited{
		Type:     "child_exited",
		ExitCode: exitCode,
	}
	select {
	case sc.ch <- streamMsg{kind: streamMsgControl, control: msg}:
	default:
	}
}

// stopLocked closes the consumer and removes it from owner.streams.
// Caller must hold sc.owner.mu.
func (sc *streamConsumer) stopLocked() {
	sc.once.Do(func() {
		close(sc.stopCh)
		delete(sc.owner.streams, sc)
	})
}

func (sc *streamConsumer) stop() {
	sc.owner.mu.Lock()
	sc.stopLocked()
	sc.owner.mu.Unlock()
}

// terminalStream implements server.DataProvider for a terminal Block.
type terminalStream struct {
	b *Block
}

func (ts *terminalStream) Attach(sink server.DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (server.DetachFunc, error) {
	_ = wantsRichFrames

	b := ts.b
	b.mu.Lock()
	if b.term == nil {
		b.mu.Unlock()
		return nil, fmt.Errorf("terminal not started")
	}

	if !resume {
		var snap []byte
		var err error
		if wantsFullSnapshot {
			snap, err = b.term.Snapshot()
		} else {
			snap, err = b.term.Format("vt", false, false)
		}
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		cols, rows, cw, ch, owner := b.cols, b.rows, b.cellW, b.cellH, b.sizeOwner
		fg, bg := b.term.Foreground(), b.term.Background()

		// Send initial snapshot + resize (+ theme) before exposing sc to
		// readLoop, all while holding b.mu so no live chunk interleaves ahead.
		if err := sink.WriteSnapshot(snap); err != nil {
			b.mu.Unlock()
			return nil, err
		}
		if err := sink.WriteControl(protocol.Rex1Resize{
			Type:         "resize",
			Cols:         cols,
			Rows:         rows,
			CellWidthPx:  cw,
			CellHeightPx: ch,
			Owner:        owner,
		}); err != nil {
			b.mu.Unlock()
			return nil, err
		}
		if fg != "" && bg != "" {
			_ = sink.WriteControl(protocol.Rex1Theme{
				Type:       "theme",
				Foreground: fg,
				Background: bg,
			})
		}
		sc := newStreamConsumer(b, sink)
		b.streams[sc] = struct{}{}
		b.mu.Unlock()
		return sc.stop, nil
	}

	// RESUME path: replay exact missing bytes [resumeOffset, total) from
	// the ring and register consumer atomically under b.mu.
	replay, ok := b.ring.ReadFrom(resumeOffset)
	if !ok {
		b.mu.Unlock()
		return nil, fmt.Errorf("resume offset %d outside ring [%d, %d]", resumeOffset, b.ring.Start(), b.ring.Total())
	}
	sc := newStreamConsumer(b, sink)
	if len(replay) > 0 {
		sc.deliverLocked(replay)
	}
	b.streams[sc] = struct{}{}
	b.mu.Unlock()
	return sc.stop, nil
}

func (ts *terminalStream) TotalSent() uint64 {
	ts.b.mu.Lock()
	defer ts.b.mu.Unlock()
	return ts.b.ring.Total()
}

func (ts *terminalStream) RingStart() uint64 {
	ts.b.mu.Lock()
	defer ts.b.mu.Unlock()
	return ts.b.ring.Start()
}
