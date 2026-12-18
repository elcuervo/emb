package script

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

func covPackF32(vals ...float32) []byte {
	buf := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func covEvalErr(t *testing.T, src string, hosts Hosts, opts EvalOptions, want string) {
	t.Helper()
	_, err := EvalWithHosts(src, nil, nil, hosts, opts)
	if err == nil {
		t.Fatalf("%s: expected error", src)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: error %q, want substring %q", src, err, want)
	}
}

// covHostErr invokes a host function under PCall so RaiseError becomes an error.
func covHostErr(t *testing.T, fn lua.LGFunction, args ...lua.LValue) error {
	t.Helper()
	ls := lua.NewState()
	defer ls.Close()
	ls.Push(ls.NewFunction(fn))
	for _, a := range args {
		ls.Push(a)
	}
	err := ls.PCall(len(args), lua.MultRet, nil)
	if err == nil {
		t.Fatal("expected host function to raise")
	}
	return err
}

func covRunHosts(t *testing.T, out map[string]onnx.NamedTensor) Hosts {
	t.Helper()
	return Hosts{Run: func([]onnx.NamedTensor) (map[string]onnx.NamedTensor, error) {
		return out, nil
	}}
}

// --- embed.go -----------------------------------------------------------

func TestCoverEmbedHost(t *testing.T) {
	vec := covPackF32(1.5, 2.5)
	hosts := Hosts{Embed: func(texts []string) ([][]byte, error) {
		out := make([][]byte, len(texts))
		for i := range texts {
			out[i] = vec
		}
		return out, nil
	}}

	v, err := EvalWithHosts(`local e = emb.embed("hi"); return tostring(#e)..":"..e[1]..":"..e[2]`, nil, nil, hosts, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "2:1.5:2.5" {
		t.Fatalf("single embed = %q", v.String())
	}

	v, err = EvalWithHosts(`local e = emb.embed({"a", "b"}); return tostring(#e)..":"..tostring(#e[1])`, nil, nil, hosts, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "2:2" {
		t.Fatalf("array embed = %q", v.String())
	}

	v, err = EvalWithHosts(`local e = emb.embed("hi", {bytes = true}); return type(e)..":"..tostring(#e)`, nil, nil, hosts, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "string:8" {
		t.Fatalf("packed embed = %q", v.String())
	}

	// A model without an embedding path does not expose emb.embed at all.
	v, err = EvalWithHosts(`return type(emb.embed)`, nil, nil, Hosts{}, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "nil" {
		t.Fatalf("emb.embed without a host = %q, want nil", v.String())
	}
}

func TestCoverEmbedHostErrors(t *testing.T) {
	ok := Hosts{Embed: func(texts []string) ([][]byte, error) {
		out := make([][]byte, len(texts))
		for i := range texts {
			out[i] = covPackF32(1, 2)
		}
		return out, nil
	}}
	for _, tc := range []struct {
		src  string
		want string
	}{
		{`return emb.embed({})`, "empty text array"},
		{`return emb.embed({1})`, "item 1 is not a string"},
		{`return emb.embed(5)`, "expected a string or an array of strings"},
	} {
		covEvalErr(t, tc.src, ok, EvalOptions{}, tc.want)
	}

	// The host's own embed failure, and a result count that does not match.
	covEvalErr(t, `return emb.embed("x")`, Hosts{Embed: func([]string) ([][]byte, error) {
		return nil, errors.New("boom")
	}}, EvalOptions{}, "emb.embed: boom")
	covEvalErr(t, `return emb.embed("x")`, Hosts{Embed: func([]string) ([][]byte, error) {
		return [][]byte{covPackF32(1), covPackF32(2)}, nil
	}}, EvalOptions{}, "got 2 embeddings for 1 texts")

	// The materialized vector is charged against the request budget.
	covEvalErr(t, `return emb.embed("x")`, ok, EvalOptions{MaxTensorElements: 1}, "request exceeds")

	// The unavailable branch is only reachable by calling the host directly:
	// registerHosts omits emb.embed entirely when Embed is nil.
	err := covHostErr(t, func(ls *lua.LState) int { return embedHost(ls, Hosts{}) })
	if !strings.Contains(err.Error(), "emb.embed is unavailable") {
		t.Fatalf("direct embedHost error = %v", err)
	}
}

func TestCoverLooksLikeImageURL(t *testing.T) {
	for _, s := range []string{"http://x", "HTTPS://x", "data:image/png;base64,AA", "Data:x"} {
		if !looksLikeImageURL([]byte(s)) {
			t.Fatalf("%q should look like a URL", s)
		}
	}
	for _, s := range []string{"", "ht", "ftp://x", "PNG"} {
		if looksLikeImageURL([]byte(s)) {
			t.Fatalf("%q should not look like a URL", s)
		}
	}
}

func TestCoverImageEmbedBranches(t *testing.T) {
	hosts := Hosts{Image: scriptImageHost(t)}

	v, err := EvalWithHosts(`local e = emb.image.embed("img", {bytes = true}); return type(e.embedding)..":"..tostring(#e.embedding)`, nil, nil, hosts, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "string:8" {
		t.Fatalf("packed image embed = %q", v.String())
	}

	// A narrowed request over an image array yields one value per image.
	v, err = EvalWithHosts(`local e = emb.image.embed({"img", "img2"}, {output = "embedding"}); return tostring(#e)..":"..tostring(#e[1])`, nil, nil, hosts, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "2:2" {
		t.Fatalf("narrowed array = %q", v.String())
	}

	// The narrowed name is validated against the returned product map.
	missing := Hosts{Image: &ImageHost{Embed: func(_ [][]byte, _ []string) ([]map[string][]byte, error) {
		return []map[string][]byte{{"embedding": covPackF32(1, 2)}}, nil
	}}}
	covEvalErr(t, `return emb.image.embed("img", {output = "patches"})`, missing, EvalOptions{}, `output "patches" missing`)

	// Product count must match image count.
	short := Hosts{Image: &ImageHost{Embed: func(_ [][]byte, _ []string) ([]map[string][]byte, error) {
		return nil, nil
	}}}
	covEvalErr(t, `return emb.image.embed("img")`, short, EvalOptions{}, "got 0 results for 1 images")

	// The materialized products are charged against the request budget.
	covEvalErr(t, `return emb.image.embed("img")`, hosts, EvalOptions{MaxTensorElements: 1}, "request exceeds")
}

func TestCoverImageEmbedErrors(t *testing.T) {
	hosts := Hosts{Image: scriptImageHost(t)}
	for _, tc := range []struct{ src, want string }{
		{`return emb.image.embed({})`, "empty image array"},
		{`return emb.image.embed({1})`, "item 1 is not an image byte string"},
		{`return emb.image.embed(5)`, "expected image bytes or an array of image bytes"},
		{`return emb.image.embed("https://example.com/x.png")`, "looks like a URL"},
	} {
		covEvalErr(t, tc.src, hosts, EvalOptions{}, tc.want)
	}

	err := covHostErr(t, func(ls *lua.LState) int { return imageEmbedHost(ls, &ImageHost{}) })
	if !strings.Contains(err.Error(), "emb.image.embed is unavailable") {
		t.Fatalf("direct imageEmbedHost error = %v", err)
	}
}

// --- host.go ------------------------------------------------------------

func TestCoverRequestBudgetFallback(t *testing.T) {
	ls := lua.NewState()
	defer ls.Close()
	if b := requestBudget(ls); b.remaining != DefaultMaxRequestElements {
		t.Fatalf("fallback budget = %d, want %d", b.remaining, DefaultMaxRequestElements)
	}
}

func TestCoverLuaFromAnyTypes(t *testing.T) {
	ls := lua.NewState()
	defer ls.Close()

	if v, ok := luaFromAny(ls, nil).(*lua.LTable); !ok || v.Len() != 0 {
		t.Fatal("nil config should be an empty table")
	}
	if got := luaFromAny(ls, true); got != lua.LTrue {
		t.Fatalf("bool = %v", got)
	}
	if got := luaFromAny(ls, "s"); got != lua.LString("s") {
		t.Fatalf("string = %v", got)
	}
	for _, n := range []any{float64(1.5), float32(2.5), int(3), int64(4), uint64(5)} {
		if _, ok := luaFromAny(ls, n).(lua.LNumber); !ok {
			t.Fatalf("%T did not become a Lua number", n)
		}
	}
	m, ok := luaFromAny(ls, map[string]any{"k": []any{true, nil}}).(*lua.LTable)
	if !ok {
		t.Fatal("map did not become a table")
	}
	list, ok := m.RawGetString("k").(*lua.LTable)
	if !ok || list.Len() != 2 {
		t.Fatalf("nested list = %v", m.RawGetString("k"))
	}
	if got := luaFromAny(ls, struct{ A int }{7}); got != lua.LString("{7}") {
		t.Fatalf("unexpected shape = %q", got)
	}
}

func TestCoverRunBindingErrors(t *testing.T) {
	out := map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{1}, DType: onnx.TensorInt64, Int64: []int64{1}},
	}
	run := covRunHosts(t, out)

	// No session: emb.run is unavailable.
	covEvalErr(t, `return emb.run({})`, Hosts{}, EvalOptions{}, "emb.run is unavailable")

	for _, tc := range []struct {
		src  string
		want string
	}{
		{`return emb.run({x = {shape = {"a"}, data = {1}}})`, "shape: element 1 is not a number"},
		{`return emb.run({x = {shape = {1}, dtype = "f32", bytes = 5}})`, "bytes must be a string"},
		{`return emb.run({x = {shape = {4294967296, 4294967296}, dtype = "f32", bytes = "x"}})`, "shape element count overflows"},
		{`return emb.run({x = {shape = {1}, data = {"a"}}})`, "data: element 1 is not a number"},
		{`return emb.run({x = {shape = {1}, data = {1}}}, 5)`, "options must be a table"},
		{`return emb.run({x = {shape = {1}, data = {1}}}, {outputs = 5})`, "outputs must be an array of output names"},
		{`return emb.run({x = {shape = {1}, data = {1}}}, {outputs = {}})`, "outputs must name at least one output"},
		{`return emb.run({x = {shape = {1}, data = {1}}}, {outputs = {1}})`, "outputs item 1 is not a string"},
	} {
		covEvalErr(t, tc.src, run, EvalOptions{}, tc.want)
	}

	// Unknown requested output.
	covEvalErr(t, `return emb.run({x = {shape = {1}, data = {1}}}, {outputs = {"nope"}})`, run, EvalOptions{}, "unknown output")

	// Output shape overflow and per-tensor byte cap.
	overflow := covRunHosts(t, map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{4294967296, 4294967296}, DType: onnx.TensorFloat32},
	})
	covEvalErr(t, `return emb.run({x = {shape = {1}, data = {1}}})`, overflow, EvalOptions{}, "shape element count overflows")

	huge := covRunHosts(t, map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{67108865}, DType: onnx.TensorFloat32},
	})
	covEvalErr(t, `return emb.run({x = {shape = {1}, data = {1}}})`, huge, EvalOptions{}, "output cap")

	// The output is charged after the input consumed the request budget.
	covEvalErr(t, `return emb.run({x = {shape = {1}, data = {1}}})`, run, EvalOptions{MaxTensorElements: 1}, "request exceeds")

	// Packed bytes inputs are charged too.
	covEvalErr(t, `return emb.run({x = {shape = {2}, dtype = "f32", bytes = string.rep("x", 8)}})`, run, EvalOptions{MaxTensorElements: 1}, "bytes: request exceeds")
}

func TestCoverShapeElementCount(t *testing.T) {
	for _, tc := range []struct {
		shape []int64
		want  int64
	}{
		{[]int64{2, 3}, 6},
		{[]int64{0}, 0},
		{[]int64{2, 0, 3}, 0},
	} {
		got, err := shapeElementCount(tc.shape)
		if err != nil || got != tc.want {
			t.Fatalf("shapeElementCount(%v) = %d, %v; want %d", tc.shape, got, err, tc.want)
		}
	}
	if _, err := shapeElementCount([]int64{1 << 32, 1 << 32}); err == nil {
		t.Fatal("expected overflow error")
	}
}

func TestCoverHostBindingErrors(t *testing.T) {
	boom := errors.New("boom")
	okTok := func(words []string, maxLen int) ([]int64, []int64, error) {
		return []int64{1}, []int64{0}, nil
	}

	for _, tc := range []struct {
		name  string
		src   string
		hosts Hosts
		want  string
	}{
		{"encode unavailable", `return emb.tokenize.encode("x")`, Hosts{}, "encode is unavailable"},
		{"encode error", `return emb.tokenize.encode("x")`, Hosts{EncodePlain: func(string, int) ([]int64, []int64, [][2]int, error) {
			return nil, nil, nil, boom
		}}, "emb.tokenize.encode: boom"},
		{"encode_pair unavailable", `return emb.tokenize.encode_pair("a", "b")`, Hosts{}, "encode_pair is unavailable"},
		{"encode_pair error", `return emb.tokenize.encode_pair("a", "b")`, Hosts{EncodePair: func(string, string, int) ([]int64, []int64, [][2]int, int, error) {
			return nil, nil, nil, 0, boom
		}}, "emb.tokenize.encode_pair: boom"},
		{"encode_plain unavailable", `return emb.tokenize.encode_plain("x")`, Hosts{}, "encode_plain is unavailable"},
		{"encode_plain error", `return emb.tokenize.encode_plain("x")`, Hosts{EncodePlainIDs: func(string, int) ([]int64, error) {
			return nil, boom
		}}, "emb.tokenize.encode_plain: boom"},
		{"special_ids unavailable", `return emb.tokenize.special_ids()`, Hosts{}, "special_ids is unavailable"},
		{"special_ids error", `return emb.tokenize.special_ids()`, Hosts{SpecialTokenIDs: func() (tokenizer.SpecialTokenIDs, error) {
			return tokenizer.SpecialTokenIDs{}, boom
		}}, "emb.tokenize.special_ids: boom"},
		{"pretokenized unavailable", `return emb.tokenize.pretokenized({"a"})`, Hosts{}, "pretokenized is unavailable"},
		{"pretokenized not array", `return emb.tokenize.pretokenized("x")`, Hosts{EncodePretokenized: okTok}, "words must be an array of strings"},
		{"pretokenized non-string", `return emb.tokenize.pretokenized({1})`, Hosts{EncodePretokenized: okTok}, "words must be an array of strings"},
		{"pretokenized error", `return emb.tokenize.pretokenized({"a"})`, Hosts{EncodePretokenized: func([]string, int) ([]int64, []int64, error) {
			return nil, nil, boom
		}}, "emb.tokenize.pretokenized: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			covEvalErr(t, tc.src, tc.hosts, EvalOptions{}, tc.want)
		})
	}
}

