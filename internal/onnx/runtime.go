package onnx

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	ort "github.com/yalue/onnxruntime_go"
)

// Execution-mode selectors for the session constructors. Sequential (the ORT
// default) is the documented choice for mostly-serial encoder graphs; the
// inter-op thread pool only exists in parallel mode, so interOpThreads is
// effectively ignored under sequential execution.
const (
	ExecModeSequential = iota
	ExecModeParallel
)

type RuntimeSession struct {
	session      *ort.DynamicAdvancedSession
	refs         *atomic.Int32
	dim          int
	hasAttnMask  bool
	hasTokenType bool
	outputRank   int // 2 (pre-pooled) or 3 (sequence)

	// outTensor is reused across runs to avoid per-run output allocation and
	// the post-run copy. Sessions serialize their runs, so the returned
	// GetData() slice stays valid until the next Run.
	outTensor *ort.Tensor[float32]
	outShape  []int64
	outFlat   int

	// inIDs/inMask/inTT are reused while the input shape is unchanged. ORT
	// keeps the Go slice as the tensor's buffer, so each run copies into it
	// rather than allocating a new native tensor.
	inIDs   *ort.Tensor[int64]
	inMask  *ort.Tensor[int64]
	inTT    *ort.Tensor[int64]
	inShape []int64
}

func (s *RuntimeSession) destroyInputs() {
	for _, t := range []*ort.Tensor[int64]{s.inIDs, s.inMask, s.inTT} {
		if t != nil {
			_ = t.Destroy()
		}
	}
	s.inIDs, s.inMask, s.inTT = nil, nil, nil
	s.inShape = nil
}

// Keep one backing array per tensor. Larger tensors can still be reused for
// identical shapes, but release their storage on the next shape change.
const (
	maxInputElements  = 8192    // 64 KiB per input
	maxOutputElements = 2 << 20 // 8 MiB; fits [32,128,384]
)

func reusableData[T int64 | float32](t *ort.Tensor[T], n, limit int) []T {
	if t != nil {
		data := t.GetData()
		if n >= 0 && n <= cap(data) && cap(data) <= limit {
			return data[:n]
		}
	}
	return nil
}

// A short input must leave a zero tail, as on a newly allocated shape.
func inputData(data []int64, n, written int) []int64 {
	if data == nil {
		return make([]int64, n)
	}
	if written < n {
		clear(data[written:])
	}
	return data
}

// Reuse the handles when the shape matches. On changes take the Go buffers
// before Destroy detaches them from their ORT handles.
func (s *RuntimeSession) ensureInputs(inputIDs, attnMask []int64, batchSize, seqLen int) ([]ort.Value, error) {
	shape := []int64{int64(batchSize), int64(seqLen)}
	if s.inIDs == nil || !slices.Equal(s.inShape, shape) {
		n := batchSize * seqLen
		idsData := reusableData(s.inIDs, n, maxInputElements)
		maskData := reusableData(s.inMask, n, maxInputElements)
		typeData := reusableData(s.inTT, n, maxInputElements)
		s.destroyInputs()
		ids, err := newInt64Tensor(shape, inputData(idsData, n, len(inputIDs)))
		if err != nil {
			return nil, fmt.Errorf("creating input_ids tensor: %w", err)
		}
		s.inIDs = ids
		if s.hasAttnMask {
			mask, err := newInt64Tensor(shape, inputData(maskData, n, len(attnMask)))
			if err != nil {
				s.destroyInputs()
				return nil, fmt.Errorf("creating attention_mask tensor: %w", err)
			}
			s.inMask = mask
		}
		if s.hasTokenType {
			// This buffer is always zero, even when a larger prefix is reused.
			tt, err := newInt64Tensor(shape, inputData(typeData, n, n))
			if err != nil {
				s.destroyInputs()
				return nil, fmt.Errorf("creating token_type_ids tensor: %w", err)
			}
			s.inTT = tt
		}
		s.inShape = shape
	}
	copy(s.inIDs.GetData(), inputIDs)
	inputs := []ort.Value{s.inIDs}
	if s.inMask != nil {
		copy(s.inMask.GetData(), attnMask)
		inputs = append(inputs, s.inMask)
	}
	if s.inTT != nil {
		// token_type_ids are always zero for embedding models.
		inputs = append(inputs, s.inTT)
	}
	return inputs, nil
}

