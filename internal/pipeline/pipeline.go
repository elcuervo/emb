package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// ErrClosed is returned when inference is submitted after a pool or batcher
// has begun closing.
var ErrClosed = errors.New("embedding pipeline is closed")

type Request struct {
	Texts  []string
	Result chan<- Response
	// Ctx bounds how long this request may wait for admission and lets a
	// cancelled request be dropped instead of run. Nil means unbounded.
	Ctx context.Context
	// Deadline is Ctx's deadline, pre-computed so a batcher can pick the
	// longest-deadline context for a coalesced batch without unwrapping each
	// request's context. Zero means no deadline.
	Deadline time.Time
}

// DeadlineOf reports a context's deadline as a zero time when it has none.
func DeadlineOf(ctx context.Context) time.Time {
	if ctx == nil {
		return time.Time{}
	}
	if d, ok := ctx.Deadline(); ok {
		return d
	}
	return time.Time{}
}

// DeadlineAfter returns the context with the latest deadline and a cancel
// function; the whole caller's work may be abandoned only once every request it
// carries has expired.
func DeadlineAfter(deads ...time.Time) (context.Context, context.CancelFunc) {
	var max time.Time
	for _, d := range deads {
		if d.After(max) {
			max = d
		}
	}
	if max.IsZero() {
		return context.Background(), func() {}
	}
	return context.WithDeadline(context.Background(), max)
}

type Response struct {
	Embeddings [][]byte
	Err        error
	// The request's own attribution, filled by the pool or batcher that served
	// it: how long it waited to be handed to a session or batch window, how long
	// its runs waited at the process CPU gate, and how long they ran. Admission
	// wait is kept out of Run, like the cumulative counters. A request that was
	// abandoned before it ran carries zeroes.
	DispatchWait  time.Duration
	AdmissionWait time.Duration
	Run           time.Duration
}

type Stats struct {
	Requests          int64
	AvgLatency        float64
	NumWorkers        int
	Tokens            int64
	Errors            int64
	Pooling           string
	Normalize         bool
	MaxLen            int
	BatchingTimeout   int
	BatchingMaxBatch  int
	BatchingMaxTokens int
	ProcessedSlots    int64 // successful batched rows × padded sequence length, before rounding efficiency
	PaddingEfficiency float64
	// Dispatch/run observability (EMB.STATS/EMB.INFO): cumulative time waiting
	// for a free worker or queue slot, cumulative time waiting at the process
	// CPU gate, cumulative inference time, the number of inference runs, and the
	// live busy/total session gauges. AdmissionWaitUs is kept out of RunUs: a
	// run's reported duration is its own, not the queue's.
	DispatchWaitUs  int64
	AdmissionWaitUs int64
	RunUs           int64
	Runs            int64
	SessionsBusy    int64
	SessionsTotal   int64
}

// admittedContextSession is implemented by gate-wrapped sessions: the wait a run
// paid at the process CPU admission gate travels back with that run's own
// result. A session is leased to several callers, so a wait read from the
// session — rather than from the run that paid it — could belong to whichever
// concurrent run wrote it last.
type admittedContextSession interface {
	RunContextAdmitted(ctx context.Context, inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, time.Duration, error)
}

// runAdmitted runs one inference and reports the wait the run paid at the CPU
// gate, zero for sessions that do not pass through the gate.
func runAdmitted(ctx context.Context, sess onnx.Session, inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if a, ok := sess.(admittedContextSession); ok {
		return a.RunContextAdmitted(ctx, inputIDs, attnMask, batchSize, seqLen, dim)
	}
	hidden, err := onnx.RunContext(ctx, sess, inputIDs, attnMask, batchSize, seqLen, dim)
	return hidden, 0, err
}

// encodeTexts returns one row per text, the real token total and the width
// PadEncodings will use, including masked positions after truncation.
func encodeTexts(tok tokenizer.Tokenizer, texts []string, maxLen int) ([]Encoding, int, int, error) {
	encs := make([]Encoding, len(texts))
	var totalTokens, width int
	for i, text := range texts {
		ids, mask, err := tok.Encode(text, maxLen)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("tokenizing text %d: %w", i, err)
		}
		totalTokens += len(ids)
		width = max(width, len(ids))
		encs[i] = Encoding{InputIDs: ids, AttentionMask: mask}
	}
	return encs, totalTokens, width, nil
}

// runEncodings pads the encodings, runs one batched inference, pools/normalizes,
// and returns the embeddings, the padded sequence length used (for padding
// efficiency measurement), and the wait the run paid at the CPU gate.
func runEncodings(ctx context.Context, sess onnx.Session, encs []Encoding, dim int, normalize bool, pooling string) ([][]byte, int, time.Duration, error) {
	inputIDs, attnMask, seqLen := PadEncodings(encs)
	batchSize := len(encs)

	hidden, waited, err := runAdmitted(ctx, sess, inputIDs, attnMask, batchSize, seqLen, dim)
	if err != nil {
		return nil, seqLen, waited, fmt.Errorf("inference: %w", err)
	}

	var embeddings [][]byte
	switch pooling {
	case "none":
		embeddings = ExtractPrePooled(hidden, batchSize, dim, normalize)
	case "cls":
		embeddings = ExtractCLS(hidden, batchSize, dim, seqLen, normalize)
	default:
		embeddings = MeanPoolAndNormalize(hidden, attnMask, dim, seqLen, batchSize, normalize)
	}

	return embeddings, seqLen, waited, nil
}

func processBatch(ctx context.Context, sess onnx.Session, tok tokenizer.Tokenizer, texts []string, dim, maxLen int, normalize bool, pooling string) ([][]byte, int, time.Duration, error) {
	encs, totalTokens, _, err := encodeTexts(tok, texts, maxLen)
	if err != nil {
		return nil, 0, 0, err
	}
	embeddings, _, waited, err := runEncodings(ctx, sess, encs, dim, normalize, pooling)
	if err != nil {
		return nil, totalTokens, waited, err
	}
	return embeddings, totalTokens, waited, nil
}
