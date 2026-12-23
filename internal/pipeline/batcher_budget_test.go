package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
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

// Run each case with a virtual clock and one producer in async mode so ready
// order is deterministic. A blocked first inference lets both queues fill.
func inBatchModes(t *testing.T, run func(*testing.T, int)) {
	t.Helper()
	for workers, name := range []string{"serial", "async"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { run(t, workers) })
		})
	}
}

// Make each text identifiable even across runs. All but the first token are
// masked: treating the mask sum as the encoded length would hide every split.
type paddingTok struct {
	fakeTok
	calls int
}

var errPaddingText = errors.New("bad padding test text")

func (tok *paddingTok) Encode(text string, maxLen int) ([]int64, []int64, error) {
	tok.calls++
	if text == "bad" {
		return nil, nil, errPaddingText
	}
	ids, mask, err := tok.fakeTok.Encode(text, maxLen)
	ids[0] = int64(text[0])
	clear(mask[1:])
	return ids, mask, err
}

type paddingSession struct {
	gatedSession
	deadlines []time.Time
	failAt    int
	failure   error
}

// A distinct wait per run makes incorrect attribution visible even when two
// runs have the same shape. CLS returns [text ID, position within this run].
func (s *paddingSession) RunContextAdmitted(ctx context.Context, ids, mask []int64, rows, width, dim int) ([]float32, time.Duration, error) {
	s.deadlines = append(s.deadlines, DeadlineOf(ctx))
	hidden, err := s.gatedSession.Run(ids, mask, rows, width, dim)
	wait := time.Duration(len(s.calls)) * time.Microsecond
	if len(s.calls) == s.failAt {
		return nil, wait, s.failure
	}
	for i := range rows {
		hidden[i*width*dim] = float32(ids[i*width])
		hidden[i*width*dim+1] = float32(i)
	}
	return hidden, wait, err
}

func queueTexts(b *Batcher, ctx context.Context, texts ...string) chan Response {
	// Leave room for an erroneous second answer so we can detect it at close.
	out := make(chan Response, 2)
	b.reqChan <- Request{Texts: texts, Result: out, Ctx: ctx, Deadline: DeadlineOf(ctx)}
	return out
}

func checkReady(t *testing.T, b *Batcher, want int) {
	t.Helper()
	synctest.Wait()
	got := len(b.reqChan)
	if b.tokenizeWorkers > 0 {
		got = len(b.workChan)
	}
	if got != want {
		t.Fatalf("ready queue = %d, want %d", got, want)
	}
}

func startPaddingBatch(t *testing.T, workers, maxBatch, budget int, opts ...BatcherOption) (*Batcher, *paddingSession, chan Response) {
	t.Helper()
	s := &paddingSession{gatedSession: gatedSession{
		runStarted: make(chan struct{}, 16),
		runRelease: make(chan struct{}),
	}}
	p, err := NewPool(func() (onnx.Session, error) { return s, nil }, &paddingTok{}, 1, 2, 128, false, "cls", 10, maxBatch, budget, workers, opts...)
	if err != nil {
		t.Fatal(err)
	}
	b := p.batcher
	t.Cleanup(func() {
		close(s.runRelease)
		_ = p.Close()
	})
	start := time.Now()
	first := queueTexts(b, nil, "x")
	waitOn(t, s.runStarted)
	if !time.Now().Equal(start) {
		t.Fatal("idle request waited for a batching window")
	}
	return b, s, first
}

func checkBatchTotals(t *testing.T, b *Batcher, tokens, slots, requests, runs, failures, admissions int64) {
	t.Helper()
	if b.Tokens() != tokens || b.realTokens.Load() != tokens || b.processedSlots.Load() != slots ||
		b.paddingEfficiency() != float64(tokens)/float64(slots) {
		t.Fatalf("tokens/real/slots/efficiency = %d/%d/%d/%g, want %d/%d/%d/%g",
			b.Tokens(), b.realTokens.Load(), b.processedSlots.Load(), b.paddingEfficiency(),
			tokens, tokens, slots, float64(tokens)/float64(slots))
	}
	if b.Requests() != requests || b.runs.Load() != runs || b.Errors() != failures || b.busy.Load() != 0 ||
		b.admissionWaitUs.Load() != admissions*(admissions+1)/2 {
		t.Fatalf("requests/runs/errors/busy/wait = %d/%d/%d/%d/%d, want %d/%d/%d/0/%d",
			b.Requests(), b.runs.Load(), b.Errors(), b.busy.Load(), b.admissionWaitUs.Load(),
			requests, runs, failures, admissions*(admissions+1)/2)
	}
}

