package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// ErrBatchDependence is returned by ProbeBatchDeterminism when a graph's
// output depends on which texts share its inference batch. Graphs with
// dynamic activation quantization (e.g. DynamicQuantizeLinear scaling over
// the whole [batch, seq, dim] tensor) fail; fp32 and static-quantized (QDQ)
// graphs are batch-invariant and pass.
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
	if dim <= 0 || maxLen <= 0 {
		return fmt.Errorf("probe requires dim and max_length > 0 (got dim=%d max_length=%d)", dim, maxLen)
	}

	sess, err := sessionFactory()
	if err != nil {
		return fmt.Errorf("opening probe session: %w", err)
	}
	defer func() { _ = sess.Close() }()

	// Tokenize both probe texts and keep their natural lengths: the solo runs
	// must use the exact shape a solo request uses, and the co-batched run lets
	// PadEncodings pad the short row to the long row's width, which is exactly
	// how a multi-text request is served. Pre-padding the solo runs would hide
	// graphs whose output depends on the padded sequence length (dynamic
	// quantization over the full [batch, seq, dim] tensor), letting a model that
	// changes bytes beside a longer text pass the probe.
	encs := make([][]Encoding, len(probeTexts))
	for i, text := range probeTexts {
		ids, mask, err := tok.Encode(text, maxLen)
		if err != nil {
			return fmt.Errorf("probe tokenization: %w", err)
		}
		if len(ids) == 0 {
			return errors.New("probe tokenization produced empty encodings")
		}
		encs[i] = []Encoding{{InputIDs: ids, AttentionMask: mask}}
	}

	aloneA, _, _, err := runEncodings(context.Background(), sess, encs[0], dim, normalize, pooling)
	if err != nil {
		return fmt.Errorf("probe solo run A: %w", err)
	}
	aloneB, _, _, err := runEncodings(context.Background(), sess, encs[1], dim, normalize, pooling)
	if err != nil {
		return fmt.Errorf("probe solo run B: %w", err)
	}
	co, _, _, err := runEncodings(context.Background(), sess, []Encoding{encs[0][0], encs[1][0]}, dim, normalize, pooling)
	if err != nil {
		return fmt.Errorf("probe co-batched run: %w", err)
	}

	if !EmbeddingsEqual(aloneA[0], co[0], tolerance) || !EmbeddingsEqual(aloneB[0], co[1], tolerance) {
		return ErrBatchDependence
	}
	return nil
}
