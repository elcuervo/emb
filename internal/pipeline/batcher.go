package pipeline

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/tokenizer"
)

type batchItem struct {
	req    Request
	encs   []Encoding
	tokens int // real tokens in this item's texts
	width  int // maximum encoded length across len(encs) rows
}

// tokResult is what a tokenizer producer hands to the run loop.
type tokResult struct {
	batchItem
	err error
}

func (b *Batcher) encode(req Request) tokResult {
	encs, tokens, width, err := encodeTexts(b.tokenizer, req.Texts, b.maxLen)
	return tokResult{batchItem{req: req, encs: encs, tokens: tokens, width: width}, err}
}

type batchShape struct {
	tokens, rows, width int
	tailLimit           int // smallest scalar-tail bound; zero means unrestricted
}

// NEON64 reduces one vector as (a+b)+(c+d). With fewer than four
// real terms that matches the scalar order. Only a tail following at
// least one complete vector can change the grouping of real terms.
func tailLimit(width int) int {
	if width <= 4 || width%4 == 0 {
		return 0
	}
	return width | 3
}

func (s *batchShape) add(it *batchItem, cuda bool) {
	s.tokens += it.tokens
	s.rows += len(it.encs)
	s.width = max(s.width, it.width)
	if cuda {
		return
	}
	if bound := tailLimit(it.width); bound != 0 && (s.tailLimit == 0 || bound < s.tailLimit) {
		s.tailLimit = bound
	}
}

// split reports whether the next whole request needs a new window. The
// count bound is checked before draining another item.
func (s batchShape) split(it *batchItem, limit int, cuda bool) bool {
	if limit <= 0 {
		return false
	}
	if s.tokens >= limit || it.tokens > limit-s.tokens {
		return true
	}
	// On CUDA, consider launch cost only after the window closes. Neither
	// the CPU reduction boundary nor incremental padding forces a launch.
	if cuda {
		return false
	}

	bound := tailLimit(it.width)
	if (s.tailLimit != 0 && it.width > s.tailLimit) || (bound != 0 && s.width > bound) {
		return true
	}

	// Only the narrower group incurs extra padding. Widen before multiplying
	// slot counts and divide the separate cost rather than quadrupling extra.
	rows, delta := s.rows, it.width-s.width
	if delta < 0 {
		rows, delta = len(it.encs), -delta
	}
	extra := int64(rows) * int64(delta)
	if extra < 32 {
		return false
	}
	separate := int64(s.rows)*int64(s.width) + int64(len(it.encs))*int64(it.width)
	return extra > separate/4
}

type Batcher struct {
	reqChan         chan Request
	workChan        chan tokResult
	session         onnx.Session
	cuda            bool
	tokenizer       tokenizer.Tokenizer
	dim             int
	maxLen          int
	normalize       bool
	pooling         string
	timeout         time.Duration
	maxBatch        int
	maxBatchTokens  int
	tokenizeWorkers int
	requests        atomic.Int64
	totalLat        atomic.Int64
	tokens          atomic.Int64
	errors          atomic.Int64
	runs            atomic.Int64
	busy            atomic.Int64
	dispatchWaitUs  atomic.Int64
	// admissionWaitUs accumulates the time this batcher's runs spent at the
	// process CPU gate, kept out of totalLat.
	admissionWaitUs atomic.Int64
	realTokens      atomic.Int64
	processedSlots  atomic.Int64
	done            chan struct{}
	runDone         chan struct{}
	producerWG      sync.WaitGroup
	lifecycleMu     sync.Mutex
	accepting       bool
	active          sync.WaitGroup
	closeOnce       sync.Once
	closeErr        error
}

// BatcherOption configures a batcher before its goroutines start.
type BatcherOption func(*Batcher)

// WithProvider selects scheduling for the session's resolved provider.
// The default is CPU.
func WithProvider(provider onnx.Provider) BatcherOption {
	return func(b *Batcher) { b.cuda = provider == onnx.ProviderCUDA }
}

