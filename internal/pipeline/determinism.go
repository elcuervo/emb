package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// ErrBatchDependence signals that a graph's output depends on which texts
// share its inference batch. This can happen with dynamic activation
// quantization or when different batch shapes select different GPU kernels.
var ErrBatchDependence = errors.New("model output depends on batch composition")

// probeTexts are the canned probe inputs, chosen to move activation extrema
// (a short phrase and a long, dense one) so a dynamic quantization grid is
// likely to shift between a 1-row run and a 2-row run.
var probeTexts = [2]string{
	"a photo of a cat sitting on a windowsill",
	"quantum entanglement and the nature of spacetime curvature across many nested scales of physical description",
}

// EmbeddingsEqual reports whether two embedding byte slices are equal under
// tolerance. With tolerance 0 (CPU or byte-exact mode) equality is byte
// equality, preserving historical behavior for identical bytes. With positive
// tolerance, every little-endian float32 element must be finite and differ by
// at most tolerance; non-finite values never compare equal.
func EmbeddingsEqual(a, b []byte, tolerance float64) bool {
	if !(tolerance > 0) {
		return bytes.Equal(a, b)
	}
	if len(a) != len(b) || len(a)%4 != 0 {
		return false
	}
	for i := 0; i < len(a); i += 4 {
		fa := math.Float32frombits(binary.LittleEndian.Uint32(a[i:]))
		fb := math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))
		if math.IsNaN(float64(fa)) || math.IsNaN(float64(fb)) ||
			math.IsInf(float64(fa), 0) || math.IsInf(float64(fb), 0) {
			return false
		}
		if math.Abs(float64(fa)-float64(fb)) > tolerance {
			return false
		}
	}
	return true
}

// ProbeBatchDeterminism verifies that a model's output is independent of batch
// composition: it embeds two probe texts alone (1-row runs at their natural
// lengths) and co-batched (1 2-row run, where the short row is padded to the
// long row's width exactly as serving pads a multi-text request), then compares
// each text's alone vs co-batched output with tolerance (0 on CPU = byte-exact;
// the model's effective tolerance on non-CPU providers).
//
// It returns nil for batch-invariant graphs and ErrBatchDependence otherwise.
// Cost: one session + three small runs, intended to run once per model at load.
func ProbeBatchDeterminism(sessionFactory func() (onnx.Session, error), tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, tolerance float64) error {
	sess, err := probeBatchDeterminism(sessionFactory, tok, dim, maxLen, normalize, pooling, tolerance, false)
	if err == nil {
		// CPU calibration can change the thread layout after the probe.
		_ = sess.Close()
	}
	return err
}

// OpenCUDABatchSession checks the normal pair plus larger uniform and mixed
// batches (at most 15 runs). CUDA's layout is fixed, so on success the caller
// owns the warmed session. A failed probe closes it before worker fallback.
func OpenCUDABatchSession(sessionFactory func() (onnx.Session, error), tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, tolerance float64) (onnx.Session, error) {
	return probeBatchDeterminism(sessionFactory, tok, dim, maxLen, normalize, pooling, tolerance, true)
}

func probeBatchDeterminism(sessionFactory func() (onnx.Session, error), tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, tolerance float64, cuda bool) (onnx.Session, error) {
	if dim <= 0 || maxLen <= 0 {
		return nil, fmt.Errorf("probe requires dim and max_length > 0 (got dim=%d max_length=%d)", dim, maxLen)
	}
	sess, err := sessionFactory()
	if err != nil {
		return nil, fmt.Errorf("opening probe session: %w", err)
	}
	if err := checkBatchDeterminism(sess, tok, dim, maxLen, normalize, pooling, tolerance, cuda); err != nil {
		_ = sess.Close()
		return nil, err
	}
	return sess, nil
}

func checkBatchDeterminism(sess onnx.Session, tok tokenizer.Tokenizer, dim, maxLen int, normalize bool, pooling string, tolerance float64, cuda bool) error {
	run := func(rows []Encoding) ([][]byte, error) {
		out, _, _, err := runEncodings(context.Background(), sess, rows, dim, normalize, pooling)
		return out, err
	}

	// Keep the solo runs at natural lengths. Pre-padding them would hide
	// graphs sensitive to the sequence length of a longer neighbour.
	pair, _, _, err := encodeTexts(tok, probeTexts[:], maxLen)
	if err != nil {
		return fmt.Errorf("probe tokenization: %w", err)
	}
	if err := compareProbeBatches(run, pair, tolerance, []int{0, 1}); err != nil || !cuda {
		return err
	}

	// Vary two common words while holding the rest of each row constant.
	// With two special tokens this targets 44 tokens, plus short and long
	// neighbours at 12 and 128. Keep fixed-width tokenizers at serving width.
	fixed := len(pair[0].InputIDs) == maxLen && len(pair[1].InputIDs) == maxLen
	samples := [...]struct {
		prefix string
		width  int
	}{
		{"house white", 44}, {"time green", 44}, {"green red", 44}, {"book white", 44},
		{"light red", 44}, {"school small", 44}, {"city big", 44}, {"car old", 44},
		{"blue sky", 12}, {"long road", 128},
	}
	var rows [len(samples)]Encoding
	for i, sample := range samples {
		limit := min(maxLen, sample.width)
		if fixed {
			limit = maxLen
		}
		ids, mask, err := tok.Encode(sample.prefix+strings.Repeat(" a", sample.width-4), limit)
		if err != nil {
			return fmt.Errorf("probe tokenization: %w", err)
		}
		rows[i] = Encoding{InputIDs: ids, AttentionMask: mask}
	}
	return compareProbeBatches(run, rows[:], tolerance,
		[]int{0, 1, 2, 3, 4, 5, 6, 7},
		[]int{8, 0, 1, 2, 3, 4, 5, 9},
	)
}

// compareProbeBatches reuses each solo result across compositions and
// compares every co-batched row with the solo result for that same input.
func compareProbeBatches(run func([]Encoding) ([][]byte, error), rows []Encoding, tolerance float64, batches ...[]int) error {
	for _, row := range rows {
		if len(row.InputIDs) == 0 {
			return errors.New("probe tokenization produced empty encodings")
		}
	}
	alone := make([][]byte, len(rows))
	for i := range rows {
		out, err := run(rows[i : i+1])
		if err != nil {
			return fmt.Errorf("probe solo run %c: %w", 'A'+i, err)
		}
		alone[i] = out[0]
	}
	for _, indices := range batches {
		batch := make([]Encoding, len(indices))
		for i, index := range indices {
			batch[i] = rows[index]
		}
		co, err := run(batch)
		if err != nil {
			return fmt.Errorf("probe co-batched run: %w", err)
		}
		for i, index := range indices {
			if !EmbeddingsEqual(alone[index], co[i], tolerance) {
				return ErrBatchDependence
			}
		}
	}
	return nil
}
