package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/tokenizer"
)

func swapCUDA(t *testing.T, fn func(int) error) {
	t.Helper()
	orig := onnx.CUDAProviderAvailable
	onnx.CUDAProviderAvailable = fn
	t.Cleanup(func() { onnx.CUDAProviderAvailable = orig })
}

func stubPoolMeta(t *testing.T) {
	t.Helper()
	origIn, origOut := modelGraphInputs, modelGraphOutputs
	modelGraphInputs = func(string) ([]string, error) { return []string{"input_ids", "attention_mask"}, nil }
	modelGraphOutputs = func(string) (map[string]onnx.OutputInfo, error) {
		return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 3, Dim: 4}}, nil
	}
	t.Cleanup(func() { modelGraphInputs, modelGraphOutputs = origIn, origOut })
}

func stubFakeTokenizer(t *testing.T) {
	t.Helper()
	orig := newTokenizer
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	t.Cleanup(func() { newTokenizer = orig })
}

func tempModelFiles(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	onnxPath := filepath.Join(dir, "model.onnx")
	tokPath := filepath.Join(dir, "tokenizer.json")
	if err := os.WriteFile(onnxPath, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return onnxPath, tokPath
}

func TestProviderResolutionAndStatus(t *testing.T) {
	t.Run("pending before resolution", func(t *testing.T) {
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "auto", CUDADeviceID: 1}}
		configured, resolved, reason, device := e.ProviderStatus()
		if configured != "auto" || resolved != "pending" || reason != "" || device != 1 {
			t.Fatalf("status = %q/%q/%q/%d, want auto/pending//1", configured, resolved, reason, device)
		}
	})

	t.Run("auto selects cuda and infers arch", func(t *testing.T) {
		swapCUDA(t, func(int) error { return nil })
		origArch := onnx.CUDAComputeCapability
		onnx.CUDAComputeCapability = func(device int) (int, int, error) {
			if device != 0 {
				t.Fatalf("capability queried for device %d, want 0", device)
			}
			return 8, 6, nil
		}
		t.Cleanup(func() { onnx.CUDAComputeCapability = origArch })
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "auto"}}
		res, err := e.resolveProvider()
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != onnx.ProviderCUDA {
			t.Fatalf("resolved = %+v, want cuda", res)
		}
		configured, resolved, reason, _ := e.ProviderStatus()
		if configured != "auto" || resolved != "cuda" || !strings.Contains(reason, "cuda") || !strings.Contains(reason, "sm_86") {
			t.Fatalf("status = %q/%q/%q, want auto/cuda/cuda reason with sm_86", configured, resolved, reason)
		}
	})

	t.Run("auto falls back to cpu with reason", func(t *testing.T) {
		swapCUDA(t, func(int) error { return errors.New("no device") })
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "auto"}}
		res, err := e.resolveProvider()
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != onnx.ProviderCPU || !strings.Contains(res.Reason, "no device") {
			t.Fatalf("resolution = %+v, want cpu fallback with cause", res)
		}
		_, resolved, reason, _ := e.ProviderStatus()
		if resolved != "cpu" || !strings.Contains(reason, "no device") {
			t.Fatalf("status = %q/%q, want cpu with cause", resolved, reason)
		}
	})

	t.Run("explicit cuda failure is an error", func(t *testing.T) {
		swapCUDA(t, func(int) error { return errors.New("driver missing") })
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "cuda", CUDADeviceID: 2}}
		_, err := e.resolveProvider()
		if err == nil {
			t.Fatal("expected error")
		}
		for _, want := range []string{"cuda", "device=2", "driver missing"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
		}
	})

	t.Run("pending tolerance uses configured provider", func(t *testing.T) {
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "auto"}}
		_ = e.BatchDeterminismTolerance()
		if _, resolved, _, _ := e.ProviderStatus(); resolved != "pending" {
			t.Fatalf("BatchDeterminismTolerance resolved provider to %q, want pending", resolved)
		}
	})

	t.Run("resolution happens once under concurrency", func(t *testing.T) {
		var calls atomic.Int64
		swapCUDA(t, func(int) error { calls.Add(1); return nil })
		e := &ModelEntry{Name: "m", cfg: config.ModelConfig{ExecutionProvider: "auto"}}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if _, err := e.resolveProvider(); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if calls.Load() != 1 {
			t.Fatalf("CUDA probe calls = %d, want 1", calls.Load())
		}
	})
}

