package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/onnx"
)

func fingerprintEntry(t *testing.T, cfg config.ModelConfig, model, tokenizer []byte) string {
	t.Helper()
	return fingerprintEntryWithImage(t, cfg, model, tokenizer, nil)
}

func fingerprintEntryWithImage(t *testing.T, cfg config.ModelConfig, model, tokenizer []byte, image *ImageResources) string {
	t.Helper()
	dir := t.TempDir()
	cfg.ONNX = filepath.Join(dir, "model.onnx")
	cfg.Tokenizer = filepath.Join(dir, "tokenizer.json")
	if err := os.WriteFile(cfg.ONNX, model, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Tokenizer, tokenizer, 0o600); err != nil {
		t.Fatal(err)
	}
	e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32", ImageRes: image}
	got, err := e.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestFingerprintIncludesOutputInputsAndExcludesScheduling(t *testing.T) {
	base := config.ModelConfig{OutputTensor: "out", Dim: 4, MaxLength: 128, Pooling: "mean", Normalize: true}
	want := fingerprintEntry(t, base, []byte("model"), []byte("tokenizer"))

	included := []struct {
		name      string
		configure func(*config.ModelConfig)
		model     []byte
		tokenizer []byte
	}{
		{"model content", func(*config.ModelConfig) {}, []byte("changed"), []byte("tokenizer")},
		{"tokenizer content", func(*config.ModelConfig) {}, []byte("model"), []byte("changed")},
		{"output tensor", func(c *config.ModelConfig) { c.OutputTensor = "other" }, []byte("model"), []byte("tokenizer")},
		{"dimension", func(c *config.ModelConfig) { c.Dim++ }, []byte("model"), []byte("tokenizer")},
		{"max length", func(c *config.ModelConfig) { c.MaxLength++ }, []byte("model"), []byte("tokenizer")},
		{"pooling", func(c *config.ModelConfig) { c.Pooling = "cls" }, []byte("model"), []byte("tokenizer")},
		{"normalize", func(c *config.ModelConfig) { c.Normalize = false }, []byte("model"), []byte("tokenizer")},
		{"pad output", func(c *config.ModelConfig) { c.PadOutput = true }, []byte("model"), []byte("tokenizer")},
	}
	for _, tc := range included {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.configure(&cfg)
			if got := fingerprintEntry(t, cfg, tc.model, tc.tokenizer); got == want {
				t.Fatal("output-affecting change did not alter fingerprint")
			}
		})
	}

	excluded := []struct {
		name      string
		configure func(*config.ModelConfig)
	}{
		{"workers", func(c *config.ModelConfig) { c.Workers = 8 }},
		{"tokenize workers", func(c *config.ModelConfig) { n := 8; c.TokenizeWorkers = &n }},
		{"batching", func(c *config.ModelConfig) { n := 5; c.Batching.Timeout = &n; c.Batching.MaxBatch = 99 }},
		{"threads", func(c *config.ModelConfig) { c.IntraOpThreads = 7; c.InterOpThreads = 3 }},
		{"execution mode", func(c *config.ModelConfig) { c.ExecutionMode = "parallel" }},
		{"preload", func(c *config.ModelConfig) { c.Preload = true }},
	}
	for _, tc := range excluded {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.configure(&cfg)
			if got := fingerprintEntry(t, cfg, []byte("model"), []byte("tokenizer")); got != want {
				t.Fatalf("scheduling-only change altered fingerprint: %s != %s", got, want)
			}
		})
	}
}