func TestCoverImageHostErrors(t *testing.T) {
	boom := errors.New("boom")
	plan := testImagePlan(2)
	okPlan := func() (imageproc.Plan, error) { return plan, nil }
	badPlan := func() (imageproc.Plan, error) { return imageproc.Plan{}, errors.New("planboom") }

	for _, tc := range []struct {
		name  string
		src   string
		hosts Hosts
		want  string
	}{
		{"preprocess unavailable", `return emb.image.preprocess("x")`, Hosts{Image: &ImageHost{Plan: okPlan}}, "preprocess is unavailable"},
		{"preprocess plan error", `return emb.image.preprocess("x")`, Hosts{Image: &ImageHost{Plan: badPlan, Preprocess: func(context.Context, []byte) ([]float32, error) { return nil, nil }}}, "emb.image.preprocess: planboom"},
		{"preprocess error", `return emb.image.preprocess("x")`, Hosts{Image: &ImageHost{Plan: okPlan, Preprocess: func(context.Context, []byte) ([]float32, error) { return nil, boom }}}, "emb.image.preprocess: boom"},
		{"info plan error", `return emb.image.info()`, Hosts{Image: &ImageHost{Plan: badPlan}}, "emb.image.info: planboom"},
		{"info outputs error", `return emb.image.info()`, Hosts{Image: &ImageHost{Plan: okPlan, Outputs: func() ([]ImageOutputInfo, error) { return nil, boom }}}, "emb.image.info: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			covEvalErr(t, tc.src, tc.hosts, EvalOptions{}, tc.want)
		})
	}

	// The preprocessed tensor is charged against the request budget.
	big := Hosts{Image: &ImageHost{Plan: okPlan, Preprocess: func(context.Context, []byte) ([]float32, error) {
		return []float32{1, 2}, nil
	}}}
	covEvalErr(t, `return emb.image.preprocess("x")`, big, EvalOptions{MaxTensorElements: 1}, "request exceeds")
}

