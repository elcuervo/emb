package onnx

import (
	"fmt"
	"sync"
	"sync/atomic"

	ort "github.com/yalue/onnxruntime_go"
)

// TensorType identifies the element type of a NamedTensor.
type TensorType int

const (
	// TensorInt64 is a signed 64-bit integer tensor (ONNX int64).
	TensorInt64 TensorType = iota
	// TensorFloat32 is a single-precision float tensor (ONNX float).
	TensorFloat32
	// TensorBool is a boolean tensor (ONNX bool), used by graphs like Laya's
	// whose marker_mask input is a bool tensor.
	TensorBool
)

// NamedTensor is a typed tensor with an explicit shape, addressed by name.
// Exactly one of Int64, Float, or Bool holds the data, matching DType.
type NamedTensor struct {
	Name  string
	Shape []int64
	DType TensorType
	Int64 []int64
	Float []float32
	Bool  []bool
}

func (t NamedTensor) elementCount() int {
	n := 1
	for _, d := range t.Shape {
		n *= int(d)
	}
	return n
}

// NamedSession is the generic multi-tensor session contract used by the
// scripted-model path (see NamedRuntimeSession). The embedding pipeline's
// narrow Session remains separate.
type NamedSession interface {
	RunNamed(inputs []NamedTensor) (map[string]NamedTensor, error)
	Close() error
}

// NamedRuntimeSession is a generic ONNX session that runs arbitrary named
// input/output tensor sets, distinct from the pooled RuntimeSession used by
// the embedding pipeline. ORT sessions are safe for concurrent Run calls, so a
// session supports concurrent callers (bounded by
// script_callers_per_session); outputs are allocated per call.
//
// Ownership: the session owns the ORT session handle, released by Close
// (idempotent). Callers must not Close while a Run is in flight (the registry
// drains evaluations before closing).
type NamedRuntimeSession struct {
	session    *ort.DynamicAdvancedSession
	inputNames []string
	outNames   []string
	closeOnce  sync.Once
	closeErr   error
}

// NewNamedRuntimeSessionFromBytes opens a scripted-model session from ONNX
// bytes. The intra/inter-op thread and execution-mode options mirror
// NewRuntimeSessionFromBytes. allowSpinning maps to ORT
// session.intra_op.allow_spinning. modelPath is the file the bytes came from
// (or "" for inline test bytes); its directory is where ORT resolves external
// initializers, so a graph whose weights live in a sidecar loads independently
// of the working directory. provider is the resolved execution provider
// applied to the session options.
func NewNamedRuntimeSessionFromBytes(data []byte, modelPath string, inputNames, outputNames []string, intraOpThreads, interOpThreads int, execMode int, allowSpinning bool, provider ProviderConfig) (*NamedRuntimeSession, error) {
	opts, err := newSessionOptions(intraOpThreads, interOpThreads, execMode, allowSpinning, provider)
	if err != nil {
		return nil, err
	}
	defer func() { _ = opts.Destroy() }()
	if err := applyExternalInitializersFolder(opts, modelPath); err != nil {
		return nil, err
	}

	session, err := ort.NewDynamicAdvancedSessionWithONNXData(data, inputNames, outputNames, opts)
	if err != nil {
		return nil, sessionCreateError(modelPath, err)
	}
	return &NamedRuntimeSession{
		session:    session,
		inputNames: inputNames,
		outNames:   outputNames,
	}, nil
}

// RunNamed runs the session with the given named inputs (matched by name
// against the graph's registered inputs, order-independent) and returns every
// registered output keyed by name. An input the graph declares that the caller
// does not supply is an error, as is a duplicated name; a name the graph does
// not declare is ignored, so it surfaces as the missing input it displaced.
// Outputs are allocated per call, so concurrent callers do not share buffers.
func (s *NamedRuntimeSession) RunNamed(inputs []NamedTensor) (map[string]NamedTensor, error) {
	byName := make(map[string]NamedTensor, len(inputs))
	for _, in := range inputs {
		if _, dup := byName[in.Name]; dup {
			return nil, fmt.Errorf("duplicate input %q", in.Name)
		}
		byName[in.Name] = in
	}

	values := make([]ort.Value, len(s.inputNames))
	// Registered before the first value is built so every early return below
	// releases what the earlier iterations created: a duplicate input name, an
	// input the graph declares but the caller did not supply, or a spec that
	// fails namedTensorValue validation. Slots the loop never filled stay nil
	// and the release path skips them.
	defer releaseNamedInputValues(values)

	for i, name := range s.inputNames {
		in, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("missing input %q", name)
		}
		v, err := namedTensorValue(in)
		if err != nil {
			return nil, err
		}
		values[i] = v
		namedInputValuesCreated.Add(1)
	}

	outputs := make([]ort.Value, len(s.outNames))
	if err := s.session.Run(values, outputs); err != nil {
		destroyValues(outputs)
		return nil, fmt.Errorf("onnx run: %w", err)
	}
	defer destroyValues(outputs)

	result := make(map[string]NamedTensor, len(s.outNames))
	for i, name := range s.outNames {
		t, err := namedOutputFromValue(name, outputs[i])
		if err != nil {
			return nil, err
		}
		result[name] = t
	}
	return result, nil
}

