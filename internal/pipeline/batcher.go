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
}

// tokResult is what a tokenizer producer hands to the run loop.
type tokResult struct {
	req    Request
	encs   []Encoding
	tokens int
	err    error
}

type Batcher struct {
	reqChan         chan Request
	workChan        chan tokResult
	session         onnx.Session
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

// NewBatcher creates a windowed batch collector. maxBatch bounds the window by
// request count; maxBatchTokens > 0 additionally bounds it by accumulated real
// tokens (0 = count-only behavior). A single request is never split, even when
// its own tokens exceed the budget. tokenizeWorkers > 0 spawns dedicated
// tokenizer goroutines so tokenization overlaps inference.
func NewBatcher(sess onnx.Session, tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, timeoutMS, maxBatch, maxBatchTokens, tokenizeWorkers int) *Batcher {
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
			encs, toks, err := encodeTexts(b.tokenizer, req.Texts, b.maxLen)
			select {
			case b.workChan <- tokResult{req: req, encs: encs, tokens: toks, err: err}:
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
	budget := 0
	var deads []time.Time
	var all []Encoding
	var offsets []int
	var timer *time.Timer
	var timerC <-chan time.Time
	var lastDispatch time.Time

	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerC = nil
	}
	armTimer := func(d time.Duration) {
		if timer == nil {
			timer = time.NewTimer(d)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(d)
		}
		timerC = timer.C
	}
	defer stopTimer()

	flush := func() {
		stopTimer()
		if len(batch) == 0 {
			return
		}
		// Drop work whose caller has already gone away before it can consume a
		// run: an abandoned request must not make the batch wait for it.
		live := batch[:0]
		deads = deads[:0]
		for _, it := range batch {
			if it.req.Ctx != nil && it.req.Ctx.Err() != nil {
				b.errors.Add(1)
				it.req.Result <- Response{Err: it.req.Ctx.Err()}
				continue
			}
			deads = append(deads, it.req.Deadline)
			live = append(live, it)
		}
		batch = live
		if len(batch) == 0 {
			budget = 0
			return
		}
		start := time.Now()
		lastDispatch = start
		b.busy.Add(1)

		all = all[:0]
		if cap(offsets) < len(batch) {
			offsets = make([]int, len(batch))
		} else {
			offsets = offsets[:len(batch)]
		}
		totalTokens := 0
		for i, it := range batch {
			offsets[i] = len(all)
			all = append(all, it.encs...)
			totalTokens += it.tokens
		}

		// A coalesced batch is abandoned only once every request in it has
		// expired, so the latest deadline is what bounds its wait for admission.
		runCtx, cancelRun := DeadlineAfter(deads...)
		resp, seqLen, waited, err := b.process(runCtx, all)
		cancelRun()
		b.busy.Add(-1)
		if !permit.IsAdmissionError(err) {
			b.runs.Add(1)
		}
		if err == nil {
			// Track padding efficiency: real tokens / processed token-slots.
			b.tokens.Add(int64(totalTokens))
			b.realTokens.Add(int64(totalTokens))
			b.processedSlots.Add(int64(len(all)) * int64(seqLen))
		} else {
			b.errors.Add(1)
		}

		b.requests.Add(int64(len(batch)))
		// The wait is subtracted from the batch's run time, never added to it.
		run := time.Since(start) - waited
		if run < 0 {
			run = 0
		}
		b.totalLat.Add(run.Microseconds())
		if waited > 0 {
			b.admissionWaitUs.Add(waited.Microseconds())
		}

		// Every item in the batch waited for and shared its run, so each
		// carries the batch's own phases rather than the model's totals.
		for i, it := range batch {
			n := len(it.encs)
			out := Response{AdmissionWait: waited, Run: run}
			if err != nil {
				out.Err = resp.Err
			} else {
				out.Embeddings = resp.Embeddings[offsets[i] : offsets[i]+n]
			}
			it.req.Result <- out
		}

		batch = batch[:0]
		budget = 0
	}

	// appendItem adds a ready item to the window.
	appendItem := func(it batchItem) {
		batch = append(batch, it)
		budget += it.tokens
	}
	// A request is indivisible; hand it to the next run instead of exceeding a
	// non-empty batch's token budget.
	appendReady := func(it batchItem) {
		if b.maxBatchTokens > 0 && len(batch) > 0 &&
			(budget >= b.maxBatchTokens || it.tokens > b.maxBatchTokens-budget) {
			flush()
		}
		appendItem(it)
	}

	// With dedicated tokenizer producers, the run loop must never pull raw
	// requests itself: encoding inline here would serialize tokenization into
	// the dispatch path (and idle-flush draining reqChan would bypass the
	// async producers). A nil channel disables that select case.
	var reqCh chan Request
	if b.tokenizeWorkers == 0 {
		reqCh = b.reqChan
	}

	// tryAppendOne non-blockingly pulls one queued request (raw or
	// pre-tokenized) into the window; returns false when nothing is ready.
	tryAppendOne := func() bool {
		select {
		case req := <-reqCh:
			encs, toks, err := encodeTexts(b.tokenizer, req.Texts, b.maxLen)
			if err != nil {
				b.errors.Add(1)
				req.Result <- Response{Err: err}
				return true
			}
			appendReady(batchItem{req: req, encs: encs, tokens: toks})
			return true
		case tr := <-b.workChan:
			if tr.err != nil {
				b.errors.Add(1)
				tr.req.Result <- Response{Err: tr.err}
				return true
			}
			appendReady(batchItem{req: tr.req, encs: tr.encs, tokens: tr.tokens})
			return true
		default:
			return false
		}
	}

	enqueue := func(it batchItem) {
		appendReady(it)
		for len(batch) < b.maxBatch &&
			(b.maxBatchTokens <= 0 || budget < b.maxBatchTokens) &&
			tryAppendOne() {
		}
		// Idle-flush: with no recent dispatch there is no window to wait out,
		// so a lone request is served immediately. After a run, hold arrivals
		// for the rest of the configured window so a burst shares one batch.
		if b.timeout <= 0 || time.Since(lastDispatch) >= b.timeout {
			flush()
			return
		}
		if len(batch) >= b.maxBatch || (b.maxBatchTokens > 0 && budget >= b.maxBatchTokens) {
			flush()
			return
		}
		armTimer(b.timeout - time.Since(lastDispatch))
	}

	for {
		select {
		case req := <-reqCh:
			// Serial (tokenizeWorkers == 0): encode inline like pre-change behavior.
			encs, toks, err := encodeTexts(b.tokenizer, req.Texts, b.maxLen)
			if err != nil {
				b.errors.Add(1)
				req.Result <- Response{Err: err}
				continue
			}
			enqueue(batchItem{req: req, encs: encs, tokens: toks})
		case tr := <-b.workChan:
			// Async: a producer tokenized this request off the run path.
			if tr.err != nil {
				b.errors.Add(1)
				tr.req.Result <- Response{Err: tr.err}
				continue
			}
			enqueue(batchItem{req: tr.req, encs: tr.encs, tokens: tr.tokens})
		case <-timerC:
			flush()
		case <-b.done:
			flush()
			return
		}
	}
}

func (b *Batcher) process(ctx context.Context, encs []Encoding) (Response, int, time.Duration, error) {
	embeddings, seqLen, waited, err := runEncodings(ctx, b.session, encs, b.dim, b.normalize, b.pooling)
	if err != nil {
		return Response{Err: err}, seqLen, waited, err
	}
	return Response{Embeddings: embeddings}, seqLen, waited, nil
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
