package registry

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
)

func TestCUDASessionsRemainInCPUAdmissionGate(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)

	origRuntime, origNamed := newRuntimeSession, newNamedSession
	t.Cleanup(func() { newRuntimeSession, newNamedSession = origRuntime, origNamed })
	newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
		return &fakeSession{}, nil
	}
	newNamedSession = func([]byte, string, []string, []string, int, int, int, bool, onnx.ProviderConfig) (onnx.NamedSession, error) {
		return &fakeNamedSession{}, nil
	}

	cfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean", Normalize: true,
		ExecutionProvider: "cuda", Workers: 1, ScriptWorkers: 1,
	}
	entry, err := LoadModel(cfg, "gpu-gate")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	t.Cleanup(func() { _ = entry.closeResources() })
	entry.cpuPolicy = true
	entry.cpuBudget = 2
	entry.cpuThreads = 2
	entry.cpuGate = permit.NewBudget(2)
	if err := entry.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	if enabled, budget, share, threads, spinning := entry.CPUSettings(); !enabled || budget != 2 || share != 2 || threads <= 0 || !spinning {
		t.Fatalf("CUDA CPUSettings = enabled=%v budget=%d share=%d threads=%d spinning=%v, want gate enabled with default spinning", enabled, budget, share, threads, spinning)
	}
	scripts, err := entry.ScriptResources()
	if err != nil {
		t.Fatalf("ScriptResources: %v", err)
	}
	if len(scripts.Sessions()) != 1 {
		t.Fatalf("script sessions = %d, want 1", len(scripts.Sessions()))
	}
	if _, ok := scripts.Sessions()[0].(*budgetedNamedSession); !ok {
		t.Fatalf("script session type = %T, want gated wrapper", scripts.Sessions()[0])
	}

	// Image sessions are gated too, still defaulting to one GPU session.
	origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
	t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })
	imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
		return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
	}
	imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
	}
	vision := filepath.Join(filepath.Dir(onnxPath), "vision.onnx")
	if err := os.WriteFile(vision, []byte("vision"), 0o600); err != nil {
		t.Fatal(err)
	}
	imgCfg := cfg
	imgCfg.Image = &config.ImageConfig{
		ONNX: vision, Input: "pixel_values", Size: 8,
		Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
	}
	imgEntry, err := LoadModel(imgCfg, "gpu-image-gate")
	if err != nil {
		t.Fatalf("LoadModel image: %v", err)
	}
	t.Cleanup(func() { _ = imgEntry.closeResources() })
	imgEntry.cpuPolicy = true
	imgEntry.cpuBudget = 2
	imgEntry.cpuThreads = 2
	imgEntry.cpuGate = permit.NewBudget(2)
	res, err := imgEntry.ImageResources()
	if err != nil {
		t.Fatalf("ImageResources: %v", err)
	}
	if len(res.Sessions) != 1 {
		t.Fatalf("image sessions = %d, want 1", len(res.Sessions))
	}
	if _, ok := res.Sessions[0].(*budgetedNamedSession); !ok {
		t.Fatalf("image session type = %T, want gated wrapper", res.Sessions[0])
	}
}