func TestFingerprintIncludesImageConfig(t *testing.T) {
	cfg := config.ModelConfig{OutputTensor: "out", Dim: 4, MaxLength: 128, Pooling: "mean", Normalize: true}
	images := func() *ImageResources {
		return &ImageResources{
			Plan:    imageproc.Plan{Input: "pixel_values", Size: 336, Crop: imageproc.CropCenter, Resample: imageproc.ResampleBicubic, Rescale: 1.0 / 255, Mean: [3]float64{0.5, 0.5, 0.5}, Std: [3]float64{0.5, 0.5, 0.5}},
			Outputs: []ImageOutput{{Name: "embedding", Tensor: "descriptor", Select: "none", Rows: 1, Dim: 4}},
		}
	}
	want := fingerprintEntryWithImage(t, cfg, []byte("model"), []byte("tokenizer"), images())

	changed := []struct {
		name   string
		mutate func(*ImageResources)
	}{
		{"size", func(r *ImageResources) { r.Plan.Size = 224 }},
		{"crop", func(r *ImageResources) { r.Plan.Crop = imageproc.CropNone }},
		{"mean", func(r *ImageResources) { r.Plan.Mean[0] = 0.4 }},
		{"normalize", func(r *ImageResources) { r.Normalize = true }},
		{"output tensor", func(r *ImageResources) { r.Outputs[0].Tensor = "other" }},
		{"output select", func(r *ImageResources) { r.Outputs[0].Select = "cls" }},
		{"output grid", func(r *ImageResources) { r.Outputs[0].Grid = 21 }},
	}
	for _, tc := range changed {
		t.Run(tc.name, func(t *testing.T) {
			res := images()
			tc.mutate(res)
			if got := fingerprintEntryWithImage(t, cfg, []byte("model"), []byte("tokenizer"), res); got == want {
				t.Fatal("image config change did not alter fingerprint")
			}
		})
	}

	// A text-only model keeps its fingerprint: the image block is absent.
	if got := fingerprintEntryWithImage(t, cfg, []byte("model"), []byte("tokenizer"), nil); got != fingerprintEntry(t, cfg, []byte("model"), []byte("tokenizer")) {
		t.Fatal("nil image resources changed the fingerprint")
	}
}

func TestFingerprintIncludesProviderToleranceAndImageGraph(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	tok := filepath.Join(dir, "tokenizer.json")
	vision := filepath.Join(dir, "vision.onnx")
	for path, data := range map[string]string{model: "model", tok: "tokenizer", vision: "vision"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := config.ModelConfig{
		ONNX: model, Tokenizer: tok, OutputTensor: "out", Dim: 4, MaxLength: 128, Pooling: "mean", Normalize: true,
	}
	fp := func(t *testing.T, cfg config.ModelConfig) string {
		t.Helper()
		e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
		got, err := e.Fingerprint()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := fp(t, base)

	changed := []struct {
		name      string
		configure func(*config.ModelConfig)
	}{
		{"execution provider", func(c *config.ModelConfig) { c.ExecutionProvider = "cpu" }},
		{"cuda device", func(c *config.ModelConfig) { c.CUDADeviceID = 1 }},
		{"tolerance", func(c *config.ModelConfig) { v := 0.0; c.BatchDeterminismTolerance = &v }},
		{"image graph", func(c *config.ModelConfig) { c.Image = &config.ImageConfig{ONNX: vision} }},
	}
	for _, tc := range changed {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.configure(&cfg)
			if got := fp(t, cfg); got == want {
				t.Fatal("fingerprint did not change")
			}
		})
	}

	// Changing the image graph contents changes the fingerprint too.
	cfg := base
	cfg.Image = &config.ImageConfig{ONNX: vision}
	first := fp(t, cfg)
	if err := os.WriteFile(vision, []byte("changed vision"), 0o600); err != nil {
		t.Fatal(err)
	}
	if second := fp(t, cfg); second == first {
		t.Fatal("image graph content change did not alter fingerprint")
	}

	// An unreadable image graph fails fingerprinting and names the file.
	missing := filepath.Join(dir, "missing-vision.onnx")
	bad := base
	bad.Image = &config.ImageConfig{ONNX: missing}
	e := &ModelEntry{cfg: bad, Dim: bad.Dim, Quantization: "fp32"}
	if _, err := e.Fingerprint(); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("err = %v, want image graph path named", err)
	}
}