func TestCoverJSONHostErrors(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`return json.encode(0/0)`, "json.encode: json: unsupported value: NaN"},
		{`return json.decode("nope")`, "json.decode:"},
		{`local t = {} for i = 1, 200 do t = {t} end return json.encode({a = t})`, "200 levels"},
	} {
		covEvalErr(t, tc.src, Hosts{}, EvalOptions{}, tc.want)
	}

	v, err := EvalWithHosts(`return json.encode(function() end)`, nil, nil, Hosts{}, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.String() != "null" {
		t.Fatalf("json.encode(function) = %q, want null", v.String())
	}

	for src, want := range map[string]string{
		`return json.encode(nil)`:  "null",
		`return json.encode(true)`: "true",
	} {
		v, err := EvalWithHosts(src, nil, nil, Hosts{}, EvalOptions{})
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if v.String() != want {
			t.Fatalf("%s = %q, want %q", src, v.String(), want)
		}
	}

	// A nested error inside a hash propagates out of the ForEach walk.
	covEvalErr(t, `local t = {} for i = 1, 200 do t = {t} end return json.encode({a = t, b = t})`, Hosts{}, EvalOptions{}, "200 levels")

	for _, src := range []string{
		`return json.decode_ordered("")`,
		`return json.decode_ordered("{\"a\":")`,
		`return json.decode_ordered("{\"a\":1")`,
		`return json.decode_ordered("{\"a\":}")`,
		`return json.decode_ordered("{,}")`,
		`return json.decode_ordered("[,]")`,
		`return json.decode_ordered("[1")`,
		`return json.decode_ordered("}")`,
		`return json.decode_ordered("[}")`,
		`return json.decode_ordered("1e999")`,
	} {
		covEvalErr(t, src, Hosts{}, EvalOptions{}, "json.decode_ordered:")
	}

	for src, want := range map[string]string{
		`return json.decode_ordered("\"x\"")`:          "x",
		`return tostring(json.decode_ordered("true"))`: "true",
	} {
		v, err := EvalWithHosts(src, nil, nil, Hosts{}, EvalOptions{})
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if v.String() != want {
			t.Fatalf("%s = %q, want %q", src, v.String(), want)
		}
	}

	// The default token arm is only reachable with a synthetic token: every
	// type encoding/json produces is handled explicitly.
	ls := lua.NewState()
	defer ls.Close()
	if _, err := orderedTokenToLua(ls, nil, struct{}{}); err == nil || !strings.Contains(err.Error(), "unexpected token") {
		t.Fatalf("synthetic token error = %v", err)
	}
	if _, err := orderedTokenToLua(ls, nil, json.Delim(']')); err == nil || !strings.Contains(err.Error(), "unexpected delimiter") {
		t.Fatalf("unexpected delimiter error = %v", err)
	}

	// jsonNullSentinel degrades to nil when the json table is absent.
	if got := jsonNullSentinel(ls); got != lua.LNil {
		t.Fatalf("jsonNullSentinel without json = %v", got)
	}

	// anyToLuaValue: nil, bool, and an unsupported Go type.
	if got := anyToLuaValue(ls, nil); got != lua.LNil {
		t.Fatalf("nil = %v", got)
	}
	if got := anyToLuaValue(ls, true); got != lua.LTrue {
		t.Fatalf("true = %v", got)
	}
	if got := anyToLuaValue(ls, 3); got != lua.LNil {
		t.Fatalf("unsupported type = %v", got)
	}
}

