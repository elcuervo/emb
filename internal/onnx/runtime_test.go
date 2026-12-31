package onnx

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ort "github.com/yalue/onnxruntime_go"
)

// TestRuntimeSessionFailedOutputCreationIsNotReused covers the reused-output
// requirement: when the session destroys its output tensor to re-create it for
// a new shape and that creation fails, the next run must create the tensor
// again rather than treat the destroyed one as still valid and hand out its
// slice. Exercise both allocating and rebinding the output buffer.
func TestRuntimeSessionFailedOutputCreationIsNotReused(t *testing.T) {
	if err := InitEnvironment(""); err != nil {
		t.Skipf("onnx runtime unavailable: %v", err)
	}
	defer func() { _ = DestroyEnvironment() }()

	data, err := os.ReadFile("../../models/minilm/model.onnx")
	if err != nil {
		t.Skipf("test model not present: %v (run: just download-model)", err)
	}

	sess, err := NewRuntimeSessionFromBytes(
		data, "",
		[]string{"input_ids", "attention_mask", "token_type_ids"},
		[]string{"last_hidden_state"},
		384, 3, 1, 2, ExecModeSequential, true, ProviderConfig{},
	)
	if err != nil {
		t.Skipf("session creation failed (model mismatch?): %v", err)
	}
	defer func() { _ = sess.Close() }()

	ids := func(n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = 101
		}
		return out
	}
	mask := func(n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = 1
		}
		return out
	}

	const seq = 4
	first, err := sess.Run(ids(seq), mask(seq), 1, seq, 384)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	firstCopy := make([]float32, len(first))
	copy(firstCopy, first)
	heldTensor := sess.outTensor

	for _, otherSeq := range []int{2, 8} {
		// Shrinking can reuse the backing slice; growing cannot.
		injected := errors.New("injected: output creation failed")
		realNew := newOutputTensor
		newOutputTensor = func(ort.Shape, []float32) (*ort.Tensor[float32], error) { return nil, injected }
		_, err := sess.Run(ids(otherSeq), mask(otherSeq), 1, otherSeq, 384)
		newOutputTensor = realNew
		if !errors.Is(err, injected) {
			t.Fatalf("run with a failing output creation = %v, want the injected error", err)
		}
		if sess.outTensor != nil || sess.outShape != nil || sess.outFlat != 0 {
			t.Fatalf("failed output creation retained tensor=%p shape=%v flat=%d", sess.outTensor, sess.outShape, sess.outFlat)
		}
		again, err := sess.Run(ids(seq), mask(seq), 1, seq, 384)
		if err != nil {
			t.Fatalf("run after the failed creation: %v", err)
		}
		if sess.outTensor == heldTensor || !slices.Equal(again, firstCopy) {
			t.Fatal("run after failed creation did not reproduce the data with a fresh tensor")
		}
		heldTensor = sess.outTensor
	}
}