// NewRuntimeSessionFromBytes opens an embedding session from ONNX bytes.
// modelPath is the file the bytes came from (or "" for inline test bytes); its
// directory is where ORT resolves external initializers, so a graph whose
// weights live in a sidecar loads independently of the working directory.
// provider is the resolved execution provider applied to the session options.
func NewRuntimeSessionFromBytes(data []byte, modelPath string, inputNames, outputNames []string, dim int, outputRank int, intraOpThreads, interOpThreads int, execMode int, allowSpinning bool, provider ProviderConfig) (*RuntimeSession, error) {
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

	return newRuntimeSession(session, inputNames, dim, outputRank), nil
}

// externalInitializersFolderKey is the session option that tells ORT where a
// graph's external initializers (for example a `<graph>.onnx.data` sidecar
// written beside it) live. Without it ORT resolves the sidecar against the
// process working directory, so a from-bytes session fails whenever that is not
// the model's directory. The sidecar's own name comes from the graph; only the
// directory is supplied here.
const externalInitializersFolderKey = "session.model_external_initializers_file_folder_path"

// addSessionConfigEntry is a seam so the folder-entry failure is testable
// without a broken ORT session.
var addSessionConfigEntry = func(opts *ort.SessionOptions, key, value string) error {
	return opts.AddSessionConfigEntry(key, value)
}

// applyExternalInitializersFolder points opts at modelPath's directory when a
// model path is known. An empty path (inline test bytes) leaves opts untouched.
func applyExternalInitializersFolder(opts *ort.SessionOptions, modelPath string) error {
	if modelPath == "" {
		return nil
	}
	dir := filepath.Dir(modelPath)
	if err := addSessionConfigEntry(opts, externalInitializersFolderKey, dir); err != nil {
		return fmt.Errorf("setting external initializers folder %q for %q: %w", dir, modelPath, err)
	}
	return nil
}

// sessionCreateError names the model and its external-initializer directory so
// a missing sidecar reads as the file problem it is, not a generic load failure.
func sessionCreateError(modelPath string, err error) error {
	if modelPath == "" {
		return fmt.Errorf("creating session: %w", err)
	}
	return fmt.Errorf("creating session for %q (external initializers folder %q): %w",
		modelPath, filepath.Dir(modelPath), err)
}

// newSessionOptionsRaw is a seam so the options-creation failure is testable.
var newSessionOptionsRaw = ort.NewSessionOptions

func newSessionOptions(intraOpThreads, interOpThreads int, execMode int, allowSpinning bool, provider ProviderConfig) (*ort.SessionOptions, error) {
	opts, err := newSessionOptionsRaw()
	if err != nil {
		return nil, fmt.Errorf("creating session options: %w", err)
	}

	if intraOpThreads <= 0 {
		intraOpThreads = 1
	}
	if interOpThreads <= 0 {
		interOpThreads = 2
	}
	_ = opts.SetIntraOpNumThreads(intraOpThreads)
	_ = opts.SetInterOpNumThreads(interOpThreads)
	_ = opts.SetGraphOptimizationLevel(ort.GraphOptimizationLevelEnableAll)
	_ = opts.SetCpuMemArena(true)
	_ = opts.SetMemPattern(true)
	if execMode == ExecModeParallel {
		// Only opt into parallel graph execution explicitly; sequential is the
		// ORT default and the documented fit for mostly-serial encoder graphs.
		_ = opts.SetExecutionMode(ort.ExecutionModeParallel)
	}
	// allow_spinning: false shares cores better among concurrent callers of one
	// session. Only set it when disabled, so unset keeps ORT's own default.
	if !allowSpinning {
		_ = opts.AddSessionConfigEntry("session.intra_op.allow_spinning", "0")
	}
	_ = opts.SetLogSeverityLevel(ort.LoggingLevelFatal)

	if err := applyExecutionProvider(opts, provider); err != nil {
		_ = opts.Destroy()
		return nil, err
	}

	return opts, nil
}

func newRuntimeSession(session *ort.DynamicAdvancedSession, inputNames []string, dim, outputRank int) *RuntimeSession {
	hasAttnMask := false
	hasTokenType := false
	for _, name := range inputNames {
		switch name {
		case "attention_mask":
			hasAttnMask = true
		case "token_type_ids":
			hasTokenType = true
		}
	}

	return &RuntimeSession{
		session:      session,
		dim:          dim,
		hasAttnMask:  hasAttnMask,
		hasTokenType: hasTokenType,
		outputRank:   outputRank,
	}
}

// Injectable so both allocation and rebinding failures are testable.
var newOutputTensor = func(shape ort.Shape, data []float32) (*ort.Tensor[float32], error) {
	if data == nil {
		return ort.NewEmptyTensor[float32](shape)
	}
	return ort.NewTensor(shape, data)
}