// --- batch.go -----------------------------------------------------------

func TestCoverMergeBatchFloat(t *testing.T) {
	items := [][]onnx.NamedTensor{
		{{Name: "x", Shape: []int64{1, 2}, DType: onnx.TensorFloat32, Float: []float32{1, 2}}},
		{{Name: "x", Shape: []int64{1, 2}, DType: onnx.TensorFloat32, Float: []float32{3, 4}}},
	}
	merged, err := mergeBatch(items, []string{"x"}, newTensorBudget(100))
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || len(merged[0].Float) != 4 {
		t.Fatalf("merged = %+v", merged)
	}
	want := []float32{1, 2, 3, 4}
	for i, v := range want {
		if merged[0].Float[i] != v {
			t.Fatalf("merged.Float = %v, want %v", merged[0].Float, want)
		}
	}
}

func TestCoverMergeBatchFloatPadding(t *testing.T) {
	// Different inner widths force the per-row scatter path for float data.
	items := [][]onnx.NamedTensor{
		{{Name: "x", Shape: []int64{1, 2}, DType: onnx.TensorFloat32, Float: []float32{1, 2}}},
		{{Name: "x", Shape: []int64{1, 1}, DType: onnx.TensorFloat32, Float: []float32{9}}},
	}
	merged, err := mergeBatch(items, []string{"x"}, newTensorBudget(100))
	if err != nil {
		t.Fatal(err)
	}
	want := []float32{1, 2, 9, 0}
	if merged[0].Shape[0] != 2 || merged[0].Shape[1] != 2 {
		t.Fatalf("merged shape = %v", merged[0].Shape)
	}
	for i, v := range want {
		if merged[0].Float[i] != v {
			t.Fatalf("merged.Float = %v, want %v", merged[0].Float, want)
		}
	}
}

