package pipeline

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
)

// closeErrSession reports a Close error so NewPool's rollback join is exercised.
type closeErrSession struct{ err error }

func (s *closeErrSession) Run(_, _ []int64, batchSize, seqLen, dim int) ([]float32, error) {
	return make([]float32, batchSize*seqLen*dim), nil
}
func (s *closeErrSession) Close() error { return s.err }

type maskCaptureSession struct{ mask []int64 }

func (s *maskCaptureSession) Run(_, mask []int64, _, _, _ int) ([]float32, error) {
	s.mask = append([]int64(nil), mask...)
	return []float32{0, 10, 20}, nil
}
func (*maskCaptureSession) Close() error { return nil }

func TestRunEncodingsPreservesExplicitMaskForONNXAndMeanPool(t *testing.T) {
	sess := &maskCaptureSession{}
	embeddings, _, _, err := runEncodings(context.Background(), sess, []Encoding{{
		InputIDs:      []int64{11, 22, 33},
		AttentionMask: []int64{1, 0, 1},
	}}, 1, false, "mean")
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.mask) != 3 || sess.mask[0] != 1 || sess.mask[1] != 0 || sess.mask[2] != 1 {
		t.Fatalf("ONNX attention mask = %v, want [1 0 1]", sess.mask)
	}
	got := math.Float32frombits(binary.LittleEndian.Uint32(embeddings[0]))
	if got != 10 {
		t.Fatalf("mean-pooled embedding = %v, want 10 from only unmasked tokens", got)
	}
}

// slowBadTok blocks on "slow", fails on "bad", and tokenizes anything else
// normally, so a test can queue a failing request while the run loop is parked
// inside an encode.
type slowBadTok struct {
	slowStarted chan struct{}
	slowRelease chan struct{}
}

func (t *slowBadTok) Encode(text string, maxLength int) ([]int64, []int64, error) {
	switch text {
	case "slow":
		t.slowStarted <- struct{}{}
		<-t.slowRelease
	case "bad":
		return nil, nil, errors.New("bad text")
	}
	return fakeTok{}.Encode(text, maxLength)
}
func (t *slowBadTok) Close() error { return nil }

func TestDeadlineOf(t *testing.T) {
	if got := DeadlineOf(nil); !got.IsZero() {
		t.Fatalf("DeadlineOf(nil) = %v, want zero", got)
	}
	if got := DeadlineOf(context.Background()); !got.IsZero() {
		t.Fatalf("DeadlineOf(background) = %v, want zero", got)
	}
}

func TestDeadlineAfterUsesLatest(t *testing.T) {
	later := time.Now().Add(time.Hour)
	ctx, cancel := DeadlineAfter(time.Time{}, later)
	defer cancel()
	got, ok := ctx.Deadline()
	if !ok || !got.Equal(later) {
		t.Fatalf("deadline = %v, %v; want %v", got, ok, later)
	}
}

func TestRunAdmittedCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := runAdmitted(ctx, &recordingSession{dim: 2}, nil, nil, 1, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestProcessBatchTokenizeError(t *testing.T) {
	if _, _, _, err := processBatch(context.Background(), &recordingSession{dim: 2}, errTok{}, []string{"a"}, 2, 16, false, "mean"); err == nil || !strings.Contains(err.Error(), "tokenizing text 0") {
		t.Fatalf("err = %v, want a tokenizing error", err)
	}
}

func TestWorkerProcessNilAndCancelledContext(t *testing.T) {
	w := &Worker{
		session:   &recordingSession{dim: 2},
		tokenizer: fakeTok{},
		dim:       2,
		maxLen:    16,
		pooling:   "mean",
	}
	resp, waited := w.process(Request{Texts: []string{"ab"}})
	if resp.Err != nil || len(resp.Embeddings) != 1 || waited != 0 {
		t.Fatalf("nil-ctx process = %+v, waited %v", resp, waited)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, _ = w.process(Request{Texts: []string{"ab"}, Ctx: ctx})
	if !errors.Is(resp.Err, context.Canceled) {
		t.Fatalf("cancelled process err = %v, want context.Canceled", resp.Err)
	}
	if got := w.Errors(); got != 1 {
		t.Fatalf("errors = %d, want 1", got)
	}
}

func TestWorkerAvgLatency(t *testing.T) {
	w := &Worker{}
	if got := w.AvgLatency(); got != 0 {
		t.Fatalf("empty AvgLatency = %v, want 0", got)
	}
	w.requests.Add(2)
	w.totalLat.Add(100)
	if got := w.AvgLatency(); got != 50 {
		t.Fatalf("AvgLatency = %v, want 50", got)
	}
}

func TestPoolTokenizerAccessor(t *testing.T) {
	if (&Pool{}).Tokenizer() != nil {
		t.Fatal("empty pool returned a tokenizer")
	}
	tok := fakeTok{}
	if got := (&Pool{tok: tok}).Tokenizer(); got != tok {
		t.Fatalf("Tokenizer() = %v, want the pool's tokenizer", got)
	}
}

func TestNewPoolBatcherSessionError(t *testing.T) {
	boom := errors.New("boom")
	_, err := NewPool(func() (onnx.Session, error) { return nil, boom }, fakeTok{}, 1, 2, 16, false, "mean", 5, 32, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "creating batcher session") || !errors.Is(err, boom) {
		t.Fatalf("err = %v, want a batcher-session error wrapping boom", err)
	}
}

func TestNewPoolRollbackCloseErrors(t *testing.T) {
	factoryErr := errors.New("factory boom")
	closeErr := errors.New("close boom")
	calls := 0
	factory := func() (onnx.Session, error) {
		calls++
		if calls == 1 {
			return &closeErrSession{err: closeErr}, nil
		}
		return nil, factoryErr
	}
	_, err := NewPool(factory, fakeTok{}, 2, 2, 16, false, "mean", 0, 32, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "rollback") || !strings.Contains(err.Error(), "close boom") || !errors.Is(err, factoryErr) {
		t.Fatalf("err = %v, want a rollback error joining the close error", err)
	}
}

func TestBatcherAvgLatencyZero(t *testing.T) {
	if got := (&Batcher{}).AvgLatency(); got != 0 {
		t.Fatalf("AvgLatency = %v, want 0", got)
	}
}

func TestBatcherProducerStopsOnClosedReqChan(t *testing.T) {
	b := &Batcher{reqChan: make(chan Request), done: make(chan struct{})}
	b.producerWG.Add(1)
	close(b.reqChan)
	b.producer() // returns when reqChan closes
}

func TestBatcherProducerStopsOnDoneDuringSend(t *testing.T) {
	tok := &gatedTok{started: make(chan struct{}, 1), allowed: make(chan struct{})}
	b := &Batcher{
		reqChan:   make(chan Request, 1),
		workChan:  make(chan tokResult), // unbuffered: the send must block
		tokenizer: tok,
		maxLen:    16,
		done:      make(chan struct{}),
	}
	b.producerWG.Add(1)
	b.reqChan <- Request{Texts: []string{"aa"}, Result: make(chan Response, 1)}

	finished := make(chan struct{})
	go func() {
		b.producer()
		close(finished)
	}()
	<-tok.started
	close(b.done)
	tok.allowed <- struct{}{}
	<-finished
}

func TestBatcherEmbedContextCancelledAtEnqueue(t *testing.T) {
	b := &Batcher{reqChan: make(chan Request, 1), accepting: true}
	b.reqChan <- Request{} // full, and no run loop is draining it

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.EmbedContext(ctx, []string{"a"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestBatcherDrainReportsTokenizeError(t *testing.T) {
	tok := &slowBadTok{slowStarted: make(chan struct{}, 1), slowRelease: make(chan struct{})}
	sess := &recordingSession{dim: 2}
	b := NewBatcher(sess, tok, 2, 16, false, "mean", 0, 10, 0, 0)
	defer func() { _ = b.Close() }()

	slowOut := make(chan Response, 1)
	go embedAsync(b, []string{"slow"}, slowOut)
	<-tok.slowStarted

	// Queue the failing request while the run loop is parked in the slow
	// encode, so the idle-flush drain is guaranteed to pick it up.
	badOut := make(chan Response, 1)
	b.reqChan <- Request{Texts: []string{"bad"}, Result: badOut}
	tok.slowRelease <- struct{}{}

	if r := <-badOut; r.Err == nil || !strings.Contains(r.Err.Error(), "bad text") {
		t.Fatalf("queued error = %v, want bad text", r.Err)
	}
	if r := <-slowOut; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("slow response = %+v", r)
	}
	if got := b.Errors(); got != 1 {
		t.Fatalf("errors = %d, want 1", got)
	}
}

// runBatcherLoop starts a manually built batcher's run loop over a
// pre-populated work channel and waits for its exit after the test closes done.
func runBatcherLoop(t *testing.T, b *Batcher) {
	t.Helper()
	b.session = &recordingSession{dim: 2}
	b.tokenizer = fakeTok{}
	b.dim = 2
	b.maxLen = 16
	b.maxBatch = 10
	b.done = make(chan struct{})
	b.runDone = make(chan struct{})
	if b.reqChan == nil {
		b.reqChan = make(chan Request)
	}
	go b.run()
}

func TestBatcherDrainHandlesWorkErrorsAndSuccesses(t *testing.T) {
	b := &Batcher{workChan: make(chan tokResult, 4)}
	runBatcherLoop(t, b)

	enc := []Encoding{{InputIDs: []int64{1, 2}, AttentionMask: []int64{1, 1}}}
	res1 := make(chan Response, 1)
	res2 := make(chan Response, 1)
	res3 := make(chan Response, 1)
	b.workChan <- tokResult{req: Request{Texts: []string{"aa"}, Result: res1}, encs: enc, tokens: 2}
	b.workChan <- tokResult{req: Request{Texts: []string{"bb"}, Result: res2}, err: errors.New("tok boom")}
	b.workChan <- tokResult{req: Request{Texts: []string{"cc"}, Result: res3}, encs: enc, tokens: 2}

	if r := <-res2; r.Err == nil || !strings.Contains(r.Err.Error(), "tok boom") {
		t.Fatalf("error result = %v, want tok boom", r.Err)
	}
	if r := <-res1; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("res1 = %+v", r)
	}
	if r := <-res3; r.Err != nil || len(r.Embeddings) != 1 {
		t.Fatalf("res3 = %+v", r)
	}
	if got := b.Errors(); got != 1 {
		t.Fatalf("errors = %d, want 1", got)
	}

	close(b.done)
	<-b.runDone
}

func TestBatcherRunReceivesWorkError(t *testing.T) {
	b := &Batcher{workChan: make(chan tokResult, 1)}
	runBatcherLoop(t, b)

	res := make(chan Response, 1)
	b.workChan <- tokResult{req: Request{Texts: []string{"bb"}, Result: res}, err: errors.New("tok boom")}
	if r := <-res; r.Err == nil || !strings.Contains(r.Err.Error(), "tok boom") {
		t.Fatalf("error result = %v, want tok boom", r.Err)
	}
	if got := b.Errors(); got != 1 {
		t.Fatalf("errors = %d, want 1", got)
	}
	close(b.done)
	<-b.runDone
}
