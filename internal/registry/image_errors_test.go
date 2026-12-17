package registry

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
)

func TestLoadModelImageMetadataUnparseable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadModelImageMetadata(filepath.Join(dir, "model.onnx")); got != (modelImageMetadata{}) {
		t.Fatalf("metadata = %+v, want zero for unparseable config.json", got)
	}
}

func TestImageEmbedInputErrors(t *testing.T) {
	plan := imageproc.Plan{Input: "pixel_values", Size: 2}
	outs := []ImageOutput{{Name: "embedding", Tensor: "out", Select: "none", Rows: 1, Dim: 2}}
	elem := plan.ElementCount()

	res := &ImageResources{Plan: plan}
	if got, _, err := res.Embed(context.Background(), nil, outs); got != nil || err != nil {
		t.Fatalf("empty batch = (%v, %v), want (nil, nil)", got, err)
	}
	if _, _, err := res.Embed(context.Background(), [][]float32{make([]float32, elem)}, nil); err == nil || !strings.Contains(err.Error(), "selected no outputs") {
		t.Fatalf("no outputs error = %v", err)
	}
	if _, _, err := res.Embed(context.Background(), [][]float32{{1}}, outs); err == nil || !strings.Contains(err.Error(), "tensor has 1 elements") {
		t.Fatalf("short tensor error = %v", err)
	}

	boom := errors.New("run failed")
	res.Sessions = []onnx.NamedSession{&fakeNamedSession{err: boom}}
	if _, _, err := res.Embed(context.Background(), [][]float32{make([]float32, elem)}, outs); !errors.Is(err, boom) {
		t.Fatalf("run error = %v, want the session error", err)
	}

	empty := &fakeNamedSession{outputs: map[string]onnx.NamedTensor{}}
	res = &ImageResources{Sessions: []onnx.NamedSession{empty}, Plan: plan}
	if _, _, err := res.Embed(context.Background(), [][]float32{make([]float32, elem)}, outs); err == nil || !strings.Contains(err.Error(), "missing from graph result") {
		t.Fatalf("missing tensor error = %v", err)
	}
}

func TestImageExtractShapeErrors(t *testing.T) {
	res := &ImageResources{Normalize: false}
	cases := []struct {
		name  string
		out   onnx.NamedTensor
		batch int
		o     ImageOutput
		want  string
	}{
		{"rank", onnx.NamedTensor{Shape: []int64{2}}, 1, ImageOutput{Name: "x", Select: "none"}, "rank 1"},
		{"batch", onnx.NamedTensor{Shape: []int64{2, 4}}, 1, ImageOutput{Name: "x", Select: "none", Dim: 4}, "batch dimension 2"},
		{"dim", onnx.NamedTensor{Shape: []int64{1, 4}}, 1, ImageOutput{Name: "x", Select: "none", Dim: 3}, "dim 4"},
		{"tokens rank", onnx.NamedTensor{Shape: []int64{1, 4}}, 1, ImageOutput{Name: "x", Select: "tokens"}, "selects tokens from a rank-2"},
		{"cls rank", onnx.NamedTensor{Shape: []int64{1, 4}}, 1, ImageOutput{Name: "x", Select: "cls", Dim: 4}, "selects cls from a rank-2"},
		{"mean rank", onnx.NamedTensor{Shape: []int64{1, 4}}, 1, ImageOutput{Name: "x", Select: "mean", Dim: 4}, "selects mean from a rank-2"},
		{"map channels", onnx.NamedTensor{Shape: []int64{1, 2, 2, 2}}, 1, ImageOutput{Name: "x", Select: "map", Rows: 2, Dim: 2}, "maps 2 channels"},
		{"map rank", onnx.NamedTensor{Shape: []int64{1, 2, 2, 2, 2}}, 1, ImageOutput{Name: "x", Select: "map", Dim: 2}, "selects map from a rank-5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := res.extract(tc.out, tc.batch, tc.o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("extract error = %v, want %q", err, tc.want)
			}
		})
	}

	blobs, err := res.extract(onnx.NamedTensor{Shape: []int64{1, 2, 3}, Float: []float32{1, 2, 3, 4, 5, 6}, DType: onnx.TensorFloat32}, 1,
		ImageOutput{Name: "x", Select: "cls", Dim: 3})
	if err != nil || len(blobs) != 1 || len(blobs[0]) != 12 {
		t.Fatalf("cls extraction = (%d blobs, %v), want one 12-byte blob", len(blobs), err)
	}
}

