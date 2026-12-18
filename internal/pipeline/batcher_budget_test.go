package pipeline

import (
	"fmt"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// fakeTok returns one token per rune, truncated to maxLen.
type fakeTok struct{}

func (fakeTok) Encode(text string, maxLength int) ([]int64, []int64, error) {
	n := len(text)
	if n > maxLength {
		n = maxLength
	}
	ids := make([]int64, n)
	mask := make([]int64, n)
	for i := 0; i < n; i++ {
		ids[i] = int64(i + 1)
		mask[i] = 1
	}
	return ids, mask, nil
}

func (fakeTok) Close() error { return nil }

// recordingSession records the (batchSize, seqLen, dim) of each run and returns
// a fixed hidden buffer of the right size for mean pooling.
type recordingSession struct {
	calls      []runCall
	dim        int
	lastHidden []float32
	// sleep lets phase-attribution tests make Run take measurable time.
	sleep time.Duration
}

type runCall struct {
	batchSize int
	seqLen    int
	dim       int
}

func (s *recordingSession) Run(inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, error) {
	s.calls = append(s.calls, runCall{batchSize, seqLen, dim})
	if s.sleep > 0 {
		time.Sleep(s.sleep)
	}
	hidden := make([]float32, batchSize*seqLen*dim)
	for b := 0; b < batchSize; b++ {
		for t := 0; t < seqLen; t++ {
			for d := 0; d < dim; d++ {
				hidden[b*seqLen*dim+t*dim+d] = float32(b*1000 + t*10 + d)
			}
		}
	}
	s.lastHidden = hidden
	return hidden, nil
}

func (s *recordingSession) Close() error { return nil }

var _ onnx.Session = (*recordingSession)(nil)
var _ tokenizer.Tokenizer = fakeTok{}

// embedAsync drives Embed from goroutines so the synchronous result wait
// doesn't deadlock the single batcher goroutine.
func embedAsync(b *Batcher, texts []string, out chan<- Response) {
	resp, err := b.Embed(texts)
	if err != nil {
		out <- Response{Err: err}
		return
	}
	out <- resp
}

func TestBatcherFushesOnTokenBudget(t *testing.T) {
	sess := &recordingSession{dim: 2}
	tok := &gatedTok{started: make(chan struct{}, 8), allowed: make(chan struct{}, 8)}
	b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 100, 7, 0)
	defer b.Close()

	out := make(chan Response, 3)
	// Tokens {1,1,5} sum to exactly the budget; no prefix reaches 7. The first
	// request parks the serial run loop inside Encode; the other two queue while
	// it is blocked, so the idle-flush drain (which encodes inline in serial
	// mode) is guaranteed to see all three and flush one padded run.
	go embedAsync(b, []string{"a"}, out)
	waitOn(t, tok.started)
	go embedAsync(b, []string{"b"}, out)
	go embedAsync(b, []string{"efghi"}, out)
	waitQueued(t, b, 2)
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}
	for range 3 {
		r := <-out
		if r.Err != nil {
			t.Fatalf("unexpected error: %v", r.Err)
		}
	}

	// All three requests were queued before the drain ran, so they must flush
	// as one run: budget 7 admits {1,1,5} and the padded run is 3×5 slots.
	if len(sess.calls) != 1 {
		t.Fatalf("expected one fully-coalesced run, got %d: %v", len(sess.calls), sess.calls)
	}
	if sess.calls[0].batchSize != 3 {
		t.Fatalf("expected batchSize 3, got %d: %v", sess.calls[0].batchSize, sess.calls)
	}
	if sess.calls[0].seqLen != 5 {
		t.Fatalf("expected seqLen 5 (padded to longest), got %d", sess.calls[0].seqLen)
	}
	if got := b.Tokens(); got != 7 {
		t.Fatalf("expected 7 total tokens, got %d", got)
	}
	if eff := b.paddingEfficiency(); eff != 7.0/15.0 {
		t.Fatalf("expected padding efficiency 7/15, got %f", eff)
	}
}

