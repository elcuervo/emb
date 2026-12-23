package onnx

import (
	"errors"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

type fakeProbeSession struct {
	run func(inputs, outputs []ort.Value) error
}

func (f *fakeProbeSession) Run(inputs, outputs []ort.Value) error {
	if f.run != nil {
		return f.run(inputs, outputs)
	}
	return nil
}

func (f *fakeProbeSession) Destroy() error { return nil }

func TestProbeCUDAProviderBranches(t *testing.T) {
	initORTForProviderTest(t)
	origOptions, origSession := newProbeOptions, newProbeSession
	origTensor, origOutput := newProbeTensor, newProbeOutputTensor
	origConfigEntry := addSessionConfigEntry
	t.Cleanup(func() {
		newProbeOptions, newProbeSession = origOptions, origSession
		newProbeTensor, newProbeOutputTensor = origTensor, origOutput
		addSessionConfigEntry = origConfigEntry
	})
	cpuOptions := func(t *testing.T) *ort.SessionOptions {
		t.Helper()
		opts, err := newSessionOptions(1, 1, ExecModeSequential, true, ProviderConfig{Provider: ProviderCPU})
		if err != nil {
			t.Fatal(err)
		}
		return opts
	}

	// Cover the default seam functions themselves.
	if opts, err := newProbeOptions(0); err == nil && opts != nil {
		_ = opts.Destroy()
	}
	opts := cpuOptions(t)
	if sess, err := newProbeSession(opts); err == nil && sess != nil {
		_ = sess.Destroy()
	}
	_ = opts.Destroy()
	if tensor, err := newProbeTensor(1); err == nil && tensor != nil {
		_ = tensor.Destroy()
	}
	if tensor, err := newProbeOutputTensor(); err == nil && tensor != nil {
		_ = tensor.Destroy()
	}

	boom := errors.New("boom")
	cases := []struct {
		name  string
		setup func(t *testing.T)
		want  string
	}{
		{
			name: "options error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return nil, boom }
			},
			want: "unavailable",
		},
		{
			name: "config entry error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = func(*ort.SessionOptions, string, string) error { return boom }
			},
			want: "configuring CUDA probe",
		},
		{
			name: "session error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return nil, boom }
			},
			want: "unavailable",
		},
		{
			name: "x tensor error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return &fakeProbeSession{}, nil }
				newProbeTensor = func(float32) (*ort.Tensor[float32], error) { return nil, boom }
			},
			want: "input",
		},
		{
			name: "y tensor error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return &fakeProbeSession{}, nil }
				calls := 0
				newProbeTensor = func(v float32) (*ort.Tensor[float32], error) {
					calls++
					if calls == 2 {
						return nil, boom
					}
					return origTensor(v)
				}
			},
			want: "input",
		},
		{
			name: "output tensor error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return &fakeProbeSession{}, nil }
				newProbeTensor = origTensor
				newProbeOutputTensor = func() (*ort.Tensor[float32], error) { return nil, boom }
			},
			want: "output",
		},
		{
			name: "run error",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeTensor = origTensor
				newProbeOutputTensor = origOutput
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) {
					return &fakeProbeSession{run: func([]ort.Value, []ort.Value) error { return boom }}, nil
				}
			},
			want: "unavailable",
		},
		{
			name: "wrong output",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeTensor = origTensor
				newProbeOutputTensor = origOutput
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return &fakeProbeSession{}, nil }
			},
			want: "probe output",
		},
		{
			name: "success",
			setup: func(t *testing.T) {
				newProbeOptions = func(int) (*ort.SessionOptions, error) { return cpuOptions(t), nil }
				addSessionConfigEntry = origConfigEntry
				newProbeTensor = origTensor
				newProbeOutputTensor = func() (*ort.Tensor[float32], error) {
					return ort.NewTensor(ort.NewShape(1), []float32{3})
				}
				newProbeSession = func(*ort.SessionOptions) (cudaProbeSession, error) { return &fakeProbeSession{}, nil }
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newProbeOptions, newProbeSession = origOptions, origSession
			newProbeTensor, newProbeOutputTensor = origTensor, origOutput
			addSessionConfigEntry = origConfigEntry
			tc.setup(t)
			err := probeCUDAProvider(0)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("probe error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("probe error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestApplyExecutionProviderBranches(t *testing.T) {
	origFactory := newCUDAProviderOptionsRaw
	origUpdate, origAppend := updateCUDAProviderOptions, appendExecutionProviderCUDA
	t.Cleanup(func() {
		newCUDAProviderOptionsRaw = origFactory
		updateCUDAProviderOptions, appendExecutionProviderCUDA = origUpdate, origAppend
	})
	newCUDAProviderOptionsRaw = func() (*ort.CUDAProviderOptions, error) {
		return new(ort.CUDAProviderOptions), nil
	}
	boom := errors.New("boom")
	t.Run("update error", func(t *testing.T) {
		updateCUDAProviderOptions = func(*ort.CUDAProviderOptions, map[string]string) error { return boom }
		appendExecutionProviderCUDA = func(*ort.SessionOptions, *ort.CUDAProviderOptions) error { return nil }
		err := applyExecutionProvider(nil, ProviderConfig{Provider: ProviderCUDA, DeviceID: 1})
		if !errors.Is(err, ErrProviderConfig) || !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped update error", err)
		}
	})
	t.Run("append error", func(t *testing.T) {
		updateCUDAProviderOptions = func(*ort.CUDAProviderOptions, map[string]string) error { return nil }
		appendExecutionProviderCUDA = func(*ort.SessionOptions, *ort.CUDAProviderOptions) error { return boom }
		err := applyExecutionProvider(nil, ProviderConfig{Provider: ProviderCUDA, DeviceID: 2})
		if !errors.Is(err, ErrProviderConfig) || !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped append error", err)
		}
	})
	t.Run("success", func(t *testing.T) {
		var options map[string]string
		updateCUDAProviderOptions = func(_ *ort.CUDAProviderOptions, values map[string]string) error {
			options = values
			return nil
		}
		appendExecutionProviderCUDA = func(*ort.SessionOptions, *ort.CUDAProviderOptions) error {
			if options["device_id"] != "3" || options["use_tf32"] != "0" {
				t.Fatalf("CUDA options before append = %v, want device 3 without TF32", options)
			}
			return nil
		}
		if err := applyExecutionProvider(nil, ProviderConfig{Provider: ProviderCUDA, DeviceID: 3}); err != nil {
			t.Fatalf("apply error = %v", err)
		}
	})
}