func TestCPUWorkersKeepIndependentTensorsAndGraphLifetime(t *testing.T) {
	ensureORT(t)
	factory, err := NewRuntimeSessionFromBytes(namedTestModel(t), "",
		[]string{"input_ids", "attention_mask", "token_type_ids"}, []string{"last_hidden_state"},
		384, 3, 1, 1, ExecModeSequential, false, ProviderConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{101, 2023, 2003, 102, 0}
	mask := []int64{1, 1, 1, 1, 0}
	workers := make([]*RuntimeSession, 3)
	want := make([][]float32, len(workers))
	for i := range workers {
		n := i + 3
		out, err := factory.Run(ids[:n], mask[:n], 1, n, 384)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = slices.Clone(out)
		workers[i] = factory.NewCPUWorker()
	}
	if err := factory.Close(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, worker := range workers {
		wg.Go(func() {
			defer func() {
				if err := worker.Close(); err != nil {
					t.Error(err)
				}
			}()
			for round := range 6 {
				j := (i + round) % len(workers)
				n := j + 3
				out, err := worker.Run(ids[:n], mask[:n], 1, n, 384)
				if err != nil || !slices.Equal(out, want[j]) {
					t.Errorf("worker %d, length %d: output differs from serial, err=%v", i, n, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestRunShrinkAndRegrow(t *testing.T) {
	ensureORT(t)
	sess, err := NewRuntimeSessionFromBytes(namedTestModel(t), "",
		[]string{"input_ids", "attention_mask", "token_type_ids"}, []string{"last_hidden_state"},
		384, 3, 1, 2, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	ids := []int64{101, 2023, 2003, 102, 101, 2003, 102, 0}
	mask := []int64{1, 1, 1, 1, 1, 1, 1, 0}
	first, err := sess.Run(ids, mask, 2, 4, 384)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(first)
	clear(first)
	small, err := sess.Run(ids[4:], mask[4:], 1, 4, 384)
	if err != nil {
		t.Fatal(err)
	}
	if len(small) != 4*384 || cap(small) != len(small) {
		t.Fatalf("smaller result exposes old rows: len=%d cap=%d", len(small), cap(small))
	}
	again, err := sess.Run(ids, mask, 2, 4, 384)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again, want) {
		t.Fatal("regrowing the batch returned stale or incorrect output")
	}
}

func TestInputReshapeClearsShortTailsAndReleasesOutliers(t *testing.T) {
	ensureORT(t)
	s := newRuntimeSession(nil, []string{"input_ids", "attention_mask", "token_type_ids"}, 384, 3)
	defer s.destroyInputs()
	if _, err := s.ensureInputs([]int64{1, 2, 3, 4}, []int64{1, 1, 1, 1}, 2, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ensureInputs([]int64{9}, []int64{1}, 1, 4); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.inIDs.GetData(), []int64{9, 0, 0, 0}) ||
		!slices.Equal(s.inMask.GetData(), []int64{1, 0, 0, 0}) ||
		!slices.Equal(s.inTT.GetData(), []int64{0, 0, 0, 0}) {
		t.Fatal("input data leaked across a change of shape")
	}
	for _, n := range []int{maxInputElements + 1, 4} {
		if _, err := s.ensureInputs(nil, nil, 1, n); err != nil {
			t.Fatal(err)
		}
	}
	for _, tensor := range []*ort.Tensor[int64]{s.inIDs, s.inMask, s.inTT} {
		if cap(tensor.GetData()) > maxInputElements {
			t.Fatal("small request retained an oversized input buffer")
		}
	}
}

func TestLibraryCandidates(t *testing.T) {
	darwin := []string{"onnxruntime.dylib", "libonnxruntime.dylib", "libonnxruntime.1.dylib"}
	linux := []string{"onnxruntime.so", "libonnxruntime.so", "libonnxruntime.so.1"}
	cases := []struct {
		name   string
		goos   string
		exeDir string
		want   []string
	}{
		{"darwin name probes", "darwin", "", darwin},
		{"darwin prefers the executable directory", "darwin", "/opt/emb/bin", append([]string{
			filepath.Join("/opt/emb/bin", "onnxruntime.dylib"),
			filepath.Join("/opt/emb/bin", "libonnxruntime.dylib"),
			filepath.Join("/opt/emb/bin", "libonnxruntime.1.dylib")}, darwin...)},
		{"linux prefers the executable directory", "linux", "/opt/emb/bin", append([]string{
			filepath.Join("/opt/emb/bin", "onnxruntime.so"),
			filepath.Join("/opt/emb/bin", "libonnxruntime.so"),
			filepath.Join("/opt/emb/bin", "libonnxruntime.so.1")}, linux...)},
		{"unknown OS has no candidates", "windows", "/opt/emb/bin", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := libraryCandidates(tc.goos, tc.exeDir); !slices.Equal(got, tc.want) {
				t.Fatalf("libraryCandidates(%q, %q) = %v, want %v", tc.goos, tc.exeDir, got, tc.want)
			}
		})
	}
}

func TestExecutableDirFollowsSymlinks(t *testing.T) {
	realDir := t.TempDir()
	real := filepath.Join(realDir, "emb")
	if err := os.WriteFile(real, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "emb")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	orig := executablePath
	executablePath = func() (string, error) { return link, nil }
	t.Cleanup(func() { executablePath = orig })
	wantDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := executableDir(); got != wantDir {
		t.Fatalf("executableDir() = %q, want the symlink target's dir %q", got, wantDir)
	}
}

// fakeFileInfo is an os.FileInfo carrying only IsDir, so the -ort-lib probe
// runs through the stat seam without a filesystem.
type fakeFileInfo struct{ dir bool }

func (f fakeFileInfo) Name() string       { return "fake" }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return 0 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.dir }
func (f fakeFileInfo) Sys() any           { return nil }

func TestResolveLibPath(t *testing.T) {
	const dir = "/opt/ort/lib"
	// exists answers the stat seam with exactly these paths present.
	exists := func(paths ...string) func(string) (os.FileInfo, error) {
		return func(p string) (os.FileInfo, error) {
			for _, e := range paths {
				if p == e {
					return fakeFileInfo{dir: p == dir}, nil
				}
			}
			return nil, errors.New("not found")
		}
	}
	orig := statPath
	t.Cleanup(func() { statPath = orig })

	cases := []struct {
		name    string
		libPath string
		goos    string
		stat    func(string) (os.FileInfo, error)
		want    string
	}{
		{"directory resolves the first candidate", dir, "darwin",
			exists(dir, filepath.Join(dir, "onnxruntime.dylib"), filepath.Join(dir, "libonnxruntime.dylib")),
			filepath.Join(dir, "onnxruntime.dylib")},
		{"directory resolves a later candidate", dir, "linux",
			exists(dir, filepath.Join(dir, "libonnxruntime.so.1")),
			filepath.Join(dir, "libonnxruntime.so.1")},
		{"file path is used unchanged", "/opt/ort/lib/libonnxruntime.so", "linux",
			exists("/opt/ort/lib/libonnxruntime.so"), "/opt/ort/lib/libonnxruntime.so"},
		{"missing path is used unchanged", "/nope", "linux", exists(), "/nope"},
		{"unknown OS directory is used unchanged", dir, "windows", exists(dir), dir},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statPath = tc.stat
			got, err := resolveLibPath(tc.libPath, tc.goos)
			if err != nil {
				t.Fatalf("resolveLibPath(%q) = %q, %v", tc.libPath, got, err)
			}
			if got != tc.want {
				t.Fatalf("resolveLibPath(%q) = %q, want %q", tc.libPath, got, tc.want)
			}
		})
	}
}

// TestResolveLibPathNoCandidate pins the failure for a directory holding none
// of the platform's runtime names: it names the directory and the names tried.
func TestResolveLibPathNoCandidate(t *testing.T) {
	const dir = "/opt/ort/lib"
	orig := statPath
	t.Cleanup(func() { statPath = orig })
	statPath = func(p string) (os.FileInfo, error) {
		if p == dir {
			return fakeFileInfo{dir: true}, nil
		}
		return nil, errors.New("not found")
	}
	_, err := resolveLibPath(dir, "linux")
	if err == nil {
		t.Fatal("resolveLibPath accepted a directory with no runtime")
	}
	for _, want := range []string{dir, "onnxruntime.so", "libonnxruntime.so", "libonnxruntime.so.1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
}

// TestInitEnvironmentExpandsLibDir proves -ort-lib is handed to the ORT call as
// the library file, not the directory.
func TestInitEnvironmentExpandsLibDir(t *testing.T) {
	const dir = "/opt/ort/lib"
	file := filepath.Join(dir, "libonnxruntime.dylib")
	orig := statPath
	t.Cleanup(func() { statPath = orig })
	statPath = func(p string) (os.FileInfo, error) {
		switch p {
		case dir:
			return fakeFileInfo{dir: true}, nil
		case file:
			return fakeFileInfo{}, nil
		}
		return nil, errors.New("not found")
	}
	var path string
	if err := initEnvironment(dir, "darwin", "", func(p string) { path = p }, func() error { return nil }); err != nil {
		t.Fatalf("initEnvironment: %v", err)
	}
	if path != file {
		t.Fatalf("setPath(%q), want the resolved %q", path, file)
	}
}

func TestInitFirst(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name       string
		candidates []string
		fails      int
		wantErr    bool
		wantTries  int
	}{
		{"empty list", nil, 0, false, 0},
		{"first candidate succeeds", []string{"a", "b"}, 0, false, 1},
		{"second candidate succeeds", []string{"a", "b"}, 1, false, 2},
		{"all candidates fail", []string{"a", "b", "c"}, 9, true, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tries := 0
			err := initFirst(tc.candidates, func(string) error {
				tries++
				if tries <= tc.fails {
					return boom
				}
				return nil
			})
			if (err != nil) != tc.wantErr || tries != tc.wantTries {
				t.Fatalf("initFirst(%v) = %v after %d tries, want error=%v after %d", tc.candidates, err, tries, tc.wantErr, tc.wantTries)
			}
			if tc.wantErr && !errors.Is(err, boom) {
				t.Fatalf("initFirst error = %v, want the last probe error", err)
			}
		})
	}
}

func TestInitEnvironment(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name      string
		libPath   string
		goos      string
		exeDir    string
		initFails int
		wantPaths []string
		wantInits int
		wantErr   bool
	}{
		{"explicit library path", "/opt/ort/lib", "darwin", "", 0, []string{"/opt/ort/lib"}, 1, false},
		{"probe succeeds after a failure", "", "linux", "", 1, []string{"onnxruntime.so", "libonnxruntime.so"}, 2, false},
		{"all probes fail then the final init is tried", "", "linux", "", 9,
			[]string{"onnxruntime.so", "libonnxruntime.so", "libonnxruntime.so.1"}, 4, true},
		{"unknown OS goes straight to the final init", "", "windows", "", 1, nil, 1, true},
		{"darwin probes the executable directory first", "", "darwin", "/opt/emb/bin", 9,
			[]string{"/opt/emb/bin/onnxruntime.dylib", "/opt/emb/bin/libonnxruntime.dylib",
				"/opt/emb/bin/libonnxruntime.1.dylib", "onnxruntime.dylib", "libonnxruntime.dylib",
				"libonnxruntime.1.dylib"}, 7, true},
		{"explicit library path fails", "/opt/ort/lib", "darwin", "", 1, []string{"/opt/ort/lib"}, 1, true},
		{"probes fail then the final init succeeds", "", "linux", "", 3,
			[]string{"onnxruntime.so", "libonnxruntime.so", "libonnxruntime.so.1"}, 4, false},
		{"unknown OS final init succeeds", "", "windows", "", 0, nil, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			inits := 0
			err := initEnvironment(tc.libPath, tc.goos, tc.exeDir,
				func(p string) { paths = append(paths, p) },
				func() error {
					inits++
					if inits <= tc.initFails {
						return boom
					}
					return nil
				})
			if (err != nil) != tc.wantErr || inits != tc.wantInits || !slices.Equal(paths, tc.wantPaths) {
				t.Fatalf("initEnvironment = %v (err=%v), inits=%d paths=%v; want err=%v, inits=%d paths=%v",
					err, err, inits, paths, tc.wantErr, tc.wantInits, tc.wantPaths)
			}
		})
	}
}

// TestInitEnvironmentRejectsUnusableLibDir pins the -ort-lib failure: a
// directory holding no runtime must fail before any path is set or loaded.
func TestInitEnvironmentRejectsUnusableLibDir(t *testing.T) {
	const dir = "/opt/ort/lib"
	orig := statPath
	t.Cleanup(func() { statPath = orig })
	statPath = func(p string) (os.FileInfo, error) {
		if p == dir {
			return fakeFileInfo{dir: true}, nil
		}
		return nil, errors.New("not found")
	}
	err := initEnvironment(dir, "linux", "",
		func(string) { t.Error("setPath called for an unusable directory") },
		func() error { t.Error("init called for an unusable directory"); return nil })
	if err == nil {
		t.Fatal("initEnvironment accepted a directory with no runtime")
	}
}

func TestNewRuntimeSessionFromBytesErrors(t *testing.T) {
	boom := errors.New("boom")
	ensureORT(t)

	t.Run("session options", func(t *testing.T) {
		real := newSessionOptionsRaw
		newSessionOptionsRaw = func() (*ort.SessionOptions, error) { return nil, boom }
		t.Cleanup(func() { newSessionOptionsRaw = real })

		if _, err := NewRuntimeSessionFromBytes(nil, "", nil, nil, 1, 3, 1, 1, ExecModeSequential, true, ProviderConfig{}); !errors.Is(err, boom) {
			t.Fatalf("options failure = %v, want the injected error", err)
		}
	})

	t.Run("external initializers folder", func(t *testing.T) {
		real := addSessionConfigEntry
		addSessionConfigEntry = func(*ort.SessionOptions, string, string) error { return boom }
		t.Cleanup(func() { addSessionConfigEntry = real })

		_, err := NewRuntimeSessionFromBytes(nil, "/models/x/model.onnx", nil, nil, 1, 3, 1, 1, ExecModeSequential, true, ProviderConfig{})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), `setting external initializers folder "/models/x"`) {
			t.Fatalf("folder failure = %v, want the injected error naming the folder", err)
		}
	})

	t.Run("session creation names the model", func(t *testing.T) {
		_, err := NewRuntimeSessionFromBytes([]byte("not onnx"), "/models/x/model.onnx", []string{"x"}, []string{"y"}, 4, 2, 1, 1, ExecModeSequential, true, ProviderConfig{})
		if err == nil || !strings.Contains(err.Error(), "/models/x") || !strings.Contains(err.Error(), "/models/x:") && !strings.Contains(err.Error(), "/models/x\"") {
			t.Fatalf("session failure = %v, want the model path named", err)
		}
	})

	t.Run("inline bytes session creation", func(t *testing.T) {
		_, err := NewRuntimeSessionFromBytes([]byte("not onnx"), "", []string{"x"}, []string{"y"}, 4, 2, 1, 1, ExecModeSequential, true, ProviderConfig{})
		if err == nil || !strings.Contains(err.Error(), "creating session:") {
			t.Fatalf("inline session failure = %v, want a creating-session error", err)
		}
	})
}