func TestCUDAPoolDefaultsToOneSessionAndHonorsWorkers(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)

	for _, tc := range []struct {
		name    string
		workers int
		want    int
	}{
		{"unset defaults to one", 0, 1},
		{"explicit workers honored", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := newRuntimeSession
			t.Cleanup(func() { newRuntimeSession = orig })
			var seen onnx.ProviderConfig
			var opens atomic.Int64
			newRuntimeSession = func(data []byte, modelPath string, inputNames, outputNames []string, dim int, rank, intraOpThreads, interOpThreads, execMode int, allowSpinning bool, provider onnx.ProviderConfig) (onnx.Session, error) {
				opens.Add(1)
				seen = provider
				return &fakeSession{}, nil
			}
			zero := 0
			entry, err := LoadModel(config.ModelConfig{
				ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
				OutputTensor: "out", Pooling: "mean", Normalize: true,
				ExecutionProvider: "cuda", Workers: tc.workers,
				Batching: config.BatchingConfig{Timeout: &zero},
			}, "gpu")
			if err != nil {
				t.Fatalf("LoadModel: %v", err)
			}
			entry.cpuPolicy = true
			entry.cpuThreads = 2
			entry.cpuBudget = 2
			entry.calibrate = true
			reg := New()
			reg.Add("gpu", entry)
			t.Cleanup(func() { _ = reg.Close() })
			if err := reg.Initialize("gpu"); err != nil {
				t.Fatalf("Initialize: %v", err)
			}
			if st := entry.Pool.Stats(); st.NumWorkers != tc.want {
				t.Fatalf("pool workers = %d, want %d", st.NumWorkers, tc.want)
			}
			if got := opens.Load(); got != int64(tc.want) {
				t.Fatalf("session opens = %d, want %d", got, tc.want)
			}
			if seen.Provider != onnx.ProviderCUDA || seen.DeviceID != 0 {
				t.Fatalf("session provider = %+v, want cuda/0", seen)
			}
			if layout, ok := entry.Layout(); !ok || layout.Source != "gpu" || layout.Workers != tc.want {
				t.Fatalf("layout = %+v ok=%v, want gpu/%d", layout, ok, tc.want)
			}
			if enabled, budget, share, threads, spinning := entry.CPUSettings(); enabled || budget != 0 || share != 0 || threads <= 0 || !spinning {
				t.Fatalf("CUDA CPUSettings = enabled=%v budget=%d share=%d threads=%d spinning=%v, want CPU policy disabled", enabled, budget, share, threads, spinning)
			}
		})
	}
}

func TestResolveProviderErrorsPropagateToResources(t *testing.T) {
	swapCUDA(t, func(int) error { return errors.New("no cuda") })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)
	baseCfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean", ExecutionProvider: "cuda",
	}
	check := func(t *testing.T, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "resolving execution provider") {
			t.Fatalf("err = %v, want execution provider error", err)
		}
	}

	t.Run("ensurePool", func(t *testing.T) {
		e := &ModelEntry{Name: "m", Dim: 4, cfg: baseCfg}
		check(t, e.ensurePool())
	})
	t.Run("openScriptResources", func(t *testing.T) {
		e := &ModelEntry{Name: "m", Dim: 4, cfg: baseCfg}
		_, err := e.openScriptResources()
		check(t, err)
	})
	t.Run("openImageResources", func(t *testing.T) {
		cfg := baseCfg
		cfg.Image = &config.ImageConfig{
			Input: "pixel_values", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "out"}},
		}
		e := &ModelEntry{Name: "m", Dim: 4, cfg: cfg}
		_, err := e.openImageResources()
		check(t, err)
	})
	t.Run("buildImageResources", func(t *testing.T) {
		cfg := baseCfg
		cfg.Image = &config.ImageConfig{
			Input: "pixel_values", Size: 8,
			Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "out"}},
		}
		e := &ModelEntry{Name: "m", Dim: 4, cfg: cfg}
		_, err := e.buildImageResources(1)
		check(t, err)
	})
}

