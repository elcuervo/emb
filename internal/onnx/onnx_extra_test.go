package onnx

import (
	"context"
	"errors"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

type fakePlainSession struct {
	ran bool
	err error
}

func (f *fakePlainSession) Run(_, _ []int64, _, _, _ int) ([]float32, error) {
	f.ran = true
	return nil, f.err
}
func (f *fakePlainSession) Close() error { return nil }

type fakeContextSession struct {
	ran bool
	err error
}

func (f *fakeContextSession) Run(_, _ []int64, _, _, _ int) ([]float32, error) {
	return nil, errors.New("plain Run must not be used for a ContextSession")
}
func (f *fakeContextSession) Close() error { return nil }
func (f *fakeContextSession) RunContext(_ context.Context, _, _ []int64, _, _, _ int) ([]float32, error) {
	f.ran = true
	return nil, f.err
}

// ownORT initializes the runtime for this test and tears it down after, so
// sibling tests that expect to initialize it themselves are not skipped.
func ownORT(t *testing.T) {
	t.Helper()
	if err := InitEnvironment(""); err != nil {
		t.Skipf("onnx runtime unavailable: %v", err)
	}
	t.Cleanup(func() { _ = DestroyEnvironment() })
}

func TestRunContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	plain := &fakePlainSession{}
	if _, err := RunContext(ctx, plain, nil, nil, 1, 1, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled err = %v, want context.Canceled", err)
	}
	if plain.ran {
		t.Fatal("cancelled context still ran the session")
	}

	if _, err := RunContext(context.Background(), plain, nil, nil, 1, 1, 1); err != nil {
		t.Fatal(err)
	}
	if !plain.ran {
		t.Fatal("plain session was not run")
	}

	cs := &fakeContextSession{}
	boom := errors.New("boom")
	cs.err = boom
	if _, err := RunContext(context.Background(), cs, nil, nil, 1, 1, 1); !errors.Is(err, boom) {
		t.Fatalf("context-session err = %v, want boom", err)
	}
	if !cs.ran {
		t.Fatal("context session was not run")
	}
}

func TestNamedTensorValueErrors(t *testing.T) {
	if _, err := namedTensorValue(NamedTensor{Name: "f", Shape: []int64{2}, DType: TensorFloat32, Float: []float32{1}}); err == nil || !strings.Contains(err.Error(), "float32") {
		t.Fatalf("float err = %v", err)
	}
	if _, err := namedTensorValue(NamedTensor{Name: "b", Shape: []int64{2}, DType: TensorBool, Bool: []bool{true}}); err == nil || !strings.Contains(err.Error(), "bool") {
		t.Fatalf("bool err = %v", err)
	}
	if _, err := namedTensorValue(NamedTensor{Name: "x", DType: TensorType(99)}); err == nil || !strings.Contains(err.Error(), "unsupported dtype") {
		t.Fatalf("dtype err = %v", err)
	}
}

func TestNamedInputValueCounts(t *testing.T) {
	created, released := NamedInputValueCounts()
	if created < released {
		t.Fatalf("created %d < released %d", created, released)
	}
}

func TestNamedTensorFromValueTypes(t *testing.T) {
	ownORT(t)

	ints, err := ort.NewTensor(ort.NewShape(2), []int64{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	defer ints.Destroy()
	got, err := namedTensorFromValue("i", ints)
	if err != nil {
		t.Fatal(err)
	}
	if got.DType != TensorInt64 || len(got.Int64) != 2 || got.Int64[1] != 2 || len(got.Shape) != 1 || got.Shape[0] != 2 {
		t.Fatalf("int64 output = %+v", got)
	}

	bools, err := ort.NewTensor(ort.NewShape(1), []bool{true})
	if err != nil {
		t.Fatal(err)
	}
	defer bools.Destroy()
	got, err = namedTensorFromValue("b", bools)
	if err != nil {
		t.Fatal(err)
	}
	if got.DType != TensorBool || len(got.Bool) != 1 || !got.Bool[0] {
		t.Fatalf("bool output = %+v", got)
	}

	// float64 is not one of the named path's supported output types.
	bad, err := ort.NewTensor(ort.NewShape(1), []float64{1})
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Destroy()
	if _, err := namedTensorFromValue("x", bad); err == nil || !strings.Contains(err.Error(), "unsupported tensor type") {
		t.Fatalf("unsupported err = %v", err)
	}
}

func TestNewNamedRuntimeSessionOptionError(t *testing.T) {
	orig := newSessionOptionsRaw
	defer func() { newSessionOptionsRaw = orig }()
	boom := errors.New("boom")
	newSessionOptionsRaw = func() (*ort.SessionOptions, error) { return nil, boom }

	if _, err := NewNamedRuntimeSessionFromBytes(nil, "", nil, nil, 1, 1, ExecModeSequential, true, ProviderConfig{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestNewNamedRuntimeSessionExternalInitializerError(t *testing.T) {
	ownORT(t)
	orig := addSessionConfigEntry
	defer func() { addSessionConfigEntry = orig }()
	boom := errors.New("boom")
	addSessionConfigEntry = func(*ort.SessionOptions, string, string) error { return boom }

	if _, err := NewNamedRuntimeSessionFromBytes(nil, "/models/m/model.onnx", nil, nil, 1, 1, ExecModeSequential, true, ProviderConfig{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func namedSessionForRun(t *testing.T) *NamedRuntimeSession {
	t.Helper()
	data := namedTestModel(t)
	inputNames, outNames := namedTestInputs(t)
	sess, err := NewNamedRuntimeSessionFromBytes(data, "", inputNames, outNames, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatalf("creating named session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func TestRunNamedSessionRunError(t *testing.T) {
	ownORT(t)
	sess := namedSessionForRun(t)

	// Right element counts, wrong rank: the graph rejects the shapes at Run.
	inputs := make([]NamedTensor, 0, len(sess.inputNames))
	for _, name := range sess.inputNames {
		inputs = append(inputs, NamedTensor{Name: name, Shape: []int64{1}, DType: TensorInt64, Int64: []int64{1}})
	}
	if _, err := sess.RunNamed(inputs); err == nil || !strings.Contains(err.Error(), "onnx run") {
		t.Fatalf("err = %v, want an onnx run error", err)
	}
}

func TestRunNamedOutputConversionError(t *testing.T) {
	ownORT(t)
	sess := namedSessionForRun(t)

	orig := namedOutputFromValue
	defer func() { namedOutputFromValue = orig }()
	boom := errors.New("boom")
	namedOutputFromValue = func(string, ort.Value) (NamedTensor, error) { return NamedTensor{}, boom }

	inputs := make([]NamedTensor, 0, len(sess.inputNames))
	for _, name := range sess.inputNames {
		shape := []int64{1, 1}
		inputs = append(inputs, NamedTensor{Name: name, Shape: shape, DType: TensorInt64, Int64: []int64{1}})
	}
	if _, err := sess.RunNamed(inputs); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}