func TestNewSessionOptionsDefaults(t *testing.T) {
	ensureORT(t)
	for _, mode := range []int{ExecModeSequential, ExecModeParallel} {
		opts, err := newSessionOptions(0, 0, mode, true, ProviderConfig{})
		if err != nil {
			t.Fatalf("newSessionOptions(mode %d): %v", mode, err)
		}
		if err := opts.Destroy(); err != nil {
			t.Fatalf("destroying options: %v", err)
		}
	}
}

func TestRunInputTensorErrors(t *testing.T) {
	boom := errors.New("boom")
	sessionWith := func(inputs ...string) *RuntimeSession { return newRuntimeSession(nil, inputs, 4, 3) }

	cases := []struct {
		name     string
		session  *RuntimeSession
		failCall int
		want     string
	}{
		{"input_ids", sessionWith("input_ids"), 1, "creating input_ids tensor"},
		{"attention_mask", sessionWith("input_ids", "attention_mask"), 2, "creating attention_mask tensor"},
		{"token_type_ids", sessionWith("input_ids", "token_type_ids"), 2, "creating token_type_ids tensor"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			real := newInt64Tensor
			calls := 0
			newInt64Tensor = func(ort.Shape, []int64) (*ort.Tensor[int64], error) {
				calls++
				if calls == tc.failCall {
					return nil, boom
				}
				return real(ort.NewShape(1, 4), make([]int64, 4))
			}
			t.Cleanup(func() { newInt64Tensor = real })

			_, err := tc.session.Run(make([]int64, 4), make([]int64, 4), 1, 4, 4)
			if !errors.Is(err, boom) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run error = %v, want %q wrapping the injected error", err, tc.want)
			}
		})
	}
}