// NewBatcher creates a windowed batch collector. maxBatch bounds the window by
// request count; maxBatchTokens > 0 additionally bounds real tokens and enables
// provider-specific padding decisions (0 = count-only). A request belongs to one
// window even when its rows need different inference widths. tokenizeWorkers > 0
// spawns dedicated tokenizer goroutines so tokenization overlaps inference.
func NewBatcher(sess onnx.Session, tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, timeoutMS, maxBatch, maxBatchTokens, tokenizeWorkers int, opts ...BatcherOption) *Batcher {
	b := &Batcher{
		reqChan:         make(chan Request, 128),
		workChan:        make(chan tokResult, 256),
		session:         sess,
		tokenizer:       tok,
		dim:             dim,
		maxLen:          maxLen,
		normalize:       normalize,
		pooling:         pooling,
		timeout:         time.Duration(timeoutMS) * time.Millisecond,
		maxBatch:        maxBatch,
		maxBatchTokens:  maxBatchTokens,
		tokenizeWorkers: tokenizeWorkers,
		done:            make(chan struct{}),
		runDone:         make(chan struct{}),
		accepting:       true,
	}
	for _, opt := range opts {
		opt(b)
	}
	for range tokenizeWorkers {
		b.producerWG.Add(1)
		go b.producer()
	}
	go b.run()
	return b
}

// producer encodes queued requests and hands encodings to the run loop,
// overlapping tokenization of later requests with inference of earlier batches.
func (b *Batcher) producer() {
	defer b.producerWG.Done()
	for {
		select {
		case req, ok := <-b.reqChan:
			if !ok {
				return
			}
			tr := b.encode(req)
			select {
			case b.workChan <- tr:
			case <-b.done:
				return
			}
		case <-b.done:
			return
		}
	}
}

func (b *Batcher) Embed(texts []string) (Response, error) {
	return b.EmbedContext(context.Background(), texts)
}

// EmbedContext embeds texts, abandoning the enqueue or the wait for the batch's
// run when ctx is done.
func (b *Batcher) EmbedContext(ctx context.Context, texts []string) (Response, error) {
	b.lifecycleMu.Lock()
	if !b.accepting {
		b.lifecycleMu.Unlock()
		return Response{}, ErrClosed
	}
	b.active.Add(1)
	b.lifecycleMu.Unlock()
	defer b.active.Done()

	result := make(chan Response, 1)
	req := Request{Texts: texts, Result: result, Ctx: ctx, Deadline: DeadlineOf(ctx)}
	waitStart := time.Now()
	select {
	case b.reqChan <- req:
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}
	dispatchWait := time.Since(waitStart)
	b.dispatchWaitUs.Add(dispatchWait.Microseconds())
	select {
	case resp := <-result:
		resp.DispatchWait = dispatchWait
		return resp, nil
	case <-ctx.Done():
		// The request is dropped out of the window before it consumes a run
		// (flush re-checks the deadline), so the caller's bound still holds
		// here: the batch it would have joined may itself be waiting for
		// admission, and that wait must not outlive the caller's deadline.
		return Response{}, ctx.Err()
	}
}

