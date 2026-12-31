package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/hfhub"
	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// ModelEntry owns every inference resource a model has: the embedding pool,
// the scripted named-tensor sessions, the image sessions, and the single
// tokenizer shared by all of them. Ownership table (resource → owner → release
// point → bound):
//
//	named-tensor script sessions → ModelEntry → Registry.Close → effectiveEmbeddingSessions (default) or explicit script_workers
//	shared tokenizer            → ModelEntry → Registry.Close (exactly once) → 1 per model
//	image sessions              → ModelEntry → Registry.Close / closeImageSessions → image pool size
//	per-call output tensors      → onnx.NamedRuntimeSession.RunNamed → destroyed after each run → len(graph outputs)
//	script source / bytecode    → scriptCache / Compiler → eviction or EMB.SCRIPT FLUSH → per-model caps
//
// Every owner releases on close; a model whose resources were never created
// closes safely without creating anything.
type ModelEntry struct {
	Pool *pipeline.Pool
	Dim  int
	Name string

	cpuPolicy    bool
	cpuThreads   int
	cpuBudget    int
	pairSlots    int // fallback room alongside the other preloaded CPU pool; zero disables
	cpuGate      *permit.Budget
	calibrate    bool
	tunedWorkers atomic.Int64
	tunedThreads atomic.Int64
	// policyThreads is the width the CPU policy derived when calibration did not
	// choose one, so the reported intra-op width is what a run actually charges
	// rather than the model's share.
	policyThreads atomic.Int64
	// cpuShareReclaimed records that the model's per-model reservation was
	// reclaimed because the configured weights over-allocated the budget. Written
	// by Add before the pool is built and read by EMB.INFO.
	cpuShareReclaimed bool

	// Quantization is "int8" when quantized weights were resolved, else "fp32".
	Quantization string
	// ModelSize is the on-disk size of the resolved weights file.
	ModelSize int64

	// BatchDeterminism and BatchDeterminismReason report the load-time
	// probe outcome: verdict "passed" (graph batch-invariant), "failed"
	// (dynamic activation quantization detected → served unbatched), or
	// "untested" (batching disabled / never loaded); reason is
	// "dql_batch_dependence" or "probe_error" on failure, else the verdict
	// itself. Written once by ensurePool before pool publication.
	BatchDeterminism       string
	BatchDeterminismReason string

	once sync.Once
	// loadKick guards the one background load ResolveReady may start, so a storm
	// of not-ready requests spawns a single goroutine rather than one per request.
	loadKick    sync.Once
	cfg         config.ModelConfig
	poolReady   atomic.Bool
	loadErr     error
	loadStarted atomic.Bool
	loadDone    atomic.Bool

	// layout is how this model's embedding layout was chosen: source
	// (calibrated, unresolved, fallback, policy, legacy), reason, and the
	// effective sessions/width published before the pool. Written inside
	// ensurePool, published atomically so EMB.INFO never forces a lazy load.
	layout atomic.Pointer[layoutOutcome]

	// scripted resources (task: scripted-model path): a generic named-tensor
	// session plus the word-aligned tokenizer, created lazily on first script
	// evaluation, separate from the embedding pool.
	scriptOnce   sync.Once
	scriptRes    *ScriptResources
	scriptResErr error
	// scriptResPtr publishes scriptRes atomically, so observability can read
	// the dispatch counters without forcing a lazy open or racing the Once.
	scriptResPtr atomic.Pointer[ScriptResources]
	// scripted-evaluation counters and resource footprint, reported by
	// EMB.STATS/EMB.INFO (see ScriptStats / ScriptFootprint). Updated
	// atomically and never reset.
	scriptRequests  atomic.Int64
	scriptErrors    atomic.Int64
	scriptSessions  atomic.Int64
	scriptTokenizer atomic.Bool

	// image resources (EMB.IMG): a pool of named-tensor sessions plus the
	// immutable preprocessing plan, resolved lazily on first image request.
	// ImageRes is exported so tests can inject fake sessions; production code
	// uses ImageResources().
	ImageRes    *ImageResources
	imageOnce   sync.Once
	imageResErr error
	// imageResPtr publishes ImageRes atomically, so observability can read the
	// image dispatch counters without forcing a lazy open or racing the Once.
	imageResPtr atomic.Pointer[ImageResources]
	// imageSessions is the number of image sessions opened so far, published
	// atomically so observability (EMB.INFO) never races the lazy open.
	imageSessions atomic.Int64
	// imagePlanOnce memoizes the resolved preprocessing plan separately from the
	// sessions, so emb.image.info can report configuration without opening any
	// image session. imagePlanRes is written inside the Once (happens-before).
	imagePlanOnce sync.Once
	imagePlanRes  *imagePlanResult

	// sharedTok is the single tokenizer for this model, shared by the
	// embedding pool and the scripted path so a model never loads two. Created
	// lazily on first use and closed once by Registry.Close.
	sharedTokOnce sync.Once
	sharedTok     tokenizer.Tokenizer
	sharedTokErr  error

	// Resolved execution provider, decided once per model before any session
	// opens and published atomically so EMB.INFO can read it without forcing a
	// lazy load.
	providerOnce  sync.Once
	providerState atomic.Pointer[providerState]

	// Fingerprints are expensive for large ONNX files. Persistence computes one
	// lazily per model and all periodic/manual saves reuse it.
	fingerprintOnce sync.Once
	fingerprint     string
	fingerprintErr  error
}

// providerState is the memoized result of resolving a model's execution
// provider, including a failure so repeated callers see the same error.
type providerState struct {
	resolution onnx.ProviderResolution
	err        error
}

// RecordScriptedEvaluation bumps the model's cumulative scripted-evaluation
// counters (one per completed EMB.EVAL/EMB.EVSHA evaluation).
func (e *ModelEntry) RecordScriptedEvaluation(failed bool) {
	e.scriptRequests.Add(1)
	if failed {
		e.scriptErrors.Add(1)
	}
}

// ScriptStats returns the model's cumulative scripted evaluations and failures.
func (e *ModelEntry) ScriptStats() (requests, errors int64) {
	return e.scriptRequests.Load(), e.scriptErrors.Load()
}

// Embeddable reports whether the model can produce pooled embeddings: a
// declared dimension and a pooling mode other than "none". Models without an
// embedding configuration (e.g. GLiNER logits graphs) are not embeddable, and
// their scripts leave emb.embed unavailable rather than loading a pool that
// cannot serve the request.
func (e *ModelEntry) Embeddable() bool {
	return e.cfg.Dim > 0 && e.cfg.Pooling != "" && e.cfg.Pooling != "none"
}

func (e *ModelEntry) CPUSettings() (enabled bool, budget, share, threads int, spinning bool) {
	budget = e.cpuBudget
	if e.cpuGate != nil {
		budget = e.cpuGate.Capacity()
	}
	if e.cudaResolved() {
		threads = e.cfg.IntraOpThreads
		if threads <= 0 {
			threads = defaultIntraOpThreads()
		}
		if !e.cpuPolicy || e.cpuGate == nil {
			return false, 0, 0, threads, e.cfg.AllowsSpinning()
		}
		return true, budget, e.cpuThreads, threads, e.cfg.AllowsSpinning()
	}
	if !e.cpuPolicy {
		threads = e.cfg.IntraOpThreads
		if threads <= 0 {
			threads = defaultIntraOpThreads()
		}
		return false, 0, 0, threads, e.cfg.AllowsSpinning()
	}
	threads = e.cpuThreads
	if tuned := int(e.tunedThreads.Load()); tuned > 0 {
		threads = tuned
	} else if policy := int(e.policyThreads.Load()); policy > 0 {
		threads = policy
	}
	if e.cfg.IntraOpThreads > 0 {
		threads = e.cfg.IntraOpThreads
	}
	spinning = e.cfg.AllowsSpinning()
	if e.cfg.AllowSpinning == nil {
		spinning = false
	}
	return true, budget, e.cpuThreads, threads, spinning
}

// ShareReclaimed reports whether this model's per-model reservation was reclaimed
// because the configured weights over-allocated the process budget. A reclaimed
// model keeps no reservation and runs on capacity its peers leave idle.
func (e *ModelEntry) ShareReclaimed() bool { return e.cpuShareReclaimed }

// ScriptFootprint reports the model's scripted resource cost without creating
// anything: the number of named-tensor sessions opened and whether the script
// tokenizer has been loaded.
func (e *ModelEntry) ScriptFootprint() (sessions int64, tokenizer bool) {
	return e.scriptSessions.Load(), e.scriptTokenizer.Load()
}

// ImageFootprint reports the number of image sessions opened so far, without
// opening any (0 for a model that has never served an image request).
func (e *ModelEntry) ImageFootprint() int64 { return e.imageSessions.Load() }

// LoadedPool returns the safely published embedding pool, or nil until its
// construction completes. poolReady is stored after Pool, so its acquire load
// makes the pointer publication visible to concurrent observability readers.
func (e *ModelEntry) LoadedPool() *pipeline.Pool {
	if !e.poolReady.Load() {
		return nil
	}
	return e.Pool
}

// ScriptResources bundles what a scripted evaluation needs for a model: a
// pool of named-tensor sessions and the tokenizer (its plain/offsets/word-level
// capabilities are type-asserted when building the host binding).
type ScriptResources struct {
	sessions []onnx.NamedSession
	// pool hands out leases over the sessions, so a call never queues behind a
	// busy session while another sits idle. Its capacity is the per-session
	// concurrency allowance times the session count, and may be resized at
	// runtime by the autotune controller.
	pool      *permit.Pool[onnx.NamedSession]
	Tokenizer tokenizer.Tokenizer
	// SplitBatch is set for graphs with dynamic activation quantization, whose
	// output depends on batch composition and padding: emb.run_batch then runs
	// each item on its own instead of one padded run.
	SplitBatch bool

	// Dispatch observability (EMB.STATS/EMB.INFO): cumulative wait for a free
	// session, cumulative ORT run time, run count, and the live busy gauge.
	dispatchWaitUs atomic.Int64
	runUs          atomic.Int64
	runs           atomic.Int64

	// Autotune state. name, cap, sessions and autotune are immutable after
	// construction; the rest are published atomically for observability.
	name        string
	cap         int
	autotune    bool
	allowance   atomic.Int64
	class       atomic.Value // permit.Class
	stop        chan struct{}
	stopOnce    sync.Once
	samplerWG   sync.WaitGroup
	samplerOnce sync.Once
}