// TestRunPooledRankUsesConfiguredShape drives the rank-2 output branch and the
// ORT run-error return: the real graph emits a rank-3 sequence, so a session
// told the output is pre-pooled fails at Run after shaping [batch,dim].
func TestRunPooledRankUsesConfiguredShape(t *testing.T) {
	ensureORT(t)
	const model = "../../models/minilm/model.onnx"
	data, err := os.ReadFile(model)
	if err != nil {
		t.Skipf("test model not present: %v (run: just download-model)", err)
	}
	sess, err := NewRuntimeSessionFromBytes(data, model,
		[]string{"input_ids", "attention_mask", "token_type_ids"}, []string{"last_hidden_state"},
		384, 2, 1, 1, ExecModeSequential, true, ProviderConfig{})
	if err != nil {
		t.Fatalf("opening the fixture session: %v", err)
	}
	defer func() { _ = sess.Close() }()

	ids := make([]int64, 4)
	mask := make([]int64, 4)
	for i := range mask {
		mask[i] = 1
	}
	if _, err := sess.Run(ids, mask, 1, 4, 384); err == nil || !strings.Contains(err.Error(), "onnx run:") {
		t.Fatalf("rank-2 shape against the fixture = %v, want an onnx run error", err)
	}
}

func writeIdentityModel(t *testing.T, dims ...int64) string {
	t.Helper()
	node := pbStringField(nil, 1, "x")
	node = pbStringField(node, 2, "y")
	node = pbStringField(node, 3, "identity")
	node = pbStringField(node, 4, "Identity")

	var graph []byte
	graph = append(graph, pbBytesField(nil, 1, node)...)
	graph = pbStringField(graph, 2, "rank1")
	graph = append(graph, pbBytesField(nil, 11, valueInfo("x", dims...))...)
	graph = append(graph, pbBytesField(nil, 12, valueInfo("y", dims...))...)

	model := pbVarintField(nil, 1, 8)
	model = append(model, pbBytesField(nil, 7, graph)...)
	opset := pbVarintField(nil, 2, 17)
	model = append(model, pbBytesField(nil, 8, opset)...)

	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, model, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInferDimFallsBackFromNonSequenceOutputs(t *testing.T) {
	ensureORT(t)
	path := writeIdentityModel(t, 2)
	if dim, err := InferDim(path); err == nil || dim != 0 {
		t.Fatalf("InferDim(rank-1 outputs) = (%d, %v), want (0, error)", dim, err)
	}

	pooled := writeIdentityModel(t, 4, 7)
	if dim, err := InferDim(pooled); err != nil || dim != 7 {
		t.Fatalf("InferDim(rank-2 outputs) = (%d, %v), want (7, nil)", dim, err)
	}

	sequence := writeIdentityModel(t, 1, 2, 3)
	if dim, err := InferDim(sequence); err != nil || dim != 3 {
		t.Fatalf("InferDim(rank-3 outputs) = (%d, %v), want (3, nil)", dim, err)
	}

	out, err := GetOutputInfo(path)
	if err != nil {
		t.Fatalf("GetOutputInfo: %v", err)
	}
	if got := out["y"]; got.Rank != 1 || got.Dim != 0 {
		t.Fatalf("rank-1 output info = %+v, want rank 1 dim 0", got)
	}
}

func TestMetadataErrorsNameTheModel(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.onnx")
	for name, call := range map[string]func() error{
		"InferDim":      func() error { _, err := InferDim(missing); return err },
		"GetInputNames": func() error { _, err := GetInputNames(missing); return err },
		"GetInputInfo":  func() error { _, err := GetInputInfo(missing); return err },
		"GetOutputInfo": func() error { _, err := GetOutputInfo(missing); return err },
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil || !strings.Contains(err.Error(), "reading ONNX metadata") || !strings.Contains(err.Error(), missing) {
				t.Fatalf("%s error = %v, want an ONNX-metadata error naming %s", name, err, missing)
			}
		})
	}
}

// ensureORT joins an already-initialized runtime instead of failing, so these
// tests do not depend on which earlier test initialized the environment.
func ensureORT(t *testing.T) {
	t.Helper()
	err := InitEnvironment("")
	if err == nil || strings.Contains(err.Error(), "already been initialized") {
		return
	}
	t.Skipf("onnx runtime unavailable: %v", err)
}

func TestExecutableDirUnavailable(t *testing.T) {
	orig := executablePath
	executablePath = func() (string, error) { return "", errors.New("no executable") }
	t.Cleanup(func() { executablePath = orig })
	if got := executableDir(); got != "" {
		t.Fatalf("executableDir() = %q, want empty", got)
	}
}