func TestFingerprintIncludesResolvedImagePlanMetadata(t *testing.T) {
	onnxPath, tokPath := tempModelFiles(t)
	dir := filepath.Dir(onnxPath)
	vision := filepath.Join(dir, "vision.onnx")
	if err := os.WriteFile(vision, []byte("vision"), 0o600); err != nil {
		t.Fatal(err)
	}
	pre := filepath.Join(dir, "preprocessor_config.json")
	writePre := func(size int) {
		t.Helper()
		if err := os.WriteFile(pre, []byte(fmt.Sprintf(`{"size":{"height":%d,"width":%d}}`, size, size)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePre(224)

	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
	}
	cfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean",
		Image: &config.ImageConfig{
			ONNX: vision, Input: "pixel_values",
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
		},
	}
	fp := func() string {
		t.Helper()
		e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
		if res := e.resolveImage(); res.err != nil {
			t.Fatalf("resolveImage: %v", res.err)
		}
		got, err := e.Fingerprint()
		if err != nil {
			t.Fatalf("Fingerprint: %v", err)
		}
		return got
	}
	first := fp()
	writePre(448)
	if second := fp(); second == first {
		t.Fatal("preprocessor_config.json change beside image graph did not alter fingerprint")
	}
}

func TestFingerprintPinsAutoProviderDecision(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	tok := filepath.Join(dir, "tokenizer.json")
	for path, data := range map[string]string{model: "model", tok: "tokenizer"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.ModelConfig{ONNX: model, Tokenizer: tok, OutputTensor: "out", Dim: 4, MaxLength: 128, Pooling: "mean", Normalize: true, ExecutionProvider: "auto"}
	origCUDA := onnx.CUDAProviderAvailable
	t.Cleanup(func() { onnx.CUDAProviderAvailable = origCUDA })

	available := true
	onnx.CUDAProviderAvailable = func(int) error {
		if available {
			return nil
		}
		return fmt.Errorf("no cuda")
	}
	e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
	cudaFP, err := e.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if _, resolved, _, _ := e.ProviderStatus(); resolved != "cuda" {
		t.Fatalf("fingerprint provider status = %q, want cuda", resolved)
	}
	// A later probe difference cannot relabel the same model's entries.
	available = false
	if again, err := e.Fingerprint(); err != nil || again != cudaFP {
		t.Fatalf("fingerprint after probe change = %q/%v, want %q", again, err, cudaFP)
	}
	if res, err := e.resolveProvider(); err != nil || res.Resolved.Provider != onnx.ProviderCUDA {
		t.Fatalf("load provider = %+v/%v, want the pinned CUDA decision", res, err)
	}
	fresh := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
	cpuFP, err := fresh.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if _, resolved, _, _ := fresh.ProviderStatus(); resolved != "cpu" {
		t.Fatalf("fresh fingerprint provider status = %q, want cpu", resolved)
	}
	if cpuFP == cudaFP {
		t.Fatal("auto-resolved CPU and CUDA fingerprints must differ")
	}
}

func externalGraphBytes(location string) []byte {
	varint := func(dst []byte, v uint64) []byte {
		for v >= 0x80 {
			dst = append(dst, byte(v)|0x80)
			v >>= 7
		}
		return append(dst, byte(v))
	}
	bytesField := func(dst []byte, field int, b []byte) []byte {
		dst = varint(dst, uint64(field<<3|2))
		dst = varint(dst, uint64(len(b)))
		return append(dst, b...)
	}
	strField := func(dst []byte, field int, s string) []byte { return bytesField(dst, field, []byte(s)) }
	varintField := func(dst []byte, field int, v uint64) []byte {
		dst = varint(dst, uint64(field<<3|0))
		return varint(dst, v)
	}
	entry := strField(strField(nil, 1, "location"), 2, location)
	tensor := bytesField(nil, 13, entry)
	tensor = varintField(tensor, 14, 1) // EXTERNAL
	graph := bytesField(nil, 5, tensor)
	return bytesField(nil, 7, graph)
}

func TestFingerprintIncludesImageGraphExternalInitializers(t *testing.T) {
	onnxPath, tokPath := tempModelFiles(t)
	dir := filepath.Dir(onnxPath)
	vision := filepath.Join(dir, "vision.onnx")
	sidecar := vision + ".data"
	if err := os.WriteFile(vision, externalGraphBytes("vision.onnx.data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecar, []byte("weights-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
	}
	cfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean",
		Image: &config.ImageConfig{
			ONNX: vision, Input: "pixel_values", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
		},
	}
	fp := func() string {
		t.Helper()
		e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
		if res := e.resolveImage(); res.err != nil {
			t.Fatalf("resolveImage: %v", res.err)
		}
		got, err := e.Fingerprint()
		if err != nil {
			t.Fatalf("Fingerprint: %v", err)
		}
		return got
	}
	first := fp()
	if err := os.WriteFile(sidecar, []byte("weights-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if second := fp(); second == first {
		t.Fatal("external initializer content change did not alter fingerprint")
	}
	// A missing referenced sidecar fails fingerprinting naming it.
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	e := &ModelEntry{cfg: cfg, Dim: cfg.Dim, Quantization: "fp32"}
	if _, err := e.Fingerprint(); err == nil || !strings.Contains(err.Error(), "vision.onnx.data") {
		t.Fatalf("missing sidecar err = %v, want sidecar named", err)
	}
}

func TestFingerprintIncludesPublishedImageResources(t *testing.T) {
	base := config.ModelConfig{OutputTensor: "out", Dim: 4, MaxLength: 16, Pooling: "mean"}
	res := &ImageResources{
		Plan:    imageproc.Plan{Input: "pixel_values", Size: 8, Crop: imageproc.CropCenter, Resample: imageproc.ResampleBicubic, Rescale: 1.0 / 255, Mean: [3]float64{0.5, 0.5, 0.5}, Std: [3]float64{0.5, 0.5, 0.5}},
		Outputs: []ImageOutput{{Name: "embedding", Tensor: "out", Select: "none", Rows: 1, Dim: 4}},
	}
	want := fingerprintEntryWithImage(t, base, []byte("model"), []byte("tokenizer"), res)
	dir := t.TempDir()
	cfg := base
	cfg.ONNX = filepath.Join(dir, "model.onnx")
	cfg.Tokenizer = filepath.Join(dir, "tokenizer.json")
	if err := os.WriteFile(cfg.ONNX, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Tokenizer, []byte("tokenizer"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &ModelEntry{cfg: cfg, Dim: 4, Quantization: "fp32"}
	e.imageResPtr.Store(res)
	got, err := e.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("published image fingerprint = %q, want %q", got, want)
	}
}

func TestFingerprintTokenizerErrorAndImagePtrCache(t *testing.T) {
	onnxPath, tokPath := tempModelFiles(t)
	cfg := config.ModelConfig{ONNX: onnxPath, Tokenizer: tokPath, OutputTensor: "out", Dim: 4, MaxLength: 16, Pooling: "mean"}
	e := &ModelEntry{cfg: cfg, Dim: cfg.Dim}
	if err := os.Remove(tokPath); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Fingerprint(); err == nil || !strings.Contains(err.Error(), "tokenizer.json") {
		t.Fatalf("missing tokenizer err = %v, want tokenizer named", err)
	}
}

func TestFingerprintIsCached(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &ModelEntry{cfg: config.ModelConfig{ONNX: model}, Dim: 4}
	first, err := e.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(model); err != nil {
		t.Fatal(err)
	}
	second, err := e.Fingerprint()
	if err != nil || second != first {
		t.Fatalf("cached fingerprint = %q, %v; want %q", second, err, first)
	}
}
