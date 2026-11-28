package registry

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
)

// Tiny ONNX protobuf writer: the simplest graph that is still a vision model,
// so the real graph paths (autodetection, named session, Embed) run without a
// downloaded export. Hand-built like internal/onnx's external-data fixture.
func pbVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbTag(dst []byte, field, wire int) []byte { return pbVarint(dst, uint64(field<<3|wire)) }

func pbVarintField(dst []byte, field int, v uint64) []byte {
	return pbVarint(pbTag(dst, field, 0), v)
}

func pbBytesField(dst []byte, field int, b []byte) []byte {
	return append(pbVarint(pbTag(dst, field, 2), uint64(len(b))), b...)
}

func pbStringField(dst []byte, field int, s string) []byte {
	return pbBytesField(dst, field, []byte(s))
}

// tinyDim encodes one DimensionProto: symbolic when name is set, fixed otherwise.
func tinyDim(value int64, name string) []byte {
	if name != "" {
		return pbStringField(nil, 2, name)
	}
	return pbVarintField(nil, 1, uint64(value))
}

// tinyValueInfo encodes ValueInfoProto{name, tensor(float, dims)}.
func tinyValueInfo(name string, dims ...[]byte) []byte {
	var shape []byte
	for _, d := range dims {
		shape = append(shape, pbBytesField(nil, 1, d)...)
	}
	tensor := pbVarintField(nil, 1, 1) // Tensor.elem_type = FLOAT
	tensor = append(tensor, pbBytesField(nil, 2, shape)...)
	typ := pbBytesField(nil, 1, tensor)
	out := pbStringField(nil, 1, name)
	return append(out, pbBytesField(nil, 2, typ)...)
}

// tinyIntsAttribute encodes AttributeProto{name, type=INTS, ints}.
func tinyIntsAttribute(name string, values ...int64) []byte {
	var packed []byte
	for _, v := range values {
		packed = pbVarint(packed, uint64(v))
	}
	attr := pbStringField(nil, 1, name)
	attr = pbBytesField(attr, 8, packed)
	return pbVarintField(attr, 20, 7)
}

// tinyImageModelBytes returns pixel_values[N,3,8,8] -> ReduceMean(axes 2,3) ->
// pooler_output[N,3]: one node, no weights, a rank-2 pooled output.
func tinyImageModelBytes() []byte {
	node := pbStringField(nil, 1, "pixel_values")
	node = pbStringField(node, 2, "pooler_output")
	node = pbStringField(node, 3, "pool")
	node = pbStringField(node, 4, "ReduceMean")
	node = append(node, pbBytesField(nil, 5, tinyIntsAttribute("axes", 2, 3))...)
	keepdims := pbStringField(nil, 1, "keepdims")
	keepdims = pbVarintField(keepdims, 3, 0)
	keepdims = pbVarintField(keepdims, 20, 2)
	node = append(node, pbBytesField(nil, 5, keepdims)...)

	batch := tinyDim(0, "batch")
	var graph []byte
	graph = append(graph, pbBytesField(nil, 1, node)...)
	graph = pbStringField(graph, 2, "tiny-vision")
	graph = append(graph, pbBytesField(nil, 11, tinyValueInfo("pixel_values",
		batch, tinyDim(3, ""), tinyDim(8, ""), tinyDim(8, "")))...)
	graph = append(graph, pbBytesField(nil, 12, tinyValueInfo("pooler_output",
		batch, tinyDim(3, "")))...)

	model := pbVarintField(nil, 1, 8) // ir_version
	model = append(model, pbBytesField(nil, 7, graph)...)
	opset := pbVarintField(nil, 2, 17) // OperatorSetIdProto.version
	return append(model, pbBytesField(nil, 8, opset)...)
}

func writeTinyImageModel(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, tinyImageModelBytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestTinyImageModelEndToEnd runs the production image path over a real ONNX
// graph with no downloaded weights: graph autodetection resolves the input and
// size, the production pool opens a named session, and one batched run returns
// a normalized pooled row.
func TestTinyImageModelEndToEnd(t *testing.T) {
	requireORT(t)

	entry, err := LoadModel(config.ModelConfig{
		ONNX:      writeTinyImageModel(t),
		Workers:   1,
		Normalize: true,
		Image: &config.ImageConfig{Outputs: []config.ImageOutputConfig{
			{Name: "embedding", Tensor: "pooler_output"},
		}},
	}, "tiny-vision")
	if err != nil {
		t.Fatalf("loading the tiny export: %v", err)
	}
	t.Cleanup(func() { _ = entry.closeResources() })

	plan, err := entry.ImagePlan()
	if err != nil {
		t.Fatalf("ImagePlan: %v", err)
	}
	if plan.Input != "pixel_values" || plan.Size != 8 {
		t.Fatalf("autodetected plan = input %q size %d, want pixel_values/8", plan.Input, plan.Size)
	}

	outputs, err := entry.ImageOutputs()
	if err != nil {
		t.Fatalf("ImageOutputs: %v", err)
	}
	if len(outputs) != 1 || outputs[0].Select != "none" || outputs[0].Dim != 3 {
		t.Fatalf("outputs = %+v, want one rank-2 pooled output of dim 3", outputs)
	}

	res, err := entry.ImageResources()
	if err != nil {
		t.Fatalf("ImageResources: %v", err)
	}
	tensor, err := plan.Tensor(goldenImage(t))
	if err != nil {
		t.Fatalf("preprocessing: %v", err)
	}
	if len(tensor) != plan.ElementCount() {
		t.Fatalf("tensor has %d elements, want %d", len(tensor), plan.ElementCount())
	}

	input := []onnx.NamedTensor{{
		Name:  plan.Input,
		Shape: []int64{1, 3, int64(plan.Size), int64(plan.Size)},
		DType: onnx.TensorFloat32,
		Float: tensor,
	}}
	named, err := res.RunNamed(context.Background(), input)
	if err != nil {
		t.Fatalf("RunNamed: %v", err)
	}
	if got := named["pooler_output"].Shape; len(got) != 2 || got[1] != 3 {
		t.Fatalf("RunNamed output shape = %v, want [1 3]", got)
	}

	results, timing, err := res.Embed(context.Background(), [][]float32{tensor}, outputs)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if timing.Runs != 1 {
		t.Fatalf("runs = %d, want 1", timing.Runs)
	}
	blob := results[0]["embedding"]
	if len(blob) != 3*4 {
		t.Fatalf("embedding = %d bytes, want 12", len(blob))
	}
	var norm float64
	for _, v := range decodeFloat32LE(blob) {
		norm += float64(v) * float64(v)
	}
	if math.Abs(norm-1) > 1e-3 {
		t.Fatalf("embedding squared norm = %v, want 1 (Normalize)", norm)
	}
}