func TestCoverScatterRowRankOne(t *testing.T) {
	in := func(dt onnx.TensorType) onnx.NamedTensor {
		t := onnx.NamedTensor{Shape: []int64{1}, DType: dt}
		switch dt {
		case onnx.TensorInt64:
			t.Int64 = []int64{7}
		case onnx.TensorBool:
			t.Bool = []bool{true}
		default:
			t.Float = []float32{7}
		}
		return t
	}

	outI := onnx.NamedTensor{DType: onnx.TensorInt64, Int64: make([]int64, 2)}
	scatterRow(outI, 1, in(onnx.TensorInt64), nil)
	if outI.Int64[1] != 7 {
		t.Fatalf("int64 scatter = %v", outI.Int64)
	}
	outB := onnx.NamedTensor{DType: onnx.TensorBool, Bool: make([]bool, 2)}
	scatterRow(outB, 1, in(onnx.TensorBool), nil)
	if !outB.Bool[1] {
		t.Fatalf("bool scatter = %v", outB.Bool)
	}
	outF := onnx.NamedTensor{DType: onnx.TensorFloat32, Float: make([]float32, 2)}
	scatterRow(outF, 1, in(onnx.TensorFloat32), nil)
	if outF.Float[1] != 7 {
		t.Fatalf("float scatter = %v", outF.Float)
	}
}

