package pipeline

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
)

// Each physical run takes one virtual millisecond, including paddingSession's
// admission wait. This makes it possible to check both phases per command.
func releaseSplitRun(s *paddingSession) {
	time.Sleep(time.Millisecond)
	s.runRelease <- struct{}{}
}

func splitResponse(t *testing.T, out <-chan Response, runs, waitUS int) Response {
	t.Helper()
	synctest.Wait()
	if len(out) != 1 {
		t.Fatalf("got %d responses, want exactly one", len(out))
	}
	r := <-out
	wait := time.Duration(waitUS) * time.Microsecond
	run := time.Duration(runs)*time.Millisecond - wait
	if r.AdmissionWait != wait || r.Run != run {
		t.Fatalf("admission/run = %s/%s, want %s/%s", r.AdmissionWait, r.Run, wait, run)
	}
	return r
}

func TestBatcherSplitRows(t *testing.T) {
	type answer struct {
		positions []int // physical row indices, in original command order
		runs      int
		waitUS    int
	}
	cuda := []BatcherOption{WithProvider(onnx.ProviderCUDA)}
	for _, tc := range []struct {
		name    string
		opts    []BatcherOption
		budget  int
		widths  [][]int
		calls   []runCall
		answers []answer
	}{
		{
			name:   "shared commands group short rows despite matching maxima",
			budget: 16384,
			widths: [][]int{{12, 44, 128}, {128, 12, 44}},
			calls:  []runCall{{2, 12, 2}, {2, 44, 2}, {2, 128, 2}},
			answers: []answer{
				{[]int{0, 0, 0}, 3, 2 + 3 + 4},
				{[]int{1, 1, 1}, 3, 2 + 3 + 4},
			},
		},
		{
			name:   "halving and gap bounds with mandatory tails",
			budget: 16384,
			widths: [][]int{{64, 32, 128, 36}, {68, 28, 13, 128}},
			calls:  []runCall{{2, 64, 2}, {2, 32, 2}, {3, 128, 2}, {1, 13, 2}},
			answers: []answer{
				{[]int{0, 0, 0, 1}, 3, 2 + 3 + 4},
				{[]int{1, 1, 0, 2}, 3, 3 + 4 + 5},
			},
		},
		{
			name:   "do not add an optional run below the gap floor",
			budget: 16384,
			widths: [][]int{{12, 44}, {16, 44}},
			calls:  []runCall{{1, 12, 2}, {3, 44, 2}},
			answers: []answer{
				{[]int{0, 0}, 2, 2 + 3},
				{[]int{1, 2}, 1, 3},
			},
		},
		{
			name:    "lone CPU command uses one narrower run",
			budget:  16384,
			widths:  [][]int{{12, 44, 128}},
			calls:   []runCall{{2, 44, 2}, {1, 128, 2}},
			answers: []answer{{[]int{0, 1, 0}, 2, 2 + 3}},
		},
		{
			name:    "CPU saves exactly 64 and a quarter at token budget",
			budget:  192,
			widths:  [][]int{{128, 64}},
			calls:   []runCall{{1, 128, 2}, {1, 64, 2}},
			answers: []answer{{[]int{0, 0}, 2, 2 + 3}},
		},
		{
			name:    "CPU saves 63 despite more total padding",
			budget:  16384,
			widths:  [][]int{{12, 40, 75}},
			calls:   []runCall{{3, 75, 2}},
			answers: []answer{{[]int{0, 1, 2}, 1, 2}},
		},
		{
			name:    "CPU short maximum saves 146 of 585 slots",
			budget:  16384,
			widths:  [][]int{{12, 44, 117, 117, 117}},
			calls:   []runCall{{5, 117, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4}, 1, 2}},
		},
		{
			name:    "mandatory CPU tail preempts optional split",
			budget:  16384,
			widths:  [][]int{{12, 44, 128, 13}},
			calls:   []runCall{{3, 128, 2}, {1, 13, 2}},
			answers: []answer{{[]int{0, 1, 2, 0}, 2, 2 + 3}},
		},
		{
			name:    "oversized CPU command skips optional split",
			budget:  183,
			widths:  [][]int{{12, 44, 128}},
			calls:   []runCall{{3, 128, 2}},
			answers: []answer{{[]int{0, 1, 2}, 1, 2}},
		},
		{
			name:    "count-only does not group compatible rows",
			budget:  0,
			widths:  [][]int{{12, 128}, {128, 12}},
			calls:   []runCall{{4, 128, 2}},
			answers: []answer{{[]int{0, 1}, 1, 2}, {[]int{2, 3}, 1, 2}},
		},
		{
			name:    "noncontiguous tails in oversized command",
			budget:  64,
			widths:  [][]int{{13, 45, 15, 128, 13}},
			calls:   []runCall{{3, 15, 2}, {1, 45, 2}, {1, 128, 2}},
			answers: []answer{{[]int{0, 0, 1, 0, 2}, 3, 2 + 3 + 4}},
		},
		{
			// The first row belongs with the eventual maximum, as do
			// aligned rows and rows shorter than a vector. Only the first
			// two commands participate in the shared width-13 run.
			name:   "maximum cohort first across commands",
			budget: 16384,
			widths: [][]int{{45, 4, 13, 3, 44, 46}, {47, 13}, {47}},
			calls:  []runCall{{7, 47, 2}, {2, 13, 2}},
			answers: []answer{
				{[]int{0, 1, 0, 2, 3, 4}, 2, 2 + 3},
				{[]int{5, 1}, 2, 2 + 3},
				{[]int{6}, 1, 2},
			},
		},
		{
			name:    "matching tails cannot cross request maximum guard",
			budget:  16384,
			widths:  [][]int{{13, 45}, {13, 48}},
			calls:   []runCall{{1, 13, 2}, {1, 45, 2}, {1, 13, 2}, {1, 48, 2}},
			answers: []answer{{[]int{0, 0}, 2, 2 + 3}, {[]int{0, 0}, 2, 4 + 5}},
		},
		{
			name:    "count only keeps mixed command intact",
			budget:  0,
			widths:  [][]int{{13, 45, 15, 128, 13}},
			calls:   []runCall{{5, 128, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4}, 1, 2}},
		},
		{
			name:    "CUDA saves 511 despite more total padding",
			opts:    cuda,
			budget:  16384,
			widths:  [][]int{{13, 13, 13, 13, 13, 13, 54}, {127}},
			calls:   []runCall{{8, 127, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4, 5, 6}, 1, 2}, {[]int{7}, 1, 2}},
		},
		{
			name:    "CUDA saves exactly 512 and a quarter",
			opts:    cuda,
			budget:  16384,
			widths:  [][]int{{128, 128, 128, 128, 128, 128, 128, 65}, {64, 64, 64, 64, 64, 64, 64, 64}},
			calls:   []runCall{{8, 128, 2}, {8, 64, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4, 5, 6, 7}, 1, 2}, {[]int{0, 1, 2, 3, 4, 5, 6, 7}, 1, 3}},
		},
		{
			name:    "CUDA saves 512 but less than a quarter",
			opts:    cuda,
			budget:  16384,
			widths:  [][]int{{64, 64, 64, 64, 64, 64, 64, 64}, {128, 128, 128, 128, 128, 128, 128, 128, 128}},
			calls:   []runCall{{17, 128, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4, 5, 6, 7}, 1, 2}, {[]int{8, 9, 10, 11, 12, 13, 14, 15, 16}, 1, 2}},
		},
		{
			name:    "CUDA count-only ignores savings",
			opts:    cuda,
			budget:  0,
			widths:  [][]int{{13, 13, 13, 13, 13}, {127}},
			calls:   []runCall{{6, 127, 2}},
			answers: []answer{{[]int{0, 1, 2, 3, 4}, 1, 2}, {[]int{5}, 1, 2}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, 32, tc.budget, tc.opts...)
				results := make([]chan Response, len(tc.widths))
				tokens, slots := int64(1), int64(1) // include the gate
				id := 'a'
				for i, widths := range tc.widths {
					texts := make([]string, len(widths))
					for j, width := range widths {
						texts[j] = strings.Repeat(string(id), width)
						id++
						tokens += int64(width)
					}
					results[i] = queueTexts(b, nil, texts...)
				}
				checkReady(t, b, len(results))
				s.runRelease <- struct{}{}
				<-first
				for _, call := range tc.calls {
					waitOn(t, s.runStarted)
					releaseSplitRun(s)
					slots += int64(call.batchSize * call.seqLen)
				}

				id = 'a'
				for i, want := range tc.answers {
					r := splitResponse(t, results[i], want.runs, want.waitUS)
					if r.Err != nil || len(r.Embeddings) != len(want.positions) {
						t.Fatalf("command %d = %+v", i, r)
					}
					for j, pos := range want.positions {
						if !bytes.Equal(r.Embeddings[j], floatsToBytes(float32(id), float32(pos))) {
							t.Fatalf("command %d row %d = %v, want [%c, %d]", i, j, r.Embeddings[j], id, pos)
						}
						id++
					}
				}
				if !slices.Equal(s.calls[1:], tc.calls) {
					t.Fatalf("runs = %v, want %v", s.calls[1:], tc.calls)
				}
				runs := int64(len(tc.calls) + 1)
				checkBatchTotals(t, b, tokens, slots, int64(len(results)+1), runs, 0, runs)
			})
		})
	}
}

