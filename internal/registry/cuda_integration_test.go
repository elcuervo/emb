package registry

import (
	"os"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
)

// TestCUDAExecutionProviderIntegration is the real-host GPU integration check;
// it skips when CUDA cannot initialize (CPU CI, or a CUDA container without a
// GPU). On a GPU host it exercises the production provider probe, provider
// resolution, session creation, embedding run, load-time determinism probe, and
// batch-composition tolerance against committed fixtures (no download needed).
func TestCUDAExecutionProviderIntegration(t *testing.T) {
	initORT(t)
	if err := onnx.CUDAProviderAvailable(0); err != nil {
		t.Skipf("CUDA unavailable on this host: %v", err)
	}
	const modelPath = "../../testdata/plain-emb/model.onnx"
	const tokPath = "../../testdata/laya/tokenizer/tokenizer.json"
	if _, err := os.Stat(modelPath); err != nil {
		t.Skipf("plain-emb fixture absent: %v", err)
	}
	if _, err := os.Stat(tokPath); err != nil {
		t.Skipf("laya tokenizer fixture absent: %v", err)
	}
	timeoutMS := 5
	entry, err := LoadModel(config.ModelConfig{
		ONNX: modelPath, Tokenizer: tokPath,
		Dim: 128, MaxLength: 2048, OutputTensor: "last_hidden_state",
		Pooling: "mean", Normalize: true,
		ExecutionProvider: "cuda", CUDADeviceID: 0, Workers: 1,
		Batching: config.BatchingConfig{Timeout: &timeoutMS},
	}, "cuda-integration")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	reg := New()
	reg.Add("cuda-integration", entry)
	t.Cleanup(func() { _ = reg.Close() })
	if err := reg.Initialize("cuda-integration"); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	configured, resolved, reason, device := entry.ProviderStatus()
	if configured != "cuda" || resolved != "cuda" || device != 0 {
		t.Fatalf("provider status = %q/%q/%d reason=%q, want cuda/cuda/0", configured, resolved, device, reason)
	}
	if entry.BatchDeterminism != "passed" || entry.BatchDeterminismReason != "passed" {
		t.Fatalf("determinism probe did not pass: verdict=%q reason=%q", entry.BatchDeterminism, entry.BatchDeterminismReason)
	}
	if got := entry.Pool.Stats().BatchingTimeout; got <= 0 {
		t.Fatalf("effective batching timeout = %d, want > 0", got)
	}

	solo, err := entry.Pool.Embed([]string{"a photo of a cat"})
	if err != nil {
		t.Fatalf("solo Embed: %v", err)
	}
	batched, err := entry.Pool.Embed([]string{"a photo of a cat", "quantum entanglement across many nested scales"})
	if err != nil {
		t.Fatalf("batched Embed: %v", err)
	}
	if len(solo.Embeddings) != 1 || len(batched.Embeddings) != 2 {
		t.Fatalf("embedding counts = %d/%d, want 1/2", len(solo.Embeddings), len(batched.Embeddings))
	}
	if len(solo.Embeddings[0]) != 128*4 || len(batched.Embeddings[0]) != 128*4 {
		t.Fatalf("embedding byte sizes = %d/%d, want %d", len(solo.Embeddings[0]), len(batched.Embeddings[0]), 128*4)
	}
	tol := entry.BatchDeterminismTolerance()
	if !pipeline.EmbeddingsEqual(solo.Embeddings[0], batched.Embeddings[0], tol) {
		t.Fatalf("solo vs batched output differs beyond tolerance %g (verdict=%s/%s, reason=%q)",
			tol, entry.BatchDeterminism, entry.BatchDeterminismReason, reason)
	}
	if strings.TrimSpace(reason) == "" {
		t.Fatal("provider reason is empty")
	}
}