func TestBatcherCarriesTokenOverflowIntoNextRun(t *testing.T) {
	sess := &gatedSession{
		recordingSession: recordingSession{dim: 2},
		runStarted:       make(chan struct{}, 4),
		runRelease:       make(chan struct{}, 4),
	}
	b := NewBatcher(sess, fakeTok{}, 2, 16, false, "mean", 1000, 10, 5, 0)
	out := make(chan Response, 3)

	go embedAsync(b, []string{"a"}, out)
	waitOn(t, sess.runStarted)
	go embedAsync(b, []string{"abcd"}, out)
	go embedAsync(b, []string{"wxyz"}, out)
	waitQueued(t, b, 2)
	sess.runRelease <- struct{}{}
	if r := <-out; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("first response = %+v", r)
	}
	waitOn(t, sess.runStarted)
	sess.runRelease <- struct{}{}
	if r := <-out; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("overflow-flushed response = %+v", r)
	}

	closed := make(chan struct{})
	go func() {
		_ = b.Close()
		close(closed)
	}()
	waitOn(t, sess.runStarted)
	sess.runRelease <- struct{}{}
	<-closed
	if r := <-out; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("carried response = %+v", r)
	}
	if len(sess.calls) != 3 {
		t.Fatalf("runs = %v, want initial request plus separate four-token requests", sess.calls)
	}
	for _, call := range sess.calls {
		if call.batchSize != 1 {
			t.Fatalf("overflow crossed token budget in run %+v", call)
		}
	}
}

func TestBatcherHonorsMaxBatchBeforeIdleDrain(t *testing.T) {
	for _, tc := range []struct {
		name            string
		tokenizeWorkers int
	}{
		{name: "serial"},
		{name: "asynchronous", tokenizeWorkers: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := &recordingSession{dim: 2}
			b := NewBatcher(sess, fakeTok{}, 2, 16, false, "mean", 0, 1, 0, tc.tokenizeWorkers)
			defer b.Close()

			out := make(chan Response, 4)
			for i := range 4 {
				go embedAsync(b, []string{fmt.Sprintf("request-%d", i)}, out)
			}
			for range 4 {
				if resp := <-out; resp.Err != nil {
					t.Fatal(resp.Err)
				}
			}
			if len(sess.calls) != 4 {
				t.Fatalf("got %d inference runs, want 4", len(sess.calls))
			}
			for _, call := range sess.calls {
				if call.batchSize != 1 {
					t.Fatalf("max_batch=1 produced inference batch size %d", call.batchSize)
				}
			}
		})
	}
}

func TestBatcherWindowCoalescesAfterRun(t *testing.T) {
	const windowMS = 100
	sess := &gatedSession{runStarted: make(chan struct{}, 8), runRelease: make(chan struct{}, 8)}
	sess.dim = 2
	b := NewBatcher(sess, fakeTok{}, 2, 16, false, "mean", windowMS, 100, 0, 0)
	defer func() { _ = b.Close() }()

	out := make(chan Response, 3)
	go embedAsync(b, []string{"a"}, out)
	waitOn(t, sess.runStarted)

	// A second request queues while the first run is in flight.
	go embedAsync(b, []string{"b"}, out)
	waitQueued(t, b, 1)
	sess.runRelease <- struct{}{}

	// It arrives within the window that started with the first dispatch, so it
	// must share the next run rather than flush alone.
	go embedAsync(b, []string{"c"}, out)
	waitOn(t, sess.runStarted)
	sess.runRelease <- struct{}{}

	for range 3 {
		if resp := <-out; resp.Err != nil {
			t.Fatalf("embed failed: %v", resp.Err)
		}
	}
	if len(sess.calls) != 2 || sess.calls[0].batchSize != 1 || sess.calls[1].batchSize != 2 {
		t.Fatalf("runs = %v, want one batch of 1 and one of 2", sess.calls)
	}
}