func TestBatcherPaddingBoundaries(t *testing.T) {
	const budget = 16384
	for _, tc := range []struct {
		name     string
		maxBatch int
		budget   int
		requests [][]int
		want     []runCall
	}{
		{"below floor", 32, budget, [][]int{{16}, {47}}, []runCall{{2, 47, 2}}},
		{"at floor", 32, budget, [][]int{{16}, {48}}, []runCall{{1, 16, 2}, {1, 48, 2}}},
		{"above floor", 32, budget, [][]int{{16}, {49}}, []runCall{{1, 16, 2}, {1, 49, 2}}},
		{"below quarter", 32, budget, [][]int{{60}, {99}}, []runCall{{2, 99, 2}}},
		{"at quarter", 32, budget, [][]int{{60}, {100}}, []runCall{{2, 100, 2}}},
		{"above quarter", 32, budget, [][]int{{60}, {101}}, []runCall{{1, 60, 2}, {1, 101, 2}}},
		{"short long", 32, budget, [][]int{{16}, {128}}, []runCall{{1, 16, 2}, {1, 128, 2}}},
		{"long short", 32, budget, [][]int{{128}, {16}}, []runCall{{1, 128, 2}, {1, 16, 2}}},
		{"equal", 32, budget, [][]int{{128}, {128}}, []runCall{{2, 128, 2}}},
		{"truncated", 32, budget, [][]int{{128}, {256}}, []runCall{{2, 128, 2}}},
		{"internal padding", 32, budget, [][]int{{16, 128}, {128}}, []runCall{{3, 128, 2}}},
		{"multi row prefix", 32, budget, [][]int{{16, 16}, {32}}, []runCall{{2, 16, 2}, {1, 32, 2}}},
		{"multi row candidate", 32, budget, [][]int{{32}, {16, 16}}, []runCall{{1, 32, 2}, {2, 16, 2}}},
		{"accumulated prefix", 32, budget, [][]int{{16}, {16}, {32}}, []runCall{{2, 16, 2}, {1, 32, 2}}},
		{"repeated carry", 32, budget, [][]int{{128}, {16}, {16}, {128}}, []runCall{{1, 128, 2}, {2, 16, 2}, {1, 128, 2}}},
		{"seven tokens", 32, 7, [][]int{{1}, {1}, {5}}, []runCall{{3, 5, 2}}},
		{"no complete vector", 32, budget, [][]int{{3}, {8}}, []runCall{{2, 8, 2}}},
		{"no complete vector reversed", 32, budget, [][]int{{8}, {3}}, []runCall{{2, 8, 2}}},
		{"first vector and tail", 32, budget, [][]int{{5}, {8}}, []runCall{{1, 5, 2}, {1, 8, 2}}},
		{"same tail", 32, budget, [][]int{{13}, {15}}, []runCall{{2, 15, 2}}},
		{"same tail reversed", 32, budget, [][]int{{15}, {13}}, []runCall{{2, 15, 2}}},
		{"cross tail", 32, budget, [][]int{{13}, {16}}, []runCall{{1, 13, 2}, {1, 16, 2}}},
		{"cross tail reversed", 32, budget, [][]int{{16}, {13}}, []runCall{{1, 16, 2}, {1, 13, 2}}},
		{"skip vector", 32, budget, [][]int{{45}, {52}}, []runCall{{1, 45, 2}, {1, 52, 2}}},
		{"skip vector reversed", 32, budget, [][]int{{52}, {45}}, []runCall{{1, 52, 2}, {1, 45, 2}}},
		{"overwidth", 32, budget, [][]int{{63}, {256}}, []runCall{{1, 63, 2}, {1, 128, 2}}},
		{"overwidth reversed", 32, budget, [][]int{{256}, {63}}, []runCall{{1, 128, 2}, {1, 63, 2}}},
		{"tail below quarter", 32, budget, [][]int{{63}, {128, 128}}, []runCall{{1, 63, 2}, {2, 128, 2}}},
		{"tail below quarter reversed", 32, budget, [][]int{{128}, {128}, {63}}, []runCall{{2, 128, 2}, {1, 63, 2}}},
		{"retain and reset tail", 32, budget, [][]int{{13}, {14}, {15}, {12}, {16}, {20}}, []runCall{{4, 15, 2}, {2, 20, 2}}},
		{"compatible request maximum", 32, budget, [][]int{{12, 16}, {20}}, []runCall{{3, 20, 2}}},
		{"whole request tail", 32, budget, [][]int{{13, 15}, {16}}, []runCall{{2, 15, 2}, {1, 16, 2}}},
		{"count only ignores tail", 32, 0, [][]int{{13}, {16}}, []runCall{{2, 16, 2}}},
		{"count only", 32, 0, [][]int{{16}, {128}}, []runCall{{2, 128, 2}}},
		{"max batch one", 1, budget, [][]int{{16, 16}, {16}}, []runCall{{2, 16, 2}, {1, 16, 2}}},
		{"oversized alone", 32, 31, [][]int{{16, 16}}, []runCall{{2, 16, 2}}},
		{"strict overflow", 32, 31, [][]int{{16}, {16}, {12, 3}}, []runCall{{1, 16, 2}, {3, 16, 2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, tc.maxBatch, tc.budget)
				results := make([]chan Response, len(tc.requests))
				tokens, slots, calls := int64(1), int64(1), 1 // include the gate run
				for i, lengths := range tc.requests {
					texts := make([]string, len(lengths))
					for j, n := range lengths {
						texts[j] = strings.Repeat(string(rune('a'+calls)), n)
						calls++
						tokens += int64(min(n, 128))
					}
					results[i] = queueTexts(b, nil, texts...)
				}
				checkReady(t, b, len(results))
				s.runRelease <- struct{}{}
				if r := <-first; r.Err != nil || r.AdmissionWait != time.Microsecond {
					t.Fatalf("gate response = %+v", r)
				}

				request, id := 0, 1
				for k, run := range tc.want {
					waitOn(t, s.runStarted)
					if b.busy.Load() != 1 {
						t.Fatal("in-flight run not counted busy")
					}
					s.runRelease <- struct{}{}
					slots += int64(run.batchSize * run.seqLen)
					for pos := 0; pos < run.batchSize; request++ {
						r := <-results[request]
						if r.Err != nil || len(r.Embeddings) != len(tc.requests[request]) || r.AdmissionWait != time.Duration(k+2)*time.Microsecond {
							t.Fatalf("run %d request %d = %+v", k, request, r)
						}
						for _, v := range r.Embeddings {
							if !bytes.Equal(v, floatsToBytes(float32('a'+id), float32(pos))) {
								t.Fatalf("run %d request %d slot %d: wrong embedding %v", k, request, pos, v)
							}
							id++
							pos++
						}
					}
				}
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(s.calls[1:], tc.want) || request != len(results) || b.tokenizer.(*paddingTok).calls != calls {
					t.Fatalf("runs %v, requests %d, encodes %d; want %v, %d, %d", s.calls[1:], request,
						b.tokenizer.(*paddingTok).calls, tc.want, len(results), calls)
				}
				for i, out := range results {
					if len(out) != 0 {
						t.Fatalf("duplicate answer for request %d", i)
					}
				}
				runs := int64(len(tc.want) + 1)
				checkBatchTotals(t, b, tokens, slots, int64(len(results)+1), runs, 0, runs)
			})
		})
	}
}

func TestBatcherCUDAWindowLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		maxBatch int
		budget   int
		widths   []int
		want     []runCall
	}{
		{"time", 32, 16384, []int{13, 45, 127, 13, 45, 127, 13, 45}, []runCall{{8, 127, 2}}},
		{"count", 8, 16384, []int{128, 13, 13, 13, 13, 13, 13, 13}, []runCall{{8, 128, 2}}},
		{"real tokens", 32, 141, []int{13, 128}, []runCall{{2, 128, 2}}},
		{"carry", 32, 140, []int{13, 128, 12}, []runCall{{1, 13, 2}, {2, 128, 2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, tc.maxBatch, tc.budget, WithProvider(onnx.ProviderCUDA))
				out := make([]chan Response, len(tc.widths))
				tokens, slots := int64(1), int64(1)
				for i, n := range tc.widths {
					out[i] = queueTexts(b, nil, strings.Repeat("x", n))
					tokens += int64(n)
				}
				checkReady(t, b, len(out))
				start := time.Now()
				s.runRelease <- struct{}{}
				<-first
				for _, run := range tc.want {
					waitOn(t, s.runStarted)
					var wantDelay time.Duration
					if tc.name == "time" {
						wantDelay = b.timeout
					}
					if elapsed := time.Since(start); elapsed != wantDelay {
						t.Fatalf("dispatch after %s, want %s", elapsed, wantDelay)
					}
					s.runRelease <- struct{}{}
					slots += int64(run.batchSize * run.seqLen)
				}
				synctest.Wait()
				if !slices.Equal(s.calls[1:], tc.want) {
					t.Fatalf("runs = %v, want %v", s.calls[1:], tc.want)
				}
				for i, ch := range out {
					if len(ch) != 1 {
						t.Fatalf("request %d got %d responses", i, len(ch))
					}
					if r := <-ch; r.Err != nil || len(r.Embeddings) != 1 {
						t.Fatalf("request %d = %+v", i, r)
					}
				}
				runs := int64(len(tc.want) + 1)
				checkBatchTotals(t, b, tokens, slots, int64(len(out)+1), runs, 0, runs)
			})
		})
	}
}