// RunNamed runs an inference on the first session that is free. Waiting calls
// are served in arrival order by the pool. ctx bounds the wait at the CPU gate;
// a run admitted before the deadline completes.
func (r *ScriptResources) RunNamed(ctx context.Context, inputs []onnx.NamedTensor) (map[string]onnx.NamedTensor, error) {
	waitStart := time.Now()
	sess, err := r.pool.AcquireContext(ctx)
	r.dispatchWaitUs.Add(time.Since(waitStart).Microseconds())
	if err != nil {
		return nil, err
	}
	defer r.pool.Release(sess)
	runStart := time.Now()
	out, waited, err := runNamedAdmitted(ctx, sess, inputs)
	// The wait at the CPU gate is not run time, and a run admission never
	// admitted is not a run. The wait stays visible in the gate's own pressure.
	if !permit.IsAdmissionError(err) {
		r.runs.Add(1)
	}
	r.runUs.Add((time.Since(runStart) - waited).Microseconds())
	return out, err
}

// DispatchCounters returns the script path's cumulative dispatch wait and ORT
// run microseconds, run count, and live busy gauge.
func (r *ScriptResources) DispatchCounters() (waitUs, runUs, runs, busy int64) {
	return r.dispatchWaitUs.Load(), r.runUs.Load(), r.runs.Load(), int64(r.pool.InFlight())
}

// InFlight returns the number of evaluations currently running.
func (r *ScriptResources) InFlight() int64 { return int64(r.pool.InFlight()) }

// Allowance returns the current per-session concurrency allowance.
func (r *ScriptResources) Allowance() int { return int(r.allowance.Load()) }

// ConcurrencyCap returns the configured per-session allowance ceiling.
func (r *ScriptResources) ConcurrencyCap() int { return r.cap }

// AutotuneActive reports whether the runtime controller is enabled.
func (r *ScriptResources) AutotuneActive() bool { return r.autotune }

// TrafficClass returns the most recently classified traffic shape.
func (r *ScriptResources) TrafficClass() string {
	if c, ok := r.class.Load().(permit.Class); ok {
		return string(c)
	}
	return string(permit.ClassIdle)
}

// Sessions exposes the pool for Close and tests.
func (r *ScriptResources) Sessions() []onnx.NamedSession { return r.sessions }