func TestBatcherCPUHalvesMatchSolo(t *testing.T) {
	s := &invariantSession{}
	b := NewBatcher(s, fakeTok{}, 8, 128, true, "mean", 0, 32, 16384, 0)
	defer b.Close()
	texts := []string{strings.Repeat("a", 128), strings.Repeat("b", 12), strings.Repeat("c", 68), strings.Repeat("d", 44)}
	mixed, err := b.Embed(texts)
	if err != nil || mixed.Err != nil || len(mixed.Embeddings) != len(texts) {
		t.Fatalf("mixed response = %+v, %v", mixed, err)
	}
	if want := []runCall{{2, 128, 8}, {2, 44, 8}}; !slices.Equal(s.calls, want) {
		t.Fatalf("runs = %v, want %v", s.calls, want)
	}
	for i := range texts {
		solo, err := b.Embed(texts[i : i+1])
		if err != nil || solo.Err != nil || len(solo.Embeddings) != 1 || !bytes.Equal(mixed.Embeddings[i], solo.Embeddings[0]) {
			t.Fatalf("row %d = %v, solo = %+v, %v", i, mixed.Embeddings[i], solo, err)
		}
	}
}

func TestBatcherCPUHalvesFailure(t *testing.T) {
	for _, failure := range []error{errors.New("failed inference"), context.Canceled, permit.ErrBusy} {
		t.Run(failure.Error(), func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, 32, 16384)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				s.failAt, s.failure = 2, failure
				if failure == context.Canceled {
					s.failAt = 0
				} else if failure == permit.ErrBusy {
					s.failAt = 3
				}
				out := queueTexts(b, ctx, strings.Repeat("a", 12), strings.Repeat("b", 128), strings.Repeat("c", 44))
				s.runRelease <- struct{}{}
				<-first
				waitOn(t, s.runStarted)
				if failure == context.Canceled {
					cancel()
				}
				releaseSplitRun(s)
				attempts, wait := 1, 2
				if failure == permit.ErrBusy {
					waitOn(t, s.runStarted)
					releaseSplitRun(s)
					attempts, wait = 2, 2+3
				}
				if r := splitResponse(t, out, attempts, wait); !errors.Is(r.Err, failure) || len(r.Embeddings) != 0 {
					t.Fatalf("failed command = %+v", r)
				}
				// The gate and first run reached inference. Only successful
				// work, including rows completed before cancellation, counts.
				tokens, slots := int64(1), int64(1)
				if failure == context.Canceled || failure == permit.ErrBusy {
					tokens += 12 + 44
					slots += 2 * 44
				}
				checkBatchTotals(t, b, tokens, slots, 2, 2, 1, int64(1+attempts))
			})
		})
	}
}