// newInt64Tensor is the input-tensor constructor, injectable so each input's
// creation failure is testable without exhausting host memory.
var newInt64Tensor = ort.NewTensor[int64]

func (s *RuntimeSession) Run(inputIDs, attnMask []int64, batchSize, seqLen, dim int) ([]float32, error) {
	inputs, err := s.ensureInputs(inputIDs, attnMask, batchSize, seqLen)
	if err != nil {
		return nil, err
	}

	var outputShape []int64
	var flatSize int
	if s.outputRank == 2 {
		outputShape = []int64{int64(batchSize), int64(dim)}
		flatSize = batchSize * dim
	} else {
		outputShape = []int64{int64(batchSize), int64(seqLen), int64(dim)}
		flatSize = batchSize * seqLen * dim
	}

	if s.outTensor == nil || !slices.Equal(s.outShape, outputShape) || s.outFlat != flatSize {
		data := reusableData(s.outTensor, flatSize, maxOutputElements)
		// Forget the old tensor before its replacement exists: if the creation
		// fails, the session must re-create on the next run instead of matching
		// this shape against a buffer that has already been destroyed.
		if s.outTensor != nil {
			_ = s.outTensor.Destroy()
		}
		s.outTensor = nil
		s.outShape = nil
		s.outFlat = 0

		tensor, err := newOutputTensor(outputShape, data)
		if err != nil {
			return nil, fmt.Errorf("creating output tensor: %w", err)
		}
		s.outTensor = tensor
		s.outShape = outputShape
		s.outFlat = flatSize
	}

	outputs := []ort.Value{s.outTensor}

	if err := s.session.Run(inputs, outputs); err != nil {
		return nil, fmt.Errorf("onnx run: %w", err)
	}

	// Zero-copy: the pooled tensor's backing slice is returned directly (no
	// per-run make + copy). The caller must not retain it past pooling.
	data := s.outTensor.GetData()
	return data[:len(data):len(data)], nil
}

// NewCPUWorker shares a CPU graph, never the mutable tensors returned by Run.
// Create workers serially before closing the factory's handle. Each worker
// must close its own handle after its last run.
func (s *RuntimeSession) NewCPUWorker() *RuntimeSession {
	if s.refs == nil {
		s.refs = new(atomic.Int32)
		s.refs.Store(1)
	}
	s.refs.Add(1)
	return &RuntimeSession{
		session: s.session, refs: s.refs, dim: s.dim, outputRank: s.outputRank,
		hasAttnMask: s.hasAttnMask, hasTokenType: s.hasTokenType,
	}
}

func (s *RuntimeSession) Close() error {
	if s.outTensor != nil {
		_ = s.outTensor.Destroy()
		s.outTensor = nil
	}
	s.destroyInputs()
	if s.refs != nil && s.refs.Add(-1) != 0 {
		return nil
	}
	return s.session.Destroy()
}

// libraryNames lists the platform's shared-library file names, in load order.
func libraryNames(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"onnxruntime.dylib", "libonnxruntime.dylib", "libonnxruntime.1.dylib"}
	case "linux":
		return []string{"onnxruntime.so", "libonnxruntime.so", "libonnxruntime.so.1"}
	}
	return nil
}

// libraryCandidates lists the shared-library paths probed, in order, for one
// OS. It is pure so both platforms' lists are testable on any host.
func libraryCandidates(goos, exeDir string) []string {
	names := libraryNames(goos)
	if len(names) == 0 {
		return nil
	}
	var cands []string
	if exeDir != "" {
		for _, name := range names {
			cands = append(cands, filepath.Join(exeDir, name))
		}
	}
	// The co-located runtime precedes the bare names: an extracted tarball must
	// never pick up a host runtime from the loader path instead.
	return append(cands, names...)
}

// statPath is a seam so the -ort-lib probe is testable.
var statPath = os.Stat

// resolveLibPath accepts either the shared library file or a directory holding
// one: dlopen needs a file, but every startup error and the docs name -ort-lib
// as a directory.
func resolveLibPath(libPath, goos string) (string, error) {
	info, err := statPath(libPath)
	if err != nil || !info.IsDir() {
		// Not ours to diagnose: dlopen reports the path it could not load.
		return libPath, nil
	}
	names := libraryNames(goos)
	for _, name := range names {
		cand := filepath.Join(libPath, name)
		if _, err := statPath(cand); err == nil {
			return cand, nil
		}
	}
	if len(names) == 0 {
		return libPath, nil
	}
	return "", fmt.Errorf("loading ONNX Runtime from %q: no shared library in the directory (tried %s)",
		libPath, strings.Join(names, ", "))
}