func hashFile(h io.Writer, path string) error {
	// #nosec G703 -- local model, tokenizer, and confined external-initializer paths hashed for identity only
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(h, f)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func hashGraphFile(h io.Writer, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, _ = h.Write(data)
	for _, file := range onnx.ExternalDataFilesFromData(data, path) {
		if err := hashFile(h, file); err != nil {
			return fmt.Errorf("hashing external initializer %q referenced by %q: %w", file, path, err)
		}
		_, _ = fmt.Fprintf(h, "\x00external_initializer=%s", file)
	}
	return nil
}

// Fingerprint identifies every model input that intentionally affects emitted
// embedding bytes. It is computed only when cache persistence asks for it.
func (e *ModelEntry) Fingerprint() (string, error) {
	e.fingerprintOnce.Do(func() {
		h := sha256.New()
		if e.cfg.ONNX != "" {
			if err := hashGraphFile(h, e.cfg.ONNX); err != nil {
				e.fingerprintErr = fmt.Errorf("hashing %q: %w", e.cfg.ONNX, err)
				return
			}
		}
		if e.cfg.Tokenizer != "" {
			if err := hashFile(h, e.cfg.Tokenizer); err != nil {
				e.fingerprintErr = fmt.Errorf("hashing %q: %w", e.cfg.Tokenizer, err)
				return
			}
		}
		if imgPath := e.cfg.Image; imgPath != nil && imgPath.ONNX != "" {
			if err := hashGraphFile(h, imgPath.ONNX); err != nil {
				e.fingerprintErr = fmt.Errorf("hashing image graph %q: %w", imgPath.ONNX, err)
				return
			}
			_, _ = fmt.Fprintf(h, "\x00image_graph=%s", imgPath.ONNX)
		}
		// Scheduling and capacity settings are deliberately absent: workers,
		// batching, tokenizer workers, ORT threads, and execution mode do not
		// alter the intended embedding output. The execution provider and
		// determinism tolerance do: output bits can differ across providers.
		// Use the same memoized decision the serving sessions will use, so a
		// pre-load fingerprint cannot admit entries for another provider.
		configuredProvider := e.cfg.EffectiveExecutionProvider()
		effectiveProvider := configuredProvider
		if res, err := e.resolveProvider(); err == nil {
			effectiveProvider = string(res.Resolved.Provider)
		}
		effectiveTolerance := config.EffectiveBatchDeterminismTolerance(effectiveProvider, e.cfg.BatchDeterminismTolerance)
		configuredTolerance := "unset"
		if e.cfg.BatchDeterminismTolerance != nil {
			configuredTolerance = fmt.Sprintf("%g", *e.cfg.BatchDeterminismTolerance)
		}
		_, _ = fmt.Fprintf(h, "\x00output=%s\x00dim=%d\x00max_length=%d\x00pooling=%s\x00normalize=%t\x00pad_output=%t\x00quantization=%s\x00execution_provider=%s\x00effective_execution_provider=%s\x00cuda_device_id=%d\x00batch_determinism_tolerance=%g\x00batch_determinism_tolerance_configured=%s",
			e.cfg.OutputTensor, e.Dim, e.cfg.MaxLength, e.cfg.Pooling,
			e.cfg.Normalize, e.cfg.PadOutput, e.Quantization,
			configuredProvider, effectiveProvider, e.cfg.CUDADeviceID, effectiveTolerance, configuredTolerance)
		// Do not restore CUDA vectors produced before TF32 was disabled.
		// CPU snapshots remain compatible.
		if effectiveProvider == string(onnx.ProviderCUDA) {
			_, _ = h.Write([]byte("\x00use_tf32=0"))
		}
		// Image entries ride the same snapshot, so the resolved preprocessing and
		// output layout belong here too: they decide the bytes an image entry
		// holds, and a same-graph edit of image.* (or of preprocessor_config.json
		// beside the image graph) would otherwise restore embeddings this
		// configuration never produced. Lazy image models resolve their plan at
		// load without opening sessions, so use that memoized plan when ImageRes
		// has not been built yet.
		writeImagePlan := func(p imageproc.Plan, outputs []ImageOutput, normalize bool) {
			_, _ = fmt.Fprintf(h, "\x00image_input=%s\x00image_size=%d\x00image_crop=%d\x00image_resample=%d\x00image_rescale=%g\x00image_mean=%v\x00image_std=%v\x00image_normalize=%t",
				p.Input, p.Size, p.Crop, p.Resample, p.Rescale, p.Mean, p.Std, normalize)
			for _, o := range outputs {
				_, _ = fmt.Fprintf(h, "\x00image_output=%s\x00image_tensor=%s\x00image_select=%s\x00image_start=%d\x00image_rows=%d\x00image_dim=%d\x00image_grid=%d",
					o.Name, o.Tensor, o.Select, o.Start, o.Rows, o.Dim, o.Grid)
			}
		}
		if res := e.imageResPtr.Load(); res != nil {
			writeImagePlan(res.Plan, res.Outputs, res.Normalize)
		} else if e.cfg.Image != nil {
			if resolved := e.resolveImage(); resolved.err == nil {
				writeImagePlan(resolved.plan, resolved.outputs, e.cfg.Normalize)
			}
		} else if res := e.ImageRes; res != nil {
			// Test-injected ImageRes for a model without an image block. The
			// production image path only writes ImageRes when cfg.Image != nil.
			writeImagePlan(res.Plan, res.Outputs, res.Normalize)
		}
		e.fingerprint = hex.EncodeToString(h.Sum(nil))
	})
	return e.fingerprint, e.fingerprintErr
}

type Registry struct {
	mu          sync.RWMutex
	models      map[string]*ModelEntry
	totalModels atomic.Int64
	closeOnce   sync.Once
	closeErr    error
	cpuPlan     CPUPlan
	cpuGate     *permit.Budget
	threadShare map[string]int
	// reclaimedShares names the models whose per-model reservation was reclaimed
	// because the configured weights over-allocated the budget.
	reclaimedShares map[string]bool
	calibrate       bool
}

func New() *Registry {
	return &Registry{
		models: make(map[string]*ModelEntry),
	}
}

func NewWithConfig(cfg *config.Config) (*Registry, error) {
	plan, err := ResolveCPUPlan(cfg, EffectiveCPUAllowance())
	if err != nil {
		return nil, err
	}
	r := New()
	r.cpuPlan = plan
	r.calibrate = cfg.CalibrationEnabled()
	if plan.Enabled {
		// Two waiters per admission unit: past that, overload is refused with a
		// busy error instead of queued without limit. The constant is the
		// provisional bound from the reproduction — the tier-2 gate asserts the
		// queue respects it (refusals past it, depth within it), not that the
		// value is right; re-deriving it needs the operator's latency SLO.
		plan.QueueBound = max(2, 2*plan.Budget)
		r.cpuPlan = plan
		r.cpuGate = permit.NewBudget(plan.Budget)
		r.cpuGate.SetQueueBound(plan.QueueBound)
		shares, reclaimed := modelThreadShares(cfg.Models, plan.Budget)
		r.threadShare = shares
		if len(reclaimed) > 0 {
			log.Printf("CPU shares reclaimed: budget %d across %d configured models; no reservation for %s (they run on capacity their peers leave idle)", plan.Budget, len(cfg.Models), strings.Join(reclaimed, ", "))
			r.reclaimedShares = make(map[string]bool, len(reclaimed))
			for _, name := range reclaimed {
				r.reclaimedShares[name] = true
			}
		}
	}
	logCPUPlan(plan)
	return r, nil
}

func (r *Registry) CPUStatus() CPUPlan {
	plan := r.cpuPlan
	if r.cpuGate != nil {
		if plan.elastic {
			plan.Budget = r.cpuGate.Capacity()
			plan.Reserve = plan.Capacity - plan.Budget
		}
		plan.Active, plan.Peak = r.cpuGate.Stats()
		pressure := r.cpuGate.Pressure()
		plan.AdmissionWaitUs = pressure.WaitUs
		plan.AdmissionWaiters = pressure.Waiters
		plan.AdmissionTimeouts = pressure.Timeouts
	}
	return plan
}

// defaultIntraOpThreads returns the default ONNX intra-op thread count when a model
// leaves intra_op_threads unset: cores−2, reserving two cores for request
// parsing/dispatch so a busy request path cannot starve inference (and vice versa).
// Machines with ≤ 2 cores floor at 1.
func defaultIntraOpThreads() int {
	return scriptIntraOpThreads(0, 1, EffectiveNumCPU())
}

// scriptIntraOpThreads returns the intra-op thread count for each script
// session: the explicit configured value when set, else the cores−2 budget
// divided across the sessions (at least 1). With one session it equals
// defaultIntraOpThreads, so a single-session model is unchanged.
func scriptIntraOpThreads(configured, sessions, cores int) int {
	if configured > 0 {
		return configured
	}
	threads := cores - 2
	if cores <= 2 {
		threads = 1
	}
	if sessions > 1 {
		threads = max(1, threads/sessions)
	}
	return threads
}

// threadUse is one path's share of a model's ORT intra-op thread budget.
type threadUse struct {
	path     string
	sessions int
	threads  int
}

// configuredScriptSessions returns how many scripted sessions the model will
// open, derived from configuration without opening anything. Zero means the
// model has no scripted surface configured.
func (e *ModelEntry) configuredScriptSessions() int {
	if e.cfg.ScriptWorkers <= 0 && !e.cfg.ScriptPreload && len(e.cfg.Scripts) == 0 {
		return 0
	}
	n := e.cfg.ScriptWorkers
	if n <= 0 {
		if e.cpuPolicy {
			n = 1
		} else {
			n = effectiveEmbeddingSessions(&e.cfg)
		}
	}
	return n
}

// threadUses derives each path's session and per-session thread counts from
// configuration only. Script sessions use the divided default; embedding and
// image sessions use the configured (or default) intra_op_threads.
func (e *ModelEntry) threadUses() []threadUse {
	th := e.cfg.IntraOpThreads
	if th <= 0 {
		th = defaultIntraOpThreads()
	}
	var uses []threadUse
	if e.Embeddable() {
		uses = append(uses, threadUse{"embed", effectiveEmbeddingSessions(&e.cfg), th})
	}
	if n := e.configuredScriptSessions(); n > 0 {
		st := th
		if e.cfg.IntraOpThreads <= 0 && n > 1 {
			st = max(1, th/n)
		}
		uses = append(uses, threadUse{"script", n, st})
	}
	if e.cfg.Image != nil {
		uses = append(uses, threadUse{"image", autoTuneWorkers(imageGraphPath(e.cfg), 0), th})
	}
	return uses
}

// ThreadBudgetEntry is one model/path group's contribution to the intra-op
// thread budget.
type ThreadBudgetEntry struct {
	Model    string
	Path     string
	Sessions int
	Threads  int
}

// OversubscribedThreads returns every model/path session group when the total
// configured intra-op thread budget (sessions × threads, across embedding,
// image and script) exceeds cores, or nil when it is within budget. It never
// changes configuration.
func OversubscribedThreads(entries []*ModelEntry, cores int) []ThreadBudgetEntry {
	var out []ThreadBudgetEntry
	total := 0
	for _, e := range entries {
		for _, u := range e.threadUses() {
			total += u.sessions * u.threads
			out = append(out, ThreadBudgetEntry{e.Name, u.path, u.sessions, u.threads})
		}
	}
	if total <= cores {
		return nil
	}
	return out
}

// WarnThreadBudget logs a boot warning when the configured intra-op thread
// budget exceeds the core count, naming each contributing model with its
// session and thread counts. It never changes configuration.
func WarnThreadBudget(entries []*ModelEntry, cores int) {
	overs := OversubscribedThreads(entries, cores)
	if overs == nil {
		return
	}
	parts := make([]string, 0, len(overs))
	total := 0
	for _, o := range overs {
		total += o.Sessions * o.Threads
		parts = append(parts, fmt.Sprintf("%s/%s=%d sessions × %d threads", o.Model, o.Path, o.Sessions, o.Threads))
	}
	log.Printf("WARNING: intra-op thread budget oversubscribed: %s = %d > %d cores; set intra_op_threads or reduce workers/script_workers",
		strings.Join(parts, ", "), total, cores)
}

func autoTuneWorkers(modelPath string, maxWorkers int) int {
	maxCores := EffectiveNumCPU()
	if maxWorkers > 0 && maxWorkers < maxCores {
		maxCores = maxWorkers
	}
	// Size from the container's memory limit when cgroup-limited, not the host's.
	mem := EffectiveMemoryLimit()
	if mem == 0 {
		return maxCores
	}
	info, err := os.Stat(modelPath)
	if err != nil {
		return maxCores
	}
	modelSize := uint64(info.Size())
	perSession := modelSize + modelSize/5 // +20% overhead
	availMem := mem / 2
	byMem := int(availMem / perSession)
	if byMem < 1 {
		byMem = 1
	}
	if byMem > maxCores {
		byMem = maxCores
	}
	return byMem
}

// newTokenizer creates a model's tokenizer. It is a package var (wrapping the
// concrete constructor) so tests can inject a counting fake and prove the
// instance shared by the embedding pool and the scripted path is closed
// exactly once.
var newTokenizer = func(path string, padOutput bool) (tokenizer.Tokenizer, error) {
	return tokenizer.NewTokenizer(path, padOutput)
}

// sharedTokenizer returns the model's single tokenizer, creating it on first
// use. Both the embedding pool and the scripted path use this instance so a
// model never pays for two tokenizers. Ownership stays with the ModelEntry:
// callers must not close it (Registry.Close does).
func (e *ModelEntry) sharedTokenizer() (tokenizer.Tokenizer, error) {
	e.sharedTokOnce.Do(func() {
		// Publish only a successfully built tokenizer: a constructor that
		// returns (nil, err) would otherwise leave a non-nil interface holding
		// a nil pointer, which Close would dereference.
		tok, err := newTokenizer(e.cfg.Tokenizer, e.cfg.PadOutput)
		if err != nil {
			e.sharedTokErr = err
			return
		}
		e.sharedTok = tok
	})
	return e.sharedTok, e.sharedTokErr
}

// effectiveEmbeddingSessions returns how many inference sessions a model's
// embedding path actually holds, derived from the model config (so computing
// it never forces a pool load). A nil batching timeout means the default
// 1 ms window is on, so the pool is a batcher holding exactly one session; a
// worker pool holds its configured (or auto-tuned) worker count. It is the
// single source of truth for the auto-tuned scripted session bound.
func effectiveEmbeddingSessions(cfg *config.ModelConfig) int {
	if cfg.Batching.Timeout == nil || *cfg.Batching.Timeout > 0 {
		return 1
	}
	if cfg.Workers > 0 {
		return cfg.Workers
	}
	return autoTuneWorkers(cfg.ONNX, 0)
}

// modelGraphInputs and modelGraphOutputs read graph metadata through onnx. They
// are package vars so a metadata read that fails after the other succeeded (and
// a readable graph whose bytes cannot be read) stay testable.
var (
	modelGraphInputs  = onnx.GetInputNames
	modelGraphOutputs = onnx.GetOutputInfo
)

// newRuntimeSession creates one inference session from weights bytes. It is a
// package var so tests can inject counting/batch-sensitive fakes and prove
// the probe runs exactly once per model lifetime.
var newRuntimeSession = func(data []byte, modelPath string, inputNames, outputNames []string, dim int, rank, intraOpThreads, interOpThreads, execMode int, allowSpinning bool, provider onnx.ProviderConfig) (onnx.Session, error) {
	return onnx.NewRuntimeSessionFromBytes(data, modelPath, inputNames, outputNames, dim, rank, intraOpThreads, interOpThreads, execMode, allowSpinning, provider)
}

// resolveProvider resolves this model's execution provider once, logging the
// greppable provider decision line. Concurrent callers share one decision.
func (e *ModelEntry) resolveProvider() (onnx.ProviderResolution, error) {
	e.providerOnce.Do(func() {
		res, err := onnx.ResolveProvider(e.cfg.EffectiveExecutionProvider(), e.cfg.CUDADeviceID, onnx.CUDAProviderAvailable)
		if err == nil {
			if res.Resolved.Provider == onnx.ProviderCUDA {
				if major, minor, archErr := onnx.CUDAComputeCapability(res.Resolved.DeviceID); archErr == nil && major > 0 {
					res.Reason = fmt.Sprintf("%s (arch %s)", res.Reason, onnx.CUDAArch(major, minor))
				}
			}
			log.Printf("  %s: execution_provider=%s configured=%s device=%d reason=%q",
				e.Name, res.Resolved.Provider, res.Configured, res.Resolved.DeviceID, res.Reason)
		}
		e.providerState.Store(&providerState{resolution: res, err: err})
	})
	st := e.providerState.Load()
	return st.resolution, st.err
}

// ProviderStatus reports the configured provider, resolved provider ("cpu",
// "cuda", or "pending" when the model has not resolved yet), resolution
// reason, and CUDA device id. It never triggers resolution.
func (e *ModelEntry) cudaResolved() bool {
	st := e.providerState.Load()
	return st != nil && st.err == nil && st.resolution.Resolved.Provider == onnx.ProviderCUDA
}

func (e *ModelEntry) ProviderStatus() (configured, resolved, reason string, deviceID int) {
	configured = e.cfg.EffectiveExecutionProvider()
	deviceID = e.cfg.CUDADeviceID
	if st := e.providerState.Load(); st != nil && st.err == nil {
		resolved = string(st.resolution.Resolved.Provider)
		reason = st.resolution.Reason
		deviceID = st.resolution.Resolved.DeviceID
		return configured, resolved, reason, deviceID
	}
	return configured, "pending", "", deviceID
}

// BatchDeterminismTolerance reports the model's effective per-element tolerance
// for comparing outputs across batch compositions. It reads published state
// only and never resolves the provider.
func (e *ModelEntry) BatchDeterminismTolerance() float64 {
	_, resolved, _, _ := e.ProviderStatus()
	provider := resolved
	if provider == "pending" {
		provider = e.cfg.EffectiveExecutionProvider()
	}
	return config.EffectiveBatchDeterminismTolerance(provider, e.cfg.BatchDeterminismTolerance)
}

// layoutOutcome is the immutable record of how a model's embedding layout was
// chosen, so the boot log and EMB.INFO can report the provenance instead of
// only the numbers: a layout selected by calibration is distinguishable from a
// policy-derived one, and an unresolved trial carries its reason.
type layoutOutcome struct {
	Source  string // calibrated | unresolved | fallback | policy | legacy
	Reason  string
	Workers int
	Threads int
	Share   int
	Elapsed time.Duration
}

// Layout reports how this model's embedding layout was chosen, and whether it
// has been decided yet. It reads published state only and never loads a model.
func (e *ModelEntry) Layout() (layoutOutcome, bool) {
	if out := e.layout.Load(); out != nil {
		return *out, true
	}
	return layoutOutcome{}, false
}

// setLayout publishes the chosen layout. The first write wins: the layout is
// decided once, before the pool exists.
func (e *ModelEntry) setLayout(out layoutOutcome) {
	e.layout.CompareAndSwap(nil, &out)
}

func (e *ModelEntry) ensurePool() error {
	if e.poolReady.Load() {
		return nil
	}

	log.Printf("  loading model %q (dim=%d, max_length=%d)...", e.Name, e.cfg.Dim, e.cfg.MaxLength)

	cfg := e.cfg
	resolvedProvider, err := e.resolveProvider()
	if err != nil {
		return fmt.Errorf("resolving execution provider for %q: %w", e.Name, err)
	}
	isCUDA := resolvedProvider.Resolved.Provider == onnx.ProviderCUDA
	providerCfg := resolvedProvider.Resolved
	cpuPolicy := e.cpuPolicy && !isCUDA
	admitCPU := e.cpuPolicy && e.cpuGate != nil
	tok, err := e.sharedTokenizer()
	if err != nil {
		return fmt.Errorf("loading tokenizer for %q: %w", e.Name, err)
	}

	numWorkers := cfg.Workers
	if numWorkers <= 0 {
		switch {
		case isCUDA:
			numWorkers = 1
		case e.cpuPolicy:
			// Superseded by policyPoolLayout once the determinism probe has
			// decided whether this pool batches.
			numWorkers = 1
		default:
			numWorkers = autoTuneWorkers(cfg.ONNX, 0)
		}
	}

	outInfo, err := modelGraphOutputs(cfg.ONNX)
	if err != nil {
		return fmt.Errorf("reading output info for %q: %w", e.Name, err)
	}
	if st, statErr := os.Stat(cfg.ONNX); statErr == nil {
		e.ModelSize = st.Size()
	}
	out, ok := outInfo[cfg.OutputTensor]
	if !ok {
		name, rank := selectOutputTensor(outInfo)
		available := make([]string, 0, len(outInfo))
		for n := range outInfo {
			available = append(available, n)
		}
		sort.Strings(available)
		log.Printf("  %s: output %q not found in graph (available: %v), auto-selected %q — set output_tensor to silence this", e.Name, cfg.OutputTensor, available, name)
		cfg.OutputTensor = name
		cfg.Pooling = poolingForRank(rank)
		out = outInfo[name]
	}

	inputNames, err := modelGraphInputs(cfg.ONNX)
	if err != nil {
		return fmt.Errorf("reading input names for %q: %w", e.Name, err)
	}
	log.Printf("  %s: inputs=%v output=%q rank=%d", e.Name, inputNames, cfg.OutputTensor, out.Rank)

	modelData, err := os.ReadFile(cfg.ONNX)
	if err != nil {
		return fmt.Errorf("reading model file for %q: %w", e.Name, err)
	}

	// Default intra_op_threads to cores−2 (reserve parse/dispatch CPU) when unset;
	// an explicit config value always wins.
	intraThreads := cfg.IntraOpThreads
	if intraThreads <= 0 {
		if cpuPolicy {
			intraThreads = e.cpuThreads
		} else {
			intraThreads = defaultIntraOpThreads()
		}
	}
	spinning := cfg.AllowsSpinning()
	if cpuPolicy && cfg.AllowSpinning == nil {
		spinning = false
	}

	execMode := onnx.ExecModeSequential
	if cfg.ExecutionMode == "parallel" {
		execMode = onnx.ExecModeParallel
	}

	// Width-one CPU workers run on their calling thread. Share the graph
	// across trials and serving, but give every worker its own tensors.
	type cpuWorkerFactory interface {
		NewCPUWorker() *onnx.RuntimeSession
		Close() error
	}
	var shared cpuWorkerFactory
	defer func() {
		if shared != nil {
			_ = shared.Close()
		}
	}()
	shareWorkers := false
	sessionFactoryFor := func(threads int) (onnx.Session, error) {
		if shared != nil {
			if threads == 1 {
				return shared.NewCPUWorker(), nil
			}
			err := shared.Close()
			shared = nil
			if err != nil {
				return nil, err
			}
		}
		sess, err := newRuntimeSession(modelData, cfg.ONNX, inputNames, []string{cfg.OutputTensor}, cfg.Dim, out.Rank,
			threads, cfg.InterOpThreads, execMode, spinning, providerCfg)
		if err == nil && shareWorkers && threads == 1 {
			if factory, ok := sess.(cpuWorkerFactory); ok {
				shared = factory
				return shared.NewCPUWorker(), nil
			}
		}
		return sess, err
	}
	sessionFactory := func() (onnx.Session, error) { return sessionFactoryFor(intraThreads) }

	maxBatchTokens := 0
	if cfg.Batching.MaxBatchTokens != nil {
		maxBatchTokens = *cfg.Batching.MaxBatchTokens
	}
	tokenizeWorkers := 0
	if cfg.TokenizeWorkers != nil {
		tokenizeWorkers = *cfg.TokenizeWorkers
	}
	timeoutMS := 0
	if cfg.Batching.Timeout != nil {
		timeoutMS = *cfg.Batching.Timeout
	}

	// Batch-determinism gating (default behavior, no config flag): whenever
	// batching would be enabled, verify the graph's output is independent of
	// batch composition; when it is not (dynamic activation quantization),
	// degrade to the worker pool — the deterministic single-row path the
	// explicit timeout: 0 configures today — and log a stable, greppable
	// line for operators and CI/deploy gates. "untested" only when batching
	// is off by config (nothing to gate). The verdict is computed at most
	// once per model lifetime: ensurePool runs once (GetOrInit's once / the
	// Preload path).
	var verified onnx.Session
	var probeErr error
	if timeoutMS > 0 {
		tolerance := e.BatchDeterminismTolerance()
		if isCUDA {
			verified, probeErr = pipeline.OpenCUDABatchSession(sessionFactory, tok, cfg.Dim, cfg.MaxLength, cfg.Normalize, cfg.Pooling, tolerance)
		} else {
			probeErr = pipeline.ProbeBatchDeterminism(sessionFactory, tok, cfg.Dim, cfg.MaxLength, cfg.Normalize, cfg.Pooling, tolerance)
		}
	}
	switch {
	case timeoutMS <= 0:
		e.BatchDeterminism, e.BatchDeterminismReason = "untested", "untested"
	case probeErr != nil:
		reason := "probe_error"
		if errors.Is(probeErr, pipeline.ErrBatchDependence) {
			reason = "dql_batch_dependence"
		}
		e.BatchDeterminism, e.BatchDeterminismReason = "failed", reason
		log.Printf("  %s: batch determinism probe failed (%v) — degrading to unbatched (worker pool); batch_determinism=failed reason=%s", e.Name, probeErr, reason)
		timeoutMS = 0
	default:
		e.BatchDeterminism, e.BatchDeterminismReason = "passed", "passed"
	}

	// The policy layout is finalised here, once the determinism probe has decided
	// whether the pool batches: an unbatched pool serves several runs at once, so
	// the share is split to leave room for a second run (see policyPoolLayout).
	if isCUDA {
		// The batcher holds one session regardless of the configured worker
		// count; report the effective layout, keeping numWorkers for an
		// unbatched pool.
		reportedWorkers := numWorkers
		if timeoutMS > 0 {
			reportedWorkers = 1
		}
		e.setLayout(layoutOutcome{Source: "gpu", Reason: "execution_provider=cuda", Workers: reportedWorkers, Threads: intraThreads})
		log.Printf("  %s: execution_provider=cuda layout workers=%d intra_op_threads=%d batched=%t explicit_workers=%t",
			e.Name, reportedWorkers, intraThreads, timeoutMS > 0, cfg.Workers > 0)
	} else if e.cpuPolicy {
		numWorkers, intraThreads = policyPoolLayout(e.cpuThreads, cfg.Workers, cfg.IntraOpThreads, timeoutMS > 0)
		e.policyThreads.Store(int64(intraThreads))
		if !e.calibrate || (cfg.IntraOpThreads > 0 && cfg.Workers > 0) {
			reason := "calibration_disabled"
			if cfg.IntraOpThreads > 0 && cfg.Workers > 0 {
				reason = "explicit_layout"
			}
			e.setLayout(layoutOutcome{Source: "policy", Reason: reason, Workers: numWorkers, Threads: intraThreads, Share: e.cpuThreads})
			log.Printf("  %s: policy layout workers=%d intra_op_threads=%d share=%d batched=%t reason=%s", e.Name, numWorkers, intraThreads, e.cpuThreads, timeoutMS > 0, reason)
		}
	}

	switch {
	case isCUDA:
		// GPU layout was fixed above; no CPU calibration or policy multiplication.
	case cpuPolicy && e.calibrate && (cfg.IntraOpThreads <= 0 || cfg.Workers <= 0):
		budget := max(1, e.cpuThreads)
		shareWorkers = timeoutMS == 0 && cfg.Workers <= 0 && execMode == onnx.ExecModeSequential
		// Trial the batch shape the pool actually serves: a batcher coalesces
		// concurrent requests, so single-row scoring under-provisions width.
		batch := 1
		if timeoutMS > 0 {
			batch = calibrationBatchRows
			if cfg.Batching.MaxBatch > 0 && cfg.Batching.MaxBatch < batch {
				batch = cfg.Batching.MaxBatch
			}
		}
		layout := calibrateLayout(func(threads int) (onnx.Session, error) {
			sess, err := sessionFactoryFor(threads)
			if err != nil {
				return nil, err
			}
			if e.cpuGate != nil {
				return &budgetedSession{Session: sess, gate: e.cpuGate, width: threads}, nil
			}
			return sess, nil
		}, tok, cfg.Dim, cfg.MaxLength, budget, autoTuneWorkers(cfg.ONNX, budget), cfg.IntraOpThreads, cfg.Workers, timeoutMS > 0, batch)
		// Never substitute the serial baseline just because the search timed out.
		switch {
		case layout.Source == "calibrated" || layout.Reason == "deadline_measured":
			intraThreads, numWorkers = layout.Threads, layout.Workers
		case layout.Reason == "deadline" && timeoutMS > 0 && e.pairSlots > 0:
			// Don't let an unmeasured batch width displace the other pool's workers.
			intraThreads = min(intraThreads, e.pairSlots)
		case layout.Reason == "over_budget" && shareWorkers && cfg.IntraOpThreads == 0 &&
			(cfg.CapacityProfile() == "throughput" || e.pairSlots > numWorkers) &&
			!e.cpuShareReclaimed && e.cpuBudget > numWorkers:
			// A one-token share cannot trial concurrent runs. Allow one extra
			// shared worker to borrow idle tokens, still charged at admission.
			if autoTuneWorkers(cfg.ONNX, numWorkers+1) > numWorkers {
				numWorkers++
			}
		}
		e.setLayout(layoutOutcome{Source: layout.Source, Reason: layout.Reason, Workers: numWorkers, Threads: intraThreads, Share: e.cpuThreads, Elapsed: layout.Elapsed})
		e.tunedThreads.Store(int64(intraThreads))
		e.tunedWorkers.Store(int64(numWorkers))
		log.Printf("  %s: layout workers=%d intra_op_threads=%d share=%d source=%s reason=%s elapsed=%s", e.Name, numWorkers, intraThreads, e.cpuThreads, layout.Source, layout.Reason, layout.Elapsed.Round(time.Millisecond))
	case cpuPolicy:
		e.tunedThreads.Store(int64(intraThreads))
		e.tunedWorkers.Store(int64(numWorkers))
	default:
		e.setLayout(layoutOutcome{Source: "legacy", Reason: "cpu_budget_off", Workers: numWorkers, Threads: intraThreads})
	}

	// A width that fills the budget was the measured defect (cpu_peak_tokens ==
	// capacity, runs admitted alone). The policy no longer derives one; an
	// operator still can, so say what it costs.
	if cpuPolicy && timeoutMS <= 0 && e.cpuGate != nil && intraThreads >= e.cpuGate.Capacity() {
		log.Printf("  %s: intra_op_threads=%d fills the admission budget %d — its runs are admitted alone; lower intra_op_threads to overlap runs", e.Name, intraThreads, e.cpuGate.Capacity())
	}

	poolFactory := func() (onnx.Session, error) {
		sess := verified
		if sess != nil {
			verified = nil // NewPool takes ownership, including on rollback.
		} else {
			var err error
			sess, err = sessionFactoryFor(intraThreads)
			if err != nil {
				return nil, err
			}
		}
		if admitCPU {
			width := intraThreads
			if isCUDA {
				width = 1
			}
			return &budgetedSession{Session: sess, gate: e.cpuGate, width: width}, nil
		}
		return sess, nil
	}
	pool, err := pipeline.NewPool(poolFactory, tok, numWorkers, cfg.Dim, cfg.MaxLength, cfg.Normalize, cfg.Pooling, timeoutMS, cfg.Batching.MaxBatch, maxBatchTokens, tokenizeWorkers, pipeline.WithProvider(providerCfg.Provider))
	if err != nil {
		return fmt.Errorf("creating pool for %q: %w", e.Name, err)
	}

	e.Pool = pool
	e.poolReady.Store(true)
	workers := numWorkers
	batchInfo := ""
	if timeoutMS > 0 {
		batchInfo = fmt.Sprintf(", batching=%dms/%d/%d", timeoutMS, cfg.Batching.MaxBatch, maxBatchTokens)
		workers = 1
	}
	log.Printf("  %s: %d workers ready (detected dim=%d%s)", e.Name, workers, cfg.Dim, batchInfo)
	return nil
}

// newNamedSession creates one named-tensor session for the scripted/image
// paths. It is a package var so tests can inject a partial-construction failure
// and count that already-opened sessions are closed.
var newNamedSession = func(data []byte, modelPath string, inputNames, outputNames []string, intraOpThreads, interOpThreads, execMode int, allowSpinning bool, provider onnx.ProviderConfig) (onnx.NamedSession, error) {
	return onnx.NewNamedRuntimeSessionFromBytes(data, modelPath, inputNames, outputNames, intraOpThreads, interOpThreads, execMode, allowSpinning, provider)
}

// ScriptResources lazily opens the generic named-tensor session and the
// word-aligned tokenizer a scripted evaluation needs, mirroring the pool's
// session options (weights bytes, graph inputs/outputs, thread counts). The
// embedding pool is intentionally not required: script models may not be
// embeddable at all (e.g. GLiNER's logits graph).
func (e *ModelEntry) ScriptResources() (*ScriptResources, error) {
	e.scriptOnce.Do(func() {
		e.scriptRes, e.scriptResErr = e.openScriptResources()
		if e.scriptRes != nil {
			e.scriptResPtr.Store(e.scriptRes)
		}
	})
	return e.scriptRes, e.scriptResErr
}

// ScriptDispatch reports the script path's cumulative dispatch wait and run
// microseconds, run count and live busy gauge, without opening resources.
// Zero values mean the model has not run a scripted inference yet.
func (e *ModelEntry) ScriptDispatch() (waitUs, runUs, runs, busy int64) {
	if res := e.scriptResPtr.Load(); res != nil {
		return res.DispatchCounters()
	}
	return 0, 0, 0, 0
}

// ScriptAutotune reports the script path's traffic class, in-flight count,
// current per-session allowance, the configured cap, and whether the runtime
// controller is active. Zero values mean script resources are not open yet.
func (e *ModelEntry) ScriptAutotune() (class string, inflight, current, target int64, active bool) {
	res := e.scriptResPtr.Load()
	if res == nil {
		return string(permit.ClassIdle), 0, 0, 0, false
	}
	return res.TrafficClass(), res.InFlight(), int64(res.Allowance()), int64(res.ConcurrencyCap()), res.AutotuneActive()
}

func (e *ModelEntry) openScriptResources() (*ScriptResources, error) {
	cfg := e.cfg
	resolvedProvider, err := e.resolveProvider()
	if err != nil {
		return nil, fmt.Errorf("resolving execution provider for %q: %w", e.Name, err)
	}
	isCUDA := resolvedProvider.Resolved.Provider == onnx.ProviderCUDA
	providerCfg := resolvedProvider.Resolved
	cpuPolicy := e.cpuPolicy && !isCUDA
	admitCPU := e.cpuPolicy && e.cpuGate != nil

	// The tokenizer is shared with the embedding pool, so a model that serves
	// both EMB and scripts loads exactly one.
	tok, err := e.sharedTokenizer()
	if err != nil {
		return nil, fmt.Errorf("loading tokenizer for %q: %w", e.Name, err)
	}

	inputNames, err := modelGraphInputs(cfg.ONNX)
	if err != nil {
		return nil, fmt.Errorf("reading input names for %q: %w", e.Name, err)
	}
	outInfo, err := modelGraphOutputs(cfg.ONNX)
	if err != nil {
		return nil, fmt.Errorf("reading output info for %q: %w", e.Name, err)
	}
	outputNames := make([]string, 0, len(outInfo))
	for n := range outInfo {
		outputNames = append(outputNames, n)
	}
	sort.Strings(outputNames)

	modelData, err := os.ReadFile(cfg.ONNX)
	if err != nil {
		return nil, fmt.Errorf("reading model file for %q: %w", e.Name, err)
	}

	execMode := onnx.ExecModeSequential
	if cfg.ExecutionMode == "parallel" {
		execMode = onnx.ExecModeParallel
	}

	// Capacity profile decides the creation-time layout: latency pins spinning
	// on and one caller per session; throughput pins spinning off and the full
	// cap; auto keeps the derived layout and enables runtime adaptation.
	// A profile selects a default layout only: an explicit allow_spinning or
	// autotune value always wins over it.
	profile := cfg.CapacityProfile()
	spinning := cfg.ScriptAllowsSpinning()
	callerCap := cfg.ScriptCallers()
	initialAllowance := callerCap
	autotune := cfg.AutotuneEnabled()
	switch profile {
	case "latency":
		if cfg.AllowSpinning == nil {
			spinning = true
		}
		initialAllowance = 1
		autotune = false
	case "throughput":
		if cfg.AllowSpinning == nil {
			spinning = false
		}
		initialAllowance = callerCap
	}

	// The auto-tuned default never exceeds the embedding path's real session
	// count (one for a batcher pool, one per worker otherwise), so scripting
	// cannot multiply a model's footprint beyond what the embedding path
	// already commits to. An explicitly configured script_workers is honoured
	// verbatim as an operator override (memory for parallelism), never clamped.
	numSessions := cfg.ScriptWorkers
	if numSessions <= 0 {
		switch {
		case isCUDA:
			numSessions = 1
		case cpuPolicy:
			numSessions = 1
		default:
			numSessions = effectiveEmbeddingSessions(&cfg)
		}
	}
	if tuned := int(e.tunedWorkers.Load()); cpuPolicy && cfg.ScriptWorkers <= 0 && tuned > 0 {
		numSessions = tuned
	}

	// Unset intra_op_threads divides the cores−2 budget across the sessions,
	// so workers × threads stays near the core count instead of multiplying it.
	// An explicit value is honoured verbatim.
	intraThreads := scriptIntraOpThreads(cfg.IntraOpThreads, numSessions, EffectiveNumCPU())
	if cpuPolicy && cfg.IntraOpThreads <= 0 {
		intraThreads = e.cpuThreads
		if tuned := int(e.tunedThreads.Load()); tuned > 0 {
			intraThreads = tuned
		}
	}

	sessions := make([]onnx.NamedSession, 0, numSessions)
	for i := 0; i < numSessions; i++ {
		sess, err := newNamedSession(
			modelData, cfg.ONNX, inputNames, outputNames, intraThreads, cfg.InterOpThreads, execMode, spinning, providerCfg,
		)
		if err != nil {
			for _, opened := range sessions {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("creating scripted session %d for %q: %w", i, e.Name, err)
		}
		if admitCPU {
			// The pool leases one session to at most ScriptCallers() concurrent
			// callers, so dividing the width charges the session's threads once
			// in total while they share its pool. Charging the full width per
			// caller would let the first run take the whole budget and serialise
			// the callers that script_callers_per_session exists to run together.
			charge := 1
			if !isCUDA {
				charge = max(1, (intraThreads+cfg.ScriptCallers()-1)/cfg.ScriptCallers())
			}
			sess = &budgetedNamedSession{NamedSession: sess, gate: e.cpuGate, width: charge}
		}
		sessions = append(sessions, sess)
	}

	split := bytes.Contains(modelData, []byte("DynamicQuantizeLinear"))
	if split {
		log.Printf("  %s: dynamic activation quantization — emb.run_batch runs items one at a time", e.Name)
	}

	e.scriptSessions.Store(int64(len(sessions)))
	e.scriptTokenizer.Store(true)

	res := &ScriptResources{
		sessions:   sessions,
		pool:       permit.New(sessions, numSessions*initialAllowance, numSessions*callerCap),
		Tokenizer:  tok,
		SplitBatch: split,
		name:       e.Name,
		cap:        callerCap,
		autotune:   autotune,
		stop:       make(chan struct{}),
	}
	res.allowance.Store(int64(initialAllowance))
	res.class.Store(permit.ClassIdle)
	if autotune {
		res.startSampler(EffectiveNumCPU())
	}
	return res, nil
}

// idleSessions was replaced by permit.Pool, which can be resized at runtime.

// newHubClient builds the Hugging Face client a download uses. It is a package
// var so tests can serve downloads from a local server.
var newHubClient = hfhub.New

var mkdirCachedArtifactParent = os.MkdirAll
var makeCachedArtifactTempDir = os.MkdirTemp
var publishCachedArtifact = os.Rename

func repairCachedArtifact(client *hfhub.Client, repo, remote, local string) error {
	if _, err := os.Stat(local); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("checking %s: %w", local, err)
	}
	if err := mkdirCachedArtifactParent(filepath.Dir(local), 0o755); err != nil {
		return fmt.Errorf("creating artifact directory for %s: %w", local, err)
	}
	tmpDir, err := makeCachedArtifactTempDir(filepath.Dir(local), ".emb-repair-*")
	if err != nil {
		return fmt.Errorf("creating repair directory beside %s: %w", local, err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	downloaded, err := client.Download(repo, remote, tmpDir)
	if err != nil {
		return err
	}
	if err := publishCachedArtifact(downloaded, local); err != nil {
		return fmt.Errorf("moving downloaded artifact to %s: %w", local, err)
	}
	return nil
}

func repairCachedTokenizer(cfg *config.ModelConfig, dir string, client *hfhub.Client) error {
	local := cfg.Tokenizer
	if local == "" && cfg.Image == nil {
		local = filepath.Join(dir, "tokenizer.json")
	}
	if local == "" {
		return nil
	}
	repo := cfg.TokenizerRepo
	if repo == "" {
		repo = cfg.ModelRepo
	}
	if repo == "" {
		return nil
	}
	candidates := []string{"tokenizer.json"}
	if cfg.OnnxFile == "" && cfg.TokenizerRepo == "" && cfg.ModelSubfolder != "" {
		prefix := strings.Trim(cfg.ModelSubfolder, "/") + "/"
		candidates = []string{prefix + "tokenizer.json", prefix + "tokenizer/tokenizer.json"}
	}
	for _, remote := range candidates {
		err := repairCachedArtifact(client, repo, remote, local)
		if err == nil {
			return nil
		}
		if !errors.Is(err, hfhub.ErrNotFound) {
			return fmt.Errorf("repairing cached tokenizer: %w", err)
		}
	}
	return fmt.Errorf("repairing cached tokenizer: %w", hfhub.ErrNotFound)
}

func cachedRemoteGraph(cfg *config.ModelConfig, client *hfhub.Client) (string, error) {
	if cfg.OnnxFile != "" {
		return filepath.ToSlash(cfg.OnnxFile), nil
	}
	files, err := client.ListFiles(cfg.ModelRepo)
	if err != nil {
		return "", err
	}
	prefix := strings.Trim(cfg.ModelSubfolder, "/")
	if prefix != "" {
		prefix += "/"
	}
	rel := make([]hfhub.FileInfo, 0, len(files))
	for _, file := range files {
		path := file.Path
		if prefix != "" {
			var ok bool
			path, ok = strings.CutPrefix(path, prefix)
			if !ok {
				continue
			}
		}
		rel = append(rel, hfhub.FileInfo{Path: path, Size: file.Size})
	}
	var selected *hfhub.FileInfo
	for _, name := range hfhub.QuantizedWeightNames {
		if filepath.Base(name) == filepath.Base(cfg.ONNX) {
			selected = client.FindQuantizedONNX(rel)
			break
		}
	}
	if selected == nil {
		selected = client.FindONNX(rel)
	}
	if selected == nil {
		return "", fmt.Errorf("no matching ONNX graph in model repository %q", cfg.ModelRepo)
	}
	return filepath.ToSlash(filepath.Join(prefix, selected.Path)), nil
}

func repairCachedModel(cfg *config.ModelConfig, dir string, client *hfhub.Client) error {
	if err := repairCachedTokenizer(cfg, dir, client); err != nil {
		return err
	}
	files, err := onnx.ExternalDataFiles(cfg.ONNX)
	if err != nil {
		return fmt.Errorf("reading cached ONNX graph %s: %w", cfg.ONNX, err)
	}
	graph := ""
	for _, local := range files {
		if _, err := os.Stat(local); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("checking %s: %w", local, err)
		}
		if graph == "" {
			graph, err = cachedRemoteGraph(cfg, client)
			if err != nil {
				return fmt.Errorf("resolving cached ONNX graph: %w", err)
			}
		}
		rel, _ := filepath.Rel(dir, local)
		remote := filepath.ToSlash(filepath.Join(filepath.Dir(graph), rel))
		if err := repairCachedArtifact(client, cfg.ModelRepo, remote, local); err != nil {
			return fmt.Errorf("repairing cached external data %s: %w", local, err)
		}
	}
	return nil
}

func downloadModel(cfg *config.ModelConfig, name string) error {
	dir := filepath.Dir(cfg.ONNX)
	if cfg.ONNX == "" {
		dir = filepath.Join("models", name)
		cfg.ONNX = filepath.Join(dir, "model.onnx")
		if cfg.Image == nil {
			cfg.Tokenizer = filepath.Join(dir, "tokenizer.json")
		}
	}
	if _, err := os.Stat(cfg.ONNX); err == nil {
		cached := *cfg
		if cfg.Quantize != "off" {
			for _, q := range hfhub.QuantizedWeightNames {
				cand := filepath.Join(dir, filepath.FromSlash(q))
				if _, err := os.Stat(cand); err == nil {
					cached.ONNX = cand
					break
				} else if !errors.Is(err, fs.ErrNotExist) {
					return fmt.Errorf("checking %s: %w", cand, err)
				}
			}
		}
		return repairCachedModel(&cached, dir, newHubClient())
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("checking %s: %w", cfg.ONNX, err)
	}
	// With quantize enabled the download writes the pre-quantized member next to
	// the configured fp32 path, which is never created. Without this the model
	// would re-download on every boot.
	if cfg.Quantize != "off" {
		for _, q := range hfhub.QuantizedWeightNames {
			cand := filepath.Join(dir, filepath.FromSlash(q))
			if _, err := os.Stat(cand); err == nil {
				cached := *cfg
				cached.ONNX = cand
				return repairCachedModel(&cached, dir, newHubClient())
			} else if !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("checking %s: %w", cand, err)
			}
		}
	}
	log.Printf("  downloading %s from %s...", name, cfg.ModelRepo)
	client := newHubClient()
	// A model may name an exact file and a separate tokenizer repo. CLAP and
	// X-CLIP both ship weights the conventional picker cannot find, and X-CLIP's
	// export carries no tokenizer at all.
	if cfg.OnnxFile != "" {
		if _, err := client.Download(cfg.ModelRepo, cfg.OnnxFile, dir); err != nil {
			return fmt.Errorf("downloading %s: %w", cfg.ModelRepo, err)
		}
		tokenizerRepo := cfg.TokenizerRepo
		if tokenizerRepo == "" {
			tokenizerRepo = cfg.ModelRepo
		}
		// Fetch only what the config asks for: an image-only model that needs no
		// tokenizer simply declares none (its repo may ship none), while a
		// dual-encoder model that names a tokenizer must get it or every text
		// command fails after a load that looked successful.
		if cfg.Tokenizer != "" {
			if _, err := os.Stat(cfg.Tokenizer); errors.Is(err, fs.ErrNotExist) {
				if _, err := client.Download(tokenizerRepo, "tokenizer.json", dir); err != nil {
					return fmt.Errorf("downloading tokenizer from %s: %w", tokenizerRepo, err)
				}
			} else if err != nil {
				return fmt.Errorf("checking %s: %w", cfg.Tokenizer, err)
			}
		}
		log.Printf("  downloaded %s to %s", name, dir)
		return nil
	}
	preferQuantized := cfg.Quantize != "off" && cfg.Quantize != ""
	if err := client.DownloadModel(cfg.ModelRepo, cfg.ModelSubfolder, dir, preferQuantized); err != nil {
		return fmt.Errorf("downloading %s: %w", cfg.ModelRepo, err)
	}
	log.Printf("  downloaded %s to %s", name, dir)
	return nil
}

func selectOutputTensor(outputs map[string]onnx.OutputInfo) (string, int) {
	var rank2Name, rank3Name, firstName string
	var firstRank int
	for name, info := range outputs {
		if firstName == "" {
			firstName = name
			firstRank = info.Rank
		}
		switch info.Rank {
		case 2:
			if rank2Name == "" {
				rank2Name = name
			}
		case 3:
			if rank3Name == "" {
				rank3Name = name
			}
		}
	}
	if rank2Name != "" {
		return rank2Name, 2
	}
	if rank3Name != "" {
		return rank3Name, 3
	}
	if firstName != "" {
		return firstName, firstRank
	}
	return "last_hidden_state", 3
}

func poolingForRank(rank int) string {
	if rank == 2 {
		return "none"
	}
	return "mean"
}

func resolveModelConfig(cfg *config.ModelConfig, name string) error {
	if cfg.Tokenizer == "" && cfg.ONNX != "" {
		cfg.Tokenizer = filepath.Join(filepath.Dir(cfg.ONNX), "tokenizer.json")
	}
	if cfg.MaxLength <= 0 && cfg.ONNX != "" {
		if ml, err := onnx.InferMaxLength(filepath.Dir(cfg.ONNX)); err == nil {
			cfg.MaxLength = ml
			log.Printf("  %s: detected max_length=%d from config.json", name, cfg.MaxLength)
		} else {
			cfg.MaxLength = 512
		}
	}
	if cfg.Dim <= 0 && cfg.ONNX != "" {
		if d, err := onnx.InferDim(cfg.ONNX); err == nil {
			cfg.Dim = d
			log.Printf("  %s: detected dim=%d from ONNX graph", name, cfg.Dim)
		}
	}
	if cfg.OutputTensor == "" || cfg.Pooling == "" {
		outInfo, err := modelGraphOutputs(cfg.ONNX)
		if err == nil {
			tensorName, rank := selectOutputTensor(outInfo)
			if cfg.OutputTensor == "" {
				cfg.OutputTensor = tensorName
				log.Printf("  %s: auto-detected output=%q rank=%d", name, cfg.OutputTensor, rank)
			}
			if cfg.Pooling == "" {
				cfg.Pooling = poolingForRank(rank)
				log.Printf("  %s: auto-detected pooling=%s", name, cfg.Pooling)
			}
		}
	}
	if cfg.Pooling == "" {
		cfg.Pooling = "mean"
	}
	if cfg.OutputTensor == "" {
		cfg.OutputTensor = "last_hidden_state"
	}
	// Batching is ON by default (1ms window) so every model gets the
	// performance path (token budget + async tokenization); explicit
	// `timeout: 0` opts back into the worker pool.
	if cfg.Batching.Timeout == nil {
		v := 1
		cfg.Batching.Timeout = &v
	}
	if cfg.Batching.MaxBatch <= 0 {
		cfg.Batching.MaxBatch = 32
	}
	// Unset max_batch_tokens defaults to TEI's 16384 when batching is enabled;
	// explicit 0 keeps count-only behavior.
	if *cfg.Batching.Timeout > 0 && cfg.Batching.MaxBatchTokens == nil {
		v := 16384
		cfg.Batching.MaxBatchTokens = &v
	}
	// Unset tokenize_workers defaults to min(4, cores) when batching is enabled;
	// explicit 0 keeps serial tokenize-in-run behavior.
	if *cfg.Batching.Timeout > 0 && cfg.TokenizeWorkers == nil {
		v := min(4, runtime.GOMAXPROCS(0))
		cfg.TokenizeWorkers = &v
	}
	return nil
}

// isQuantizedWeights reports whether a resolved weight path names pre-quantized
// weights: a filename-marked export (text_model_int8.onnx, model_quantized.onnx)
// or one resolved from the onnx/quantized/ layout. The load log and the EMB.INFO
// label read this one predicate so they cannot disagree.
func isQuantizedWeights(path string) bool {
	if strings.Contains(filepath.ToSlash(path), "quantized") {
		return true
	}
	return strings.Contains(filepath.Base(path), "int8")
}

// resolveQuantize normalizes the quantize setting and, when enabled, points
// cfg.ONNX at pre-quantized weights next to the current path when present.
func resolveQuantize(cfg *config.ModelConfig) error {
	if cfg.Quantize == "" {
		cfg.Quantize = "auto"
	}
	switch cfg.Quantize {
	case "auto", "on", "off":
	default:
		return fmt.Errorf("quantize must be auto|on|off, got %q", cfg.Quantize)
	}
	if cfg.Quantize == "off" || cfg.ONNX == "" {
		return nil
	}

	dir := filepath.Dir(cfg.ONNX)
	for _, name := range hfhub.QuantizedWeightNames {
		cand := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Stat(cand); err == nil {
			if cand != cfg.ONNX {
				log.Printf("  using int8 weights %s", cand)
				cfg.ONNX = cand
			}
			return nil
		}
	}
	if cfg.Quantize == "on" {
		return fmt.Errorf("quantize=on but no quantized weights found next to %q", cfg.ONNX)
	}
	return nil
}

func LoadModel(cfg config.ModelConfig, name string) (*ModelEntry, error) {
	return loadModel(cfg, name, true)
}

// LoadModelDeferred resolves model metadata and resources without preloading;
// callers can apply process policy before constructing sessions.
func LoadModelDeferred(cfg config.ModelConfig, name string) (*ModelEntry, error) {
	return loadModel(cfg, name, false)
}

func loadModel(cfg config.ModelConfig, name string, preload bool) (*ModelEntry, error) {
	if cfg.ModelRepo != "" {
		if err := downloadModel(&cfg, name); err != nil {
			return nil, err
		}
	}

	if err := resolveQuantize(&cfg); err != nil {
		return nil, err
	}

	// resolveModelConfig fills metadata from the graph; it never fails.
	_ = resolveModelConfig(&cfg, name)

	// Publish the resolved precision before lazy load so INFO can read it
	// without racing session creation.
	precision := "fp32"
	if isQuantizedWeights(cfg.ONNX) {
		precision = "int8"
	}
	if cfg.Quantize == "on" || cfg.Quantize == "auto" {
		log.Printf("  %s: quantization=%s weights=%s", name, precision, filepath.Base(cfg.ONNX))
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating model %q: %w", name, err)
	}

	entry := &ModelEntry{
		Name:         name,
		Dim:          cfg.Dim,
		cfg:          cfg,
		Quantization: precision,
	}

	if cfg.Image != nil {
		// Image declarations are resolved and validated at load, not on the first
		// EMB.IMG: a missing tensor, a rank that contradicts its selector, or an
		// undeterminable grid is a boot error. Resolution opens no session.
		if resolved := entry.resolveImage(); resolved.err != nil {
			return nil, fmt.Errorf("model %q: %w", name, resolved.err)
		} else {
			logImagePlan(name, resolved.plan, resolved.outputs, resolved.sources)
		}
	}

	if preload {
		if err := entry.Preload(); err != nil {
			_ = entry.closeResources()
			return nil, err
		}
	}

	return entry, nil
}

func (e *ModelEntry) Preload() error {
	cfg, name := e.cfg, e.Name
	if cfg.Preload {
		log.Printf("  preloading model %q...", name)
		e.once.Do(e.startLoad)
		if e.loadErr != nil {
			return e.loadErr
		}
	}
	if cfg.ScriptPreload {
		res, err := e.ScriptResources()
		if err != nil {
			return err
		}
		log.Printf("  preloaded scripted sessions for %q (workers=%d)", name, len(res.Sessions()))
	}
	if cfg.ImagePreload && cfg.Image != nil {
		if _, err := e.ImageResources(); err != nil {
			return err
		}
	}
	return nil
}

// ErrNotReady reports that a model's embedding layout is not decided yet. The
// request that met it did not wait for initialization: the layout is decided off
// the request path, and the caller gets an explicit answer it can retry.
var ErrNotReady = errors.New("not ready")

// ErrModelNotFound reports a lookup for a model that is not registered.
var ErrModelNotFound = errors.New("model not found")

// spawnBackgroundLoad runs a lazy initialization off the request path. It is a
// package var so tests can run that goroutine deterministically (before, during
// or after a Close).
var spawnBackgroundLoad = func(f func()) { go f() }

// ResolveReady returns a model entry whose embedding layout is decided, without
// ever initializing one on the caller's path. An undecided model is started in
// the background (once, idempotent) and reported as not ready, so no request
// runs calibration and no request waits on another request's initialization.
func (r *Registry) ResolveReady(name string) (*ModelEntry, error) {
	// Hold the read lock across the lookup so a concurrent Close (which takes
	// the write lock) waits for the decision instead of racing it.
	r.mu.RLock()
	entry, ok := r.models[name]
	if !ok {
		r.mu.RUnlock()
		return nil, fmt.Errorf("%w: %q", ErrModelNotFound, name)
	}
	if entry.layoutDecided() {
		r.mu.RUnlock()
		return entry, nil
	}

	// Start the load off the request path. once makes it single-flight, so
	// concurrent requests cannot each start a load or wait on one another;
	// loadKick makes the *goroutine* single-flight too, so a storm of not-ready
	// requests spawns one background load instead of one goroutine per request.
	// The read lock stays held across the spawn, so a Close already waiting
	// cannot clear the map before the load is registered. The goroutine then
	// takes the read lock itself and re-checks that its entry is still the
	// registered one: a registry closed in between no longer holds it, and the
	// load returns without opening a session. Holding the lock for the load's
	// duration (the goroutine's own RLock) is what makes Close wait for it
	// instead of closing resources under it.
	entry.loadKick.Do(func() {
		spawnBackgroundLoad(func() {
			r.mu.RLock()
			defer r.mu.RUnlock()
			if r.models[name] != entry {
				return
			}
			entry.once.Do(entry.startLoad)
		})
	})
	r.mu.RUnlock()

	if entry.layoutDecided() {
		return entry, nil
	}
	if err := entry.LoadError(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: model %q is initializing", ErrNotReady, name)
}

// startLoad runs the pool initialization once, marking the entry as started and
// finished so observers can tell "initializing" from "uninitialized" and
// "failed" without waiting for it.
func (e *ModelEntry) startLoad() {
	e.loadStarted.Store(true)
	defer e.loadDone.Store(true)
	e.loadErr = e.ensurePool()
}

// layoutDecided reports whether this model can serve embeddings now: its pool
// is published. The layout decision is written before the pool is built (so a
// caller can see the chosen layout while the sessions are still opening), which
// means a decided layout alone would let a request reach an unbuilt pool: require
// the pool. A caller that injected one publishes it too (see Add).
func (e *ModelEntry) layoutDecided() bool {
	return e.LoadedPool() != nil
}

// LoadError reports a failed initialization: nil while it is undecided, in
// flight, or has succeeded. It never waits for an initialization.
func (e *ModelEntry) LoadError() error {
	if !e.loadDone.Load() {
		return nil
	}
	return e.loadErr
}

// Status is the model's readiness answer, exported by EMB.MODELS: "ready" once
// its embedding layout is decided, "failed" once a load has failed, "loading"
// while initialization runs, "uninitialized" for a lazy model that has not been
// asked for anything yet. A failure reports no reason: the chain names host
// paths and is logged at load time. It reads published state only and never
// starts an initialization.
func (e *ModelEntry) Status() string {
	switch {
	case e.layoutDecided():
		return "ready"
	case e.loadDone.Load():
		if e.loadErr != nil {
			return "failed"
		}
		return "ready"
	case e.loadStarted.Load():
		return "loading"
	default:
		return "uninitialized"
	}
}

// LayoutsDecided reports whether every model that must be laid out at startup
// has a decided layout, naming the first blocker and its reason when not. Models
// configured without preload are intentionally lazy and never block readiness.
func (r *Registry) LayoutsDecided() (bool, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, entry := range r.models {
		if !entry.cfg.Preload || entry.layoutDecided() {
			continue
		}
		if err := entry.LoadError(); err != nil {
			return false, fmt.Sprintf("model %q: %v", entry.Name, err)
		}
		return false, fmt.Sprintf("model %q: layout not decided", entry.Name)
	}
	return true, ""
}

// PreloadOrder puts the smaller CPU share first so a batcher can account
// for the actual number of workers left by a failed determinism probe.
func (r *Registry) PreloadOrder() []*ModelEntry {
	entries := r.List()
	if r.cpuPlan.elastic && len(entries) == 2 && entries[0].cpuThreads > entries[1].cpuThreads {
		entries[0], entries[1] = entries[1], entries[0]
	}
	return entries
}

// Initialize loads the model's embedding pool and returns only when its layout
// is decided (or the load failed). It is the startup path: it holds the registry
// read lock for the load's duration, so a concurrent Close waits for it instead
// of closing resources under it. The request path uses ResolveReady, which never
// blocks on a load.
func (r *Registry) Initialize(name string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.models[name]
	if !ok {
		return fmt.Errorf("model '%s' not found", name)
	}
	entry.once.Do(func() {
		entry.pairSlots = r.pairFallbackSlots(entry)
		entry.startLoad()
	})
	return entry.loadErr
}

// Resolve returns a model entry without requiring the embedding pool. Script
// evaluation uses it so non-embeddable models (e.g. GLiNER logits graphs) can
// be addressed by name.
func (r *Registry) Resolve(name string) (*ModelEntry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.models[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrModelNotFound, name)
	}
	return entry, nil
}

func (r *Registry) Add(name string, entry *ModelEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry.Pool != nil {
		// The caller handed over a built pool: publish it as loaded so
		// observation and the request path agree that this model can serve.
		entry.poolReady.Store(true)
	}
	if r.cpuGate != nil {
		if entry.Pool != nil {
			// LoadModel preloads, so a caller that adds afterwards left this pool
			// with legacy sizing and no admission gate. Say so instead of running
			// one model outside the process budget silently.
			log.Printf("WARNING: model %q already built its pool before the CPU budget was applied; its sessions keep legacy sizing — use LoadModelDeferred then Add", name)
		}
		entry.cpuPolicy = true
		entry.cpuGate = r.cpuGate
		entry.cpuBudget = r.cpuPlan.Budget
		entry.cpuThreads = r.threadShare[name]
		entry.cpuShareReclaimed = r.reclaimedShares[name]
		entry.calibrate = r.calibrate
		if entry.cpuThreads < 1 {
			entry.cpuThreads = 1
		}
		threads := entry.cpuThreads
		if entry.cfg.IntraOpThreads > 0 {
			threads = entry.cfg.IntraOpThreads
		}
		embedSessions := 0
		if entry.Embeddable() {
			embedSessions = 1
			if entry.cfg.Batching.Timeout != nil && *entry.cfg.Batching.Timeout == 0 && entry.cfg.Workers > 0 {
				embedSessions = entry.cfg.Workers
			}
		}
		imageSessions := 0
		if entry.cfg.Image != nil {
			imageSessions = 1
		}
		log.Printf("CPU plan model=%q weight=%.3g intra_op_threads=%d resident_sessions=embed:%d,script:%d,image:%d", name, entry.cfg.AdmissionWeight(), threads, embedSessions, entry.configuredScriptSessions(), imageSessions)
		if threads > r.cpuPlan.Budget {
			log.Printf("WARNING: model %q intra_op_threads=%d exceeds cpu_budget=%d; its runs will be admitted alone", name, threads, r.cpuPlan.Budget)
		}
		if entry.cfg.AllowSpinning != nil && *entry.cfg.AllowSpinning {
			log.Printf("WARNING: model %q explicitly enables ORT spinning outside active CPU admission", name)
		}
	}
	// Tests and embedders may register an already-constructed pool. Publish its
	// initialized state before the entry becomes visible and consume Once so a
	// later GetOrInit does not try to rebuild it from absent config paths.
	if entry.Pool != nil {
		entry.poolReady.Store(true)
		entry.once.Do(func() {})
	}
	r.models[name] = entry
}

func (r *Registry) SetModelCount(n int) {
	r.totalModels.Store(int64(n))
}

func (r *Registry) List() []*ModelEntry {
	r.mu.RLock()
	list := make([]*ModelEntry, 0, len(r.models))
	for _, entry := range r.models {
		list = append(list, entry)
	}
	r.mu.RUnlock()
	// The registry is a map, so iteration order is randomized; sort by name so
	// EMB.MODELS (and any other listing) is deterministic across calls.
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

func (r *Registry) HasModel(name string) bool {
	r.mu.RLock()
	_, ok := r.models[name]
	r.mu.RUnlock()
	return ok
}

func (r *Registry) Fingerprints() (map[string]ModelFingerprint, error) {
	models := r.List()
	result := make(map[string]ModelFingerprint, len(models))
	for _, entry := range models {
		fingerprint, err := entry.Fingerprint()
		if err != nil {
			log.Printf("snapshot: skipping model %q fingerprint: %v", entry.Name, err)
			continue
		}
		result[entry.Name] = ModelFingerprint{Fingerprint: fingerprint, Dim: entry.Dim}
	}
	return result, nil
}

func (r *Registry) FingerprintState() map[string]ModelFingerprint {
	models := r.List()
	result := make(map[string]ModelFingerprint, len(models))
	for _, entry := range models {
		st := ModelFingerprint{Dim: entry.Dim}
		if entry.LoadedPool() != nil {
			fp, err := entry.Fingerprint()
			if err != nil {
				log.Printf("snapshot: skipping loaded model %q fingerprint: %v", entry.Name, err)
				result[entry.Name] = st
				continue
			}
			st.Fingerprint = fp
			st.Loaded = true
		}
		result[entry.Name] = st
	}
	return result
}

type ModelFingerprint struct {
	Fingerprint string
	Dim         int
	// Loaded reports whether the fingerprint was verified from the model this
	// run. Lazy (never-loaded) models have an empty fingerprint until their
	// first load; restore quarantines their entries until then.
	Loaded bool
}

func (r *Registry) TotalErrors() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var total int64
	for _, entry := range r.models {
		if pool := entry.LoadedPool(); pool != nil {
			total += pool.Stats().Errors
		}
	}
	return total
}

func (r *Registry) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		var closeErrs []error
		for _, entry := range r.models {
			closeErrs = append(closeErrs, entry.closeResources())
		}
		clear(r.models)
		r.closeErr = errors.Join(closeErrs...)
	})
	return r.closeErr
}

func (e *ModelEntry) closeResources() error {
	var closeErrs []error
	if pool := e.LoadedPool(); pool != nil {
		closeErrs = append(closeErrs, pool.Close())
	}
	if e.scriptRes != nil {
		e.scriptRes.stopSampler()
		for _, sess := range e.scriptRes.Sessions() {
			closeErrs = append(closeErrs, sess.Close())
		}
	}
	e.closeImageSessions()
	// The tokenizer is shared by every path and is released last, after all
	// workers and sessions that can reference it have stopped.
	if e.sharedTok != nil {
		closeErrs = append(closeErrs, e.sharedTok.Close())
	}
	return errors.Join(closeErrs...)
}
