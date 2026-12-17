package onnx

import (
	"errors"
	"fmt"
	"strconv"

	ort "github.com/yalue/onnxruntime_go"
)

// Provider identifies an ONNX Runtime execution provider.
type Provider string

const (
	// ProviderAuto resolves to CUDA when a usable CUDA provider and device
	// exist, otherwise to CPU.
	ProviderAuto Provider = "auto"
	// ProviderCPU is the CPU execution provider.
	ProviderCPU Provider = "cpu"
	// ProviderCUDA is the CUDA execution provider.
	ProviderCUDA Provider = "cuda"
)

// ProviderConfig is the resolved execution-provider configuration applied to
// sessions. Provider is always CPU or CUDA (never auto). DeviceID is the CUDA
// device id and is ignored when Provider is CPU.
type ProviderConfig struct {
	Provider Provider
	DeviceID int
}

// ProviderResolution records how a configured provider resolved, including the
// human-readable reason reported in logs and EMB.INFO.
type ProviderResolution struct {
	Configured Provider
	Resolved   ProviderConfig
	Reason     string
}

// CUDAProviderAvailable reports whether a CUDA execution provider can be
// initialized for deviceID. It is a package variable so tests can simulate an
// available, unavailable, or failing device without a GPU.
var CUDAProviderAvailable = func(deviceID int) error {
	return cudaProviderAvailable(deviceID)
}

// cudaProviderAvailable is the inner seam for tests in this package.
var cudaProviderAvailable = probeCUDAProvider

// probeCUDAProvider creates CUDA provider options, applies device_id, and
// attaches them to temporary session options. It needs no model and never
// creates a session; options are destroyed before returning.
func probeCUDAProvider(deviceID int) error {
	cudaOpts, err := newCUDAProviderOptionsRaw()
	if err != nil {
		return fmt.Errorf("CUDA execution provider unavailable: %w", err)
	}
	defer func() { _ = cudaOpts.Destroy() }()
	if err := cudaOpts.Update(map[string]string{"device_id": strconv.Itoa(deviceID)}); err != nil {
		return fmt.Errorf("CUDA device %d unavailable: %w", deviceID, err)
	}
	opts, err := newSessionOptionsRaw()
	if err != nil {
		return fmt.Errorf("creating session options for CUDA probe: %w", err)
	}
	defer func() { _ = opts.Destroy() }()
	if err := appendExecutionProviderCUDA(opts, cudaOpts); err != nil {
		return fmt.Errorf("CUDA execution provider unavailable on device %d: %w", deviceID, err)
	}
	return nil
}

// ResolveProvider resolves a configured provider (auto, cpu, or cuda) for
// deviceID. auto falls back to CPU with a recorded reason when cudaAvailable
// reports an error; explicit cuda returns an error naming the provider, device
// id, and underlying cause instead of falling back.
func ResolveProvider(configured string, deviceID int, cudaAvailable func(int) error) (ProviderResolution, error) {
	if configured == "" {
		configured = string(ProviderAuto)
	}
	switch Provider(configured) {
	case ProviderCPU:
		return ProviderResolution{
			Configured: ProviderCPU,
			Resolved:   ProviderConfig{Provider: ProviderCPU, DeviceID: deviceID},
			Reason:     "configured cpu",
		}, nil
	case ProviderCUDA:
		if err := cudaAvailable(deviceID); err != nil {
			return ProviderResolution{}, fmt.Errorf("execution_provider=cuda device=%d: %w", deviceID, err)
		}
		return ProviderResolution{
			Configured: ProviderCUDA,
			Resolved:   ProviderConfig{Provider: ProviderCUDA, DeviceID: deviceID},
			Reason:     fmt.Sprintf("cuda available on device %d", deviceID),
		}, nil
	case ProviderAuto:
		if err := cudaAvailable(deviceID); err != nil {
			return ProviderResolution{
				Configured: ProviderAuto,
				Resolved:   ProviderConfig{Provider: ProviderCPU, DeviceID: deviceID},
				Reason:     fmt.Sprintf("CUDA unavailable on device %d: %v", deviceID, err),
			}, nil
		}
		return ProviderResolution{
			Configured: ProviderAuto,
			Resolved:   ProviderConfig{Provider: ProviderCUDA, DeviceID: deviceID},
			Reason:     fmt.Sprintf("cuda available on device %d", deviceID),
		}, nil
	default:
		return ProviderResolution{}, fmt.Errorf("unknown execution_provider %q (want auto|cpu|cuda)", configured)
	}
}

// ErrProviderConfig reports a failure configuring a resolved provider on
// session options.
var ErrProviderConfig = errors.New("configuring execution provider")

// newCUDAProviderOptionsRaw and appendExecutionProviderCUDA are seams so the
// CUDA option-wiring failure and cleanup paths are testable without a GPU.
var newCUDAProviderOptionsRaw = ort.NewCUDAProviderOptions

var appendExecutionProviderCUDA = func(opts *ort.SessionOptions, cudaOpts *ort.CUDAProviderOptions) error {
	return opts.AppendExecutionProviderCUDA(cudaOpts)
}

// applyExecutionProvider attaches provider to opts. CPU is the zero-effect
// path; CUDA creates provider options, sets device_id, and appends the CUDA
// execution provider, always destroying the provider options afterward.
func applyExecutionProvider(opts *ort.SessionOptions, provider ProviderConfig) error {
	if provider.Provider != ProviderCUDA {
		return nil
	}
	cudaOpts, err := newCUDAProviderOptionsRaw()
	if err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	defer func() { _ = cudaOpts.Destroy() }()
	if err := cudaOpts.Update(map[string]string{"device_id": strconv.Itoa(provider.DeviceID)}); err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	if err := appendExecutionProviderCUDA(opts, cudaOpts); err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	return nil
}