func TestCUDABatchedLayoutReportsEffectiveWorkers(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)
	orig := newRuntimeSession
	t.Cleanup(func() { newRuntimeSession = orig })
	var opens, closes atomic.Int64
	newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
		if opens.Add(1) != 1 {
			return nil, errors.New("unexpected reopen after successful CUDA probe")
		}
		return &poolCloseSession{closes: &closes}, nil
	}
	window := 5
	entry, err := LoadModel(config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean", Normalize: true,
		ExecutionProvider: "cuda", Workers: 3,
		Batching: config.BatchingConfig{Timeout: &window},
	}, "gpubatch")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	reg := New()
	reg.Add("gpubatch", entry)
	t.Cleanup(func() { _ = reg.Close() })
	if err := reg.Initialize("gpubatch"); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	layout, ok := entry.Layout()
	if !ok || layout.Source != "gpu" || layout.Workers != 1 {
		t.Fatalf("layout = %+v ok=%v, want gpu with 1 effective worker", layout, ok)
	}
	if got := entry.Pool.Stats().NumWorkers; got != 1 {
		t.Fatalf("pool workers = %d, want 1", got)
	}
	resp, err := entry.Pool.Embed([]string{"first", "second"})
	if err != nil || resp.Err != nil || len(resp.Embeddings) != 2 || closes.Load() != 0 {
		t.Fatalf("serving after probe: err=%v response=%v rows=%d closes=%d", err, resp.Err, len(resp.Embeddings), closes.Load())
	}
	if err := reg.Close(); err != nil || closes.Load() != 1 {
		t.Fatalf("closing warmed session: err=%v closes=%d", err, closes.Load())
	}
}

func TestCUDAScriptAndImageSizingHonorOverrides(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)

	origNamed := newNamedSession
	t.Cleanup(func() { newNamedSession = origNamed })

	t.Run("script defaults to one and honors explicit", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			workers int
			want    int
		}{{"default", 0, 1}, {"explicit", 2, 2}} {
			t.Run(tc.name, func(t *testing.T) {
				var seen onnx.ProviderConfig
				newNamedSession = func(_ []byte, _ string, _, _ []string, _, _, _ int, _ bool, provider onnx.ProviderConfig) (onnx.NamedSession, error) {
					seen = provider
					return &fakeNamedSession{}, nil
				}
				entry, err := LoadModel(config.ModelConfig{
					ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
					OutputTensor: "out", Pooling: "mean", ExecutionProvider: "cuda",
					ScriptWorkers: tc.workers,
				}, "gpu")
				if err != nil {
					t.Fatalf("LoadModel: %v", err)
				}
				t.Cleanup(func() { _ = entry.closeResources() })
				res, err := entry.ScriptResources()
				if err != nil {
					t.Fatalf("ScriptResources: %v", err)
				}
				if got := len(res.Sessions()); got != tc.want {
					t.Fatalf("script sessions = %d, want %d", got, tc.want)
				}
				if seen.Provider != onnx.ProviderCUDA {
					t.Fatalf("script session provider = %+v, want cuda", seen)
				}
			})
		}
	})

	t.Run("image defaults to one and honors explicit workers", func(t *testing.T) {
		origIn, origOut := imageGraphInputInfo, imageGraphOutputInfo
		imageGraphInputInfo = func(string) ([]onnx.InputInfo, error) {
			return []onnx.InputInfo{{Name: "pixel_values", Rank: 4, Dimensions: []int64{-1, 3, 8, 8}}}, nil
		}
		imageGraphOutputInfo = func(string) (map[string]onnx.OutputInfo, error) {
			return map[string]onnx.OutputInfo{"out": {Name: "out", Rank: 2, Dim: 4}}, nil
		}
		t.Cleanup(func() { imageGraphInputInfo, imageGraphOutputInfo = origIn, origOut })

		for _, tc := range []struct {
			name    string
			workers int
			want    int
		}{{"default", 0, 1}, {"explicit", 2, 2}} {
			t.Run(tc.name, func(t *testing.T) {
				var seen onnx.ProviderConfig
				newNamedSession = func(_ []byte, _ string, _, _ []string, _, _, _ int, _ bool, provider onnx.ProviderConfig) (onnx.NamedSession, error) {
					seen = provider
					return &fakeNamedSession{}, nil
				}
				entry, err := LoadModel(config.ModelConfig{
					ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
					ExecutionProvider: "cuda", Workers: tc.workers,
					Image: &config.ImageConfig{
						Input: "pixel_values", Size: 8,
						Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "out"}},
					},
				}, "gpu")
				if err != nil {
					t.Fatalf("LoadModel: %v", err)
				}
				t.Cleanup(func() { _ = entry.closeResources() })
				res, err := entry.ImageResources()
				if err != nil {
					t.Fatalf("ImageResources: %v", err)
				}
				if got := len(res.Sessions); got != tc.want {
					t.Fatalf("image sessions = %d, want %d", got, tc.want)
				}
				if seen.Provider != onnx.ProviderCUDA {
					t.Fatalf("image session provider = %+v, want cuda", seen)
				}
			})
		}
	})
}

