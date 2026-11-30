package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestStatsHubReplacesAnUndrainedFrame(t *testing.T) {
	h := newStatsHub(4)
	ch, _, cancel, ok := h.subscribe()
	if !ok {
		t.Fatal("subscribe refused below the bound")
	}
	defer cancel()

	h.publish(statsEvent{Kind: "frame", HTML: "one"})
	h.publish(statsEvent{Kind: "frame", HTML: "two"})

	select {
	case payload := <-ch:
		var ev statsEvent
		if err := json.Unmarshal(payload, &ev); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if ev.HTML != "two" {
			t.Fatalf("delivered frame = %q, want the newest", ev.HTML)
		}
	default:
		t.Fatal("no frame delivered after the replacement")
	}
}

func TestStatsPublishAndSSESurviveAnEncodeFailure(t *testing.T) {
	real := marshalEvent
	marshalEvent = func(any) ([]byte, error) { return nil, errors.New("nope") }
	t.Cleanup(func() { marshalEvent = real })

	h := newStatsHub(1)
	h.publish(statsEvent{Kind: "frame", HTML: "x"})
	if h.latest != nil {
		t.Fatal("a failed encode still stored a payload")
	}

	var buf bytes.Buffer
	writeSSE(&buf, statsEvent{Kind: "frame", HTML: "x"})
	if buf.Len() != 0 {
		t.Fatalf("writeSSE wrote %q despite the encode failure", buf.String())
	}
}

func TestStatsLoopFloorsAZeroRetryDelay(t *testing.T) {
	s := &statsService{hub: newStatsHub(1), retryDelay: 0}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.loop(ctx, "true", "", time.Second, 300) // must return without touching time.After
}

func TestStatsLoopStopsWhenCancelledDuringBackoff(t *testing.T) {
	s := &statsService{hub: newStatsHub(1), retryDelay: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.loop(ctx, "true", "", time.Second, 300)
		close(done)
	}()

	// Wait until the loop has published its unavailable status, which is the
	// last thing before it parks in the backoff select.
	for {
		s.hub.mu.Lock()
		published := s.hub.latest != nil
		s.hub.mu.Unlock()
		if published {
			break
		}
		runtime.Gosched()
	}
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not return when its context was cancelled during backoff")
	}
}

func TestStatsLoopStopsWhenCancelledWhileSupervising(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	script := filepath.Join(dir, "slow.sh")
	body := "#!/bin/sh\n: > " + marker + "\nexec sleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	s := &statsService{hub: newStatsHub(1), retryDelay: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.loop(ctx, script, "", time.Second, 300)
		close(done)
	}()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		runtime.Gosched()
	}
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not return when its context was cancelled during supervision")
	}
}

func TestSuperviseReportsAPipeFailure(t *testing.T) {
	real := stdoutPipe
	stdoutPipe = func(*exec.Cmd) (io.ReadCloser, error) { return nil, errors.New("pipe failed") }
	t.Cleanup(func() { stdoutPipe = real })

	err := newStatsService().supervise(context.Background(), "true", "", time.Second, 300)
	if err == nil || err.Error() != "pipe failed" {
		t.Fatalf("supervise = %v, want the pipe failure", err)
	}
}

func TestSuperviseReportsAStartFailure(t *testing.T) {
	err := newStatsService().supervise(context.Background(), filepath.Join(t.TempDir(), "no-such-producer"), "", time.Second, 300)
	if err == nil {
		t.Fatal("supervise with a missing producer returned nil")
	}
}

func TestSuperviseKillsAProducerThatOverrunsTheFrameBuffer(t *testing.T) {
	script := filepath.Join(t.TempDir(), "big.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nhead -c 1100000 /dev/zero | tr '\\0' x\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	err := newStatsService().supervise(context.Background(), script, "", time.Second, 300)
	if err == nil || err == io.EOF {
		t.Fatalf("supervise = %v, want the scanner's overlong-line error", err)
	}
}

func TestHandleStatsOnlyServesItsExactPath(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
	rec := httptest.NewRecorder()
	b.handleStats(rec, httptest.NewRequest(http.MethodGet, "/stats/extra", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /stats/extra on the handler = %d, want 404", rec.Code)
	}
}

// plainWriter is an http.ResponseWriter with no Flusher.
type plainWriter struct {
	h    http.Header
	code int
	body bytes.Buffer
}

func (w *plainWriter) Header() http.Header         { return w.h }
func (w *plainWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *plainWriter) WriteHeader(code int)        { w.code = code }

func TestStatsStreamNeedsAFlusher(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
	w := &plainWriter{h: make(http.Header)}
	b.handleStatsStream(w, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
	if w.code != http.StatusInternalServerError || !bytes.Contains(w.body.Bytes(), []byte("streaming unsupported")) {
		t.Fatalf("stream without a flusher = %d %q, want 500", w.code, w.body.String())
	}
}

// failWriter fails the write whose one-based call number is failAt; Flush
// publishes a frame so the stream loop has a message to write.
type failWriter struct {
	h       http.Header
	writes  int
	failAt  int
	onFlush func()
}

func (w *failWriter) Header() http.Header { return w.h }
func (w *failWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, errors.New("write failed")
	}
	return len(p), nil
}
func (w *failWriter) WriteHeader(int) {}
func (w *failWriter) Flush() {
	if w.onFlush != nil {
		f := w.onFlush
		w.onFlush = nil
		f()
	}
}

func TestStatsStreamReturnsWhenAWriteFails(t *testing.T) {
	// The first three writes are the starting frame; the stream's own writes
	// follow, so 4/5/6 fail at the prefix, the payload and the terminator.
	for _, failAt := range []int{4, 5, 6} {
		b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
		b.stats.hub.publish(statsEvent{Kind: "frame", HTML: "latest"})

		w := &failWriter{h: make(http.Header), failAt: failAt}
		w.onFlush = func() { b.stats.hub.publish(statsEvent{Kind: "frame", HTML: "next"}) }

		done := make(chan struct{})
		go func() {
			b.handleStatsStream(w, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("the stream handler did not return after write %d failed", failAt)
		}
		if w.writes != failAt {
			t.Fatalf("writes = %d, want the handler to stop at %d", w.writes, failAt)
		}
	}
}

func TestDecodeEventFallsBackOnGarbage(t *testing.T) {
	ev := decodeEvent([]byte("not json"))
	if ev.Kind != "status" || ev.Text != "the live dashboard is starting" {
		t.Fatalf("decodeEvent garbage = %+v", ev)
	}
}
