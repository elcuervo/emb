package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/tokenizer"
)

type Worker struct {
	session   onnx.Session
	tokenizer tokenizer.Tokenizer
	reqChan   chan Request
	dim       int
	maxLen    int
	normalize bool
	pooling   string
	requests  atomic.Int64
	totalLat  atomic.Int64
	tokens    atomic.Int64
	errors    atomic.Int64
	runs      atomic.Int64
	busy      atomic.Int64
	// admissionWaitUs accumulates the time this worker's requests spent at the
	// process CPU gate, kept out of totalLat.
	admissionWaitUs atomic.Int64
	stop            chan struct{}
	done            chan struct{}
	closeOnce       sync.Once
	closeErr        error
}

// NewWorker starts a worker reading from reqChan. The channel is shared by
// every worker in an unbatched pool, so a request is served by whichever
// worker is free rather than a fixed round-robin index.
func NewWorker(sess onnx.Session, tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, reqChan chan Request) *Worker {
	w := &Worker{
		session:   sess,
		tokenizer: tok,
		reqChan:   reqChan,
		dim:       dim,
		maxLen:    maxLen,
		normalize: normalize,
		pooling:   pooling,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	go w.run()
	return w
}

func (w *Worker) run() {
	defer close(w.done)
	for {
		var req Request
		select {
		case req = <-w.reqChan:
		case <-w.stop:
			return
		}
		start := time.Now()
		w.busy.Add(1)
		resp, waited := w.process(req)
		w.busy.Add(-1)

		w.requests.Add(1)
		// The wait at the CPU gate is not run time: it is reported apart from it.
		run := time.Since(start) - waited
		if run < 0 {
			run = 0
		}
		w.totalLat.Add(run.Microseconds())
		if waited > 0 {
			w.admissionWaitUs.Add(waited.Microseconds())
		}
		// The request carries the time it paid, not just the model's total.
		resp.AdmissionWait = waited
		resp.Run = run

		req.Result <- resp
	}
}

// process runs one single-row inference per text. A worker-pool model is the
// unbatched path (explicit timeout: 0, or degraded after a failed determinism
// probe): co-batching a request's texts in one run would reintroduce exactly
// the batch dependence the probe exists to reject. It returns the response with
// the wait every text of the request paid at the CPU gate summed in: a session
// is leased to several callers, so the request can only be credited with the
// runs it made itself.
func (w *Worker) process(req Request) (Response, time.Duration) {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	embeddings := make([][]byte, 0, len(req.Texts))
	var totalTokens int
	var gateWait time.Duration
	for _, text := range req.Texts {
		// A request whose caller has gone away stops here instead of occupying a
		// worker for the rest of its texts.
		if err := ctx.Err(); err != nil {
			w.tokens.Add(int64(totalTokens))
			w.errors.Add(1)
			return Response{Err: err}, gateWait
		}
		emb, toks, waited, err := processBatch(ctx, w.session, w.tokenizer, []string{text}, w.dim, w.maxLen, w.normalize, w.pooling)
		gateWait += waited
		// A run admission refused or abandoned is not a run.
		if !permit.IsAdmissionError(err) {
			w.runs.Add(1)
		}
		totalTokens += toks
		if err != nil {
			w.tokens.Add(int64(totalTokens))
			w.errors.Add(1)
			return Response{Err: err}, gateWait
		}
		embeddings = append(embeddings, emb...)
	}
	w.tokens.Add(int64(totalTokens))
	return Response{Embeddings: embeddings}, gateWait
}

func (w *Worker) Requests() int64 {
	return w.requests.Load()
}

func (w *Worker) AvgLatency() float64 {
	r := w.requests.Load()
	if r == 0 {
		return 0
	}
	return float64(w.totalLat.Load()) / float64(r)
}

func (w *Worker) Tokens() int64 {
	return w.tokens.Load()
}

func (w *Worker) Errors() int64 {
	return w.errors.Load()
}

func (w *Worker) Close() error {
	w.closeOnce.Do(func() {
		close(w.stop)
		<-w.done
		w.closeErr = w.session.Close()
	})
	return w.closeErr
}

type Pool struct {
	workers []*Worker
	batcher *Batcher
	// req is the shared request channel every unbatched worker reads from: a
	// work-conserving queue, so a free worker takes the next request instead of
	// the caller picking a fixed round-robin index.
	req       chan Request
	pooling   string
	normalize bool
	maxLen    int
	// dispatchWaitUs accumulates time a request spent waiting for a free worker
	// (the send handoff). Batcher pools measure their own queue instead.
	dispatchWaitUs atomic.Int64
	// tok is the tokenizer shared by every worker/batcher in the pool. It is
	// retained so the scripted path can reuse it instead of loading a second
	// tokenizer for the same model (see registry.openScriptResources).
	tok tokenizer.Tokenizer

	lifecycleMu sync.Mutex
	accepting   bool
	active      sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

// Tokenizer returns the tokenizer shared by the pool, or nil when the pool was
// constructed without one. Callers must not close it: the registry owns its
// lifetime.
func (p *Pool) Tokenizer() tokenizer.Tokenizer { return p.tok }

func NewPool(sessionFactory func() (onnx.Session, error), tok tokenizer.Tokenizer, numWorkers, dim, maxLen int, normalize bool, pooling string, timeoutMS, maxBatch, maxBatchTokens, tokenizeWorkers int, opts ...BatcherOption) (*Pool, error) {
	if timeoutMS > 0 {
		sess, err := sessionFactory()
		if err != nil {
			return nil, fmt.Errorf("creating batcher session: %w", err)
		}
		return &Pool{
			batcher:   NewBatcher(sess, tok, dim, maxLen, normalize, pooling, timeoutMS, maxBatch, maxBatchTokens, tokenizeWorkers, opts...),
			pooling:   pooling,
			normalize: normalize,
			maxLen:    maxLen,
			tok:       tok,
			accepting: true,
		}, nil
	}

	// Construct every native session before starting any worker. If a later
	// factory call fails, roll back the sessions already opened so a failed
	// pool is never partially published and leaves no goroutine behind.
	sessions := make([]onnx.Session, 0, numWorkers)
	for i := range numWorkers {
		sess, err := sessionFactory()
		if err != nil {
			var closeErrs []error
			for _, opened := range sessions {
				if closeErr := opened.Close(); closeErr != nil {
					closeErrs = append(closeErrs, closeErr)
				}
			}
			if closeErr := errors.Join(closeErrs...); closeErr != nil {
				return nil, fmt.Errorf("creating worker %d session: %w (rollback: %v)", i, err, closeErr)
			}
			return nil, fmt.Errorf("creating worker %d session: %w", i, err)
		}
		sessions = append(sessions, sess)
	}
	req := make(chan Request)
	workers := make([]*Worker, len(sessions))
	for i, sess := range sessions {
		workers[i] = NewWorker(sess, tok, dim, maxLen, normalize, pooling, req)
	}
	return &Pool{
		workers:   workers,
		req:       req,
		pooling:   pooling,
		normalize: normalize,
		maxLen:    maxLen,
		tok:       tok,
		accepting: true,
	}, nil
}

func (p *Pool) Embed(texts []string) (Response, error) {
	return p.EmbedContext(context.Background(), texts)
}

// EmbedContext embeds texts, abandoning the wait for a free worker or batch
// window when ctx is done. Work already submitted runs to completion: the
// caller stops waiting, the pipeline keeps its accounting.
func (p *Pool) EmbedContext(ctx context.Context, texts []string) (Response, error) {
	p.lifecycleMu.Lock()
	if !p.accepting {
		p.lifecycleMu.Unlock()
		return Response{}, ErrClosed
	}
	p.active.Add(1)
	p.lifecycleMu.Unlock()
	defer p.active.Done()

	if p.batcher != nil {
		return p.batcher.EmbedContext(ctx, texts)
	}
	result := make(chan Response, 1)
	req := Request{Texts: texts, Result: result, Ctx: ctx, Deadline: DeadlineOf(ctx)}
	waitStart := time.Now()
	select {
	case p.req <- req:
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}
	dispatchWait := time.Since(waitStart)
	p.dispatchWaitUs.Add(dispatchWait.Microseconds())
	// Once a worker owns the request the deadline no longer applies: the run is
	// in flight, and reporting busy would refuse work that is about to complete.
	// Work whose caller gave up before admission is dropped by the worker's own
	// context check and answered with its error.
	resp := <-result
	resp.DispatchWait = dispatchWait
	return resp, nil
}

func (p *Pool) Stats() Stats {
	if p.batcher != nil {
		return Stats{
			Requests:          p.batcher.Requests(),
			AvgLatency:        p.batcher.AvgLatency(),
			NumWorkers:        1,
			Tokens:            p.batcher.Tokens(),
			Errors:            p.batcher.Errors(),
			Pooling:           p.pooling,
			Normalize:         p.normalize,
			MaxLen:            p.maxLen,
			BatchingTimeout:   int(p.batcher.timeout.Milliseconds()),
			BatchingMaxBatch:  p.batcher.maxBatch,
			BatchingMaxTokens: p.batcher.maxBatchTokens,
			ProcessedSlots:    p.batcher.processedSlots.Load(),
			PaddingEfficiency: p.batcher.paddingEfficiency(),
			DispatchWaitUs:    p.batcher.dispatchWaitUs.Load(),
			AdmissionWaitUs:   p.batcher.admissionWaitUs.Load(),
			RunUs:             p.batcher.totalLat.Load(),
			Runs:              p.batcher.runs.Load(),
			SessionsBusy:      p.batcher.busy.Load(),
			SessionsTotal:     1,
		}
	}
	var totalReqs int64
	var totalLat int64
	var totalAdmissionWait int64
	var totalTokens int64
	var totalErrors int64
	var totalRuns int64
	var busy int64
	for _, w := range p.workers {
		totalReqs += w.Requests()
		totalLat += w.totalLat.Load()
		totalAdmissionWait += w.admissionWaitUs.Load()
		totalTokens += w.Tokens()
		totalErrors += w.Errors()
		totalRuns += w.runs.Load()
		busy += w.busy.Load()
	}
	avg := 0.0
	if totalReqs > 0 {
		avg = float64(totalLat) / float64(totalReqs)
	}
	return Stats{
		Requests:        totalReqs,
		AvgLatency:      avg,
		NumWorkers:      len(p.workers),
		Tokens:          totalTokens,
		Errors:          totalErrors,
		Pooling:         p.pooling,
		Normalize:       p.normalize,
		MaxLen:          p.maxLen,
		DispatchWaitUs:  p.dispatchWaitUs.Load(),
		AdmissionWaitUs: totalAdmissionWait,
		RunUs:           totalLat,
		Runs:            totalRuns,
		SessionsBusy:    busy,
		SessionsTotal:   int64(len(p.workers)),
	}
}

func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		p.lifecycleMu.Lock()
		p.accepting = false
		p.lifecycleMu.Unlock()
		p.active.Wait()

		var closeErrs []error
		if p.batcher != nil {
			closeErrs = append(closeErrs, p.batcher.Close())
		} else {
			for _, w := range p.workers {
				closeErrs = append(closeErrs, w.Close())
			}
		}
		p.closeErr = errors.Join(closeErrs...)
	})
	return p.closeErr
}