func TestBatcherPaddingTimer(t *testing.T) {
	inBatchModes(t, func(t *testing.T, workers int) {
		b, s, first := startPaddingBatch(t, workers, 32, 64)
		start := time.Now()
		s.runRelease <- struct{}{}
		<-first
		<-time.After(3 * time.Millisecond)
		one := queueTexts(b, nil, "a")
		synctest.Wait()
		<-time.After(3 * time.Millisecond)
		two := queueTexts(b, nil, "bb")
		waitOn(t, s.runStarted)
		if elapsed := time.Since(start); elapsed != b.timeout {
			t.Fatalf("dispatch after %s, want original window %s", elapsed, b.timeout)
		}
		s.runRelease <- struct{}{}
		if a, c := <-one, <-two; a.Err != nil || c.Err != nil {
			t.Fatalf("responses: %+v, %+v", a, c)
		}
		checkBatchTotals(t, b, 4, 5, 3, 2, 0, 2)

		start = time.Now()
		large := queueTexts(b, nil, strings.Repeat("a", 32), strings.Repeat("b", 33))
		waitOn(t, s.runStarted)
		if !time.Now().Equal(start) {
			t.Fatal("oversized command waited for the window to expire")
		}
		s.runRelease <- struct{}{}
		if r := <-large; r.Err != nil || len(r.Embeddings) != 2 {
			t.Fatalf("oversized response: %+v", r)
		}
		checkBatchTotals(t, b, 69, 71, 4, 3, 0, 3)
	})
}