func TestBatcherCUDAMixedCommands(t *testing.T) {
	for _, widths := range [][3]int{{12, 44, 128}, {13, 45, 127}} {
		short, mid, long := widths[0], widths[1], widths[2]
		inBatchModes(t, func(t *testing.T, workers int) {
			b, s, first := startPaddingBatch(t, workers, 7, 16384, WithProvider(onnx.ProviderCUDA))
			var results [7]chan Response
			for i := range results {
				results[i] = queueTexts(b, nil, strings.Repeat("a", short), strings.Repeat("b", long), strings.Repeat("c", mid))
			}
			checkReady(t, b, len(results))
			s.runRelease <- struct{}{}
			<-first
			for range 2 {
				waitOn(t, s.runStarted)
				releaseSplitRun(s)
			}
			for i, out := range results {
				r := splitResponse(t, out, 2, 2+3)
				if r.Err != nil || len(r.Embeddings) != 3 {
					t.Fatalf("command %d = %+v", i, r)
				}
				for j, pos := range []int{2 * i, i, 2*i + 1} {
					if !bytes.Equal(r.Embeddings[j], floatsToBytes(float32('a'+j), float32(pos))) {
						t.Fatalf("command %d row %d = %v, want position %d", i, j, r.Embeddings[j], pos)
					}
				}
			}
			if want := []runCall{{14, mid, 2}, {7, long, 2}}; !slices.Equal(s.calls[1:], want) {
				t.Fatalf("runs = %v, want %v", s.calls[1:], want)
			}
			checkBatchTotals(t, b, int64(1+7*(short+mid+long)), int64(1+14*mid+7*long), 8, 3, 0, 3)
		})
	}
}