func TestBatcherNeverSplitsOversizedRequest(t *testing.T) {
	sess := &recordingSession{dim: 2}
	b := NewBatcher(sess, fakeTok{}, 2, 16, false, "mean", 0, 100, 3, 0)
	defer b.Close()

	out := make(chan Response, 1)
	go embedAsync(b, []string{"vwxyz"}, out) // 5 tokens > budget 3
	r := <-out
	if r.Err != nil {
		t.Fatalf("unexpected error: %v", r.Err)
	}
	if len(r.Embeddings) != 1 {
		t.Fatalf("expected 1 embedding, got %d", len(r.Embeddings))
	}
	if len(sess.calls) != 1 || sess.calls[0].batchSize != 1 {
		t.Fatalf("expected a single unsplit run, got %+v", sess.calls)
	}
}

func TestBatcherCountOnlyMode(t *testing.T) {
	sess := &recordingSession{dim: 2}
	tok := &gatedTok{started: make(chan struct{}, 8), allowed: make(chan struct{}, 8)}
	// maxBatchTokens = 0 -> count-only flush at maxBatch=2. The first request
	// parks the run loop in Encode; the other two queue while it is blocked, so
	// the idle-flush drain deterministically pairs two requests and the third
	// flushes alone.
	b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 2, 0, 0)
	defer b.Close()

	out := make(chan Response, 3)
	go embedAsync(b, []string{"a"}, out)
	waitOn(t, tok.started)
	go embedAsync(b, []string{"b"}, out)
	go embedAsync(b, []string{"c"}, out)
	waitQueued(t, b, 2)
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}
	for range 3 {
		r := <-out
		if r.Err != nil {
			t.Fatalf("unexpected error: %v", r.Err)
		}
		if len(r.Embeddings) != 1 {
			t.Fatalf("request was split: expected 1 embedding, got %d", len(r.Embeddings))
		}
	}
	// Count-only mode truncates the first drain at maxBatch 2; the third queued
	// request flushes on its own. Two runs of sizes {2,1}, nothing oversized,
	// no request split.
	if len(sess.calls) != 2 {
		t.Fatalf("expected 2 runs (2+1), got %d: %v", len(sess.calls), sess.calls)
	}
	if sess.calls[0].batchSize != 2 || sess.calls[1].batchSize != 1 {
		t.Fatalf("unexpected batch sizes: %+v", sess.calls)
	}
}

func TestBatcherDistributesEmbeddingsToRightRequests(t *testing.T) {
	sess := &recordingSession{dim: 2}
	tok := &gatedTok{started: make(chan struct{}, 8), allowed: make(chan struct{}, 8)}
	// Serial tokenization (tokenizeWorkers=0) plus gates pins the order: the
	// first request parks the run loop in Encode while the other two queue
	// behind it, so all three flush in one run at batch slots 0, 1, 2.
	b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 100, 6, 0)
	defer b.Close()

	// One result channel per request: each reply must carry its own slot's
	// embedding, so swapping two offsets cannot pass.
	results := []chan Response{make(chan Response, 1), make(chan Response, 1), make(chan Response, 1)}
	go embedAsync(b, []string{"a"}, results[0])
	waitOn(t, tok.started)
	go embedAsync(b, []string{"b"}, results[1])
	waitQueued(t, b, 1)
	go embedAsync(b, []string{"c"}, results[2])
	waitQueued(t, b, 2)
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}
	tok.allowed <- struct{}{}

	for i, ch := range results {
		r := <-ch
		if r.Err != nil {
			t.Fatalf("request %d: unexpected error: %v", i, r.Err)
		}
		if len(r.Embeddings) != 1 {
			t.Fatalf("request %d: expected its own 1 embedding, got %d", i, len(r.Embeddings))
		}
		// Slot i of the fake's hidden buffer is [i*1000, i*1000+1]; one token
		// per text means seqLen=1 and mean pooling yields that vector exactly.
		want := string(f32Bytes([]float32{float32(i * 1000), float32(i*1000 + 1)}))
		if got := string(r.Embeddings[0]); got != want {
			t.Fatalf("request %d got another request's slice: got %v, want %v", i, r.Embeddings[0], want)
		}
	}
	if len(sess.calls) != 1 || sess.calls[0].batchSize != 3 {
		t.Fatalf("expected one run of 3 texts, got %+v", sess.calls)
	}
}

