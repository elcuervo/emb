package pipeline

import (
	"encoding/binary"
	"errors"
	"math"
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
