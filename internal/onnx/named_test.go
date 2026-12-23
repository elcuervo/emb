package onnx

import (
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

func namedTestModel(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../models/minilm/model.onnx")
	if err != nil {
		t.Skipf("test model not present: %v (run: just download-model)", err)
	}
	return data
}

func namedTestInputs(t *testing.T) (inputNames []string, outNames []string) {
	t.Helper()
	names, err := GetInputNames("../../models/minilm/model.onnx")
	if err != nil {
		t.Fatalf("reading input names: %v", err)
	}
	outInfo, err := GetOutputInfo("../../models/minilm/model.onnx")
	if err != nil {
		t.Fatalf("reading output info: %v", err)
	}
	outNames = make([]string, 0, len(outInfo))
	for n := range outInfo {
		outNames = append(outNames, n)
	}
	return names, outNames
}

// TestRunNamedMatchesRun verifies the generic named path produces the same
// output as the pooled Session path for identical inputs (batch=2, seq=4).
func TestRunNamedMatchesRun(t *testing.T) {
	if err := InitEnvironment(""); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = DestroyEnvironment() }()

	data := namedTestModel(t)
	inputNames, outNames := namedTestInputs(t)

	// The embed path needs a single named output tensor; use the first.
	if len(outNames) == 0 {
		t.Fatal("model has no outputs")
	}
	dim := 384
	rank := 3

	// Baseline: existing Session path.
	sess, err := NewRuntimeSessionFromBytes(data, "", inputNames, outNames[:1], dim, rank, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Skipf("session creation failed (model mismatch?): %v", err)
	}
	defer func() { _ = sess.Close() }()

	ids := []int64{101, 2003, 2023, 102, 101, 2003, 2023, 102}
	masks := []int64{1, 1, 1, 1, 1, 1, 1, 1}
	baseline, err := sess.Run(ids, masks, 2, 4, dim)
	if err != nil {
		// Only inputs present in the graph can be bound; if the graph lacks
		// token_type_ids the baseline failure is expected and the test skips.
		t.Skipf("baseline run failed (graph may lack optional inputs): %v", err)
	}

	// Named path with the same inputs, order-independent.
	named, err := NewNamedRuntimeSessionFromBytes(data, "", inputNames, outNames, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatalf("creating named session: %v", err)
	}
	defer func() { _ = named.Close() }()

	var namedInputs []NamedTensor
	for _, name := range inputNames {
		switch name {
		case "input_ids":
			namedInputs = append(namedInputs, NamedTensor{Name: name, Shape: []int64{2, 4}, DType: TensorInt64, Int64: ids})
		case "attention_mask":
			namedInputs = append(namedInputs, NamedTensor{Name: name, Shape: []int64{2, 4}, DType: TensorInt64, Int64: masks})
		case "token_type_ids":
			namedInputs = append(namedInputs, NamedTensor{Name: name, Shape: []int64{2, 4}, DType: TensorInt64, Int64: make([]int64, 8)})
		default:
			t.Fatalf("unexpected graph input %q", name)
		}
	}

	// Shuffle input order to prove name-based matching.
	for i, j := 0, len(namedInputs)-1; i < j; i, j = i+1, j-1 {
		namedInputs[i], namedInputs[j] = namedInputs[j], namedInputs[i]
	}

	out, err := named.RunNamed(namedInputs)
	if err != nil {
		t.Fatalf("RunNamed: %v", err)
	}
	if len(out) != len(outNames) {
		t.Fatalf("expected %d outputs, got %d", len(outNames), len(out))
	}
	first := out[outNames[0]]
	if first.DType != TensorFloat32 {
		t.Fatalf("output %q: expected float32, got %v", outNames[0], first.DType)
	}
	got := first.Float
	if len(got) != len(baseline) {
		t.Fatalf("output %q: expected %d floats, got %d", outNames[0], len(baseline), len(got))
	}
	for i := range got {
		if got[i] != baseline[i] {
			t.Fatalf("output %q[%d]: named=%v session=%v", outNames[0], i, got[i], baseline[i])
		}
	}
}