func TestBatcherTokenizeErrorIsolation(t *testing.T) {
	sess := &recordingSession{dim: 2}
	b := NewBatcher(sess, errTok{}, 2, 16, false, "mean", 0, 100, 5, 0)
	defer b.Close()

	out := make(chan Response, 1)
	go embedAsync(b, []string{"boom"}, out)
	r := <-out
	if r.Err == nil {
		t.Fatal("expected tokenize error")
	}
	if len(sess.calls) != 0 {
		t.Fatalf("expected no session run on tokenize error, got %d", len(sess.calls))
	}
}

type errTok struct{ fakeTok }

func (errTok) Encode(text string, maxLength int) ([]int64, []int64, error) {
	return nil, nil, fmt.Errorf("boom")
}

// gatedTok blocks each Encode until the test releases it, letting the test
// control exactly when tokenized results become available to the batcher.
type gatedTok struct {
	fakeTok
	started chan struct{}
	allowed chan struct{}
}

func (t *gatedTok) Encode(text string, maxLength int) ([]int64, []int64, error) {
	t.started <- struct{}{}
	<-t.allowed
	return t.fakeTok.Encode(text, maxLength)
}

// gatedSession blocks each Run until released, letting the test hold an
// inference in flight while inspecting whether tokenization is progressing.
type gatedSession struct {
	recordingSession
	runStarted chan struct{}
	runRelease chan struct{}
}

func (s *gatedSession) Run(inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, error) {
	s.runStarted <- struct{}{}
	<-s.runRelease
	return s.recordingSession.Run(inputIDs, attnMask, batchSize, seqLen, dim)
}

var _ onnx.Session = (*gatedSession)(nil)
var _ tokenizer.Tokenizer = (*gatedTok)(nil)

// waitOn waits for a gated signal with a generous timeout so a regression
// fails the test (via t.Fatal) instead of hanging the suite.
func waitOn(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for gated signal")
	}
}

// waitQueued waits until n requests sit in the batcher's pending queue. Used
// with the serial (tokenizeWorkers=0) path, where the run loop encodes from
// reqChan inline: guaranteeing the queue is full before releasing the gate
// makes the idle-flush drain's coalescing deterministic.
func waitQueued(t *testing.T, b *Batcher, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(b.reqChan) < n {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d queued requests, have %d", n, len(b.reqChan))
		}
		time.Sleep(time.Millisecond)
	}
}

