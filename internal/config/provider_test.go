package config

import (
	"strings"
	"testing"
)

func TestExecutionProviderConfigDefaults(t *testing.T) {
	path := writeExtraConfig(t, "models:\n  m:\n    onnx: ./model.onnx\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	m := cfg.Models["m"]
	if m.ExecutionProvider != "auto" {
		t.Fatalf("execution_provider = %q, want auto", m.ExecutionProvider)
	}
	if m.CUDADeviceID != 0 {
		t.Fatalf("cuda_device_id = %d, want 0", m.CUDADeviceID)
	}
	if m.BatchDeterminismTolerance != nil {
		t.Fatalf("batch_determinism_tolerance = %v, want unset", *m.BatchDeterminismTolerance)
	}
}

func TestExecutionProviderConfigParsesExplicitValues(t *testing.T) {
	path := writeExtraConfig(t, `models:
  m:
    onnx: ./text_model.onnx
    execution_provider: cuda
    cuda_device_id: 1
    batch_determinism_tolerance: 0.00001
    image:
      onnx: ./vision_model.onnx
      preset: siglip
      size: 224
      outputs:
        - name: embedding
          tensor: pooler_output
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	m := cfg.Models["m"]
	if m.ExecutionProvider != "cuda" || m.CUDADeviceID != 1 {
		t.Fatalf("provider/device = %q/%d, want cuda/1", m.ExecutionProvider, m.CUDADeviceID)
	}
	if m.BatchDeterminismTolerance == nil || *m.BatchDeterminismTolerance != 0.00001 {
		t.Fatalf("tolerance = %v, want 0.00001", m.BatchDeterminismTolerance)
	}
	if m.Image == nil || m.Image.ONNX != "./vision_model.onnx" {
		t.Fatalf("image.onnx = %+v, want ./vision_model.onnx", m.Image)
	}
}

func TestExecutionProviderConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"unknown provider", "execution_provider: metal", "execution_provider"},
		{"negative device", "cuda_device_id: -1", "cuda_device_id"},
		{"negative tolerance", "batch_determinism_tolerance: -0.1", "batch_determinism_tolerance"},
		{"nan tolerance", "batch_determinism_tolerance: .nan", "batch_determinism_tolerance"},
		{"oversized device", "cuda_device_id: 2147483648", "cuda_device_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeExtraConfig(t, "models:\n  m:\n    onnx: ./model.onnx\n    "+tc.yaml+"\n")
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `model "m"`) {
				t.Fatalf("err = %v, want model m naming %q", err, tc.want)
			}
		})
	}
}

func TestCLIExecutionProviderFlags(t *testing.T) {
	fc, err := ParseFlags([]string{
		"-model", "m", "-model-onnx", "./text.onnx",
		"-model-execution-provider", "cuda",
		"-model-cuda-device-id", "2",
		"-model-batch-determinism-tolerance", "0.001",
		"-model-image-onnx", "./vision.onnx",
		"-model-image-output", "embedding=pooler_output",
	})
	if err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	m := fc.Models["m"]
	if m.ExecutionProvider != "cuda" || m.CUDADeviceID != 2 {
		t.Fatalf("provider/device = %q/%d, want cuda/2", m.ExecutionProvider, m.CUDADeviceID)
	}
	if m.BatchDeterminismTolerance == nil || *m.BatchDeterminismTolerance != 0.001 {
		t.Fatalf("tolerance = %v, want 0.001", m.BatchDeterminismTolerance)
	}
	if m.Image == nil || m.Image.ONNX != "./vision.onnx" {
		t.Fatalf("image = %+v, want image.onnx ./vision.onnx", m.Image)
	}
	if len(m.Image.Outputs) != 1 || m.Image.Outputs[0].Name != "embedding" || m.Image.Outputs[0].Tensor != "pooler_output" {
		t.Fatalf("image outputs = %+v, want embedding=pooler_output", m.Image.Outputs)
	}
}

func TestCLIExecutionProviderDefaultsAndInvalid(t *testing.T) {
	fc, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx"})
	if err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	if got := fc.Models["m"].ExecutionProvider; got != "auto" {
		t.Fatalf("default provider = %q, want auto", got)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-execution-provider", "metal"}); err == nil || !strings.Contains(err.Error(), "execution_provider") {
		t.Fatalf("invalid provider err = %v", err)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-cuda-device-id", "-1"}); err == nil || !strings.Contains(err.Error(), "cuda_device_id") {
		t.Fatalf("negative device err = %v", err)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-cuda-device-id", "abc"}); err == nil || !strings.Contains(err.Error(), "model-cuda-device-id") {
		t.Fatalf("malformed device err = %v", err)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-batch-determinism-tolerance", "-0.1"}); err == nil || !strings.Contains(err.Error(), "batch_determinism_tolerance") {
		t.Fatalf("negative tolerance err = %v", err)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-image-output", "embedding"}); err == nil || !strings.Contains(err.Error(), "model-image-output") {
		t.Fatalf("malformed image-output err = %v", err)
	}
	if _, err := ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-batch-determinism-tolerance", "abc"}); err == nil || !strings.Contains(err.Error(), "model-batch-determinism-tolerance") {
		t.Fatalf("malformed tolerance err = %v", err)
	}
	if _, err := ParseFlags([]string{
		"-model", "m", "-model-onnx", "./m.onnx",
		"-model-image-output", "embedding=out",
		"-model-image-output", "embedding=out2",
	}); err == nil || !strings.Contains(err.Error(), "duplicate image output name") {
		t.Fatalf("duplicate image-output err = %v", err)
	}
	// The flag creates the image block when -model-image-onnx is absent.
	fc, err = ParseFlags([]string{"-model", "m", "-model-onnx", "./m.onnx", "-model-image-output", "embedding=out"})
	if err != nil {
		t.Fatalf("ParseFlags image output only: %v", err)
	}
	if img := fc.Models["m"].Image; img == nil || len(img.Outputs) != 1 || img.Outputs[0].Name != "embedding" {
		t.Fatalf("image block = %+v, want one output", img)
	}
}

func TestConfigValidateChecksModelProvider(t *testing.T) {
	cfg := &Config{Models: map[string]ModelConfig{"m": {ONNX: "model.onnx", ExecutionProvider: "metal"}}}
	if err := cfg.validate(); err == nil || !strings.Contains(err.Error(), `model "m"`) || !strings.Contains(err.Error(), "execution_provider") {
		t.Fatalf("validate err = %v, want model provider rejection", err)
	}
}

func TestEffectiveBatchDeterminismTolerance(t *testing.T) {
	zero := 0.0
	small := 0.01
	cases := []struct {
		name     string
		provider string
		cfg      *float64
		want     float64
	}{
		{"cpu unset", "cpu", nil, 0},
		{"cpu explicit ignored", "cpu", &small, 0},
		{"cpu explicit zero", "cpu", &zero, 0},
		{"cuda unset", "cuda", nil, DefaultCUDABatchDeterminismTolerance},
		{"cuda explicit", "cuda", &small, small},
		{"cuda explicit zero", "cuda", &zero, 0},
		{"auto unset", "auto", nil, DefaultCUDABatchDeterminismTolerance},
		{"auto explicit zero", "auto", &zero, 0},
		{"empty unset", "", nil, DefaultCUDABatchDeterminismTolerance},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveBatchDeterminismTolerance(tc.provider, tc.cfg); got != tc.want {
				t.Fatalf("tolerance(%q, %v) = %g, want %g", tc.provider, tc.cfg, got, tc.want)
			}
		})
	}
	if got := (ModelConfig{}).EffectiveExecutionProvider(); got != "auto" {
		t.Fatalf("EffectiveExecutionProvider = %q, want auto", got)
	}
	if got := (ModelConfig{ExecutionProvider: "cpu"}).EffectiveExecutionProvider(); got != "cpu" {
		t.Fatalf("EffectiveExecutionProvider = %q, want cpu", got)
	}
}