// Each permit becomes available after two virtual milliseconds. As at the
// CPU gate, expiration while queued refuses the run before it reaches ONNX.
type delayedAdmissionSession struct {
	recordingSession
}

func (s *delayedAdmissionSession) RunContextAdmitted(ctx context.Context, ids, mask []int64, rows, width, dim int) ([]float32, time.Duration, error) {
	start := time.Now()
	select {
	case <-ctx.Done():
		return nil, time.Since(start), ctx.Err()
	case <-time.After(2 * time.Millisecond):
	}
	hidden, err := s.Run(ids, mask, rows, width, dim)
	return hidden, time.Since(start), err
}

func TestBatcherSplitWindowDeadline(t *testing.T) {
	inBatchModes(t, func(t *testing.T, workers int) {
		s := &delayedAdmissionSession{}
		b := NewBatcher(s, fakeTok{}, 2, 128, false, "cls", 0, 3, 16384, workers)
		defer b.Close()
		first := queueTexts(b, nil, "x")
		synctest.Wait() // hold the batcher at the first admission while the window fills

		// The first request expires during the tail's wait (2–4 ms). The
		// third owns no tail row but keeps the window alive for the second.
		early, cancelEarly := context.WithTimeout(context.Background(), 3*time.Millisecond)
		defer cancelEarly()
		late, cancelLate := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancelLate()
		short, long := strings.Repeat("a", 13), strings.Repeat("b", 128)
		a := queueTexts(b, early, short, long)
		unbounded := queueTexts(b, nil, short, long)
		c := queueTexts(b, late, long)
		checkReady(t, b, 3)
		<-first
		if r := <-a; !errors.Is(r.Err, context.DeadlineExceeded) || len(r.Embeddings) != 0 {
			t.Fatalf("expired command = %+v", r)
		}
		if r := <-unbounded; r.Err != nil || len(r.Embeddings) != 2 || r.AdmissionWait != 4*time.Millisecond {
			t.Fatalf("unbounded command = %+v", r)
		}
		if r := <-c; r.Err != nil || len(r.Embeddings) != 1 || r.AdmissionWait != 2*time.Millisecond {
			t.Fatalf("later command = %+v", r)
		}
		if want := []runCall{{1, 1, 2}, {2, 13, 2}, {2, 128, 2}}; !slices.Equal(s.calls, want) {
			t.Fatalf("runs = %v, want %v", s.calls, want)
		}
	})
}

func TestBatcherSplitDropsAbandonedWindowDeadline(t *testing.T) {
	inBatchModes(t, func(t *testing.T, workers int) {
		b, s, first := startPaddingBatch(t, workers, 3, 16384)
		live, cancelLive := context.WithTimeout(context.Background(), time.Minute)
		defer cancelLive()
		gone, cancelGone := context.WithTimeout(context.Background(), time.Hour)
		defer cancelGone()
		long := strings.Repeat("c", 128)
		mixed := queueTexts(b, nil, strings.Repeat("a", 13), strings.Repeat("b", 17), long)
		survivor := queueTexts(b, live, long)
		abandoned := queueTexts(b, gone, long)
		checkReady(t, b, 3)
		s.runRelease <- struct{}{}
		<-first
		waitOn(t, s.runStarted)
		cancelGone() // neither bounded caller participates in either tail
		releaseSplitRun(s)
		for range 2 {
			waitOn(t, s.runStarted)
			releaseSplitRun(s)
		}
		if r := splitResponse(t, mixed, 3, 2+3+4); r.Err != nil || len(r.Embeddings) != 3 {
			t.Fatalf("mixed command = %+v", r)
		}
		if r := splitResponse(t, survivor, 1, 4); r.Err != nil || len(r.Embeddings) != 1 {
			t.Fatalf("survivor = %+v", r)
		}
		if r := splitResponse(t, abandoned, 0, 0); !errors.Is(r.Err, context.Canceled) || len(r.Embeddings) != 0 {
			t.Fatalf("abandoned command = %+v", r)
		}
		want := []time.Time{DeadlineOf(gone), DeadlineOf(live), DeadlineOf(live)}
		if !slices.Equal(s.deadlines[1:], want) {
			t.Fatalf("admission deadlines = %v, want %v", s.deadlines[1:], want)
		}
	})
}