// initFirst probes candidates in order and returns the last error when none
// loads.
func initFirst(candidates []string, init func(string) error) error {
	var last error
	for _, p := range candidates {
		if err := init(p); err != nil {
			last = err
			continue
		}
		return nil
	}
	return last
}

// initEnvironment is InitEnvironment with the platform and the ORT calls
// injected, so every branch runs without loading a real shared library.
func initEnvironment(libPath, goos, exeDir string, setPath func(string), init func() error) error {
	if libPath != "" {
		path, err := resolveLibPath(libPath, goos)
		if err != nil {
			return err
		}
		setPath(path)
		if err := init(); err != nil {
			return fmt.Errorf("loading ONNX Runtime from %q: %w", path, err)
		}
		return nil
	}
	candidates := libraryCandidates(goos, exeDir)
	if len(candidates) == 0 {
		if err := init(); err != nil {
			return fmt.Errorf("loading ONNX Runtime: pass -ort-lib <dir> or install libonnxruntime: %w", err)
		}
		return nil
	}
	if err := initFirst(candidates, func(p string) error {
		setPath(p)
		return init()
	}); err == nil {
		return nil
	}
	if err := init(); err != nil {
		return fmt.Errorf("loading ONNX Runtime: tried %s; pass -ort-lib <dir> or install it beside the binary: %w",
			strings.Join(candidates, ", "), err)
	}
	return nil
}

// executablePath is a seam so the symlink resolution is testable.
var executablePath = os.Executable

// executableDir returns the real directory of the running executable, following
// symlinks so a linked binary still finds a runtime beside its target.
func executableDir() string {
	exe, err := executablePath()
	if err != nil || exe == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

func InitEnvironment(libPath string) error {
	return initEnvironment(libPath, runtime.GOOS, executableDir(), ort.SetSharedLibraryPath,
		func() error { return ort.InitializeEnvironment() })
}

func DestroyEnvironment() error {
	return ort.DestroyEnvironment()
}

func InferDim(modelPath string) (int, error) {
	_, outputs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return 0, fmt.Errorf("reading ONNX metadata from %q: %w", modelPath, err)
	}
	for _, o := range outputs {
		if len(o.Dimensions) == 2 {
			return int(o.Dimensions[1]), nil
		}
	}
	for _, o := range outputs {
		if len(o.Dimensions) == 3 {
			return int(o.Dimensions[2]), nil
		}
	}
	return 0, fmt.Errorf("could not infer dim from %q outputs", modelPath)
}

func GetInputNames(modelPath string) ([]string, error) {
	inputs, _, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("reading ONNX metadata from %q: %w", modelPath, err)
	}
	names := make([]string, len(inputs))
	for i, inp := range inputs {
		names[i] = inp.Name
	}
	return names, nil
}

// GetInputInfo returns the graph's inputs with rank and dimensions (dynamic
// axes as -1). The registry uses it to auto-detect a model's image input tensor
// and static spatial size.
func GetInputInfo(modelPath string) ([]InputInfo, error) {
	inputs, _, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("reading ONNX metadata from %q: %w", modelPath, err)
	}
	result := make([]InputInfo, len(inputs))
	for i, inp := range inputs {
		dims := make([]int64, len(inp.Dimensions))
		copy(dims, inp.Dimensions)
		result[i] = InputInfo{Name: inp.Name, Rank: len(inp.Dimensions), Dimensions: dims}
	}
	return result, nil
}

func GetOutputInfo(modelPath string) (map[string]OutputInfo, error) {
	_, outputs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("reading ONNX metadata from %q: %w", modelPath, err)
	}
	result := make(map[string]OutputInfo, len(outputs))
	for _, o := range outputs {
		rank := len(o.Dimensions)
		var dim int64
		if rank >= 2 {
			dim = o.Dimensions[rank-1]
		}
		result[o.Name] = OutputInfo{Name: o.Name, Rank: rank, Dim: dim}
	}
	return result, nil
}

func InferMaxLength(modelDir string) (int, error) {
	data, err := os.ReadFile(filepath.Join(modelDir, "config.json"))
	if err != nil {
		return 0, fmt.Errorf("reading config.json: %w", err)
	}
	var mc struct {
		MaxPositionEmbeddings int `json:"max_position_embeddings"`
	}
	if err := json.Unmarshal(data, &mc); err != nil {
		return 0, fmt.Errorf("parsing config.json: %w", err)
	}
	if mc.MaxPositionEmbeddings <= 0 {
		return 0, fmt.Errorf("max_position_embeddings not found in config.json")
	}
	return mc.MaxPositionEmbeddings, nil
}
