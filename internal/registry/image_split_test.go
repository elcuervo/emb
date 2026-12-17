package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
)

func TestImageGraphPath(t *testing.T) {
	cfg := config.ModelConfig{ONNX: "text.onnx"}
	if got := imageGraphPath(cfg); got != "text.onnx" {
		t.Fatalf("shared graph path = %q, want text.onnx", got)
	}
	cfg.Image = &config.ImageConfig{}
	if got := imageGraphPath(cfg); got != "text.onnx" {
		t.Fatalf("empty image.onnx path = %q, want text.onnx", got)
	}
	cfg.Image.ONNX = "vision.onnx"
	if got := imageGraphPath(cfg); got != "vision.onnx" {
		t.Fatalf("split graph path = %q, want vision.onnx", got)
	}
}

func TestSharedImageGraphUsesTopLevelONNX(t *testing.T) {
	stubFakeTokenizer(t)
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
	}
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })

	origNamed := newNamedSession
	t.Cleanup(func() { newNamedSession = origNamed })
	var gotPath string
	newNamedSession = func(_ []byte, modelPath string, _, _ []string, _, _, _ int, _ bool, _ onnx.ProviderConfig) (onnx.NamedSession, error) {
		gotPath = modelPath
		return &fakeNamedSession{}, nil
	}
	onnxPath, tokPath := tempModelFiles(t)
	entry, err := LoadModel(config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		Image: &config.ImageConfig{
			Input: "pixel_values", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
		},
	}, "shared")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	t.Cleanup(func() { _ = entry.closeResources() })
	if _, err := entry.ImageResources(); err != nil {
		t.Fatalf("ImageResources: %v", err)
	}
	if gotPath != onnxPath {
		t.Fatalf("image session graph = %q, want top-level %q", gotPath, onnxPath)
	}
}