// TestAsyncTokenizerOverlapsWork proves dedicated tokenizer workers hide
// tokenization behind inference. Instead of wall-clock timing (which is
// machine- and load-dependent), it uses gates: with tokenizeWorkers >= 1 the
// producer keeps tokenizing the next queued request while the batcher's Run is
// blocked mid-inference; with tokenizeWorkers == 0 the single run loop cannot
// encode while it is inside Run.
func TestAsyncTokenizerOverlapsWork(t *testing.T) {
	t.Run("async tokenization overlaps inference", func(t *testing.T) {
		sess := &gatedSession{runStarted: make(chan struct{}, 8), runRelease: make(chan struct{}, 8)}
		sess.dim = 2
		tok := &gatedTok{started: make(chan struct{}, 8), allowed: make(chan struct{}, 8)}
		b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 100, 1, 1)
		defer b.Close()

		out := make(chan Response, 3)
		go embedAsync(b, []string{"a"}, out)
		go embedAsync(b, []string{"b"}, out)
		go embedAsync(b, []string{"c"}, out)

		// req1 is tokenized, then handed to the run loop which blocks in Run.
		waitOn(t, tok.started)
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)

		// While inference of req1 is held in flight, the producer must already
		// be tokenizing req2 — the definitive overlap signal.
		waitOn(t, tok.started)

		// Drain the remainder one result at a time: R1, E2, R2, E3, R3.
		sess.runRelease <- struct{}{}
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)
		sess.runRelease <- struct{}{}
		waitOn(t, tok.started)
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)
		sess.runRelease <- struct{}{}

		for range 3 {
			r := <-out
			if r.Err != nil {
				t.Fatalf("unexpected error: %v", r.Err)
			}
		}
		if len(sess.calls) != 3 {
			t.Fatalf("expected 3 runs (budget 1), got %d: %v", len(sess.calls), sess.calls)
		}
	})

	t.Run("serial path cannot overlap", func(t *testing.T) {
		sess := &gatedSession{runStarted: make(chan struct{}, 8), runRelease: make(chan struct{}, 8)}
		sess.dim = 2
		tok := &gatedTok{started: make(chan struct{}, 8), allowed: make(chan struct{}, 8)}
		b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 100, 1, 0)
		defer b.Close()

		out := make(chan Response, 3)

		// The run loop tokenizes req1 inline, then blocks inside Run.
		go embedAsync(b, []string{"a"}, out)
		waitOn(t, tok.started)
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)

		// Send the next request only while inference is blocked: in serial mode
		// the single run loop cannot tokenize it, so a short probe must see
		// nothing start.
		go embedAsync(b, []string{"b"}, out)
		select {
		case <-tok.started:
			t.Fatal("serial path tokenized a later request while running")
		case <-time.After(50 * time.Millisecond):
		}

		sess.runRelease <- struct{}{}
		waitOn(t, tok.started)
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)

		go embedAsync(b, []string{"c"}, out)
		select {
		case <-tok.started:
			t.Fatal("serial path tokenized a later request while running")
		case <-time.After(50 * time.Millisecond):
		}

		sess.runRelease <- struct{}{}
		waitOn(t, tok.started)
		tok.allowed <- struct{}{}
		waitOn(t, sess.runStarted)
		sess.runRelease <- struct{}{}

		for range 3 {
			r := <-out
			if r.Err != nil {
				t.Fatalf("unexpected error: %v", r.Err)
			}
		}
		if len(sess.calls) != 3 {
			t.Fatalf("expected 3 runs (budget 1), got %d: %v", len(sess.calls), sess.calls)
		}
	})
}

func TestBatcherWindowFlushesAtMaxBatch(t *testing.T) {
	sess := &gatedSession{runStarted: make(chan struct{}, 8), runRelease: make(chan struct{}, 8)}
	sess.dim = 2
	// A 200ms window with maxBatch 1: the queued follower must flush as soon as
	// the bound is reached, not wait out the window.
	b := NewBatcher(sess, fakeTok{}, 2, 16, false, "mean", 200, 1, 0, 0)
	defer func() { _ = b.Close() }()

	out := make(chan Response, 2)
	go embedAsync(b, []string{"a"}, out)
	waitOn(t, sess.runStarted)
	go embedAsync(b, []string{"b"}, out)
	waitQueued(t, b, 1)
	sess.runRelease <- struct{}{}

	select {
	case <-sess.runStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("maxBatch did not flush before the window elapsed")
	}
	sess.runRelease <- struct{}{}
	for range 2 {
		if resp := <-out; resp.Err != nil {
			t.Fatalf("embed failed: %v", resp.Err)
		}
	}
}

func BenchmarkBatcherTokenBudgetBoundary(b *testing.B) {
	session := &recordingSession{dim: 2}
	batcher := NewBatcher(session, fakeTok{}, 2, 16, false, "mean", 0, 16, 5, 0)
	b.Cleanup(func() { _ = batcher.Close() })
	b.ReportAllocs()
	for b.Loop() {
		if _, err := batcher.Embed([]string{"abcd", "efgh"}); err != nil {
			b.Fatal(err)
		}
	}
}