func (b *Batcher) run() {
	defer close(b.runDone)
	var batch []batchItem
	var shape batchShape
	var deads []time.Time
	var all []Encoding
	var timer *time.Timer
	var timerC <-chan time.Time
	var lastDispatch time.Time

	stopTimer := func() {
		if timer == nil {
			return
		}
		timer.Stop()
		timerC = nil
	}
	armTimer := func(d time.Duration) {
		if timer == nil {
			timer = time.NewTimer(d)
		} else {
			timer.Stop()
			timer.Reset(d)
		}
		timerC = timer.C
	}
	defer stopTimer()

	dropCanceled := func(req Request) bool {
		if req.Ctx != nil {
			if err := req.Ctx.Err(); err != nil {
				b.errors.Add(1)
				req.Result <- Response{Err: err}
				return true
			}
		}
		return false
	}

	// When a candidate triggered the flush, removing canceled work may
	// let it fit after all. Keep the original timer in that case.
	flush := func(next *batchItem) {
		live := batch[:0]
		deads = deads[:0]
		for _, it := range batch {
			if dropCanceled(it.req) {
				continue
			}
			deads = append(deads, it.req.Deadline)
			live = append(live, it)
		}
		if len(live) > 0 && len(live) < len(batch) {
			shape = batchShape{}
			for i := range live {
				shape.add(&live[i], b.cuda)
			}
			if next != nil && !shape.split(next, b.maxBatchTokens, b.cuda) {
				clear(batch[len(live):])
				batch = live
				return
			}
		}
		stopTimer()
		window := shape
		shape = batchShape{}
		if len(live) != 0 {
			lastDispatch = time.Now()
			b.requests.Add(int64(len(live)))
			if plan := b.splitPlan(live, window); plan != noSplit {
				b.runSplit(live, window, plan)
			} else {
				all = all[:0]
				for i := range live {
					all = append(all, live[i].encs...)
				}
				resp := b.infer(all, deads, window.tokens)
				for i := range live {
					out := resp
					if resp.Err == nil {
						n := len(live[i].encs)
						out.Embeddings = resp.Embeddings[:n:n]
						resp.Embeddings = resp.Embeddings[n:]
					}
					live[i].req.Result <- out
				}
				clear(all)
			}
		}
		clear(batch)
		batch = batch[:0]
	}

	appendReady := func(tr tokResult) {
		if tr.err != nil {
			b.errors.Add(1)
			tr.req.Result <- Response{Err: tr.err}
			return
		}
		if dropCanceled(tr.req) {
			return
		}
		if len(batch) > 0 && shape.split(&tr.batchItem, b.maxBatchTokens, b.cuda) {
			flush(&tr.batchItem)
			// The caller may have left while the preceding run was in flight.
			if dropCanceled(tr.req) {
				return
			}
		}
		batch = append(batch, tr.batchItem)
		shape.add(&tr.batchItem, b.cuda)
	}

	// With dedicated tokenizer producers, the run loop must never pull raw
	// requests itself: encoding inline here would serialize tokenization into
	// the dispatch path (and idle-flush draining reqChan would bypass the
	// async producers). A nil channel disables that select case.
	var reqCh chan Request
	if b.tokenizeWorkers == 0 {
		reqCh = b.reqChan
	}

	for {
		select {
		case req := <-reqCh:
			appendReady(b.encode(req))
		case tr := <-b.workChan:
			appendReady(tr)
		case <-timerC:
			flush(nil)
			continue
		case <-b.done:
			flush(nil)
			return
		}

		// Drain only ready work, never reading past either hard bound.
	drain:
		for len(batch) < b.maxBatch && (b.maxBatchTokens <= 0 || shape.tokens < b.maxBatchTokens) {
			select {
			case req := <-reqCh:
				appendReady(b.encode(req))
			case tr := <-b.workChan:
				appendReady(tr)
			default:
				break drain
			}
		}
		if len(batch) == 0 {
			continue
		}
		// Idle-flush: a lone request has no window to wait out. After a run,
		// hold arrivals only for the remainder of the configured window.
		remaining := b.timeout - time.Since(lastDispatch)
		if remaining <= 0 || len(batch) >= b.maxBatch || (b.maxBatchTokens > 0 && shape.tokens >= b.maxBatchTokens) {
			flush(nil)
			continue
		}
		armTimer(remaining)
	}
}

// infer charges a physical run once, independent of how many commands
// consume its rows. A refused admission never reached the model.
func (b *Batcher) infer(encs []Encoding, deadlines []time.Time, tokens int) Response {
	start := time.Now()
	b.busy.Add(1)
	ctx, cancel := DeadlineAfter(deadlines...)
	embeddings, width, waited, err := runEncodings(ctx, b.session, encs, b.dim, b.normalize, b.pooling)
	cancel()
	b.busy.Add(-1)
	if !permit.IsAdmissionError(err) {
		b.runs.Add(1)
	}
	if err == nil {
		b.tokens.Add(int64(tokens))
		b.realTokens.Add(int64(tokens))
		b.processedSlots.Add(int64(len(encs)) * int64(width))
	} else {
		b.errors.Add(1)
	}
	run := max(time.Since(start)-waited, 0)
	b.totalLat.Add(run.Microseconds())
	if waited > 0 {
		b.admissionWaitUs.Add(waited.Microseconds())
	}
	return Response{Embeddings: embeddings, Err: err, AdmissionWait: waited, Run: run}
}

func (b *Batcher) paddingEfficiency() float64 {
	slots := b.processedSlots.Load()
	if slots == 0 {
		return 0
	}
	return float64(b.realTokens.Load()) / float64(slots)
}

func (b *Batcher) Requests() int64 {
	return b.requests.Load()
}

func (b *Batcher) AvgLatency() float64 {
	r := b.requests.Load()
	if r == 0 {
		return 0
	}
	return float64(b.totalLat.Load()) / float64(r)
}

func (b *Batcher) Tokens() int64 {
	return b.tokens.Load()
}

func (b *Batcher) Errors() int64 {
	return b.errors.Load()
}

func (b *Batcher) Close() error {
	b.closeOnce.Do(func() {
		b.lifecycleMu.Lock()
		b.accepting = false
		b.lifecycleMu.Unlock()
		b.active.Wait()
		close(b.done)
		b.producerWG.Wait()
		<-b.runDone
		b.closeErr = b.session.Close()
	})
	return b.closeErr
}