func TestCUDABatchDeterminismTolerance(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)

	orig := newRuntimeSession
	t.Cleanup(func() { newRuntimeSession = orig })
	newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
		return &fakeSession{sensitive: true}, nil
	}

	run := func(t *testing.T, tolerance *float64) *ModelEntry {
		t.Helper()
		one := 1
		entry, err := LoadModel(config.ModelConfig{
			ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
			OutputTensor: "out", Pooling: "mean", ExecutionProvider: "cuda",
			BatchDeterminismTolerance: tolerance,
			Batching:                  config.BatchingConfig{Timeout: &one},
		}, "gpu")
		if err != nil {
			t.Fatalf("LoadModel: %v", err)
		}
		reg := New()
		reg.Add("gpu", entry)
		t.Cleanup(func() { _ = reg.Close() })
		if err := reg.Initialize("gpu"); err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		return entry
	}

	// fakeSession adds batchSize to every element. The two-row check
	// differs by one, but the wider CUDA check differs by seven.
	t.Run("drift only outside the two-row tolerance degrades", func(t *testing.T) {
		tol := 2.0
		entry := run(t, &tol)
		if entry.BatchDeterminism != "failed" || entry.BatchDeterminismReason != "dql_batch_dependence" || entry.Pool.Stats().BatchingTimeout != 0 {
			t.Fatalf("wider probe did not disable batching: %s/%s", entry.BatchDeterminism, entry.BatchDeterminismReason)
		}
	})

	t.Run("explicit tolerance accepts drift at the boundary", func(t *testing.T) {
		tol := 7.0
		entry := run(t, &tol)
		if entry.BatchDeterminism != "passed" {
			t.Fatalf("verdict = %q/%q, want passed", entry.BatchDeterminism, entry.BatchDeterminismReason)
		}
		if entry.Pool.Stats().BatchingTimeout != 1 {
			t.Fatalf("batching timeout = %d, want 1", entry.Pool.Stats().BatchingTimeout)
		}
	})

	t.Run("zero tolerance restores byte exact and degrades", func(t *testing.T) {
		zero := 0.0
		entry := run(t, &zero)
		if entry.BatchDeterminism != "failed" || entry.BatchDeterminismReason != "dql_batch_dependence" {
			t.Fatalf("verdict = %q/%q, want failed/dql_batch_dependence", entry.BatchDeterminism, entry.BatchDeterminismReason)
		}
		if entry.Pool.Stats().BatchingTimeout != 0 {
			t.Fatalf("batching timeout = %d, want 0 after degradation", entry.Pool.Stats().BatchingTimeout)
		}
	})
}

func TestCUDAPoolConstructionFailureClosesOpenedSessions(t *testing.T) {
	swapCUDA(t, func(int) error { return nil })
	stubPoolMeta(t)
	stubFakeTokenizer(t)
	onnxPath, tokPath := tempModelFiles(t)

	orig := newRuntimeSession
	t.Cleanup(func() { newRuntimeSession = orig })

	zero := 0
	cfg := config.ModelConfig{
		ONNX: onnxPath, Tokenizer: tokPath, Dim: 4, MaxLength: 16,
		OutputTensor: "out", Pooling: "mean", ExecutionProvider: "cuda", Workers: 2,
		Batching: config.BatchingConfig{Timeout: &zero},
	}

	t.Run("construction failure closes opened sessions", func(t *testing.T) {
		var creates, closes atomic.Int64
		newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
			if creates.Add(1) == 2 {
				return nil, errors.New("session open failed")
			}
			return &poolCloseSession{closes: &closes}, nil
		}
		entry, err := LoadModel(cfg, "gpu")
		if err != nil {
			t.Fatalf("LoadModel: %v", err)
		}
		reg := New()
		reg.Add("gpu", entry)
		t.Cleanup(func() { _ = reg.Close() })
		if err := reg.Initialize("gpu"); err == nil {
			t.Fatal("expected pool construction failure")
		}
		if got := closes.Load(); got != 1 {
			t.Fatalf("closed opened sessions = %d, want 1", got)
		}
	})

	t.Run("shutdown closes every session once", func(t *testing.T) {
		var closes atomic.Int64
		newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
			return &poolCloseSession{closes: &closes}, nil
		}
		entry, err := LoadModel(cfg, "gpu")
		if err != nil {
			t.Fatalf("LoadModel: %v", err)
		}
		reg := New()
		reg.Add("gpu", entry)
		if err := reg.Initialize("gpu"); err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		if err := reg.Close(); err != nil {
			t.Fatal(err)
		}
		if got := closes.Load(); got != 2 {
			t.Fatalf("close calls after shutdown = %d, want 2", got)
		}
	})
}

type poolCloseSession struct {
	fakeSession
	closes *atomic.Int64
}

func (s *poolCloseSession) Close() error {
	s.closes.Add(1)
	return nil
}
