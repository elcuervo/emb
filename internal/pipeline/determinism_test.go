package pipeline

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/onnx"
)

// invariantSession returns hidden rows whose values depend only on (token,
// dim), never on the row index or batch size — a position- and
// batch-invariant graph (fp32 / static-QDQ style). Row b in any batch is
// byte-identical to the same text in a 1-row run. When pooled is set the
// fake acts like a pre-pooled graph (pooling "none") and returns [batch, dim]
// instead of [batch, seq, dim].
type invariantSession struct {
	calls  []runCall
	pooled bool
}

func (s *invariantSession) Run(inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, error) {
	s.calls = append(s.calls, runCall{batchSize, seqLen, dim})
	if s.pooled {
		hidden := make([]float32, batchSize*dim)
		for b := 0; b < batchSize; b++ {
			for d := 0; d < dim; d++ {
				hidden[b*dim+d] = float32(d)
			}
		}
		return hidden, nil
	}
	hidden := make([]float32, batchSize*seqLen*dim)
	for b := 0; b < batchSize; b++ {
		for t := 0; t < seqLen; t++ {
			for d := 0; d < dim; d++ {
				hidden[b*seqLen*dim+t*dim+d] = float32(t*10 + d)
			}
		}
	}
	return hidden, nil
}

func (s *invariantSession) Close() error { return nil }

var _ onnx.Session = (*invariantSession)(nil)

// batchSensitiveSession returns hidden rows whose values depend on the batch
// size, emulating a dynamic-quantized graph (DynamicQuantizeLinear derives a
// per-tensor scale from the whole batch, so every row shifts when other rows
// are present). The shift changes the vector's direction, so L2 normalization
// does not mask it. pooled mirrors the pre-pooled ([batch, dim]) output shape.
type batchSensitiveSession struct {
	pooled bool
}

func (s *batchSensitiveSession) Run(inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, error) {
	if s.pooled {
		hidden := make([]float32, batchSize*dim)
		for b := 0; b < batchSize; b++ {
			for d := 0; d < dim; d++ {
				hidden[b*dim+d] = float32(d) + float32(batchSize)
			}
		}
		return hidden, nil
	}
	hidden := make([]float32, batchSize*seqLen*dim)
	for b := 0; b < batchSize; b++ {
		for t := 0; t < seqLen; t++ {
			for d := 0; d < dim; d++ {
				hidden[b*seqLen*dim+t*dim+d] = float32(t*10+d) + float32(batchSize)
			}
		}
	}
	return hidden, nil
}

func (s *batchSensitiveSession) Close() error { return nil }

var _ onnx.Session = (*batchSensitiveSession)(nil)

func TestProbeBatchDeterminismPassesInvariantGraph(t *testing.T) {
	for _, pooling := range []string{"mean", "cls", "none"} {
		sess := &invariantSession{pooled: pooling == "none"}
		err := ProbeBatchDeterminism(
			func() (onnx.Session, error) { return sess, nil },
			fakeTok{}, 4, 128, true, pooling, 0,
		)
		if err != nil {
			t.Fatalf("pooling=%s: batch-invariant graph must pass, got %v", pooling, err)
		}
	}
}

func TestProbeBatchDeterminismFailsSensitiveGraph(t *testing.T) {
	for _, pooling := range []string{"mean", "cls", "none"} {
		sess := &batchSensitiveSession{pooled: pooling == "none"}
		err := ProbeBatchDeterminism(
			func() (onnx.Session, error) { return sess, nil },
			fakeTok{}, 4, 128, true, pooling, 0,
		)
		if !errors.Is(err, ErrBatchDependence) {
			t.Fatalf("pooling=%s: batch-sensitive graph must fail with ErrBatchDependence, got %v", pooling, err)
		}
	}
}