func TestCoverPackTensorBool(t *testing.T) {
	got := packTensor(onnx.NamedTensor{DType: onnx.TensorBool, Bool: []bool{true, false, true}})
	want := []byte{1, 0, 1}
	if string(got) != string(want) {
		t.Fatalf("packTensor bool = %v, want %v", got, want)
	}
}

func TestCoverMathShape3Length(t *testing.T) {
	if _, _, _, err := mathShape3("f", []int64{1, 2}, 2); err == nil || !strings.Contains(err.Error(), "{batch, seq, dim}") {
		t.Fatalf("mathShape3 length error = %v", err)
	}
}

func TestCoverMergeBatchEmptyShape(t *testing.T) {
	items := [][]onnx.NamedTensor{{{Name: "x", Shape: []int64{}}}}
	if _, err := mergeBatch(items, []string{"x"}, newTensorBudget(10)); err == nil || !strings.Contains(err.Error(), "empty shape") {
		t.Fatalf("empty shape error = %v", err)
	}
}

func TestCoverRunBatchErrors(t *testing.T) {
	item := `{x = {shape = {1}, data = {1}}}`
	ok := covRunHosts(t, map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{1}, DType: onnx.TensorInt64, Int64: []int64{1}},
	})

	for _, tc := range []struct {
		name  string
		src   string
		hosts Hosts
		opts  EvalOptions
		want  string
	}{
		{"unavailable", `return emb.run_batch({` + item + `})`, Hosts{}, EvalOptions{}, "emb.run_batch is unavailable"},
		{"not table", `return emb.run_batch("x")`, ok, EvalOptions{}, "expected an array of input specs"},
		{"empty", `return emb.run_batch({})`, ok, EvalOptions{}, "empty item array"},
		{"options", `return emb.run_batch({` + item + `}, 5)`, ok, EvalOptions{}, "options must be a table"},
		{"item not table", `return emb.run_batch({5})`, ok, EvalOptions{}, "item 1 must be a table"},
		{"input not table", `return emb.run_batch({{x = 5}})`, ok, EvalOptions{}, `input "x" must be a table`},
		{"input tensor error", `return emb.run_batch({{x = {shape = {"a"}, data = {1}}}})`, ok, EvalOptions{}, "shape: element 1 is not a number"},
		{"run error", `return emb.run_batch({` + item + `})`, Hosts{Run: func([]onnx.NamedTensor) (map[string]onnx.NamedTensor, error) {
			return nil, errors.New("boom")
		}}, EvalOptions{}, "emb.run_batch: boom"},
		{"select error", `return emb.run_batch({` + item + `}, {outputs = {"nope"}})`, ok, EvalOptions{}, "unknown output"},
		{"charge error", `return emb.run_batch({` + item + `})`, ok, EvalOptions{MaxTensorElements: 2}, "request exceeds"},
		{"split run error", `return emb.run_batch({` + item + `})`, Hosts{
			Run:        func([]onnx.NamedTensor) (map[string]onnx.NamedTensor, error) { return nil, errors.New("boom") },
			SplitBatch: func() bool { return true },
		}, EvalOptions{}, "emb.run_batch: boom"},
		{"split select error", `return emb.run_batch({` + item + `}, {outputs = {"nope"}})`, Hosts{
			Run:        ok.Run,
			SplitBatch: func() bool { return true },
		}, EvalOptions{}, "unknown output"},
		{"split charge error", `return emb.run_batch({` + item + `})`, Hosts{
			Run:        ok.Run,
			SplitBatch: func() bool { return true },
		}, EvalOptions{MaxTensorElements: 1}, "request exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			covEvalErr(t, tc.src, tc.hosts, tc.opts, tc.want)
		})
	}
}

