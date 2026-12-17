package pipeline

import (
	"errors"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

func TestF32BytesEmpty(t *testing.T) {
	if got := f32Bytes(nil); got != nil {
		t.Fatalf("f32Bytes(nil) = %v, want nil", got)
	}
}

func TestMarshalRowsEmpty(t *testing.T) {
	dst := make([]byte, 8)
	marshalRows(dst, nil, 1, 2)
	marshalRows(nil, []float32{1, 2}, 1, 2)
}

func TestPoolingZeroBatchSizes(t *testing.T) {
	if got := MeanPoolAndNormalize(nil, nil, 2, 2, 0, false); got != nil {
		t.Fatalf("MeanPool zero batch = %v, want nil", got)
	}
	if got := ExtractPrePooled(nil, 0, 2, false); got != nil {
		t.Fatalf("ExtractPrePooled zero batch = %v, want nil", got)
	}
	if got := ExtractCLS(nil, 0, 2, 2, false); got != nil {
		t.Fatalf("ExtractCLS zero batch = %v, want nil", got)
	}
}

func TestExtractMap(t *testing.T) {
	if got := ExtractMap(nil, 0, 2); got != nil {
		t.Fatalf("zero batch = %v, want nil", got)
	}
	if got := ExtractMap(nil, 2, 0); got != nil {
		t.Fatalf("zero elems = %v, want nil", got)
	}
	rows := ExtractMap([]float32{1, 2, 3, 4}, 2, 2)
	if len(rows) != 2 || string(rows[0]) != string(f32Bytes([]float32{1, 2})) || string(rows[1]) != string(f32Bytes([]float32{3, 4})) {
		t.Fatalf("rows = %v", rows)
	}
}

func TestExtractTokenRowsZeroRows(t *testing.T) {
	if got := ExtractTokenRows(make([]float32, 4), 1, 2, 2, 2, false); got != nil {
		t.Fatalf("start == seqLen = %v, want nil", got)
	}
}

func TestExtractTokenRowsScalarGuards(t *testing.T) {
	if got := extractTokenRowsScalar(nil, 0, 2, 2, 0, false); got != nil {
		t.Fatalf("zero batch = %v, want nil", got)
	}
	if got := extractTokenRowsScalar(make([]float32, 4), 1, 2, 2, -1, false); got != nil {
		t.Fatalf("negative start = %v, want nil", got)
	}
	if got := extractTokenRowsScalar(make([]float32, 4), 1, 2, 2, 3, false); got != nil {
		t.Fatalf("start > seqLen = %v, want nil", got)
	}
	if got := extractTokenRowsScalar(make([]float32, 4), 1, 2, 2, 2, false); got != nil {
		t.Fatalf("zero rows = %v, want nil", got)
	}
}

// runFailSession fails its nth run, so each probe run's error path is reachable.
type runFailSession struct {
	failAt int
	calls  int
}

func (s *runFailSession) Run(_, _ []int64, batchSize, seqLen, dim int) ([]float32, error) {
	s.calls++
	if s.calls == s.failAt {
		return nil, errors.New("run boom")
	}
	return make([]float32, batchSize*seqLen*dim), nil
}
func (s *runFailSession) Close() error { return nil }

type errorProbeTok struct{}

func (errorProbeTok) Encode(string, int) ([]int64, []int64, error) {
	return nil, nil, errors.New("tok boom")
}
func (errorProbeTok) Close() error { return nil }

type emptyProbeTok struct{}

func (emptyProbeTok) Encode(string, int) ([]int64, []int64, error) { return nil, nil, nil }
func (emptyProbeTok) Close() error                                 { return nil }

func TestProbeBatchDeterminismErrors(t *testing.T) {
	boom := errors.New("open boom")
	if err := ProbeBatchDeterminism(func() (onnx.Session, error) { return nil, boom }, fakeTok{}, 2, 16, false, "mean", 0); err == nil || !errors.Is(err, boom) {
		t.Fatalf("factory err = %v, want boom", err)
	}

	newSession := func(failAt int) func() (onnx.Session, error) {
		return func() (onnx.Session, error) { return &runFailSession{failAt: failAt}, nil }
	}

	for _, tc := range []struct {
		name   string
		failAt int
		tok    tokenizer.Tokenizer
		want   string
	}{
		{"tokenize", 999, errorProbeTok{}, "probe tokenization"},
		{"empty encoding", 999, emptyProbeTok{}, "empty encodings"},
		{"solo A", 1, fakeTok{}, "probe solo run A"},
		{"solo B", 2, fakeTok{}, "probe solo run B"},
		{"co-batched", 3, fakeTok{}, "probe co-batched run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ProbeBatchDeterminism(newSession(tc.failAt), tc.tok, 2, 16, false, "mean", 0)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
