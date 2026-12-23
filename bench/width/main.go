// Command width compares real-token hidden states and final embedding bytes
// across CPU tensor shapes. Run from the checkout root with the fp32 fixtures.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"strings"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/tokenizer"
)

const (
	dim   = 384
	limit = 128
)

type row struct {
	hidden []float32
	vector []byte
}

type difference struct {
	Hidden int `json:"hidden"`
	Pooled int `json:"pooled"`
}

func compare(a, b row) difference {
	var d difference
	for i, x := range a.hidden {
		if math.Float32bits(x) != math.Float32bits(b.hidden[i]) {
			d.Hidden++
		}
	}
	for i := 0; i < len(a.vector); i += 4 {
		if !bytes.Equal(a.vector[i:i+4], b.vector[i:i+4]) {
			d.Pooled++
		}
	}
	return d
}

// The hidden slice borrows the session output until the next run.
func run(sess onnx.Session, ids []int64, width, rows, pos int) (row, error) {
	input := make([]int64, rows*width)
	mask := make([]int64, len(input))
	for r := range rows {
		start := r * width
		n := width
		if r == pos {
			n = copy(input[start:], ids)
		} else {
			for j := range width {
				input[start+j] = 2697 // lake, a distinct full-width companion
			}
		}
		for j := range n {
			mask[start+j] = 1
		}
	}
	hidden, err := sess.Run(input, mask, rows, width, dim)
	if err != nil {
		return row{}, err
	}
	offset := pos * width * dim
	vector := pipeline.MeanPoolAndNormalize(hidden, mask, dim, width, rows, true)[pos]
	return row{hidden[offset : offset+len(ids)*dim], vector}, nil
}

func sweep(model string, threads int, out *json.Encoder) error {
	dir := "models/" + model + "/"
	tok, err := tokenizer.NewTokenizer(dir+"tokenizer.json", false)
	if err != nil {
		return err
	}
	defer func() { _ = tok.Close() }()
	path := dir + "model.onnx"
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sess, err := onnx.NewRuntimeSessionFromBytes(data, path,
		[]string{"input_ids", "attention_mask", "token_type_ids"}, []string{"last_hidden_state"},
		dim, 3, threads, 2, onnx.ExecModeSequential, false, onnx.ProviderConfig{Provider: onnx.ProviderCPU})
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()
	for n := 1; n <= limit; n++ {
		// BERT inserts two special tokens. Width one exercises the tensor
		// boundary with just CLS, not a user-visible tokenizer result.
		ids, _, err := tok.Encode(strings.Repeat("river ", max(n-2, 0)), limit)
		if err != nil {
			return err
		}
		if n == 1 {
			ids = ids[:1]
		}
		if len(ids) != n {
			return fmt.Errorf("expected %d tokens, got %d", n, len(ids))
		}
		base, err := run(sess, ids, n, 1, 0)
		if err != nil {
			return err
		}
		base.hidden = slices.Clone(base.hidden)
		result := map[string]any{"model": model, "runtime": ort.GetVersion(), "threads": threads, "length": n,
			"solo": fmt.Sprintf("%x", sha256.Sum256(base.vector))}
		rounded := base
		if n%4 != 0 {
			rounded, err = run(sess, ids, (n+3)&^3, 1, 0)
			if err != nil {
				return err
			}
			rounded.hidden = slices.Clone(rounded.hidden)
		}
		result["rounded"] = compare(base, rounded)
		for _, shape := range []struct {
			name             string
			width, rows, pos int
		}{
			{"same", n, 2, 1}, {"tail", min(n|3, limit), 2, 0},
			{"masked", limit, 1, 0}, {"mixed", limit, 2, 0}, {"last", limit, 2, 1},
		} {
			other, err := run(sess, ids, shape.width, shape.rows, shape.pos)
			if err != nil {
				return err
			}
			result[shape.name] = compare(base, other)
			if shape.name == "mixed" {
				result["canonical"] = compare(rounded, other)
			}
		}
		if err := out.Encode(result); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	lib := flag.String("ort-lib", "", "ONNX Runtime shared library or directory")
	threads := flag.Int("threads", 8, "intra-op threads per session")
	flag.Parse()
	if *threads < 1 {
		log.Fatal("threads must be positive")
	}
	if err := onnx.InitEnvironment(*lib); err != nil {
		log.Fatal(err)
	}
	out := json.NewEncoder(os.Stdout)
	for _, name := range []string{"minilm", "bge"} {
		if err := sweep(name, *threads, out); err != nil {
			log.Fatal(name, ": ", err)
		}
	}
	if err := onnx.DestroyEnvironment(); err != nil {
		log.Fatal(err)
	}
}