func TestCoverSliceBatchOutputErrors(t *testing.T) {
	// Empty output shape has no batch dimension.
	empty := covRunHosts(t, map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{}, DType: onnx.TensorFloat32},
	})
	covEvalErr(t, `return emb.run_batch({{x = {shape = {1}, data = {1}}}})`, empty, EvalOptions{}, "empty shape (no batch dimension)")

	// Shape claims two items but the data is short.
	short := covRunHosts(t, map[string]onnx.NamedTensor{
		"o": {Name: "o", Shape: []int64{2, 2}, DType: onnx.TensorFloat32, Float: []float32{1, 2}},
	})
	covEvalErr(t, `return emb.run_batch({{x = {shape = {1, 1}, data = {1}}}, {x = {shape = {1, 1}, data = {2}}}})`, short, EvalOptions{}, "want at least")

	// The output sliced has an overflowing inner shape; chargeOutputs accepts
	// it only when it is not selected, so call the slicer directly.
	overflow := onnx.NamedTensor{Name: "o", Shape: []int64{1, 4294967296, 4294967296}, DType: onnx.TensorFloat32}
	err := covHostErr(t, func(ls *lua.LState) int {
		sliceBatchOutput(ls, overflow, 0, 1, false)
		return 0
	})
	if !strings.Contains(err.Error(), "shape element count overflows") {
		t.Fatalf("slicer overflow error = %v", err)
	}
}

// --- compiler.go / engine.go -------------------------------------------