func TestImageResourcesErrorBranches(t *testing.T) {
	initORT(t)
	boom := errors.New("boom")
	preResolved := func(t *testing.T) *ModelEntry {
		t.Helper()
		e := &ModelEntry{Name: "tiny", cfg: config.ModelConfig{
			ONNX:              writeTinyImageModel(t),
			ExecutionProvider: "cpu",
			Workers:           1,
			Image:             &config.ImageConfig{Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "pooler_output"}}},
		}}
		if _, err := e.ImagePlan(); err != nil {
			t.Fatalf("resolving the tiny plan: %v", err)
		}
		return e
	}
	useInputs := func(t *testing.T, fn func(string) ([]onnx.InputInfo, error)) {
		real := imageGraphInputInfo
		imageGraphInputInfo = fn
		t.Cleanup(func() { imageGraphInputInfo = real })
	}
	useOutputs := func(t *testing.T, fn func(string) (map[string]onnx.OutputInfo, error)) {
		real := imageGraphOutputInfo
		imageGraphOutputInfo = fn
		t.Cleanup(func() { imageGraphOutputInfo = real })
	}

	t.Run("input info", func(t *testing.T) {
		e := preResolved(t)
		useInputs(t, func(string) ([]onnx.InputInfo, error) { return nil, boom })
		if _, err := e.buildImageResources(1); !errors.Is(err, boom) || !strings.Contains(err.Error(), "reading input info") {
			t.Fatalf("build error = %v, want the input-info failure", err)
		}
	})

	t.Run("output info", func(t *testing.T) {
		e := preResolved(t)
		useOutputs(t, func(string) (map[string]onnx.OutputInfo, error) { return nil, boom })
		if _, err := e.buildImageResources(1); !errors.Is(err, boom) || !strings.Contains(err.Error(), "reading output info") {
			t.Fatalf("build error = %v, want the output-info failure", err)
		}
	})

	t.Run("model bytes", func(t *testing.T) {
		e := preResolved(t)
		useInputs(t, func(string) ([]onnx.InputInfo, error) {
			return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
		})
		useOutputs(t, func(string) (map[string]onnx.OutputInfo, error) {
			return map[string]onnx.OutputInfo{"pooler_output": {Name: "pooler_output", Rank: 2, Dim: 3}}, nil
		})
		e.cfg.ONNX = filepath.Join(t.TempDir(), "missing.onnx")
		if _, err := e.buildImageResources(1); err == nil || !strings.Contains(err.Error(), "reading image graph") {
			t.Fatalf("build error = %v, want the read failure", err)
		}
	})

	t.Run("resolve failure reached directly", func(t *testing.T) {
		e := &ModelEntry{Name: "bad", cfg: config.ModelConfig{
			ONNX:  filepath.Join(t.TempDir(), "missing.onnx"),
			Image: &config.ImageConfig{Input: "x", Size: 8, Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "out"}}},
		}}
		if _, err := e.buildImageResources(1); err == nil {
			t.Fatal("buildImageResources with an unresolvable plan returned no error")
		}
		if _, err := e.openImageResources(); err == nil {
			t.Fatal("openImageResources with an unresolvable plan returned no error")
		}
	})

	t.Run("cpu policy and gate", func(t *testing.T) {
		e := &ModelEntry{Name: "tuned", cfg: config.ModelConfig{
			ONNX:              writeTinyImageModel(t),
			ExecutionProvider: "cpu",
			Workers:           0,
			ExecutionMode:     "parallel",
			IntraOpThreads:    0,
			Image:             &config.ImageConfig{Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "pooler_output"}}},
		}}
		e.cpuPolicy = true
		e.cpuThreads = 2
		e.tunedWorkers.Store(3)
		e.tunedThreads.Store(4)
		e.cpuGate = permit.NewBudget(1)
		t.Cleanup(func() { _ = e.closeResources() })

		real := newNamedSession
		t.Cleanup(func() { newNamedSession = real })
		var threads, mode int
		var spinning bool
		newNamedSession = func(_ []byte, _ string, _, _ []string, intra, _ int, execMode int, allowSpinning bool, _ onnx.ProviderConfig) (onnx.NamedSession, error) {
			threads, mode, spinning = intra, execMode, allowSpinning
			return &countingSession{closes: new(atomic.Int64)}, nil
		}

		res, err := e.ImageResources()
		if err != nil {
			t.Fatalf("ImageResources: %v", err)
		}
		if len(res.Sessions) != 3 {
			t.Fatalf("sessions = %d, want the tuned worker count 3", len(res.Sessions))
		}
		if threads != 4 || mode != onnx.ExecModeParallel || spinning {
			t.Fatalf("threads=%d mode=%d spinning=%v, want 4/parallel/false", threads, mode, spinning)
		}
		if _, ok := res.Sessions[0].(*budgetedNamedSession); !ok {
			t.Fatalf("session type = %T, want the budgeted wrapper", res.Sessions[0])
		}
	})
}