// namedIdentityModel passes a dynamic-length vector of each supported type
// through ORT without changing the bits of any element.
func namedIdentityModel() []byte {
	graph := pbStringField(nil, 2, "identities")
	shape := pbBytesField(nil, 1, pbStringField(nil, 2, "n")) // dim_param
	for _, v := range []struct {
		name string
		elem uint64
	}{
		{"i", 7}, // INT64
		{"f", 1}, // FLOAT
		{"b", 9}, // BOOL
	} {
		in, out := v.name, v.name+"_out"
		node := pbStringField(pbStringField(nil, 1, in), 2, out)
		graph = pbBytesField(graph, 1, pbStringField(node, 4, "Identity"))

		tensor := pbBytesField(pbVarintField(nil, 1, v.elem), 2, shape)
		typ := pbBytesField(nil, 1, tensor)
		graph = pbBytesField(graph, 11, pbBytesField(pbStringField(nil, 1, in), 2, typ))
		graph = pbBytesField(graph, 12, pbBytesField(pbStringField(nil, 1, out), 2, typ))
	}
	model := pbBytesField(pbVarintField(nil, 1, 8), 7, graph) // IR version 8
	return pbBytesField(model, 8, pbVarintField(nil, 2, 17))  // opset 17
}

func TestRunNamedOutputOwnership(t *testing.T) {
	ownORT(t)
	sess, err := NewNamedRuntimeSessionFromBytes(namedIdentityModel(), "",
		[]string{"i", "f", "b"}, []string{"i_out", "f_out", "b_out"},
		1, 1, ExecModeSequential, false, ProviderConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	const negativeZero, nanPayload = 0x80000000, 0x7fc01234
	shape := []int64{2}
	inputs := []NamedTensor{
		{Name: "i", Shape: shape, DType: TensorInt64, Int64: []int64{1<<60 + 3, -7}},
		{Name: "f", Shape: shape, DType: TensorFloat32,
			Float: []float32{math.Float32frombits(negativeZero), math.Float32frombits(nanPayload)}},
		{Name: "b", Shape: shape, DType: TensorBool, Bool: []bool{true, false}},
	}
	retained, err := sess.RunNamed(inputs)
	if err != nil {
		t.Fatal(err)
	}
	clear(shape)
	clear(inputs[0].Int64)
	clear(inputs[1].Float)
	clear(inputs[2].Bool)

	// Reuse the session concurrently with both the same and a different
	// shape. Each caller can overwrite its own results immediately.
	var wg sync.WaitGroup
	for _, n := range []int64{2, 3} {
		wg.Go(func() {
			dims := []int64{n}
			out, err := sess.RunNamed([]NamedTensor{
				{Name: "i", Shape: dims, DType: TensorInt64, Int64: make([]int64, n)},
				{Name: "f", Shape: dims, DType: TensorFloat32, Float: make([]float32, n)},
				{Name: "b", Shape: dims, DType: TensorBool, Bool: make([]bool, n)},
			})
			if err != nil {
				t.Error(err)
				return
			}
			for _, v := range out {
				clear(v.Shape)
				clear(v.Int64)
				clear(v.Float)
				clear(v.Bool)
			}
		})
	}
	wg.Wait()
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}

	for name, v := range retained {
		if v.Name != name || len(v.Shape) != 1 || v.Shape[0] != 2 {
			t.Errorf("retained %q: name %q, shape %v", name, v.Name, v.Shape)
		}
	}
	if v := retained["i_out"]; v.DType != TensorInt64 || len(v.Int64) != 2 || v.Int64[0] != 1<<60+3 || v.Int64[1] != -7 {
		t.Errorf("retained int64 output = %+v", v)
	}
	if v := retained["f_out"]; v.DType != TensorFloat32 || len(v.Float) != 2 ||
		math.Float32bits(v.Float[0]) != negativeZero || math.Float32bits(v.Float[1]) != nanPayload {
		t.Errorf("retained float32 output = %+v", v)
	}
	if v := retained["b_out"]; v.DType != TensorBool || len(v.Bool) != 2 || !v.Bool[0] || v.Bool[1] {
		t.Errorf("retained bool output = %+v", v)
	}
}

