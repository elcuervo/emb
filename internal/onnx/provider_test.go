package onnx

import (
	"errors"
	"os"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

func TestResolveProvider(t *testing.T) {
	ok := func(int) error { return nil }
	denied := func(device int) error { return errors.New("no CUDA device") }

	t.Run("cpu always resolves cpu", func(t *testing.T) {
		res, err := ResolveProvider("cpu", 1, func(int) error {
			t.Fatal("cpu must not probe CUDA")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != ProviderCPU || res.Configured != ProviderCPU {
			t.Fatalf("resolution = %+v, want cpu", res)
		}
	})

	t.Run("cuda resolves when available", func(t *testing.T) {
		res, err := ResolveProvider("cuda", 1, func(device int) error {
			if device != 1 {
				t.Fatalf("probed device %d, want 1", device)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != ProviderCUDA || res.Resolved.DeviceID != 1 {
			t.Fatalf("resolution = %+v, want cuda/1", res)
		}
	})

	t.Run("explicit cuda fails loudly", func(t *testing.T) {
		_, err := ResolveProvider("cuda", 2, denied)
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, want := range []string{"cuda", "device=2", "no CUDA device"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
		}
	})

	t.Run("auto selects cuda when available", func(t *testing.T) {
		res, err := ResolveProvider("auto", 0, ok)
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != ProviderCUDA {
			t.Fatalf("resolved = %+v, want cuda", res)
		}
	})

	t.Run("auto falls back to cpu with reason", func(t *testing.T) {
		res, err := ResolveProvider("", 0, denied)
		if err != nil {
			t.Fatal(err)
		}
		if res.Resolved.Provider != ProviderCPU {
			t.Fatalf("resolved = %+v, want cpu", res)
		}
		if !strings.Contains(res.Reason, "no CUDA device") {
			t.Fatalf("reason = %q, want the availability error", res.Reason)
		}
	})

	t.Run("unknown provider rejected", func(t *testing.T) {
		if _, err := ResolveProvider("metal", 0, ok); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestApplyExecutionProviderCUDAFailureNamesProviderAndDevice(t *testing.T) {
	orig := newCUDAProviderOptionsRaw
	t.Cleanup(func() { newCUDAProviderOptionsRaw = orig })
	boom := errors.New("cuda init failed")
	newCUDAProviderOptionsRaw = func() (*ort.CUDAProviderOptions, error) { return nil, boom }

	err := applyExecutionProvider(nil, ProviderConfig{Provider: ProviderCUDA, DeviceID: 3})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !errors.Is(err, ErrProviderConfig) || !errors.Is(err, boom) {
		t.Fatalf("err = %v, want ErrProviderConfig wrapping boom", err)
	}
	for _, want := range []string{"cuda", "device=3", "cuda init failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}

func TestApplyExecutionProviderCPUIgnoresCUDA(t *testing.T) {
	orig := newCUDAProviderOptionsRaw
	t.Cleanup(func() { newCUDAProviderOptionsRaw = orig })
	newCUDAProviderOptionsRaw = func() (*ort.CUDAProviderOptions, error) {
		t.Fatal("CPU provider must not create CUDA options")
		return nil, nil
	}
	if err := applyExecutionProvider(nil, ProviderConfig{Provider: ProviderCPU}); err != nil {
		t.Fatalf("CPU provider error = %v", err)
	}
}

func TestCUDAArchFormatting(t *testing.T) {
	cases := []struct {
		major, minor int
		want         string
	}{
		{7, 5, "sm_75"},
		{8, 6, "sm_86"},
		{9, 0, "sm_90"},
		{10, 0, "sm_100"},
		{12, 1, "sm_121"},
	}
	for _, tc := range cases {
		if got := CUDAArch(tc.major, tc.minor); got != tc.want {
			t.Errorf("CUDAArch(%d, %d) = %q, want %q", tc.major, tc.minor, got, tc.want)
		}
	}
}

// initORTForProviderTest initializes the ORT environment for this test and
// destroys it on cleanup, so later tests that call InitEnvironment directly
// are not skipped with "already initialized".
func initORTForProviderTest(t *testing.T) {
	t.Helper()
	err := InitEnvironment("")
	if err == nil {
		t.Cleanup(func() { _ = DestroyEnvironment() })
		return
	}
	if strings.Contains(err.Error(), "already been initialized") {
		return
	}
	t.Skipf("onnx runtime unavailable: %v", err)
}

func TestCUDAProbeModelRunsOnCPU(t *testing.T) {
	initORTForProviderTest(t)
	opts, err := newSessionOptions(1, 1, ExecModeSequential, true, ProviderConfig{Provider: ProviderCPU})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opts.Destroy() }()
	sess, err := ort.NewDynamicAdvancedSessionWithONNXData(cudaProbeModelBytes(), []string{"x", "y"}, []string{"z"}, opts)
	if err != nil {
		t.Fatalf("probe graph session: %v", err)
	}
	defer func() { _ = sess.Destroy() }()
	x, err := ort.NewTensor(ort.NewShape(1), []float32{1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Destroy() }()
	y, err := ort.NewTensor(ort.NewShape(1), []float32{2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = y.Destroy() }()
	out, err := ort.NewEmptyTensor[float32](ort.NewShape(1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Destroy() }()
	if err := sess.Run([]ort.Value{x, y}, []ort.Value{out}); err != nil {
		t.Fatalf("probe graph run: %v", err)
	}
	if got := out.GetData(); len(got) != 1 || got[0] != 3 {
		t.Fatalf("probe graph output = %v, want [3]", got)
	}
}

func TestSessionConstructorsPropagateCUDAFailure(t *testing.T) {
	initORTForProviderTest(t)
	orig := newCUDAProviderOptionsRaw
	t.Cleanup(func() { newCUDAProviderOptionsRaw = orig })
	boom := errors.New("no cuda driver")
	newCUDAProviderOptionsRaw = func() (*ort.CUDAProviderOptions, error) { return nil, boom }

	provider := ProviderConfig{Provider: ProviderCUDA, DeviceID: 1}
	if _, err := NewRuntimeSessionFromBytes(nil, "", nil, nil, 4, 2, 1, 1, ExecModeSequential, true, provider); err == nil || !strings.Contains(err.Error(), "device=1") {
		t.Fatalf("runtime session err = %v, want cuda device error", err)
	}
	if _, err := NewNamedRuntimeSessionFromBytes(nil, "", nil, nil, 1, 1, ExecModeSequential, true, provider); err == nil || !strings.Contains(err.Error(), "device=1") {
		t.Fatalf("named session err = %v, want cuda device error", err)
	}
}

// TestRuntimeSessionCUDAIntegration is skipped unless CUDA is usable on this
// host; on a GPU host it proves the provider actually opens a session and runs.
func TestRuntimeSessionCUDAIntegration(t *testing.T) {
	initORTForProviderTest(t)
	if err := CUDAProviderAvailable(0); err != nil {
		t.Skipf("CUDA unavailable: %v", err)
	}
	data, err := os.ReadFile("../../models/minilm/model.onnx")
	if err != nil {
		t.Skipf("test model not present: %v (run: just download-model)", err)
	}
	sess, err := NewRuntimeSessionFromBytes(data, "../../models/minilm/model.onnx",
		[]string{"input_ids", "attention_mask", "token_type_ids"},
		[]string{"last_hidden_state"}, 384, 3, 1, 2, ExecModeSequential, true,
		ProviderConfig{Provider: ProviderCUDA, DeviceID: 0})
	if err != nil {
		t.Fatalf("CUDA session creation: %v", err)
	}
	defer func() { _ = sess.Close() }()
	ids := []int64{101, 202, 203}
	mask := []int64{1, 1, 1}
	out, err := sess.Run(ids, mask, 1, len(ids), 384)
	if err != nil {
		t.Fatalf("CUDA run: %v", err)
	}
	if len(out) != 3*384 {
		t.Fatalf("output len = %d, want %d", len(out), 3*384)
	}
}