// TestProbeBatchDeterminismRunsExactlyThreeRuns locks the probe's run shape:
// two 1-row runs at the probe texts' own lengths and one 2-row run padded to
// the longer text — the same shapes a solo request and a two-text request are
// served with. Comparing equal-sequence-length runs instead would hide graphs
// whose output depends on the padded sequence length.
func TestProbeBatchDeterminismRunsExactlyThreeRuns(t *testing.T) {
	sess := &invariantSession{}
	err := ProbeBatchDeterminism(
		func() (onnx.Session, error) { return sess, nil },
		fakeTok{}, 2, 128, true, "mean", 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.calls) != 3 {
		t.Fatalf("probe runs = %d, want exactly 3", len(sess.calls))
	}
	if sess.calls[0].batchSize != 1 || sess.calls[1].batchSize != 1 || sess.calls[2].batchSize != 2 {
		t.Fatalf("probe batch sizes = %+v, want [1 1 2]", sess.calls)
	}
	if sess.calls[0].seqLen == sess.calls[1].seqLen {
		t.Fatalf("probe solo runs should keep their natural lengths: %+v", sess.calls)
	}
	wantCo := sess.calls[0].seqLen
	if sess.calls[1].seqLen > wantCo {
		wantCo = sess.calls[1].seqLen
	}
	if sess.calls[2].seqLen != wantCo {
		t.Fatalf("co-batched seqLen = %d, want %d (max of solo lengths)", sess.calls[2].seqLen, wantCo)
	}
}

func floatsToBytes(vals ...float32) []byte {
	out := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(v))
	}
	return out
}