func TestRunNamedErrors(t *testing.T) {
	if err := InitEnvironment(""); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = DestroyEnvironment() }()

	data := namedTestModel(t)
	inputNames, outNames := namedTestInputs(t)

	named, err := NewNamedRuntimeSessionFromBytes(data, "", inputNames, outNames, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatalf("creating named session: %v", err)
	}
	defer func() { _ = named.Close() }()

	// Missing input.
	if _, err := named.RunNamed(nil); err == nil {
		t.Fatal("expected error for missing inputs")
	}
	// Duplicate input name.
	dup := []NamedTensor{
		{Name: inputNames[0], Shape: []int64{1, 1}, DType: TensorInt64, Int64: []int64{1}},
		{Name: inputNames[0], Shape: []int64{1, 1}, DType: TensorInt64, Int64: []int64{1}},
	}
	if _, err := named.RunNamed(dup); err == nil {
		t.Fatal("expected error for duplicate inputs")
	}
	// Data/size mismatch.
	wrong := []NamedTensor{
		{Name: inputNames[0], Shape: []int64{1, 2}, DType: TensorInt64, Int64: []int64{1}},
	}
	if _, err := named.RunNamed(wrong); err == nil {
		t.Fatal("expected error for shape/data mismatch")
	}
}

// TestRunNamedInputFailuresReleaseBuiltValues proves the obligation the
// resource-lifecycle spec states for input assembly: an unknown, duplicated or
// missing input name, and a spec that fails validation, release the values
// created for the earlier inputs before the error is returned. The leak was a
// fixed-size abandonment of ORT values per failed run, invisible to a Go heap
// probe, so the release path is counted through the destroyValue seam named.go
// exposes for exactly this.
func TestRunNamedInputFailuresReleaseBuiltValues(t *testing.T) {
	if err := InitEnvironment(""); err != nil {
		t.Skipf("onnx runtime unavailable: %v", err)
	}
	defer func() { _ = DestroyEnvironment() }()

	// Counting fake: the values stay real (so ort.NewTensor is what is being
	// exercised) but every release is recorded.
	realDestroy := destroyValue
	var destroyed atomic.Int64
	destroyValue = func(v ort.Value) {
		destroyed.Add(1)
		realDestroy(v)
	}
	t.Cleanup(func() { destroyValue = realDestroy })

	// The graph declares two inputs, so every failure below except the
	// duplicate happens after the first input's value already exists. The
	// session is never run: all four failures return from input assembly.
	sess := &NamedRuntimeSession{inputNames: []string{"a", "b"}}
	valid := func(name string) NamedTensor {
		return NamedTensor{Name: name, Shape: []int64{1}, DType: TensorInt64, Int64: []int64{7}}
	}

	cases := []struct {
		name      string
		inputs    []NamedTensor
		wantErr   string
		wantBuilt int64
	}{
		{
			name:      "missing input after a valid one",
			inputs:    []NamedTensor{valid("a")},
			wantErr:   `missing input "b"`,
			wantBuilt: 1,
		},
		{
			// An unknown name is not an error by itself (RunNamed matches by
			// name and ignores the rest); the failure is the graph input the
			// caller's set no longer covers, and it must release "a" too.
			name:      "unknown input name in place of a declared one",
			inputs:    []NamedTensor{valid("a"), valid("bogus")},
			wantErr:   `missing input "b"`,
			wantBuilt: 1,
		},
		{
			// The duplicate scan runs before any value is allocated, so this
			// path has nothing to release — asserted rather than assumed.
			name:      "duplicate input name",
			inputs:    []NamedTensor{valid("a"), valid("a")},
			wantErr:   `duplicate input "a"`,
			wantBuilt: 0,
		},
		{
			name: "invalid input spec after a valid one",
			inputs: []NamedTensor{
				valid("a"),
				{Name: "b", Shape: []int64{1, 2}, DType: TensorInt64, Int64: []int64{1}},
			},
			wantErr:   `input "b": expected 2 int64 elements, got 1`,
			wantBuilt: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			createdBefore := namedInputValuesCreated.Load()
			destroyed.Store(0)

			_, err := sess.RunNamed(tc.inputs)

			if err == nil {
				t.Fatalf("RunNamed: got no error, want one containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("RunNamed error = %q, want it to contain %q", err, tc.wantErr)
			}
			created := namedInputValuesCreated.Load() - createdBefore
			if created != tc.wantBuilt {
				t.Fatalf("created %d input values before the failure, want %d", created, tc.wantBuilt)
			}
			if released := destroyed.Load(); released != created {
				t.Errorf("input assembly created %d values and released %d: %d leaked", created, released, created-released)
			}
		})
	}
}

