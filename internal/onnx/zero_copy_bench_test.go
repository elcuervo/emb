package onnx

import (
	"os"
	"strconv"
	"testing"
)

// BenchmarkRuntimeSessionRun measures per-run allocation of the real ONNX
// session path. The pre-zero-copy code allocated two flatSize float slices per
// run (output tensor backing + result copy). Stable shapes reuse backing;
// mixed shapes exercise the allocation path observed in cold twins.
// It skips when the minilm fixture is absent (run: just download-model), so
// `just bench` stays green on a fresh checkout.
func BenchmarkRuntimeSessionRun(b *testing.B) {
	data := modelBytes(b)
	if err := InitEnvironment(""); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = DestroyEnvironment() }()

	sess, err := NewRuntimeSessionFromBytes(
		data, "",
		[]string{"input_ids", "attention_mask", "token_type_ids"},
		[]string{"last_hidden_state"},
		384, 3, 1, 2, ExecModeSequential, true, ProviderConfig{},
	)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	type shape struct{ batch, seq int }
	type input struct {
		shape
		ids, mask []int64
	}
	measure := func(b *testing.B, inputs []input, cycle []int) {
		b.Helper()
		b.ReportAllocs()
		in := inputs[cycle[len(cycle)-1]]
		if _, err := sess.Run(in.ids, in.mask, in.batch, in.seq, 384); err != nil {
			b.Fatal(err)
		}
		i := 0
		for b.Loop() {
			in := inputs[cycle[i]]
			if _, err := sess.Run(in.ids, in.mask, in.batch, in.seq, 384); err != nil {
				b.Fatal(err)
			}
			i++
			if i == len(cycle) {
				i = 0
			}
		}
	}
	makeInput := func(s shape) input {
		ids, mask := make([]int64, s.batch*s.seq), make([]int64, s.batch*s.seq)
		for i := range mask {
			mask[i] = 1
		}
		return input{s, ids, mask}
	}
	for _, s := range []shape{{1, 512}, {32, 512}, {1, 16}} {
		b.Run(batchSeqName(s.batch, s.seq), func(b *testing.B) {
			measure(b, []input{makeInput(s)}, []int{0})
		})
	}

	b.Run("mixed-shapes", func(b *testing.B) {
		// Dominant shapes observed in the cold twin replay. Measure the
		// same shapes alone so a larger run isn't mistaken for churn cost.
		shapes := []shape{{7, 128}, {1, 128}, {1, 20}, {6, 128}, {1, 63}}
		inputs := make([]input, len(shapes))
		for i, s := range shapes {
			inputs[i] = makeInput(s)
			b.Run(batchSeqName(s.batch, s.seq), func(b *testing.B) {
				measure(b, inputs, []int{i})
			})
		}
		b.Run("alternating", func(b *testing.B) {
			cycle := []int{0, 1, 0, 2, 0, 1, 0, 3, 0, 1, 0, 4, 0, 1, 2, 3, 0, 1, 4, 3, 0, 1, 2, 4, 1, 2, 3, 0, 1, 2, 4, 3}
			measure(b, inputs, cycle)
		})
	})
}

func batchSeqName(batch, seq int) string {
	return "batch=" + strconv.Itoa(batch) + "_seq=" + strconv.Itoa(seq)
}

func modelBytes(b *testing.B) []byte {
	data, err := os.ReadFile("../../models/minilm/model.onnx")
	if err != nil {
		b.Skipf("minilm test model not present: %v (run: just download-model)", err)
	}
	return data
}