func TestCoverCompileErrors(t *testing.T) {
	if err := Compile("("); err == nil || !strings.Contains(err.Error(), "compiling script") {
		t.Fatalf("Compile invalid = %v", err)
	}

	// Parse succeeds but the compiler rejects an over-large local table.
	src := "local a\n" + strings.Repeat("local x\n", 300)
	if _, err := Eval(src, nil, nil, EvalOptions{}); err == nil || !strings.Contains(err.Error(), "compiling script") {
		t.Fatalf("Eval too many locals = %v", err)
	}
	c := NewCompiler()
	if err := c.Precompile("m", src); err == nil {
		t.Fatal("Precompile should reject a script the compiler rejects")
	}
}

// --- config.go ----------------------------------------------------------

func TestCoverConfigDigestMarshalError(t *testing.T) {
	if got := ConfigDigest(map[string]any{"x": make(chan int)}); got != "" {
		t.Fatalf("unmarshalable config digest = %q, want empty", got)
	}
}

// --- convert.go ---------------------------------------------------------

func TestCoverConvertTrueAndNonContiguous(t *testing.T) {
	buf := &respBuffer{}
	if err := Convert(buf, lua.LTrue); err != nil {
		t.Fatal(err)
	}
	if got := buf.b.String(); got != ":1\r\n" {
		t.Fatalf("Convert(true) = %q", got)
	}

	// A nested error reply inside a hash propagates through the value conversion.
	v, err := Eval(`return {a = {err = "bad\rframe"}}`, nil, nil, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := Convert(&respBuffer{}, v); err == nil || !strings.Contains(err.Error(), "CR or LF") {
		t.Fatalf("nested error reply = %v", err)
	}
}

// --- math.go / math_ops.go / vector.go ---------------------------------

func TestCoverMathErrors(t *testing.T) {
	for _, src := range []string{
		`return emb.math.sigmoid(true)`,
		`return emb.math.argmax(true)`,
		`return emb.math.float32_bytes({"a"})`,
	} {
		evalErr(t, src)
	}
}

func TestCoverMathOpsErrors(t *testing.T) {
	for _, src := range []string{
		`return emb.math.norm(true)`,
		`return emb.math.mean_pool({1}, true, {1})`,
		`return emb.math.mean_pool({1}, {1, 1, -1}, {1})`,
		`return emb.math.mean_pool({1}, {1, 1}, {1})`,
		`return emb.math.mean_pool({1}, {1099511627776, 1073741824, 1}, {1})`,
		`return emb.math.mean_pool(true, {1, 1, 1}, {1})`,
		`return emb.math.mean_pool({1, 2, 3}, {1, 1, 3}, true)`,
		`return emb.math.mean_pool({1, 2}, {1, 2, 1}, {1})`,
		`return emb.math.cls(true, {1, 1, 1})`,
		`return emb.math.cls({1}, true)`,
		`return emb.math.cls({1}, {1, 0, 1})`,
		`return emb.math.topk(true, 1)`,
		`return emb.math.topk({1, 2}, 0)`,
		`return emb.math.gather(true, {1})`,
		`return emb.math.gather({1}, true)`,
		`return emb.math.gather({1, 2}, {5})`,
		`return emb.math.slice(true, {1}, 1, 1)`,
		`return emb.math.slice({1}, true, 1, 1)`,
		`return emb.math.slice({1, 2, 3, 4}, {4294967296, 4294967296}, 1, 1)`,
		`return emb.math.slice({1, 2}, {3}, 1, 1)`,
		`return emb.math.scale(true, 2)`,
		`return emb.math.add(true, {1})`,
		`return emb.math.add({1}, true)`,
		`return emb.math.add({1}, {1, 2})`,
	} {
		evalErr(t, src)
	}

	// A zero vector mean still normalizes to zeros (no NaN).
	if got := evalNum(t, `return emb.math.mean_pool({0, 0}, {1, 1, 2}, {1})[1][1]`); got != 0 {
		t.Fatalf("zero-vector mean_pool[1][1] = %v", got)
	}
}

func TestCoverVectorErrors(t *testing.T) {
	for _, src := range []string{
		`return emb.similarity({1}, {1}, 5)`,
		`return emb.similarity({1}, "x")`,
		`return emb.distance("x", {1})`,
	} {
		evalErr(t, src)
	}
}