func TestBatcherPaddingCancellation(t *testing.T) {
	for _, phase := range []string{"before append", "during prefix", "inside window", "only item"} {
		t.Run(phase, func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, 32, 16384)
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				long, short := strings.Repeat("l", 128), strings.Repeat("s", 16)
				var prefix chan Response
				if phase != "only item" {
					prefix = queueTexts(b, nil, short)
				}
				if phase == "inside window" {
					long = long[:47] // joins 16, but not a subsequent 4
				}
				gone := queueTexts(b, ctx, long)
				if phase == "before append" {
					cancel()
				}
				if phase == "only item" {
					checkReady(t, b, 1)
				} else {
					checkReady(t, b, 2)
				}
				s.runRelease <- struct{}{}
				<-first
				switch phase {
				case "during prefix":
					waitOn(t, s.runStarted)
					cancel()
					s.runRelease <- struct{}{}
					if r := <-prefix; r.Err != nil {
						t.Fatal(r.Err)
					}
					prefix = nil
				case "inside window", "only item":
					synctest.Wait() // the item was appended and the timer armed
					cancel()
				}
				if phase == "only item" {
					<-time.After(b.timeout)
					synctest.Wait()
					if len(gone) != 1 || len(s.runStarted) != 0 {
						t.Fatal("canceled-only window did not flush without inference")
					}
					// Start another cycle to exercise the next nonempty window.
					idle := queueTexts(b, nil, "x")
					waitOn(t, s.runStarted)
					s.runRelease <- struct{}{}
					<-idle
				}
				if prefix == nil {
					prefix = queueTexts(b, nil, short)
				}
				tail := queueTexts(b, nil, short[:4])
				waitOn(t, s.runStarted)
				s.runRelease <- struct{}{}
				if r := <-gone; !errors.Is(r.Err, context.Canceled) || len(r.Embeddings) != 0 || r.AdmissionWait != 0 {
					t.Fatalf("cancellation = %+v", r)
				}
				if a, c := <-prefix, <-tail; a.Err != nil || c.Err != nil || a.AdmissionWait != c.AdmissionWait {
					t.Fatalf("live responses = %+v, %+v", a, c)
				}
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				if len(gone)+len(prefix)+len(tail) != 0 || s.calls[len(s.calls)-1] != (runCall{2, 16, 2}) {
					t.Fatalf("duplicate response or stale shape: %v", s.calls)
				}
				for _, d := range s.deadlines {
					if !d.IsZero() {
						t.Fatalf("canceled deadline leaked to admission: %v", d)
					}
				}
				switch phase {
				case "during prefix":
					checkBatchTotals(t, b, 37, 49, 4, 3, 1, 3)
				case "only item":
					checkBatchTotals(t, b, 22, 34, 4, 3, 1, 3)
				default:
					checkBatchTotals(t, b, 21, 33, 3, 2, 1, 2)
				}
			})
		})
	}
}

func TestBatcherPaddingCanceledAfterAdmission(t *testing.T) {
	inBatchModes(t, func(t *testing.T, workers int) {
		b, s, first := startPaddingBatch(t, workers, 32, 16384)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		caller := make(chan error, 1)
		go func() {
			_, err := b.EmbedContext(ctx, []string{strings.Repeat("a", 16)})
			caller <- err
		}()
		checkReady(t, b, 1)
		carried := queueTexts(b, nil, strings.Repeat("b", 128))
		checkReady(t, b, 2)
		s.runRelease <- struct{}{}
		<-first
		waitOn(t, s.runStarted)
		cancel()
		if err := <-caller; !errors.Is(err, context.Canceled) {
			t.Fatalf("abandoned caller = %v", err)
		}
		s.runRelease <- struct{}{}
		waitOn(t, s.runStarted)
		s.runRelease <- struct{}{}
		if r := <-carried; r.Err != nil || len(r.Embeddings) != 1 || r.AdmissionWait != 3*time.Microsecond {
			t.Fatalf("carried response = %+v", r)
		}
		// Unlike cancellation before admission, the abandoned run executed.
		checkBatchTotals(t, b, 145, 145, 3, 3, 0, 3)
	})
}