func TestBatcherSplitFailureIsolation(t *testing.T) {
	t.Run("CPU", func(t *testing.T) { testSplitFailure(t, onnx.ProviderCPU, 1) })
	// Five short rows save enough padding for the extra CUDA launch.
	t.Run("CUDA", func(t *testing.T) { testSplitFailure(t, onnx.ProviderCUDA, 5) })
}

func testSplitFailure(t *testing.T, provider onnx.Provider, shortRows int) {
	for _, failure := range []error{errors.New("failed inference"), context.Canceled, permit.ErrBusy} {
		t.Run(failure.Error(), func(t *testing.T) {
			inBatchModes(t, func(t *testing.T, workers int) {
				b, s, first := startPaddingBatch(t, workers, 32, 16384, WithProvider(provider))
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				short, long := strings.Repeat("a", 13), strings.Repeat("b", 128)
				texts := slices.Repeat([]string{short}, shortRows+1)
				texts[shortRows] = long
				want := []runCall{{shortRows, 13, 2}, {1, 128, 2}}
				badRuns, badWait, liveWait, livePos := 1, 2, 3, 0
				// Gate, live command, and a fresh recovery command.
				tokens, runs := int64(1+128+13), int64(4)
				switch failure {
				case context.Canceled:
					tokens += int64(shortRows * 13) // the first run completes after cancellation
				case permit.ErrBusy:
					// Reject the second run after both commands shared a
					// successful run. Only the split command must fail.
					texts[0], texts[shortRows] = long, short
					want = []runCall{{2, 128, 2}, {shortRows, 13, 2}}
					s.failAt, s.failure = 3, failure
					badRuns, badWait, liveWait, livePos = 2, 2+3, 2, 1
					tokens += 128
					runs-- // rejected before inference
				default:
					s.failAt, s.failure = 2, failure
				}
				bad := queueTexts(b, ctx, texts...)
				live := queueTexts(b, nil, strings.Repeat("c", 128))
				checkReady(t, b, 2)
				s.runRelease <- struct{}{}
				<-first
				waitOn(t, s.runStarted)
				if failure == context.Canceled {
					cancel()
				}
				releaseSplitRun(s)
				waitOn(t, s.runStarted)
				if failure == permit.ErrBusy && len(bad) != 0 {
					t.Fatal("split command answered before its final run")
				}
				releaseSplitRun(s)
				if r := splitResponse(t, bad, badRuns, badWait); !errors.Is(r.Err, failure) || len(r.Embeddings) != 0 {
					t.Fatalf("failed command = %+v", r)
				}
				if r := splitResponse(t, live, 1, liveWait); r.Err != nil || len(r.Embeddings) != 1 ||
					!bytes.Equal(r.Embeddings[0], floatsToBytes('c', float32(livePos))) {
					t.Fatalf("unaffected command = %+v", r)
				}
				if failure != permit.ErrBusy && !s.deadlines[2].IsZero() {
					t.Fatalf("failed command's deadline leaked to survivor: %v", s.deadlines[2])
				}

				recovery := queueTexts(b, nil, short)
				waitOn(t, s.runStarted)
				releaseSplitRun(s)
				if r := splitResponse(t, recovery, 1, 4); r.Err != nil || len(r.Embeddings) != 1 ||
					!bytes.Equal(r.Embeddings[0], floatsToBytes('a', 0)) {
					t.Fatalf("recovery = %+v", r)
				}
				want = append(want, runCall{1, 13, 2})
				if len(bad)+len(live) != 0 || !slices.Equal(s.calls[1:], want) {
					t.Fatalf("duplicate response or wrong runs: %v, want %v", s.calls[1:], want)
				}
				checkBatchTotals(t, b, tokens, tokens, 4, runs, 1, 4)
			})
		})
	}
}