// TestRunNamedBoolGraph feeds the vendored tiny Laya graph's five inputs —
// including the ONNX bool marker_mask — through the named session, proving a
// bool tensor round-trips a real graph input (the enabling slice's core).
func TestRunNamedBoolGraph(t *testing.T) {
	if err := InitEnvironment(""); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = DestroyEnvironment() }()

	data, err := os.ReadFile("../../testdata/laya/model.onnx")
	if err != nil {
		t.Fatalf("vendored laya model missing: %v", err)
	}
	inputNames, err := GetInputNames("../../testdata/laya/model.onnx")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, n := range inputNames {
		have[n] = true
	}
	for _, want := range []string{"input_ids", "attention_mask", "marker_pos", "marker_mask", "qtype"} {
		if !have[want] {
			t.Fatalf("graph inputs %v missing %q", inputNames, want)
		}
	}

	sess, err := NewNamedRuntimeSessionFromBytes(data, "", inputNames, []string{"logits", "act_logits"}, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	// Two rows, seq 8, two markers: a valid minimum batch for the graph.
	inputs := []NamedTensor{
		{Name: "input_ids", Shape: []int64{2, 8}, DType: TensorInt64,
			Int64: []int64{2, 16, 15, 79, 33, 3, 0, 0, 2, 18, 15, 79, 13, 3, 0, 0}},
		{Name: "attention_mask", Shape: []int64{2, 8}, DType: TensorInt64,
			Int64: []int64{1, 1, 1, 1, 1, 1, 0, 0, 1, 1, 1, 1, 1, 1, 0, 0}},
		{Name: "marker_pos", Shape: []int64{2, 2}, DType: TensorInt64,
			Int64: []int64{6, 0, 6, 0}},
		{Name: "marker_mask", Shape: []int64{2, 2}, DType: TensorBool,
			Bool: []bool{true, false, true, true}},
		{Name: "qtype", Shape: []int64{2}, DType: TensorInt64,
			Int64: []int64{0, 2}},
	}
	out, err := sess.RunNamed(inputs)
	if err != nil {
		t.Fatalf("bool-input run failed: %v", err)
	}
	logits, ok := out["logits"]
	if !ok {
		t.Fatal("no logits output")
	}
	if len(logits.Shape) != 2 || logits.Shape[0] != 2 || logits.Shape[1] != 2 {
		t.Fatalf("logits shape = %v, want [2 2]", logits.Shape)
	}
	act, ok := out["act_logits"]
	if !ok {
		t.Fatal("no act_logits output")
	}
	if len(act.Shape) != 2 || act.Shape[0] != 2 || act.Shape[1] != 2 {
		t.Fatalf("act_logits shape = %v, want [2 2]", act.Shape)
	}
	for i, v := range logits.Float {
		if v == 0 || v != v || math.IsInf(float64(v), 0) { // finite, nonzero per-row output
			t.Fatalf("logits[%d] = %v, want a finite nonzero value", i, v)
		}
	}
}