func TestResolveImageInjectedResources(t *testing.T) {
	plan := imageproc.Plan{Input: "pixel_values", Size: 4}
	outs := []ImageOutput{{Name: "e", Tensor: "out", Select: "none", Rows: 1, Dim: 2}}
	e := &ModelEntry{cfg: config.ModelConfig{}, ImageRes: &ImageResources{Plan: plan, Outputs: outs}}
	if got := e.resolveImage(); got.err != nil || got.plan.Input != "pixel_values" || len(got.outputs) != 1 {
		t.Fatalf("injected resolution = %+v", got)
	}
	textOnly := &ModelEntry{cfg: config.ModelConfig{}}
	if got := textOnly.resolveImage(); got.err != nil || got.plan != (imageproc.Plan{}) || got.outputs != nil {
		t.Fatalf("text-only resolution = %+v, want zero", got)
	}
}

func TestPreprocessorConfigMalformed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "preprocessor_config.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPreprocessorConfig(filepath.Join(dir, "model.onnx")); err == nil || !strings.Contains(err.Error(), "parsing") {
		t.Fatalf("malformed preprocessor config error = %v", err)
	}
}

func TestPreprocessorSizeBranches(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{``, 0, false},
		{`0`, 0, false},
		{`{"height":8,"width":8}`, 8, true},
		{`{"height":8,"width":0}`, 8, true},
		{`{"shortest_edge":8}`, 8, true},
		{`{"height":8,"width":9}`, 0, false},
		{`true`, 0, false},
	}
	for _, tc := range cases {
		got, ok := preprocessorSize([]byte(tc.raw))
		if got != tc.want || ok != tc.ok {
			t.Fatalf("preprocessorSize(%s) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPreprocessorResampleBranches(t *testing.T) {
	cases := []struct {
		raw  string
		want imageproc.Resample
		ok   bool
	}{
		{``, 0, false},
		{`0`, imageproc.ResampleNearest, true},
		{`1`, imageproc.ResampleLanczos, true},
		{`2`, imageproc.ResampleBilinear, true},
		{`3`, imageproc.ResampleBicubic, true},
		{`9`, 0, false},
		{`"bilinear"`, imageproc.ResampleBilinear, true},
		{`"unknown"`, 0, false},
		{`true`, 0, false},
	}
	for _, tc := range cases {
		got, ok := preprocessorResample([]byte(tc.raw))
		if got != tc.want || ok != tc.ok {
			t.Fatalf("preprocessorResample(%s) = (%v, %v), want (%v, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDetectImageInputFailures(t *testing.T) {
	if _, _, found := detectImageInput(filepath.Join(t.TempDir(), "missing.onnx")); found {
		t.Fatal("missing model detected an image input")
	}
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, []byte("not onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, found := detectImageInput(path); found {
		t.Fatal("unreadable graph detected an image input")
	}

	// A rank-4 input with a non-RGB channel axis falls through to the third
	// pass, and a rank-4 input with a short shape still counts.
	for _, tc := range []struct {
		name string
		info onnx.InputInfo
		size int
	}{
		{"non-rgb channels", onnx.InputInfo{Name: "image", Rank: 4, Dimensions: []int64{1, 4, 8, 8}}, 8},
		{"short shape", onnx.InputInfo{Name: "image", Rank: 4, Dimensions: []int64{1, 4, 8}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, size, found := detectImageInputFromInfos([]onnx.InputInfo{tc.info})
			if !found || name != "image" || size != tc.size {
				t.Fatalf("detected (%q, %d, %v), want (image, %d, true)", name, size, found, tc.size)
			}
		})
	}
}

func TestStaticSquareSizePartialAxes(t *testing.T) {
	for _, tc := range []struct {
		dims []int64
		want int
	}{
		{[]int64{1, 3, 8, 0}, 8},
		{[]int64{1, 3, 0, 8}, 8},
		{[]int64{1, 3, 0, 0}, 0},
		{[]int64{1, 3, 8}, 0},
	} {
		if got := staticSquareSize(tc.dims); got != tc.want {
			t.Fatalf("staticSquareSize(%v) = %d, want %d", tc.dims, got, tc.want)
		}
	}
}

func TestResolveImageResourcesErrors(t *testing.T) {
	initORT(t)
	outputs := []config.ImageOutputConfig{{Name: "e", Tensor: "pooler_output"}}
	cases := []struct {
		name string
		cfg  config.ModelConfig
		want string
	}{
		{"plan", config.ModelConfig{Image: &config.ImageConfig{Crop: "bogus", Size: 4, Outputs: outputs}}, "unknown crop mode"},
		{"preset", config.ModelConfig{Image: &config.ImageConfig{Preset: "bogus", Size: 4, Outputs: outputs}}, "unknown image.preset"},
		{"output info", config.ModelConfig{
			ONNX:  filepath.Join(t.TempDir(), "missing.onnx"),
			Image: &config.ImageConfig{Input: "pixel_values", Size: 4, Outputs: outputs},
		}, "reading output info"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := resolveImageResources(tc.cfg, "m"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("outputs", func(t *testing.T) {
		cfg := config.ModelConfig{
			ONNX:  writeTinyImageModel(t),
			Image: &config.ImageConfig{Size: 8, Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "absent"}}},
		}
		if _, _, _, err := resolveImageResources(cfg, "m"); err == nil || !strings.Contains(err.Error(), "not found in graph") {
			t.Fatalf("error = %v, want the missing-tensor failure", err)
		}
	})
}

func TestResolveImagePlanErrors(t *testing.T) {
	initORT(t)
	outputs := []config.ImageOutputConfig{{Name: "e", Tensor: "pooler_output"}}
	rescale := -1.0
	cases := []struct {
		name string
		cfg  config.ModelConfig
		want string
	}{
		{"no image block", config.ModelConfig{}, ""},
		{"crop", config.ModelConfig{Image: &config.ImageConfig{Crop: "bogus", Size: 4, Outputs: outputs}}, "unknown crop mode"},
		{"resample", config.ModelConfig{Image: &config.ImageConfig{Resample: "bogus", Size: 4, Outputs: outputs}}, "unknown resample mode"},
		{"size unknown", config.ModelConfig{ONNX: filepath.Join(t.TempDir(), "missing.onnx"), Image: &config.ImageConfig{Input: "x", Outputs: outputs}}, "image.size could not be determined"},
		{"rescale", config.ModelConfig{Image: &config.ImageConfig{Input: "x", Size: 4, Rescale: &rescale, Outputs: outputs}}, "rescale must be finite and non-negative"},
		{"mean", config.ModelConfig{Image: &config.ImageConfig{Input: "x", Size: 4, Mean: []float64{math.NaN(), 0, 0}, Outputs: outputs}}, "mean channel 0 must be finite"},
		{"std", config.ModelConfig{Image: &config.ImageConfig{Input: "x", Size: 4, Std: []float64{0, 1, 1}, Outputs: outputs}}, "std channel 0 must be finite and positive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := resolveImagePlan(tc.cfg, "m")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("error = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("preprocessor parse", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "preprocessor_config.json"), []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := config.ModelConfig{
			ONNX:  filepath.Join(dir, "model.onnx"),
			Image: &config.ImageConfig{Input: "x", Size: 4, Outputs: outputs},
		}
		if _, _, err := resolveImagePlan(cfg, "m"); err == nil || !strings.Contains(err.Error(), "parsing") {
			t.Fatalf("error = %v, want the preprocessor parse failure", err)
		}
	})

	t.Run("explicit input reads the graph size", func(t *testing.T) {
		cfg := config.ModelConfig{
			ONNX:  writeTinyImageModel(t),
			Image: &config.ImageConfig{Input: "pixel_values", Outputs: outputs},
		}
		plan, src, err := resolveImagePlan(cfg, "m")
		if err != nil {
			t.Fatal(err)
		}
		if plan.Size != 8 || src.Size != "graph" || src.Input != "explicit" {
			t.Fatalf("plan = size %d (source %q), input source %q; want 8/graph/explicit", plan.Size, src.Size, src.Input)
		}
	})

	t.Run("default input", func(t *testing.T) {
		cfg := config.ModelConfig{
			ONNX:  filepath.Join(t.TempDir(), "missing.onnx"),
			Image: &config.ImageConfig{Size: 4, Outputs: outputs},
		}
		plan, src, err := resolveImagePlan(cfg, "m")
		if err != nil {
			t.Fatal(err)
		}
		if plan.Input != "pixel_values" || src.Input != "default" {
			t.Fatalf("input = %q (source %q), want pixel_values/default", plan.Input, src.Input)
		}
	})

	t.Run("preprocessor center-crop off", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "preprocessor_config.json"), []byte(`{"do_center_crop":false,"size":6}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := config.ModelConfig{
			ONNX:  filepath.Join(dir, "model.onnx"),
			Image: &config.ImageConfig{Input: "x", Outputs: outputs},
		}
		plan, src, err := resolveImagePlan(cfg, "m")
		if err != nil {
			t.Fatal(err)
		}
		if plan.Crop != imageproc.CropNone || src.Crop != "preprocessor_config.json" {
			t.Fatalf("crop = %v (source %q), want none/preprocessor_config.json", plan.Crop, src.Crop)
		}
	})

	t.Run("preprocessor crop_size", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "preprocessor_config.json"), []byte(`{"crop_size":{"height":6,"width":6}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := config.ModelConfig{
			ONNX:  filepath.Join(dir, "model.onnx"),
			Image: &config.ImageConfig{Input: "x", Outputs: outputs},
		}
		plan, src, err := resolveImagePlan(cfg, "m")
		if err != nil {
			t.Fatal(err)
		}
		if plan.Size != 6 || src.Size != "preprocessor_config.json" {
			t.Fatalf("size = %d (source %q), want 6/preprocessor_config.json", plan.Size, src.Size)
		}
	})
}

func TestResolveImageOutputsTokenLayoutErrors(t *testing.T) {
	info := map[string]onnx.OutputInfo{"tokens": {Name: "tokens", Rank: 3, Dim: 4}}
	tokens := config.ImageOutputConfig{Name: "p", Tensor: "tokens", Select: "tokens"}

	cfg := imageOutputFixture(tokens)
	if _, err := resolveImageOutputs(cfg, "m", 8, imagePreset{}, false, info, modelImageMetadata{PatchSize: 3}); err == nil || !strings.Contains(err.Error(), "not a multiple of the model's patch_size") {
		t.Fatalf("patch-size error = %v", err)
	}
	if _, err := resolveImageOutputs(cfg, "m", 8, imagePresets["clip"], true, info, modelImageMetadata{}); err == nil || !strings.Contains(err.Error(), "keeps the token layout explicit") {
		t.Fatalf("preset hint error = %v", err)
	}
}

func TestValidateImagePlanValues(t *testing.T) {
	cases := []struct {
		name string
		plan imageproc.Plan
		want string
	}{
		{"rescale", imageproc.Plan{Rescale: math.Inf(1)}, "rescale must be finite"},
		{"mean", imageproc.Plan{Rescale: 1, Mean: [3]float64{0, math.NaN(), 0}}, "mean channel 1"},
		{"std", imageproc.Plan{Rescale: 1, Std: [3]float64{1, 1, math.Inf(1)}}, "std channel 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateImagePlan("m", tc.plan); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