// destroyValue releases one ORT value. It is a package var so the release path
// can be tested with counting fakes without an ONNX environment.
var destroyValue = func(v ort.Value) { _ = v.Destroy() }

func destroyValues(values []ort.Value) {
	for _, v := range values {
		if v != nil {
			destroyValue(v)
		}
	}
}

// Named-input value accounting. A run that fails while assembling its inputs
// abandons ORT-owned allocations, which a Go heap probe cannot see and an RSS
// sample cannot separate from allocator churn; the scripted leak gate asserts
// instead that the input path released exactly what it created.
var (
	namedInputValuesCreated  atomic.Int64
	namedInputValuesReleased atomic.Int64
)

// NamedInputValueCounts reports how many ORT input values the named path has
// created and released since process start. It is a test-only seam — the
// scripted leak gate counts created-but-never-released values with it, which is
// exactly the leak — and production never calls it.
func NamedInputValueCounts() (created, released int64) {
	return namedInputValuesCreated.Load(), namedInputValuesReleased.Load()
}

// releaseNamedInputValues releases the values one run's input assembly built,
// counting them so the leak gate can prove a failed run destroyed what it made.
func releaseNamedInputValues(values []ort.Value) {
	for _, v := range values {
		if v != nil {
			destroyValue(v)
			namedInputValuesReleased.Add(1)
		}
	}
}

func (s *NamedRuntimeSession) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.session.Destroy()
	})
	return s.closeErr
}

func namedTensorValue(t NamedTensor) (ort.Value, error) {
	shape := ort.NewShape(t.Shape...)
	switch t.DType {
	case TensorInt64:
		if len(t.Int64) != t.elementCount() {
			return nil, fmt.Errorf("input %q: expected %d int64 elements, got %d", t.Name, t.elementCount(), len(t.Int64))
		}
		return ort.NewTensor(shape, t.Int64)
	case TensorFloat32:
		if len(t.Float) != t.elementCount() {
			return nil, fmt.Errorf("input %q: expected %d float32 elements, got %d", t.Name, t.elementCount(), len(t.Float))
		}
		return ort.NewTensor(shape, t.Float)
	case TensorBool:
		if len(t.Bool) != t.elementCount() {
			return nil, fmt.Errorf("input %q: expected %d bool elements, got %d", t.Name, t.elementCount(), len(t.Bool))
		}
		return ort.NewTensor(shape, t.Bool)
	default:
		return nil, fmt.Errorf("input %q: unsupported dtype %d", t.Name, t.DType)
	}
}

// namedOutputFromValue converts one ORT output; a package var so RunNamed's
// conversion-failure path is testable without a graph emitting a type it does
// not support.
var namedOutputFromValue = namedTensorFromValue

// Only take ownership of outputs from nil slots in DynamicAdvancedSession.Run.
// onnxruntime_go v1.31.0's createTensorWithCData already copies each of these
// types into a fresh Go slice. GetShape clones the shape, and Destroy releases
// the handle without invalidating either slice. Preallocated or bound outputs
// would not give us the same ownership guarantee.
func namedTensorFromValue(name string, v ort.Value) (NamedTensor, error) {
	switch t := v.(type) {
	case *ort.Tensor[int64]:
		return NamedTensor{Name: name, Shape: t.GetShape(), DType: TensorInt64, Int64: t.GetData()}, nil
	case *ort.Tensor[float32]:
		return NamedTensor{Name: name, Shape: t.GetShape(), DType: TensorFloat32, Float: t.GetData()}, nil
	case *ort.Tensor[bool]:
		return NamedTensor{Name: name, Shape: t.GetShape(), DType: TensorBool, Bool: t.GetData()}, nil
	default:
		return NamedTensor{}, fmt.Errorf("output %q: unsupported tensor type %T", name, v)
	}
}
