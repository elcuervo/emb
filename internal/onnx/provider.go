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

type cudaProbeSession interface {
	Run(inputs, outputs []ort.Value) error
	Destroy() error
}

var (
	newProbeOptions = func(deviceID int) (*ort.SessionOptions, error) {
		return newSessionOptions(1, 1, ExecModeSequential, true, ProviderConfig{Provider: ProviderCUDA, DeviceID: deviceID})
	}
	newProbeSession = func(opts *ort.SessionOptions) (cudaProbeSession, error) {
		return ort.NewDynamicAdvancedSessionWithONNXData(cudaProbeModelBytes(), []string{"x", "y"}, []string{"z"}, opts)
	}
	newProbeTensor = func(v float32) (*ort.Tensor[float32], error) {
		return ort.NewTensor(ort.NewShape(1), []float32{v})
	}
	newProbeOutputTensor = func() (*ort.Tensor[float32], error) {
		return ort.NewEmptyTensor[float32](ort.NewShape(1))
	}
)

// probeCUDAProvider verifies that the CUDA execution provider can initialize
// and execute a kernel on deviceID. Session options alone only load the provider
// library: device id validation, CUDA/cuDNN runtime compatibility, and GPU
// architecture coverage (CUDA 13 packages ship SASS with no PTX fallback) are
// only proven by initializing a session and running a node on the device.
func probeCUDAProvider(deviceID int) error {
	opts, err := newProbeOptions(deviceID)
	if err != nil {
		return fmt.Errorf("CUDA execution provider unavailable on device %d: %w", deviceID, err)
	}
	defer func() { _ = opts.Destroy() }()
	// Fail session creation instead of silently falling back to the CPU EP.
	if err := addSessionConfigEntry(opts, "session.disable_cpu_ep_fallback", "1"); err != nil {
		return fmt.Errorf("configuring CUDA probe on device %d: %w", deviceID, err)
	}
	sess, err := newProbeSession(opts)
	if err != nil {
		return fmt.Errorf("CUDA execution provider unavailable on device %d: %w", deviceID, err)
	}
	defer func() { _ = sess.Destroy() }()

	x, err := newProbeTensor(1)
	if err != nil {
		return fmt.Errorf("CUDA probe input on device %d: %w", deviceID, err)
	}
	defer func() { _ = x.Destroy() }()
	y, err := newProbeTensor(2)
	if err != nil {
		return fmt.Errorf("CUDA probe input on device %d: %w", deviceID, err)
	}
	defer func() { _ = y.Destroy() }()
	out, err := newProbeOutputTensor()
	if err != nil {
		return fmt.Errorf("CUDA probe output on device %d: %w", deviceID, err)
	}
	defer func() { _ = out.Destroy() }()

	if err := sess.Run([]ort.Value{x, y}, []ort.Value{out}); err != nil {
		return fmt.Errorf("CUDA execution provider unavailable on device %d: %w", deviceID, err)
	}
	if got := out.GetData(); len(got) != 1 || got[0] != 3 {
		return fmt.Errorf("CUDA execution provider unavailable on device %d: probe output = %v, want [3]", deviceID, got)
	}
	return nil
}

// cudaProbeModelBytes returns a minimal ONNX graph (Add of two [1] float32
// inputs) used only to initialize and exercise the CUDA execution provider.
func cudaProbeModelBytes() []byte {
	varint := func(dst []byte, v uint64) []byte {
		// Every field number, length, and fixed value in this model is < 128.
		return append(dst, byte(v))
	}
	field := func(dst []byte, num, wire int) []byte {
		return varint(dst, uint64(num<<3|wire))
	}
	varintField := func(dst []byte, num int, v uint64) []byte {
		return varint(field(dst, num, 0), v)
	}
	bytesField := func(dst []byte, num int, b []byte) []byte {
		dst = field(dst, num, 2)
		dst = varint(dst, uint64(len(b)))
		return append(dst, b...)
	}
	stringField := func(dst []byte, num int, s string) []byte {
		return bytesField(dst, num, []byte(s))
	}
	valueInfo := func(name string) []byte {
		dim := varintField(nil, 1, 1)                 // Dimension.dim_value = 1
		shape := bytesField(nil, 1, dim)              // TensorShapeProto.dim
		tensorType := varintField(nil, 1, 1)          // Tensor.elem_type = FLOAT
		tensorType = bytesField(tensorType, 2, shape) // Tensor.shape
		typ := bytesField(nil, 1, tensorType)         // TypeProto.tensor_type
		out := stringField(nil, 1, name)
		return bytesField(out, 2, typ)
	}
	node := stringField(nil, 1, "x")
	node = stringField(node, 1, "y")
	node = stringField(node, 2, "z")
	node = stringField(node, 3, "probe_add")
	node = stringField(node, 4, "Add")

	graph := bytesField(nil, 1, node)
	graph = stringField(graph, 2, "cuda_probe")
	graph = bytesField(graph, 11, valueInfo("x"))
	graph = bytesField(graph, 11, valueInfo("y"))
	graph = bytesField(graph, 12, valueInfo("z"))

	model := varintField(nil, 1, 8)
	model = bytesField(model, 7, graph)
	opset := varintField(nil, 2, 17)
	return bytesField(model, 8, opset)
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

var updateCUDAProviderOptions = (*ort.CUDAProviderOptions).Update

var appendExecutionProviderCUDA = (*ort.SessionOptions).AppendExecutionProviderCUDA

// applyExecutionProvider attaches provider to opts. CPU is the zero-effect
// path. Disable TF32 in the CUDA provider rather than mutating process-wide
// NVIDIA settings: its reduced mantissa can exceed the batch tolerance on L4.
func applyExecutionProvider(opts *ort.SessionOptions, provider ProviderConfig) error {
	if provider.Provider != ProviderCUDA {
		return nil
	}
	cudaOpts, err := newCUDAProviderOptionsRaw()
	if err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	defer func() { _ = cudaOpts.Destroy() }()
	if err := updateCUDAProviderOptions(cudaOpts, map[string]string{
		"device_id": strconv.Itoa(provider.DeviceID),
		"use_tf32":  "0",
	}); err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	if err := appendExecutionProviderCUDA(opts, cudaOpts); err != nil {
		return fmt.Errorf("%w: execution_provider=cuda device=%d: %w", ErrProviderConfig, provider.DeviceID, err)
	}
	return nil
}