func TestBatcherPaddingFailureRecovery(t *testing.T) {
	for _, failure := range []error{errors.New("failed inference"), permit.ErrBusy} {
		t.Run(failure.Error(), func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, 32, 16384)
				s.failAt, s.failure = 2, failure
				long := strings.Repeat("x", 128)
				a := queueTexts(b, nil, long)
				bad := queueTexts(b, nil, "a", "bad")
				c := queueTexts(b, nil, long)
				d := queueTexts(b, nil, "abc")
				e := queueTexts(b, nil, "de")
				checkReady(t, b, 5)
				s.runRelease <- struct{}{}
				<-first
				waitOn(t, s.runStarted)
				s.runRelease <- struct{}{}
				for _, ch := range []chan Response{a, c} {
					if r := <-ch; !errors.Is(r.Err, failure) || len(r.Embeddings) != 0 || r.AdmissionWait != 2*time.Microsecond {
						t.Fatalf("failed run response = %+v", r)
					}
				}
				if r := <-bad; !errors.Is(r.Err, errPaddingText) || r.AdmissionWait != 0 {
					t.Fatalf("tokenization failure = %+v", r)
				}
				waitOn(t, s.runStarted)
				s.runRelease <- struct{}{}
				for _, ch := range []chan Response{d, e} {
					if r := <-ch; r.Err != nil || len(r.Embeddings) != 1 || r.AdmissionWait != 3*time.Microsecond {
						t.Fatalf("recovery response = %+v", r)
					}
				}
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				if len(a)+len(bad)+len(c)+len(d)+len(e) != 0 || !slices.Equal(s.calls[1:], []runCall{{2, 128, 2}, {2, 3, 2}}) {
					t.Fatalf("duplicate response or wrong calls: %v", s.calls)
				}
				runs := int64(3)
				if failure == permit.ErrBusy {
					runs--
				}
				checkBatchTotals(t, b, 6, 7, 5, runs, 2, 3)
			})
		})
	}
}

func TestBatcherPaddingCloseDrainsCarry(t *testing.T) {
	inBatchModes(t, func(t *testing.T, workers int) {
		b, s, first := startPaddingBatch(t, workers, 32, 16384)
		a, c := make(chan Response, 1), make(chan Response, 1)
		go embedAsync(b, []string{strings.Repeat("a", 16)}, a)
		checkReady(t, b, 1)
		go embedAsync(b, []string{strings.Repeat("c", 128)}, c)
		checkReady(t, b, 2)
		s.runRelease <- struct{}{}
		<-first
		waitOn(t, s.runStarted)
		closed := make(chan error, 1)
		go func() { closed <- b.Close() }()
		synctest.Wait()
		if _, err := b.Embed([]string{"late"}); !errors.Is(err, ErrClosed) {
			t.Fatalf("late submission = %v", err)
		}
		s.runRelease <- struct{}{}
		waitOn(t, s.runStarted)
		if len(closed) != 0 {
			t.Fatal("closed before the carried request finished")
		}
		s.runRelease <- struct{}{}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if x, y := <-a, <-c; x.Err != nil || y.Err != nil || len(x.Embeddings) != 1 || len(y.Embeddings) != 1 ||
			!bytes.Equal(x.Embeddings[0], floatsToBytes('a', 0)) || !bytes.Equal(y.Embeddings[0], floatsToBytes('c', 0)) {
			t.Fatalf("prefix and carry responses: %+v, %+v", x, y)
		}
		checkBatchTotals(t, b, 145, 145, 3, 3, 0, 3)
	})
}

func TestDisabledBatchingKeepsSingleRowRuns(t *testing.T) {
	for _, workers := range []int{0, 1} {
		s := &recordingSession{}
		p, err := NewPool(func() (onnx.Session, error) { return s, nil }, fakeTok{}, 1, 2, 128, false, "cls", 0, 32, 16384, workers)
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.Embed([]string{strings.Repeat("s", 16), strings.Repeat("l", 128), strings.Repeat("x", 128)})
		if closeErr := p.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || r.Err != nil || len(r.Embeddings) != 3 || !slices.Equal(s.calls, []runCall{{1, 16, 2}, {1, 128, 2}, {1, 128, 2}}) {
			t.Fatalf("workers=%d: runs=%v, response=%+v, err=%v", workers, s.calls, r, err)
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