func TestEmbeddingsEqual(t *testing.T) {
	nanA := math.Float32frombits(0x7fc00001)
	nanB := math.Float32frombits(0x7fc00002)
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	cases := []struct {
		name string
		a, b []byte
		tol  float64
		want bool
	}{
		{"identical bytes even with NaN", floatsToBytes(nanA), floatsToBytes(nanA), 0, true},
		{"identical with zero tolerance", floatsToBytes(1, 2), floatsToBytes(1, 2), 0, true},
		{"differing with zero tolerance", floatsToBytes(1), floatsToBytes(1.0001), 0, false},
		{"within tolerance", floatsToBytes(1, 2), floatsToBytes(1.00005, 2.00005), 1e-4, true},
		{"out of tolerance", floatsToBytes(1), floatsToBytes(1.01), 1e-4, false},
		{"length mismatch", floatsToBytes(1), floatsToBytes(1, 2), 1, false},
		{"non float length", []byte{1, 2, 3}, []byte{1, 2, 4}, 1, false},
		{"distinct NaN payloads", floatsToBytes(nanA), floatsToBytes(nanB), 1, false},
		{"NaN vs finite", floatsToBytes(nanA), floatsToBytes(1), 1, false},
		{"differing infinities", floatsToBytes(inf), floatsToBytes(negInf), 1, false},
		{"infinity vs finite", floatsToBytes(inf), floatsToBytes(1), 1, false},
		{"mixed finite and non-finite", floatsToBytes(1, nanA), floatsToBytes(1, 1), 1, false},
		{"NaN tolerance", floatsToBytes(1), floatsToBytes(2), math.NaN(), false},
		{"identical NaN bytes under positive tolerance", floatsToBytes(nanA), floatsToBytes(nanA), 1e-4, false},
		{"identical finite bytes under positive tolerance", floatsToBytes(1, 2), floatsToBytes(1, 2), 1e-4, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EmbeddingsEqual(tc.a, tc.b, tc.tol); got != tc.want {
				t.Fatalf("EmbeddingsEqual = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestProbeBatchDeterminismUsesTolerance(t *testing.T) {
	sess := &batchSensitiveSession{}
	if err := ProbeBatchDeterminism(func() (onnx.Session, error) { return sess, nil }, fakeTok{}, 4, 128, false, "mean", 2); err != nil {
		t.Fatalf("within tolerance probe = %v, want pass", err)
	}
	if err := ProbeBatchDeterminism(func() (onnx.Session, error) { return sess, nil }, fakeTok{}, 4, 128, false, "mean", 0); !errors.Is(err, ErrBatchDependence) {
		t.Fatalf("zero tolerance probe = %v, want ErrBatchDependence", err)
	}
}

func TestProbeBatchDeterminismRequiresValidDims(t *testing.T) {
	if err := ProbeBatchDeterminism(func() (onnx.Session, error) { return nil, nil }, fakeTok{}, 0, 128, true, "mean", 0); err == nil {
		t.Fatal("expected error for dim=0")
	}
	if err := ProbeBatchDeterminism(func() (onnx.Session, error) { return nil, nil }, fakeTok{}, 4, 0, true, "mean", 0); err == nil {
		t.Fatal("expected error for max_length=0")
	}
}

// Model a word tokenizer with two special tokens. Different inputs produce
// different outputs, so comparing a mixed row with the wrong solo is visible.
type cudaProbeTok struct {
	fixed bool
	err   error
}

func (t cudaProbeTok) Encode(text string, limit int) ([]int64, []int64, error) {
	words := strings.Fields(text)
	if len(words) > 20 && t.err != nil {
		return nil, nil, t.err
	}
	n := min(limit, len(words)+2)
	if t.fixed {
		n = limit
	}
	ids := make([]int64, n)
	ids[0] = int64(text[0])
	return ids, nil, nil
}

func (cudaProbeTok) Close() error { return nil }

type cudaProbeSession struct {
	calls, closes int
	driftWidth    int
	drift         float32
	batchErr      error
	batchWidths   []int
}

func (s *cudaProbeSession) Run(ids, mask []int64, size, width, dim int) ([]float32, error) {
	s.calls++
	out := make([]float32, size*dim)
	for i := range size {
		out[i*dim] = float32(ids[i*width])
	}
	if size <= 2 {
		return out, nil
	}
	s.batchWidths = append(s.batchWidths, width)
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	// Drift only in a later row of the affected shape. A uniform kernel
	// sees no padding, whereas a mixed batch has all three real lengths.
	if size == 8 && width == s.driftWidth {
		var lengths [8]int
		for i, m := range mask {
			lengths[i/width] += int(m)
		}
		if lengths == [8]int{44, 44, 44, 44, 44, 44, 44, 44} ||
			(lengths[0] == 12 && lengths[1] == 44 && lengths[7] == 128) {
			out[6*dim+1] = s.drift
		}
	}
	return out, nil
}

func (s *cudaProbeSession) Close() error {
	s.closes++
	return nil
}

func TestProbeCUDABatchDeterminismLaterRowDrift(t *testing.T) {
	for _, tc := range []struct {
		name      string
		width     int
		drift     float32
		tolerance float64
		want      error
	}{
		{"uniform", 44, 1.2e-4, 1e-4, ErrBatchDependence},
		{"mixed", 128, 1.2e-4, 1e-4, ErrBatchDependence},
		{"within tolerance", 44, 5e-5, 1e-4, nil},
		{"custom tolerance", 128, 1.2e-4, 2e-4, nil},
		{"byte exact", 128, 5e-5, 0, ErrBatchDependence},
		{"nonfinite", 44, float32(math.NaN()), 1e-4, ErrBatchDependence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &cudaProbeSession{driftWidth: tc.width, drift: tc.drift}
			session, err := OpenCUDABatchSession(func() (onnx.Session, error) { return s, nil }, cudaProbeTok{}, 2, 512, false, "none", tc.tolerance)
			if session != nil {
				if err != nil || s.closes != 0 {
					t.Fatalf("returned an unusable session: error=%v closes=%d", err, s.closes)
				}
				_ = session.Close()
			}
			if !errors.Is(err, tc.want) || s.closes != 1 {
				t.Fatalf("error = %v, closes = %d; want %v and one close", err, s.closes, tc.want)
			}
		})
	}
}

func TestProbeCUDABatchDeterminismBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		maxLen int
		fixed  bool
		want   []int
	}{
		{"short", 1, false, []int{1, 1}},
		{"truncated", 64, false, []int{44, 64}},
		{"long context", 32768, false, []int{44, 128}},
		{"fixed padding", 77, true, []int{77, 77}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &cudaProbeSession{}
			session, err := OpenCUDABatchSession(func() (onnx.Session, error) { return s, nil }, cudaProbeTok{fixed: tc.fixed}, 2, tc.maxLen, false, "none", 0)
			if err != nil || session != s || !slices.Equal(s.batchWidths, tc.want) || s.calls > 15 || s.closes != 0 {
				t.Fatalf("error = %v, session = %+v; want widths %v within probe budget", err, s, tc.want)
			}
			_ = session.Close()
		})
	}
}

func TestProbeCUDABatchDeterminismReleasesOnError(t *testing.T) {
	boom := errors.New("probe failure")
	for _, tc := range []struct {
		name     string
		tokErr   error
		batchErr error
	}{
		{"tokenization", boom, nil},
		{"inference", nil, boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &cudaProbeSession{batchErr: tc.batchErr}
			session, err := OpenCUDABatchSession(func() (onnx.Session, error) { return s, nil }, cudaProbeTok{err: tc.tokErr}, 2, 128, false, "none", 0)
			if session != nil || !errors.Is(err, boom) || s.closes != 1 {
				t.Fatalf("error = %v, closes = %d; want underlying error and one close", err, s.closes)
			}
		})
	}
}