func TestSplitSigLIP2ImageGraphAndMetadata(t *testing.T) {
	stubFakeTokenizer(t)
	root := t.TempDir()
	textDir := filepath.Join(root, "text")
	visionDir := filepath.Join(root, "vision")
	for _, dir := range []string{textDir, visionDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	textPath := filepath.Join(textDir, "text_model.onnx")
	visionPath := filepath.Join(visionDir, "vision_model.onnx")
	for path, data := range map[string]string{textPath: "text-weights", visionPath: "vision-weights"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Preprocessing metadata and model layout live beside the vision graph.
	if err := os.WriteFile(filepath.Join(visionDir, "preprocessor_config.json"),
		[]byte(`{"size":{"height":224,"width":224},"rescale_factor":0.00392156862745098,"image_mean":[0.5,0.5,0.5],"image_std":[0.5,0.5,0.5]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(visionDir, "config.json"),
		[]byte(`{"patch_size":16,"num_register_tokens":4}`), 0o600); err != nil {
		t.Fatal(err)
	}

	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(path string) ([]onnx.InputInfo, error) {
		if path != visionPath {
			t.Fatalf("image graph input metadata read from %q, want vision graph %q", path, visionPath)
		}
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 224, 224}}}, nil
	}
	imageGraphOutputInfo = func(path string) (map[string]onnx.OutputInfo, error) {
		if path != visionPath {
			t.Fatalf("image graph metadata read from %q, want vision graph %q", path, visionPath)
		}
		return map[string]onnx.OutputInfo{
			"pooler_output":     {Name: "pooler_output", Rank: 2, Dim: 768},
			"last_hidden_state": {Name: "last_hidden_state", Rank: 3, Dim: 768},
		}, nil
	}

	origNamed := newNamedSession
	t.Cleanup(func() { newNamedSession = origNamed })
	var gotPath string
	var gotData []byte
	newNamedSession = func(data []byte, modelPath string, _, _ []string, _, _, _ int, _ bool, _ onnx.ProviderConfig) (onnx.NamedSession, error) {
		gotPath, gotData = modelPath, data
		return &fakeNamedSession{}, nil
	}

	entry, err := LoadModel(config.ModelConfig{
		ONNX: textPath, Dim: 768, MaxLength: 64, OutputTensor: "last_hidden_state", Pooling: "mean",
		Image: &config.ImageConfig{
			ONNX:   visionPath,
			Input:  "pixel_values",
			Preset: "siglip",
			Outputs: []config.ImageOutputConfig{
				{Name: "embedding", Tensor: "pooler_output", Select: "none"},
				{Name: "tokens", Tensor: "last_hidden_state", Select: "tokens", Grid: 14},
			},
		},
	}, "siglip2")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	t.Cleanup(func() { _ = entry.closeResources() })

	plan, err := entry.ImagePlan()
	if err != nil {
		t.Fatalf("ImagePlan: %v", err)
	}
	if plan.Size != 224 {
		t.Fatalf("image size = %d, want 224 from preprocessor_config.json beside vision graph", plan.Size)
	}
	outputs, err := entry.ImageOutputs()
	if err != nil {
		t.Fatalf("ImageOutputs: %v", err)
	}
	if len(outputs) != 2 || outputs[0].Dim != 768 || outputs[1].Dim != 768 {
		t.Fatalf("outputs = %+v, want two 768-dim outputs", outputs)
	}
	if outputs[1].Start != 5 {
		t.Fatalf("tokens start = %d, want 5 (CLS + 4 register tokens from config.json beside vision graph)", outputs[1].Start)
	}
	if _, err := entry.ImageResources(); err != nil {
		t.Fatalf("ImageResources: %v", err)
	}
	if gotPath != visionPath {
		t.Fatalf("image session graph = %q, want %q", gotPath, visionPath)
	}
	if string(gotData) != "vision-weights" {
		t.Fatalf("image session bytes = %q, want vision graph bytes", gotData)
	}
}

func TestSplitImageGraphInputNameValidation(t *testing.T) {
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)
	vision := filepath.Join(filepath.Dir(onnxPath), "vision.onnx")
	if err := os.WriteFile(vision, []byte("vision"), 0o600); err != nil {
		t.Fatal(err)
	}
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	var inputErr error
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		if inputErr != nil {
			return nil, inputErr
		}
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
	}
	cfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean", ExecutionProvider: "cpu",
		Image: &config.ImageConfig{
			ONNX: vision, Input: "wrong_input", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
		},
	}
	if _, err := LoadModel(cfg, "badinput"); err == nil ||
		!strings.Contains(err.Error(), "image.input") || !strings.Contains(err.Error(), "wrong_input") ||
		!strings.Contains(err.Error(), "pixel_values") {
		t.Fatalf("mismatched input err = %v, want wrong_input/pixel_values named", err)
	}
	inputErr = errors.New("boom")
	cfg.Image.Input = "pixel_values"
	if _, err := LoadModel(cfg, "inputerr"); err == nil || !strings.Contains(err.Error(), "reading input info") {
		t.Fatalf("input info error = %v, want read failure", err)
	}
}

func TestSplitImageGraphFallsBackToTopLevelMetadata(t *testing.T) {
	stubFakeTokenizer(t)
	root := t.TempDir()
	textDir := filepath.Join(root, "text")
	visionDir := filepath.Join(root, "vision")
	for _, dir := range []string{textDir, visionDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	textPath := filepath.Join(textDir, "text_model.onnx")
	visionPath := filepath.Join(visionDir, "vision_model.onnx")
	for path, data := range map[string]string{textPath: "text-weights", visionPath: "vision-weights"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(textDir, "preprocessor_config.json"),
		[]byte(`{"size":{"height":224,"width":224},"rescale_factor":0.00392156862745098,"image_mean":[0.5,0.5,0.5],"image_std":[0.5,0.5,0.5]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(textDir, "config.json"),
		[]byte(`{"patch_size":16,"num_register_tokens":4}`), 0o600); err != nil {
		t.Fatal(err)
	}
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 224, 224}}}, nil
	}
	imageGraphOutputInfo = func(path string) (map[string]onnx.OutputInfo, error) {
		if path != visionPath {
			t.Fatalf("image graph metadata read from %q, want %q", path, visionPath)
		}
		return map[string]onnx.OutputInfo{"last_hidden_state": {Name: "last_hidden_state", Rank: 3, Dim: 4}}, nil
	}
	plan, outputs, _, err := resolveImageResources(config.ModelConfig{
		ONNX: textPath, Dim: 4, MaxLength: 64, Pooling: "mean",
		Image: &config.ImageConfig{
			ONNX: visionPath, Input: "pixel_values", Preset: "dinov3",
			Outputs: []config.ImageOutputConfig{{Name: "tokens", Tensor: "last_hidden_state", Select: "tokens"}},
		},
	}, "fallback")
	if err != nil {
		t.Fatalf("resolveImageResources: %v", err)
	}
	if plan.Size != 224 {
		t.Fatalf("plan size = %d, want 224 from top-level preprocessor metadata", plan.Size)
	}
	if len(outputs) != 1 || outputs[0].Start != 5 || outputs[0].Grid != 14 || outputs[0].Rows != 196 {
		t.Fatalf("outputs = %+v, want start=5 grid=14 rows=196 from top-level config metadata", outputs)
	}
}

func TestSplitImageGraphMissingFailsLoad(t *testing.T) {
	initORT(t)
	onnxPath, tokPath := tempModelFiles(t)
	for _, tc := range []struct {
		name  string
		setup func(path string)
	}{
		{"missing", func(string) {}},
		{"unreadable", func(path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := filepath.Join(t.TempDir(), "bad_vision.onnx")
			tc.setup(bad)
			_, err := LoadModel(config.ModelConfig{
				ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
				OutputTensor: "out", Pooling: "mean",
				Image: &config.ImageConfig{
					ONNX: bad, Input: "pixel_values", Size: 8,
					Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
				},
			}, "split")
			if err == nil || !strings.Contains(err.Error(), "split") || !strings.Contains(err.Error(), bad) {
				t.Fatalf("err = %v, want model name and image graph path %q", err, bad)
			}
		})
	}
}

func TestSplitImageGraphDimensionMismatchRejected(t *testing.T) {
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)
	visionPath := filepath.Join(filepath.Dir(onnxPath), "vision.onnx")
	if err := os.WriteFile(visionPath, []byte("vision"), 0o600); err != nil {
		t.Fatal(err)
	}
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 12}}, nil
	}
	_, err := LoadModel(config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean",
		Image: &config.ImageConfig{
			ONNX: visionPath, Input: "pixel_values", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
		},
	}, "mismatch")
	if err == nil || !strings.Contains(err.Error(), "pairing") || !strings.Contains(err.Error(), "4") || !strings.Contains(err.Error(), "12") {
		t.Fatalf("err = %v, want dual-encoder pairing mismatch naming dims 4 and 12", err)
	}
}
