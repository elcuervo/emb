package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/hfhub"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/tokenizer"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
)

// covSwapSeams installs the tokenizer/session/graph-metadata seams for one test
// and restores them afterwards.
func covSwapSeams(t *testing.T) {
	t.Helper()
	origTok, origRT := newTokenizer, newRuntimeSession
	origNamed := newNamedSession
	origIn, origOut := modelGraphInputs, modelGraphOutputs
	t.Cleanup(func() {
		newTokenizer, newRuntimeSession = origTok, origRT
		newNamedSession = origNamed
		modelGraphInputs, modelGraphOutputs = origIn, origOut
	})
}

// covGraphMeta stubs the graph metadata readers for a test.
func covGraphMeta(t *testing.T, inputs []string, outputs map[string]onnx.OutputInfo, err error) {
	t.Helper()
	modelGraphInputs = func(string) ([]string, error) { return inputs, err }
	modelGraphOutputs = func(string) (map[string]onnx.OutputInfo, error) { return outputs, err }
}

// lockedBuffer is a log sink safe to read while the sampler goroutine writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lockedBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

func (l *lockedBuffer) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}

func covCaptureLog(t *testing.T) *lockedBuffer {
	t.Helper()
	logged := &lockedBuffer{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	return logged
}

// --- cgroup/proc accounting -------------------------------------------------

func TestCgroupParsersRejectMalformedValues(t *testing.T) {
	for _, fields := range [][]string{
		{"abc", "100000"},
		{"0", "100000"},
		{"-1", "100000"},
		{"100000", "abc"},
		{"100000", "0"},
	} {
		if got, ok := parseCPUQuotaFloat(fields); ok || got != 0 {
			t.Fatalf("parseCPUQuotaFloat(%v) = (%v,%v), want (0,false)", fields, got, ok)
		}
	}
	for _, fields := range [][]string{{"100000", "abc"}, {"100000", "0"}, {"abc", "100000"}} {
		if got := parseCPUQuota(fields); got != 0 {
			t.Fatalf("parseCPUQuota(%v) = %d, want 0", fields, got)
		}
	}
}

func TestReadCurrentCPUQuotaWithoutAMembershipGroup(t *testing.T) {
	root := t.TempDir()
	for _, membership := range []string{"0::\n", "nothing-to-parse\n", ""} {
		file := filepath.Join(t.TempDir(), "cgroup")
		if err := os.WriteFile(file, []byte(membership), 0o600); err != nil {
			t.Fatal(err)
		}
		if quota, source := readCurrentCPUQuota(root, file); quota != 0 || source != "" {
			t.Fatalf("membership %q = (%v,%q), want no quota", membership, quota, source)
		}
	}
	if quota, source := readCurrentCPUQuota(root, filepath.Join(root, "missing")); quota != 0 || source != "" {
		t.Fatalf("unreadable membership = (%v,%q), want no quota", quota, source)
	}
}

func TestParseProcStatStealSkipsOtherLinesAndFailures(t *testing.T) {
	// Non-"cpu " lines are skipped; a malformed steal column fails the read.
	if _, ok := parseProcStatSteal("intr 1\ncpu0 1 2 3 4 5 6 7 8 9\n"); ok {
		t.Fatal("a per-core line without the aggregate cpu line parsed")
	}
	if _, ok := parseProcStatSteal("cpu  1 2 3 4 5 6 7 bad\n"); ok {
		t.Fatal("a malformed steal column parsed")
	}
	if _, ok := parseProcStatSteal(""); ok {
		t.Fatal("empty /proc/stat parsed")
	}
}

func TestReadCPUThrottleReadsStealFromProcStatPath(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cpu.stat"), []byte("nr_periods 10\nnr_throttled 2\nthrottled_usec 500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	procStat := filepath.Join(t.TempDir(), "stat")
	if err := os.WriteFile(procStat, []byte("cpu  1 2 3 4 5 6 7 42 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	prevRoot, prevStat := cgroupRoot, procStatPath
	cgroupRoot, procStatPath = root, procStat
	t.Cleanup(func() { cgroupRoot, procStatPath = prevRoot, prevStat })

	got := ReadCPUThrottle()
	if !got.Known || got.Periods != 10 || got.Throttled != 2 || got.ThrottleUs != 500 || got.StealUs != 420_000 {
		t.Fatalf("ReadCPUThrottle = %+v, want the cgroup counters plus steal", got)
	}

	// A /proc/stat without the steal column leaves the cgroup reading intact.
	if err := os.WriteFile(procStat, []byte("cpu  1 2 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = ReadCPUThrottle()
	if !got.Known || got.StealUs != 0 || got.Periods != 10 {
		t.Fatalf("ReadCPUThrottle = %+v, want cgroup-known with no steal", got)
	}
}

// --- resources --------------------------------------------------------------

func TestSampleUint64RejectsNonCounterMetrics(t *testing.T) {
	if got := sampleUint64("/gc/pauses:seconds"); got != 0 {
		t.Fatalf("sampleUint64(histogram) = %d, want 0", got)
	}
}

func TestCurrentMemoryUsageFallsBackWhenProcessIsUnreadable(t *testing.T) {
	orig := processMemoryInfo
	t.Cleanup(func() { processMemoryInfo = orig })

	processMemoryInfo = func(int32) (*process.MemoryInfoStat, error) { return nil, errors.New("no process") }
	got, fromRSS := CurrentMemoryUsage()
	if fromRSS || got == 0 {
		t.Fatalf("CurrentMemoryUsage = (%d,%v), want the heap fallback", got, fromRSS)
	}
	processMemoryInfo = func(int32) (*process.MemoryInfoStat, error) { return nil, nil }
	if got, fromRSS := CurrentMemoryUsage(); fromRSS || got == 0 {
		t.Fatalf("nil memory info = (%d,%v), want the heap fallback", got, fromRSS)
	}
}

func TestProcessCPUTimesReturnsZeroWhenUnavailable(t *testing.T) {
	orig := processTimes
	t.Cleanup(func() { processTimes = orig })
	processTimes = func(int32) (*cpu.TimesStat, error) { return nil, errors.New("no process") }
	if user, sys := ProcessCPUTimes(); user != 0 || sys != 0 {
		t.Fatalf("ProcessCPUTimes = (%d,%d), want zeros", user, sys)
	}
}

func TestTotalSystemMemoryReportsZeroWhenUnavailable(t *testing.T) {
	orig := hostMemory
	t.Cleanup(func() { hostMemory = orig })
	hostMemory = func() (*mem.VirtualMemoryStat, error) { return nil, errors.New("no memory info") }
	if got := TotalSystemMemory(); got != 0 {
		t.Fatalf("TotalSystemMemory = %d, want 0", got)
	}
}

// --- sampler ----------------------------------------------------------------

func TestCPUSamplerAdmitsWaiterAndReclaimsReserveOnStop(t *testing.T) {
	origTimes, origRoot := processTimes, cgroupRoot
	t.Cleanup(func() { processTimes, cgroupRoot = origTimes, origRoot })
	cgroupRoot = t.TempDir()
	processTimes = func(int32) (*cpu.TimesStat, error) { return &cpu.TimesStat{User: 1}, nil }

	reg := New()
	reg.cpuPlan = CPUPlan{Capacity: 4, Budget: 3, Reserve: 1, Enabled: true, elastic: true}
	reg.cpuGate = permit.NewBudget(3)
	release, err := reg.cpuGate.AcquireContext(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	stop := reg.StartCPUSampler()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	extra, err := reg.cpuGate.AcquireContext(ctx, 1)
	during := reg.CPUStatus()
	stop()
	if err != nil {
		t.Fatalf("waiting request never got the reserve: %v", err)
	}
	defer extra()
	if during.Budget != 4 || during.Active != 4 || during.Reserve != 0 {
		t.Fatalf("unexpected loan: %+v", during)
	}
	if after := reg.CPUStatus(); after.Budget != 3 || after.Reserve != 1 || after.Active != 4 {
		t.Fatalf("stop must reclaim capacity without preempting admitted work: %+v", after)
	}
}

func TestStopSamplerWithoutAChannelIsANoOp(t *testing.T) {
	(&ScriptResources{}).stopSampler()
}

func TestSamplerShrinksTheAllowanceOnSustainedLatency(t *testing.T) {
	prevTick, prevCPU := autotuneTick, sampleCPUTimes
	t.Cleanup(func() { autotuneTick, sampleCPUTimes = prevTick, prevCPU })
	autotuneTick = time.Millisecond

	res := idleScriptResources(&countingSession{closes: new(atomic.Int64)})
	res.cap = 4
	res.allowance.Store(4)
	sampleCPUTimes = func() (uint64, uint64) {
		// A completed run per window with real run time and no dispatch wait:
		// a latency-shaped sample, which shrinks after the dwell.
		res.runs.Add(1)
		res.runUs.Add(1000)
		return 0, 0
	}

	res.startSampler(1)
	defer res.stopSampler()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if res.Allowance() == 2 {
			if got := res.TrafficClass(); got != string(permit.ClassLatency) {
				t.Fatalf("traffic class = %q, want latency", got)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("sampler never shrank the allowance (allowance %d, class %q)", res.Allowance(), res.TrafficClass())
}

func TestSamplerRecommendsRaisingOnSaturation(t *testing.T) {
	prevTick, prevCPU := autotuneTick, sampleCPUTimes
	t.Cleanup(func() { autotuneTick, sampleCPUTimes = prevTick, prevCPU })
	autotuneTick = time.Millisecond

	res := idleScriptResources(&countingSession{closes: new(atomic.Int64)})
	var usec uint64
	sampleCPUTimes = func() (uint64, uint64) {
		res.runs.Add(1)
		usec += 1_000_000
		return usec, 0
	}
	logged := covCaptureLog(t)

	res.startSampler(1)
	defer res.stopSampler()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logged.String(), "CPU-saturated") {
			if got := res.TrafficClass(); got != string(permit.ClassSaturated) {
				t.Fatalf("traffic class = %q, want saturated", got)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("sampler never logged the recommendation (log %q, class %q)", logged.String(), res.TrafficClass())
}

// --- cpu budget -------------------------------------------------------------

func TestResolveCPUPlanSchedulerCapsCapacity(t *testing.T) {
	plan, err := ResolveCPUPlan(&config.Config{}, CPUAllowance{CPUs: 8, Scheduler: 2})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Capacity != 2 || plan.Budget != 2 {
		t.Fatalf("plan = %+v, want capacity and budget 2", plan)
	}
}

func TestResolveCPUPlanRejectsMalformedSettings(t *testing.T) {
	for _, budget := range []string{"abc", "0", "-3"} {
		if _, err := ResolveCPUPlan(&config.Config{CPUBudget: budget}, CPUAllowance{CPUs: 4}); err == nil {
			t.Fatalf("cpu_budget %q accepted", budget)
		}
	}
	reserve := 1
	if _, err := ResolveCPUPlan(&config.Config{CPUBudget: "3", CPUReserve: &reserve}, CPUAllowance{CPUs: 4}); err == nil {
		t.Fatal("cpu_budget and cpu_reserve together accepted")
	}
}

func TestModelThreadSharesEmptyAndNegativeBudget(t *testing.T) {
	if shares, reclaimed := modelThreadShares(map[string]config.ModelConfig{}, 4); len(shares) != 0 || reclaimed != nil {
		t.Fatalf("empty models = %v/%v, want an empty allocation", shares, reclaimed)
	}
	// A non-positive budget cannot reserve anything: every model is reclaimed
	// and the allocation loop must terminate instead of spinning.
	shares, reclaimed := modelThreadShares(map[string]config.ModelConfig{"a": {}}, -1)
	if shares["a"] != 0 || len(reclaimed) != 1 || reclaimed[0] != "a" {
		t.Fatalf("negative budget = %v/%v, want every model reclaimed", shares, reclaimed)
	}
}

func TestLogCPUPlanWarnsOverTheAllowance(t *testing.T) {
	logged := covCaptureLog(t)
	logCPUPlan(CPUPlan{Enabled: true, Warning: "cpu_budget 9 exceeds detected CPU capacity"})
	if !strings.Contains(logged.String(), "WARNING: cpu_budget 9") {
		t.Fatalf("log = %q, want the plan warning", logged.String())
	}
}

func TestBudgetedSessionsReportRejectedAdmission(t *testing.T) {
	gate := permit.NewBudget(1)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	sess := &budgetedSession{Session: budgetTestSession{}, gate: gate, width: 1}
	if _, _, err := sess.RunContextAdmitted(cancelled, nil, nil, 0, 0, 0); err == nil {
		t.Fatal("a cancelled wait was admitted")
	}

	named := &budgetedNamedSession{NamedSession: &fakeNamedSession{}, gate: gate, width: 1}
	if _, err := named.RunNamed(nil); err != nil {
		t.Fatalf("RunNamed: %v", err)
	}
	if _, _, err := named.RunNamedAdmitted(cancelled, nil); err == nil {
		t.Fatal("a cancelled named wait was admitted")
	}
	if _, waited, err := named.RunNamedAdmitted(context.Background(), nil); err != nil || waited != 0 {
		t.Fatalf("admitted named run = (%s,%v), want no wait and no error", waited, err)
	}
}

// --- ModelEntry observability ----------------------------------------------

func TestModelEntryScriptCounters(t *testing.T) {
	e := &ModelEntry{}
	e.RecordScriptedEvaluation(false)
	e.RecordScriptedEvaluation(true)
	requests, errs := e.ScriptStats()
	if requests != 2 || errs != 1 {
		t.Fatalf("ScriptStats = (%d,%d), want (2,1)", requests, errs)
	}
}

func TestCPUSettingsReportsTunedAndExplicitWidths(t *testing.T) {
	on := true
	tuned := &ModelEntry{cfg: config.ModelConfig{}}
	tuned.cpuPolicy = true
	tuned.cpuThreads = 2
	tuned.cpuBudget = 6
	tuned.tunedThreads.Store(5)
	if enabled, budget, share, threads, spinning := tuned.CPUSettings(); !enabled || budget != 6 || share != 2 || threads != 5 || spinning {
		t.Fatalf("tuned settings = (%v,%d,%d,%d,%v), want the tuned width 5", enabled, budget, share, threads, spinning)
	}

	policy := &ModelEntry{cfg: config.ModelConfig{AllowSpinning: &on}}
	policy.cpuPolicy = true
	policy.cpuThreads = 3
	policy.policyThreads.Store(4)
	if _, _, _, threads, _ := policy.CPUSettings(); threads != 4 {
		t.Fatalf("policy width = %d, want the policy's 4", threads)
	}

	explicit := &ModelEntry{cfg: config.ModelConfig{IntraOpThreads: 7, AllowSpinning: &on}}
	explicit.cpuPolicy = true
	explicit.cpuThreads = 3
	explicit.policyThreads.Store(4)
	if _, _, _, threads, spinning := explicit.CPUSettings(); threads != 7 || !spinning {
		t.Fatalf("explicit settings = (%d,%v), want width 7 and spinning on", threads, spinning)
	}

	legacy := &ModelEntry{}
	if enabled, _, _, threads, spinning := legacy.CPUSettings(); enabled || threads <= 0 || !spinning {
		t.Fatalf("legacy settings = (%v,%d,%v), want the default width with spinning", enabled, threads, spinning)
	}
}

func TestScriptResourcesAccessors(t *testing.T) {
	res := idleScriptResources(&countingSession{closes: new(atomic.Int64)})
	res.cap = 4
	if got := res.InFlight(); got != 0 {
		t.Fatalf("InFlight = %d, want 0", got)
	}
	if got := res.ConcurrencyCap(); got != 4 {
		t.Fatalf("ConcurrencyCap = %d, want 4", got)
	}
	if got := res.TrafficClass(); got != string(permit.ClassIdle) {
		t.Fatalf("TrafficClass = %q, want idle", got)
	}
	if got := (&ScriptResources{}).TrafficClass(); got != string(permit.ClassIdle) {
		t.Fatalf("unset class = %q, want the idle fallback", got)
	}
	res.class.Store(permit.ClassThroughput)
	if got := res.TrafficClass(); got != string(permit.ClassThroughput) {
		t.Fatalf("stored class = %q, want throughput", got)
	}
}

type covFailWriter struct{ err error }

func (w covFailWriter) Write([]byte) (int, error) { return 0, w.err }

func TestHashFileSurfacesOpenAndCopyFailures(t *testing.T) {
	if err := hashFile(io.Discard, filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("hashFile of a missing file returned no error")
	}
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := errors.New("sink failed")
	if err := hashFile(covFailWriter{err: want}, path); !errors.Is(err, want) {
		t.Fatalf("hashFile copy error = %v, want the sink failure", err)
	}
}

func TestFingerprintReportsUnreadableInputs(t *testing.T) {
	e := &ModelEntry{cfg: config.ModelConfig{ONNX: filepath.Join(t.TempDir(), "missing.onnx")}}
	if _, err := e.Fingerprint(); err == nil {
		t.Fatal("Fingerprint of a missing model returned no error")
	}
}

func TestNewWithConfigPropagatesPlanErrors(t *testing.T) {
	if _, err := NewWithConfig(&config.Config{CPUBudget: "nonsense"}); err == nil {
		t.Fatal("an invalid cpu_budget built a registry")
	}
}

func TestConfiguredScriptSessionsDerivation(t *testing.T) {
	zero := 0
	cases := []struct {
		name string
		e    *ModelEntry
		want int
	}{
		{name: "no script surface", e: &ModelEntry{}, want: 0},
		{name: "explicit workers", e: &ModelEntry{cfg: config.ModelConfig{ScriptWorkers: 3}}, want: 3},
		{name: "policy default", e: &ModelEntry{cfg: config.ModelConfig{ScriptPreload: true}, cpuPolicy: true}, want: 1},
		{
			name: "embedding sessions",
			e:    &ModelEntry{cfg: config.ModelConfig{Scripts: []config.ScriptEntry{{}}, Batching: config.BatchingConfig{Timeout: &zero}, Workers: 2}},
			want: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.e.configuredScriptSessions(); got != tc.want {
				t.Fatalf("configuredScriptSessions = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestThreadUsesDerivesEveryPath(t *testing.T) {
	e := &ModelEntry{
		Name: "m",
		cfg: config.ModelConfig{
			Dim:            4,
			Pooling:        "mean",
			ScriptWorkers:  4,
			IntraOpThreads: 0,
			Image:          &config.ImageConfig{},
		},
	}
	uses := e.threadUses()
	byPath := map[string]threadUse{}
	for _, u := range uses {
		byPath[u.path] = u
	}
	if u, ok := byPath["script"]; !ok || u.sessions != 4 || u.threads < 1 {
		t.Fatalf("script use = %+v, want 4 sessions with a divided width", byPath["script"])
	}
	if u, ok := byPath["image"]; !ok || u.sessions < 1 {
		t.Fatalf("image use = %+v, want at least one session", byPath["image"])
	}
	if u, ok := byPath["embed"]; !ok || u.sessions != 1 {
		t.Fatalf("embed use = %+v, want the batcher's single session", byPath["embed"])
	}
}

func TestWarnThreadBudgetNamesOversubscribedGroups(t *testing.T) {
	entries := []*ModelEntry{
		{Name: "a", cfg: config.ModelConfig{Dim: 4, Pooling: "mean", IntraOpThreads: 8}},
		{Name: "b", cfg: config.ModelConfig{Dim: 4, Pooling: "mean", IntraOpThreads: 8}},
	}
	logged := covCaptureLog(t)
	WarnThreadBudget(entries, 2)
	got := logged.String()
	if !strings.Contains(got, "oversubscribed") || !strings.Contains(got, "a/embed=1 sessions × 8 threads") {
		t.Fatalf("log = %q, want the contributing groups named", got)
	}
	logged.Reset()
	WarnThreadBudget(entries[:1], 64)
	if logged.Len() != 0 {
		t.Fatalf("within-budget log = %q, want silence", logged.String())
	}
}

func TestAutoTuneWorkersWithoutAMemoryReading(t *testing.T) {
	origMem := systemMemory
	t.Cleanup(func() { systemMemory = origMem })
	systemMemory = func() uint64 { return 0 }

	prevRoot := cgroupRoot
	cgroupRoot = t.TempDir()
	t.Cleanup(func() { cgroupRoot = prevRoot })

	got := autoTuneWorkers(filepath.Join(t.TempDir(), "absent.onnx"), 0)
	if got < 1 || got != EffectiveNumCPU() {
		t.Fatalf("autoTuneWorkers = %d, want the CPU allowance %d", got, EffectiveNumCPU())
	}
}

func TestAutoTuneWorkersHonorsTheCap(t *testing.T) {
	origMem := systemMemory
	t.Cleanup(func() { systemMemory = origMem })
	systemMemory = func() uint64 { return 0 }

	prevRoot := cgroupRoot
	cgroupRoot = t.TempDir()
	t.Cleanup(func() { cgroupRoot = prevRoot })
	if err := os.WriteFile(filepath.Join(cgroupRoot, "cpu.max"), []byte("800000 100000\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := autoTuneWorkers(filepath.Join(t.TempDir(), "absent.onnx"), 3); got != 3 {
		t.Fatalf("autoTuneWorkers(..., 3) = %d, want the 3-worker cap below the 8-core allowance", got)
	}
}

func TestSharedTokenizerReportsConstructionFailure(t *testing.T) {
	covSwapSeams(t)
	want := errors.New("tokenizer unavailable")
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }

	e := &ModelEntry{cfg: config.ModelConfig{Tokenizer: "tok"}}
	if _, err := e.sharedTokenizer(); !errors.Is(err, want) {
		t.Fatalf("sharedTokenizer error = %v, want the construction failure", err)
	}
	if _, err := e.sharedTokenizer(); !errors.Is(err, want) {
		t.Fatalf("second call error = %v, want the memoized failure", err)
	}
}

// --- ensurePool branches ----------------------------------------------------

func TestEnsurePoolReportsConstructionFailures(t *testing.T) {
	initORT(t)
	cfg := modelConfigOnMinilm(0, 1)

	t.Run("tokenizer", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("no tokenizer")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }
		e := &ModelEntry{Name: "x", cfg: cfg}
		if err := e.ensurePool(); !errors.Is(err, want) {
			t.Fatalf("ensurePool = %v, want the tokenizer failure", err)
		}
	})

	t.Run("input names", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("no inputs")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		modelGraphInputs = func(string) ([]string, error) { return nil, want }
		e := &ModelEntry{Name: "x", cfg: cfg}
		if err := e.ensurePool(); !errors.Is(err, want) {
			t.Fatalf("ensurePool = %v, want the input-name failure", err)
		}
	})

	t.Run("model bytes", func(t *testing.T) {
		covSwapSeams(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"last_hidden_state": {Rank: 3, Dim: 384}}, nil)
		bad := cfg
		bad.ONNX = filepath.Join(t.TempDir(), "missing.onnx")
		e := &ModelEntry{Name: "x", cfg: bad}
		if err := e.ensurePool(); err == nil || !strings.Contains(err.Error(), "reading model file") {
			t.Fatalf("ensurePool = %v, want the read failure", err)
		}
	})

	t.Run("pool creation", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("session failed")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
			return nil, want
		}
		e := &ModelEntry{Name: "x", cfg: cfg}
		if err := e.ensurePool(); !errors.Is(err, want) {
			t.Fatalf("ensurePool = %v, want the pool-creation failure", err)
		}
	})
}

func TestEnsurePoolAutoSelectsAMissingOutputTensor(t *testing.T) {
	initORT(t)
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	var outputs []string
	newRuntimeSession = func(_ []byte, _ string, _, out []string, _ int, _ int, _ int, _ int, _ int, _ bool, _ onnx.ProviderConfig) (onnx.Session, error) {
		outputs = out
		return &fakeSession{}, nil
	}

	cfg := modelConfigOnMinilm(0, 1)
	cfg.OutputTensor = "absent_tensor"
	cfg.Pooling = ""
	e := &ModelEntry{Name: "auto", Dim: cfg.Dim, cfg: cfg}
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	info, err := modelGraphOutputs(cfg.ONNX)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := selectOutputTensor(info)
	if len(outputs) != 1 || outputs[0] != want {
		t.Fatalf("session outputs = %v, want the auto-selected %q", outputs, want)
	}
}

func TestEnsurePoolHonoursParallelExecutionMode(t *testing.T) {
	initORT(t)
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	var mode int
	newRuntimeSession = func(_ []byte, _ string, _, _ []string, _ int, _ int, _ int, _ int, execMode int, _ bool, _ onnx.ProviderConfig) (onnx.Session, error) {
		mode = execMode
		return &fakeSession{}, nil
	}
	cfg := modelConfigOnMinilm(0, 1)
	cfg.ExecutionMode = "parallel"
	e := &ModelEntry{Name: "par", Dim: cfg.Dim, cfg: cfg}
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	if mode != onnx.ExecModeParallel {
		t.Fatalf("session exec mode = %d, want parallel", mode)
	}
}

// --- policy/calibration wiring ---------------------------------------------

// covPolicyEntry builds a policy-governed entry with the session seams faked, so
// ensurePool runs the calibration and admission paths.
func covPolicyEntry(t *testing.T, cfg config.ModelConfig, gate *permit.Budget, share int, session func() (onnx.Session, error)) *ModelEntry {
	t.Helper()
	if cfg.ExecutionProvider == "" {
		cfg.ExecutionProvider = "cpu"
	}
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
		return session()
	}
	e := &ModelEntry{Name: "policy", Dim: cfg.Dim, cfg: cfg}
	e.cpuPolicy = true
	e.calibrate = true
	e.cpuThreads = share
	e.cpuGate = gate
	e.cpuBudget = share
	return e
}

func TestEnsurePoolExplicitLayoutSkipsCalibration(t *testing.T) {
	cfg := modelConfigOnMinilm(1, 1)
	cfg.IntraOpThreads = 2
	e := covPolicyEntry(t, cfg, nil, 4, func() (onnx.Session, error) { return &fakeSession{}, nil })
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	outcome, ok := e.Layout()
	if !ok || outcome.Reason != "explicit_layout" || outcome.Source != "policy" {
		t.Fatalf("layout = %+v (ok=%v), want policy:explicit_layout", outcome, ok)
	}
}

func TestEnsurePoolCalibrationClampsTrialBatchToMaxBatch(t *testing.T) {
	cfg := modelConfigOnMinilm(1, 0)
	cfg.Batching.MaxBatch = 2
	e := covPolicyEntry(t, cfg, permit.NewBudget(4), 4, func() (onnx.Session, error) { return &fakeSession{}, nil })
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	if outcome, ok := e.Layout(); !ok || outcome.Source == "" {
		t.Fatalf("layout = %+v (ok=%v), want a decided layout", outcome, ok)
	}
}

type trackedCPUFactory struct {
	*onnx.RuntimeSession
	closes int
	err    error
}

func (f *trackedCPUFactory) Close() error {
	f.closes++
	return errors.Join(f.RuntimeSession.Close(), f.err)
}

func TestSharedCPUFactoryLifetime(t *testing.T) {
	requireMinilm(t)
	initORT(t)
	for _, tc := range []struct {
		name  string
		share int
		err   error
	}{
		{"workers survive factory close", 1, nil},
		{"width change fails to release factory", 4, errors.New("release graph")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// End calibration after the serial trial so the four-token policy
			// switches from a shared one-thread graph to two-thread sessions.
			now := time.Unix(0, 0)
			withCalibrationSeams(t, func() (uint64, uint64) {
				now = now.Add(time.Hour)
				return 1, 0
			}, func() time.Time { return now })
			covSwapSeams(t)
			var factory *trackedCPUFactory
			newRuntimeSession = func(data []byte, path string, inputs, outputs []string, dim, rank, intra, inter, mode int, spin bool, provider onnx.ProviderConfig) (onnx.Session, error) {
				if factory != nil {
					t.Fatal("opened another graph instead of sharing or stopping on release failure")
				}
				s, err := onnx.NewRuntimeSessionFromBytes(data, path, inputs, outputs, dim, rank, intra, inter, mode, spin, provider)
				if err != nil {
					return nil, err
				}
				factory = &trackedCPUFactory{RuntimeSession: s, err: tc.err}
				return factory, nil
			}
			cfg := modelConfigOnMinilm(0, 0)
			e := &ModelEntry{Name: "shared", Dim: cfg.Dim, cfg: cfg, cpuPolicy: true, calibrate: true, cpuThreads: tc.share}
			t.Cleanup(func() { _ = e.closeResources() })
			err := e.ensurePool()
			if !errors.Is(err, tc.err) || factory == nil || factory.closes != 1 {
				t.Fatalf("pool error=%v, factory=%+v, want error %v and one close", err, factory, tc.err)
			}
			if tc.err != nil {
				if e.LoadedPool() != nil {
					t.Fatal("published a pool after a failed width change")
				}
				return
			}
			resp, err := e.Pool.Embed([]string{"first", "second"})
			if err != nil || resp.Err != nil || len(resp.Embeddings) != 2 ||
				len(resp.Embeddings[0]) != cfg.Dim*4 || len(resp.Embeddings[1]) != cfg.Dim*4 ||
				bytes.Equal(resp.Embeddings[0], resp.Embeddings[1]) {
				t.Fatalf("shared workers failed to serve distinct embeddings: %v, %v", err, resp.Err)
			}
		})
	}
}

func TestEnsurePoolCalibrationSessionFailureKeepsThePolicyLayout(t *testing.T) {
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	want := errors.New("session unavailable")
	newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
		return nil, want
	}
	cfg := modelConfigOnMinilm(1, 0)
	e := &ModelEntry{Name: "cal", Dim: cfg.Dim, cfg: cfg}
	e.cpuPolicy = true
	e.calibrate = true
	e.cpuThreads = 4
	if err := e.ensurePool(); !errors.Is(err, want) {
		t.Fatalf("ensurePool = %v, want the session failure", err)
	}
	outcome, ok := e.Layout()
	if !ok || outcome.Source == "calibrated" {
		t.Fatalf("layout = %+v (ok=%v), want the non-calibrated policy layout", outcome, ok)
	}
}

func TestEnsurePoolWarnsWhenTheWidthFillsTheAdmissionBudget(t *testing.T) {
	logged := covCaptureLog(t)
	cfg := modelConfigOnMinilm(0, 1)
	cfg.IntraOpThreads = 2
	e := covPolicyEntry(t, cfg, permit.NewBudget(2), 2, func() (onnx.Session, error) { return &fakeSession{}, nil })
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	if !strings.Contains(logged.String(), "fills the admission budget") {
		t.Fatalf("log = %q, want the exclusive-admission warning", logged.String())
	}
}

// --- openScriptResources ----------------------------------------------------

func TestOpenScriptResourcesReportsFailures(t *testing.T) {
	t.Run("tokenizer", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("no tokenizer")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }
		e := &ModelEntry{Name: "x", cfg: config.ModelConfig{ONNX: "model.onnx"}}
		if _, err := e.ScriptResources(); !errors.Is(err, want) {
			t.Fatalf("ScriptResources = %v, want the tokenizer failure", err)
		}
	})

	t.Run("input names", func(t *testing.T) {
		covSwapSeams(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		want := errors.New("no inputs")
		modelGraphInputs = func(string) ([]string, error) { return nil, want }
		e := &ModelEntry{Name: "x"}
		if _, err := e.ScriptResources(); !errors.Is(err, want) {
			t.Fatalf("ScriptResources = %v, want the input-name failure", err)
		}
	})

	t.Run("output info", func(t *testing.T) {
		covSwapSeams(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		modelGraphInputs = func(string) ([]string, error) { return []string{"input_ids"}, nil }
		want := errors.New("no outputs")
		modelGraphOutputs = func(string) (map[string]onnx.OutputInfo, error) { return nil, want }
		e := &ModelEntry{Name: "x"}
		if _, err := e.ScriptResources(); !errors.Is(err, want) {
			t.Fatalf("ScriptResources = %v, want the output-info failure", err)
		}
	})

	t.Run("model bytes", func(t *testing.T) {
		covSwapSeams(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
		e := &ModelEntry{Name: "x", cfg: config.ModelConfig{ONNX: filepath.Join(t.TempDir(), "missing.onnx")}}
		if _, err := e.ScriptResources(); err == nil || !strings.Contains(err.Error(), "reading model file") {
			t.Fatalf("ScriptResources = %v, want the read failure", err)
		}
	})
}

func TestOpenScriptResourcesPolicyWrapsSessionsInTheGate(t *testing.T) {
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
	model := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(model, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	newNamedSession = func([]byte, string, []string, []string, int, int, int, bool, onnx.ProviderConfig) (onnx.NamedSession, error) {
		return &fakeNamedSession{}, nil
	}

	e := &ModelEntry{Name: "script", cfg: config.ModelConfig{
		ONNX:                    model,
		ExecutionProvider:       "cpu",
		IntraOpThreads:          4,
		ScriptCallersPerSession: 2,
	}}
	e.cpuPolicy = true
	e.cpuThreads = 2
	e.cpuGate = permit.NewBudget(2)
	res, err := e.ScriptResources()
	if err != nil {
		t.Fatalf("ScriptResources: %v", err)
	}
	if len(res.Sessions()) != 1 {
		t.Fatalf("sessions = %d, want the policy's single session", len(res.Sessions()))
	}
	if _, ok := res.Sessions()[0].(*budgetedNamedSession); !ok {
		t.Fatalf("session type = %T, want the gated wrapper", res.Sessions()[0])
	}
}

func TestOpenScriptResourcesUsesTunedCounts(t *testing.T) {
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
	model := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(model, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	var threads int
	newNamedSession = func(_ []byte, _ string, _, _ []string, intra int, _ int, _ int, _ bool, _ onnx.ProviderConfig) (onnx.NamedSession, error) {
		threads = intra
		return &fakeNamedSession{}, nil
	}
	e := &ModelEntry{Name: "tuned", cfg: config.ModelConfig{ONNX: model, ExecutionProvider: "cpu"}}
	e.cpuPolicy = true
	e.cpuThreads = 2
	e.tunedWorkers.Store(3)
	e.tunedThreads.Store(7)
	res, err := e.ScriptResources()
	if err != nil {
		t.Fatalf("ScriptResources: %v", err)
	}
	if len(res.Sessions()) != 3 || threads != 7 {
		t.Fatalf("sessions/threads = %d/%d, want the tuned 3/7", len(res.Sessions()), threads)
	}
}

func TestOpenScriptResourcesFlagsDynamicQuantization(t *testing.T) {
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
	model := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(model, []byte("weights DynamicQuantizeLinear weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	newNamedSession = func([]byte, string, []string, []string, int, int, int, bool, onnx.ProviderConfig) (onnx.NamedSession, error) {
		return &fakeNamedSession{}, nil
	}
	e := &ModelEntry{Name: "dql", cfg: config.ModelConfig{ONNX: model, ScriptWorkers: 1}}
	res, err := e.ScriptResources()
	if err != nil {
		t.Fatalf("ScriptResources: %v", err)
	}
	if !res.SplitBatch {
		t.Fatal("SplitBatch = false, want the dynamic-quantization flag")
	}
}

// --- Preload ----------------------------------------------------------------

func TestPreloadReportsFailures(t *testing.T) {
	t.Run("embedding load", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("no tokenizer")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }
		e := &ModelEntry{Name: "pre", cfg: config.ModelConfig{Preload: true, ONNX: "model.onnx"}}
		if err := e.Preload(); !errors.Is(err, want) {
			t.Fatalf("Preload = %v, want the load failure", err)
		}
	})

	t.Run("script preload", func(t *testing.T) {
		covSwapSeams(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
		want := errors.New("no session")
		newNamedSession = func([]byte, string, []string, []string, int, int, int, bool, onnx.ProviderConfig) (onnx.NamedSession, error) {
			return nil, want
		}
		model := filepath.Join(t.TempDir(), "model.onnx")
		if err := os.WriteFile(model, []byte("weights"), 0o600); err != nil {
			t.Fatal(err)
		}
		e := &ModelEntry{Name: "pre", cfg: config.ModelConfig{ScriptPreload: true, ONNX: model}}
		if err := e.Preload(); !errors.Is(err, want) {
			t.Fatalf("Preload = %v, want the scripted-session failure", err)
		}
	})

	t.Run("image preload", func(t *testing.T) {
		initORT(t)
		covSwapSeams(t)
		_, entry := loadModelFixture(t, imageFixtureConfig())
		entry.cfg.ImagePreload = true
		want := errors.New("no image session")
		newNamedSession = func([]byte, string, []string, []string, int, int, int, bool, onnx.ProviderConfig) (onnx.NamedSession, error) {
			return nil, want
		}
		if err := entry.Preload(); !errors.Is(err, want) {
			t.Fatalf("Preload = %v, want the image-session failure", err)
		}
	})
}

// --- readiness/observability ------------------------------------------------

func TestResolveReadyReturnsADecidedModel(t *testing.T) {
	reg := New()
	entry := &ModelEntry{Name: "ready", Pool: &pipeline.Pool{}}
	reg.Add("ready", entry)
	got, err := reg.ResolveReady("ready")
	if err != nil || got != entry {
		t.Fatalf("ResolveReady = (%v,%v), want the decided entry", got, err)
	}
}

func TestResolveReadyRunsTheBackgroundLoadSynchronously(t *testing.T) {
	orig := spawnBackgroundLoad
	t.Cleanup(func() { spawnBackgroundLoad = orig })
	spawnBackgroundLoad = func(f func()) { f() }

	t.Run("success", func(t *testing.T) {
		covSwapSeams(t)
		initORT(t)
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
		newRuntimeSession = func([]byte, string, []string, []string, int, int, int, int, int, bool, onnx.ProviderConfig) (onnx.Session, error) {
			return &fakeSession{}, nil
		}
		entry, err := LoadModelDeferred(modelConfigOnMinilm(0, 1), "lazy")
		if err != nil {
			t.Skipf("test model not present: %v", err)
		}
		reg := New()
		reg.Add("lazy", entry)
		t.Cleanup(func() { _ = reg.Close() })
		if got, err := reg.ResolveReady("lazy"); err != nil || got != entry {
			t.Fatalf("ResolveReady = (%v,%v), want the now-ready entry", got, err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		covSwapSeams(t)
		want := errors.New("no tokenizer")
		newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }
		reg := New()
		reg.Add("broken", &ModelEntry{Name: "broken", cfg: config.ModelConfig{ONNX: "model.onnx"}})
		if _, err := reg.ResolveReady("broken"); !errors.Is(err, want) {
			t.Fatalf("ResolveReady = %v, want the load failure", err)
		}
	})
}

func TestResolveReadyLoadAfterCloseOpensNothing(t *testing.T) {
	orig := spawnBackgroundLoad
	t.Cleanup(func() { spawnBackgroundLoad = orig })
	var deferred func()
	spawnBackgroundLoad = func(f func()) { deferred = f }

	entry := &ModelEntry{Name: "late", cfg: config.ModelConfig{ONNX: "model.onnx"}}
	reg := New()
	reg.Add("late", entry)
	if _, err := reg.ResolveReady("late"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("ResolveReady = %v, want ErrNotReady", err)
	}
	if deferred == nil {
		t.Fatal("ResolveReady started no background load")
	}
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	deferred()
	if entry.LoadedPool() != nil || entry.loadStarted.Load() {
		t.Fatal("a load started after Close opened resources")
	}
}

func TestStatusAndLoadErrorReportReadiness(t *testing.T) {
	ready := &ModelEntry{Pool: &pipeline.Pool{}}
	ready.poolReady.Store(true)
	if got := ready.Status(); got != "ready" {
		t.Fatalf("Status = %q, want ready", got)
	}

	failed := &ModelEntry{}
	failed.loadStarted.Store(true)
	failed.loadDone.Store(true)
	failed.loadErr = errors.New("load failed")
	if got := failed.Status(); got != "failed" {
		t.Fatalf("Status = %q, want failed", got)
	}
	if err := failed.LoadError(); err == nil {
		t.Fatal("LoadError = nil after a failed load")
	}

	done := &ModelEntry{}
	done.loadDone.Store(true)
	if got := done.Status(); got != "ready" {
		t.Fatalf("Status of a finished load = %q, want ready", got)
	}

	loading := &ModelEntry{}
	loading.loadStarted.Store(true)
	if got := loading.Status(); got != "loading" {
		t.Fatalf("Status = %q, want loading", got)
	}
	if err := loading.LoadError(); err != nil {
		t.Fatalf("LoadError while loading = %v, want nil", err)
	}

	if got := (&ModelEntry{}).Status(); got != "uninitialized" {
		t.Fatalf("Status = %q, want uninitialized", got)
	}
}

func TestLayoutsDecidedReportsBlockers(t *testing.T) {
	t.Run("lazy models never block", func(t *testing.T) {
		reg := New()
		reg.Add("lazy", &ModelEntry{Name: "lazy"})
		if ok, reason := reg.LayoutsDecided(); !ok || reason != "" {
			t.Fatalf("LayoutsDecided = (%v,%q), want ready", ok, reason)
		}
	})

	t.Run("preloaded model without a layout", func(t *testing.T) {
		reg := New()
		reg.Add("pending", &ModelEntry{Name: "pending", cfg: config.ModelConfig{Preload: true}})
		ok, reason := reg.LayoutsDecided()
		if ok || !strings.Contains(reason, "layout not decided") {
			t.Fatalf("LayoutsDecided = (%v,%q), want the undecided blocker", ok, reason)
		}
	})

	t.Run("preloaded model that failed", func(t *testing.T) {
		reg := New()
		entry := &ModelEntry{Name: "broken", cfg: config.ModelConfig{Preload: true}}
		entry.loadDone.Store(true)
		entry.loadErr = errors.New("load failed")
		reg.Add("broken", entry)
		ok, reason := reg.LayoutsDecided()
		if ok || !strings.Contains(reason, `model "broken": load failed`) {
			t.Fatalf("LayoutsDecided = (%v,%q), want the failure named", ok, reason)
		}
	})
}

func TestInitializeAndResolveLookups(t *testing.T) {
	reg := New()
	if err := reg.Initialize("absent"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Initialize = %v, want not found", err)
	}
	if _, err := reg.Resolve("absent"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("Resolve = %v, want ErrModelNotFound", err)
	}
	entry := &ModelEntry{Name: "m"}
	reg.Add("m", entry)
	if got, err := reg.Resolve("m"); err != nil || got != entry {
		t.Fatalf("Resolve = (%v,%v), want the registered entry", got, err)
	}
	if !reg.HasModel("m") || reg.HasModel("absent") {
		t.Fatal("HasModel disagrees with the registered model")
	}
	reg.SetModelCount(3)
	if got := reg.totalModels.Load(); got != 3 {
		t.Fatalf("model count = %d, want 3", got)
	}
}

func TestRegistryFingerprintViews(t *testing.T) {
	dir := t.TempDir()
	good := &ModelEntry{Name: "good", Dim: 4, cfg: config.ModelConfig{
		ONNX:      filepath.Join(dir, "model.onnx"),
		Tokenizer: filepath.Join(dir, "tokenizer.json"),
	}}
	for _, path := range []string{good.cfg.ONNX, good.cfg.Tokenizer} {
		if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	broken := &ModelEntry{Name: "broken", Dim: 2, cfg: config.ModelConfig{
		ONNX: filepath.Join(dir, "missing.onnx"),
	}}

	reg := New()
	reg.Add("good", good)
	reg.Add("broken", broken)

	prints, err := reg.Fingerprints()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := prints["good"]; !ok || prints["good"].Dim != 4 || prints["good"].Fingerprint == "" {
		t.Fatalf("fingerprints = %+v, want the readable model", prints)
	}
	if _, ok := prints["broken"]; ok {
		t.Fatalf("fingerprints = %+v, want the unreadable model skipped", prints)
	}

	loaded := &ModelEntry{Name: "loaded", Dim: 4, cfg: good.cfg, Pool: &pipeline.Pool{}}
	unreadable := &ModelEntry{Name: "unreadable", Dim: 2, cfg: broken.cfg, Pool: &pipeline.Pool{}}
	state := New()
	state.Add("loaded", loaded)
	state.Add("unreadable", unreadable)
	state.Add("lazy", &ModelEntry{Name: "lazy", Dim: 7})

	got := state.FingerprintState()
	if st := got["loaded"]; !st.Loaded || st.Fingerprint == "" || st.Dim != 4 {
		t.Fatalf("loaded state = %+v, want a verified fingerprint", st)
	}
	if st := got["unreadable"]; st.Loaded || st.Fingerprint != "" || st.Dim != 2 {
		t.Fatalf("unreadable state = %+v, want the unverified entry", st)
	}
	if st := got["lazy"]; st.Loaded || st.Fingerprint != "" || st.Dim != 7 {
		t.Fatalf("lazy state = %+v, want the untouched entry", st)
	}
}

func TestTotalErrorsSumsLoadedPools(t *testing.T) {
	reg := New()
	reg.Add("p", &ModelEntry{Name: "p", Pool: &pipeline.Pool{}})
	reg.Add("lazy", &ModelEntry{Name: "lazy"})
	if got := reg.TotalErrors(); got != 0 {
		t.Fatalf("TotalErrors = %d, want 0", got)
	}
}

func TestAddAccountsForResidentSessions(t *testing.T) {
	reg, err := NewWithConfig(&config.Config{Models: map[string]config.ModelConfig{"m": {}}})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	logged := covCaptureLog(t)
	reg.Add("m", &ModelEntry{Name: "m", cfg: config.ModelConfig{
		Dim:     4,
		Pooling: "mean",
		Workers: 3,
		Batching: config.BatchingConfig{
			Timeout: &zero,
		},
		Image: &config.ImageConfig{},
	}})
	entry := reg.models["m"]
	if !entry.cpuPolicy || entry.cpuGate == nil {
		t.Fatal("the added model was not governed by the CPU policy")
	}
	if !strings.Contains(logged.String(), "embed:3") || !strings.Contains(logged.String(), "image:1") {
		t.Fatalf("log = %q, want the resident session counts", logged.String())
	}
}

func TestSelectOutputTensorFallsBackToTheOnlyOutput(t *testing.T) {
	name, rank := selectOutputTensor(map[string]onnx.OutputInfo{
		"logits": {Name: "logits", Rank: 4, Dim: 8},
	})
	if name != "logits" || rank != 4 {
		t.Fatalf("selectOutputTensor = (%q,%d), want the only output", name, rank)
	}
}

// --- downloadModel ----------------------------------------------------------

// covHubClient starts a local Hub stand-in and points newHubClient at it.
// weightStatus/tokenizerStatus drive the two transfer outcomes.
func covHubClient(t *testing.T, weightStatus, tokenizerStatus int, paths *[]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if paths != nil {
			*paths = append(*paths, r.URL.Path)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/models/"):
			_, _ = w.Write([]byte(`{"siblings":[{"rfilename":"model.onnx"}]}`))
		case strings.HasSuffix(r.URL.Path, "model.onnx"):
			if weightStatus != http.StatusOK {
				w.WriteHeader(weightStatus)
				return
			}
			_, _ = w.Write([]byte("weights"))
		case strings.HasSuffix(r.URL.Path, "tokenizer.json") && tokenizerStatus != http.StatusNotFound:
			if tokenizerStatus != http.StatusOK {
				w.WriteHeader(tokenizerStatus)
				return
			}
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	orig := newHubClient
	t.Cleanup(func() { newHubClient = orig })
	newHubClient = func() *hfhub.Client {
		return &hfhub.Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
	}
}

func cachedArtifactHub(t *testing.T, artifacts map[string][]byte, failures map[string]int, requests *[]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/models/") {
			siblings := []hfhub.FileInfo{{Path: "model.onnx"}, {Path: "model_quantized.onnx"}}
			for path, data := range artifacts {
				siblings = append(siblings, hfhub.FileInfo{Path: path, Size: int64(len(data))})
			}
			_ = json.NewEncoder(w).Encode(struct {
				Siblings []hfhub.FileInfo `json:"siblings"`
			}{Siblings: siblings})
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/test/model/resolve/main/")
		*requests = append(*requests, name)
		if status := failures[name]; status != 0 {
			w.WriteHeader(status)
			return
		}
		data, ok := artifacts[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	orig := newHubClient
	t.Cleanup(func() { newHubClient = orig })
	newHubClient = func() *hfhub.Client { return &hfhub.Client{HTTPClient: srv.Client(), BaseURL: srv.URL} }
}

func TestDownloadModelRepairsCachedArtifacts(t *testing.T) {
	t.Run("missing tokenizer and split weights", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("weights/model.onnx.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{
			"tokenizer.json":          []byte("{}"),
			"weights/model.onnx.data": []byte("split weights"),
		}, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Tokenizer: filepath.Join(dir, "nested", "tokenizer.json")}
		if err := downloadModel(cfg, "cached"); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{cfg.Tokenizer, filepath.Join(dir, "weights", "model.onnx.data")} {
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("repaired artifact %s: %v", file, err)
			}
		}
		if len(requests) != 2 {
			t.Fatalf("download requests = %v, want tokenizer and split weights only", requests)
		}
	})

	t.Run("transfer failure preserves graph", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("model.onnx.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		tokenizer := filepath.Join(dir, "tokenizer.json")
		if err := os.WriteFile(tokenizer, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, nil, map[string]int{"model.onnx.data": http.StatusInternalServerError}, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Tokenizer: tokenizer}
		if err := downloadModel(cfg, "cached"); err == nil {
			t.Fatal("missing split weights with failed transfer were accepted")
		}
		if _, err := os.Stat(graph); err != nil {
			t.Fatalf("cached graph was removed: %v", err)
		}
		if len(requests) != 1 || requests[0] != "model.onnx.data" {
			t.Fatalf("download requests = %v, want sidecar only", requests)
		}
	})

	t.Run("image-only model repairs weights without tokenizer", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("model.onnx.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{"model.onnx.data": []byte("weights")}, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Image: &config.ImageConfig{Size: 224}}
		if err := downloadModel(cfg, "image"); err != nil {
			t.Fatalf("image-only cached model: %v", err)
		}
		if len(requests) != 1 || requests[0] != "model.onnx.data" {
			t.Fatalf("image-only downloads = %v, want sidecar only", requests)
		}
	})

	t.Run("complete offline cache", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("model.onnx.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(graph+".data", []byte("weights"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "tokenizer.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, nil, map[string]int{"model.onnx.data": http.StatusInternalServerError}, &requests)
		if err := downloadModel(&config.ModelConfig{ModelRepo: "test/model", ONNX: graph}, "offline"); err != nil {
			t.Fatalf("complete offline cache: %v", err)
		}
		if len(requests) != 0 {
			t.Fatalf("complete offline cache requested files: %v", requests)
		}
	})

	t.Run("quantized graph sidecar", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		quantized := filepath.Join(dir, "model_quantized.onnx")
		for _, path := range []string{graph, quantized} {
			if err := os.WriteFile(path, externalGraphBytes("model_quantized.onnx.data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "tokenizer.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{"model_quantized.onnx.data": []byte("weights")}, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Quantize: "auto"}
		if err := downloadModel(cfg, "quantized"); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 1 || requests[0] != "model_quantized.onnx.data" {
			t.Fatalf("download requests = %v, want quantized graph sidecar", requests)
		}
	})

	t.Run("non-absence stat error", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Join(dir, "not-a-directory")
		if err := os.WriteFile(parent, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, nil, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Tokenizer: filepath.Join(parent, "tokenizer.json")}
		if err := downloadModel(cfg, "bad-cache"); err == nil || !strings.Contains(err.Error(), "checking") {
			t.Fatalf("downloadModel error = %v, want tokenizer stat failure", err)
		}
		if len(requests) != 0 {
			t.Fatalf("stat error triggered downloads: %v", requests)
		}
	})
	t.Run("implicit text tokenizer and nested checkpoint candidates", func(t *testing.T) {
		for _, tc := range []struct {
			name, subfolder, remote string
		}{
			{name: "implicit root", remote: "tokenizer.json"},
			{name: "nested tokenizer", subfolder: "multilingual", remote: "multilingual/tokenizer/tokenizer.json"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				graph := filepath.Join(dir, "model.onnx")
				if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
					t.Fatal(err)
				}
				var requests []string
				cachedArtifactHub(t, map[string][]byte{tc.remote: []byte("selected tokenizer")}, nil, &requests)
				cfg := &config.ModelConfig{ModelRepo: "test/model", ModelSubfolder: tc.subfolder, ONNX: graph}
				if err := downloadModel(cfg, "implicit"); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(dir, "tokenizer.json"))
				if err != nil || string(got) != "selected tokenizer" {
					t.Fatalf("repaired default tokenizer = %q, %v", got, err)
				}
				if len(requests) == 0 || requests[len(requests)-1] != tc.remote {
					t.Fatalf("download requests = %v, want %q", requests, tc.remote)
				}
			})
		}
	})

	t.Run("preserves colliding tokenizer basename", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
			t.Fatal(err)
		}
		existing := filepath.Join(dir, "tokenizer.json")
		if err := os.WriteFile(existing, []byte("other model tokenizer"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{"tokenizer.json": []byte("requested tokenizer")}, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Tokenizer: filepath.Join(dir, "custom.json")}
		if err := downloadModel(cfg, "custom"); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{existing: "other model tokenizer", cfg.Tokenizer: "requested tokenizer"} {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want {
				t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
			}
		}
	})

	t.Run("resolves nested external-data path", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("model.onnx.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{
			"multilingual/onnx/model.onnx":      []byte("remote graph"),
			"multilingual/onnx/model.onnx.data": []byte("remote weights"),
		}, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ModelSubfolder: "multilingual", ONNX: graph, Image: &config.ImageConfig{Size: 224}}
		if err := downloadModel(cfg, "nested"); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 1 || requests[0] != "multilingual/onnx/model.onnx.data" {
			t.Fatalf("download requests = %v, want nested sidecar", requests)
		}
		got, err := os.ReadFile(graph + ".data")
		if err != nil || string(got) != "remote weights" {
			t.Fatalf("repaired sidecar = %q, %v", got, err)
		}
	})

	t.Run("install failure is returned", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, map[string][]byte{"tokenizer.json": []byte("tokenizer")}, nil, &requests)
		want := errors.New("install failed")
		old := publishCachedArtifact
		publishCachedArtifact = func(string, string) error { return want }
		t.Cleanup(func() { publishCachedArtifact = old })
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Tokenizer: filepath.Join(dir, "custom.json")}
		if err := downloadModel(cfg, "install"); !errors.Is(err, want) {
			t.Fatalf("downloadModel error = %v, want %v", err, want)
		}
	})

	t.Run("unreadable cached graph is returned", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &config.ModelConfig{ONNX: dir, Image: &config.ImageConfig{Size: 224}}
		if err := downloadModel(cfg, "directory"); err == nil || !strings.Contains(err.Error(), "reading cached ONNX graph") {
			t.Fatalf("downloadModel error = %v, want graph read failure", err)
		}
	})
}

func cachedArtifactListClient(t *testing.T, status int, files []hfhub.FileInfo) *hfhub.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(struct {
			Siblings []hfhub.FileInfo `json:"siblings"`
		}{Siblings: files})
	}))
	t.Cleanup(srv.Close)
	return &hfhub.Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
}

func TestCachedArtifactRepairFailures(t *testing.T) {
	t.Run("directory creation failures", func(t *testing.T) {
		dir := t.TempDir()
		want := errors.New("filesystem unavailable")
		oldMkdir, oldTemp := mkdirCachedArtifactParent, makeCachedArtifactTempDir
		t.Cleanup(func() {
			mkdirCachedArtifactParent, makeCachedArtifactTempDir = oldMkdir, oldTemp
		})
		mkdirCachedArtifactParent = func(string, os.FileMode) error { return want }
		if err := repairCachedArtifact(nil, "", "", filepath.Join(dir, "artifact")); !errors.Is(err, want) {
			t.Fatalf("mkdir error = %v, want %v", err, want)
		}
		mkdirCachedArtifactParent = oldMkdir
		makeCachedArtifactTempDir = func(string, string) (string, error) { return "", want }
		if err := repairCachedArtifact(nil, "", "", filepath.Join(dir, "artifact")); !errors.Is(err, want) {
			t.Fatalf("temp dir error = %v, want %v", err, want)
		}
	})

	t.Run("tokenizer candidates exhausted", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
			t.Fatal(err)
		}
		var requests []string
		cachedArtifactHub(t, nil, nil, &requests)
		cfg := &config.ModelConfig{ModelRepo: "test/model", ModelSubfolder: "multilingual", ONNX: graph}
		if err := downloadModel(cfg, "missing-tokenizer"); !errors.Is(err, hfhub.ErrNotFound) {
			t.Fatalf("downloadModel error = %v, want tokenizer not found", err)
		}
	})

	t.Run("remote graph resolution", func(t *testing.T) {
		explicit := &config.ModelConfig{OnnxFile: "onnx/model.onnx"}
		graph, err := cachedRemoteGraph(explicit, nil)
		if err != nil || graph != "onnx/model.onnx" {
			t.Fatalf("explicit remote graph = %q, %v", graph, err)
		}
		cfg := &config.ModelConfig{ModelRepo: "test/model"}
		if _, err := cachedRemoteGraph(cfg, cachedArtifactListClient(t, http.StatusOK, []hfhub.FileInfo{{Path: "README.md"}})); err == nil {
			t.Fatal("missing graph accepted")
		}
		if _, err := cachedRemoteGraph(cfg, cachedArtifactListClient(t, http.StatusInternalServerError, nil)); err == nil {
			t.Fatal("failed file listing accepted")
		}
	})

	t.Run("sidecar failures", func(t *testing.T) {
		dir := t.TempDir()
		graph := filepath.Join(dir, "model.onnx")
		if err := os.WriteFile(graph, externalGraphBytes("sidecar.data"), 0o600); err != nil {
			t.Fatal(err)
		}
		loop := filepath.Join(dir, "sidecar.data")
		if err := os.Symlink(loop, loop); err != nil {
			t.Fatal(err)
		}
		cfg := &config.ModelConfig{ModelRepo: "test/model", ONNX: graph, Image: &config.ImageConfig{Size: 224}}
		if err := repairCachedModel(cfg, dir, nil); err == nil || !strings.Contains(err.Error(), "checking") {
			t.Fatalf("sidecar stat error = %v, want checking error", err)
		}

		if err := os.Remove(loop); err != nil {
			t.Fatal(err)
		}
		if err := repairCachedModel(cfg, dir, cachedArtifactListClient(t, http.StatusInternalServerError, nil)); err == nil || !strings.Contains(err.Error(), "resolving cached ONNX graph") {
			t.Fatalf("remote graph resolution error = %v, want resolution error", err)
		}
		var requests []string
		cachedArtifactHub(t, nil, nil, &requests)
		if err := repairCachedModel(cfg, dir, newHubClient()); err == nil || !strings.Contains(err.Error(), "repairing cached external data") {
			t.Fatalf("sidecar download error = %v, want repair error", err)
		}
	})
}

func TestDownloadModelReturnsQuantizedCandidateStatError(t *testing.T) {
	dir := t.TempDir()
	graph := filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(graph, []byte("graph"), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, hfhub.QuantizedWeightNames[0])
	if err := os.MkdirAll(filepath.Dir(candidate), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(candidate, candidate); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ModelConfig{ONNX: graph, Quantize: "auto"}
	if err := downloadModel(cfg, "quantized-stat"); err == nil || !strings.Contains(err.Error(), "checking") {
		t.Fatalf("downloadModel error = %v, want quantized candidate stat error", err)
	}
}

func TestDownloadModelAutoPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	covHubClient(t, http.StatusOK, http.StatusNotFound, nil)
	cfg := &config.ModelConfig{ModelRepo: "test/model", Quantize: "off"}
	if err := downloadModel(cfg, "auto"); err != nil {
		t.Fatalf("downloadModel: %v", err)
	}
	if _, err := os.Stat(cfg.ONNX); err != nil {
		t.Fatalf("weights not downloaded to %s: %v", cfg.ONNX, err)
	}
	if cfg.Tokenizer != filepath.Join("models", "auto", "tokenizer.json") {
		t.Fatalf("tokenizer path = %q, want the conventional sibling", cfg.Tokenizer)
	}
}

func TestDownloadModelExactFileAndTokenizer(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	covHubClient(t, http.StatusOK, http.StatusOK, &paths)
	cfg := &config.ModelConfig{
		ModelRepo:     "test/model",
		TokenizerRepo: "test/tok",
		OnnxFile:      "onnx/model.onnx",
		ONNX:          filepath.Join(dir, "model.onnx"),
		Tokenizer:     filepath.Join(dir, "tokenizer.json"),
		Quantize:      "off",
	}
	if err := downloadModel(cfg, "exact"); err != nil {
		t.Fatalf("downloadModel: %v", err)
	}
	for _, path := range []string{cfg.ONNX, cfg.Tokenizer} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s was not downloaded: %v", path, err)
		}
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "/test/tok/resolve/main/tokenizer.json") {
		t.Fatalf("requests = %v, want the tokenizer repo used", paths)
	}
}

func TestDownloadModelSurfacesTransferFailures(t *testing.T) {
	t.Run("weights", func(t *testing.T) {
		dir := t.TempDir()
		covHubClient(t, http.StatusInternalServerError, http.StatusOK, nil)
		cfg := &config.ModelConfig{
			ModelRepo: "test/model",
			OnnxFile:  "model.onnx",
			ONNX:      filepath.Join(dir, "model.onnx"),
			Quantize:  "off",
		}
		if err := downloadModel(cfg, "w"); err == nil {
			t.Fatal("a failed weight transfer booted")
		}
	})

	t.Run("tokenizer", func(t *testing.T) {
		dir := t.TempDir()
		covHubClient(t, http.StatusOK, http.StatusInternalServerError, nil)
		cfg := &config.ModelConfig{
			ModelRepo: "test/model",
			OnnxFile:  "model.onnx",
			ONNX:      filepath.Join(dir, "model.onnx"),
			Tokenizer: filepath.Join(dir, "tokenizer.json"),
			Quantize:  "off",
		}
		if err := downloadModel(cfg, "t"); err == nil {
			t.Fatal("a failed tokenizer transfer booted")
		}
	})

	t.Run("model picker", func(t *testing.T) {
		dir := t.TempDir()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		orig := newHubClient
		t.Cleanup(func() { newHubClient = orig })
		newHubClient = func() *hfhub.Client { return &hfhub.Client{HTTPClient: srv.Client(), BaseURL: srv.URL} }
		cfg := &config.ModelConfig{
			ModelRepo: "test/model",
			ONNX:      filepath.Join(dir, "model.onnx"),
			Quantize:  "off",
		}
		if err := downloadModel(cfg, "p"); err == nil {
			t.Fatal("a failed repository listing booted")
		}
	})
}

func TestDownloadModelSurfacesQuantizedCandidateErrors(t *testing.T) {
	dir := t.TempDir()
	cand := filepath.Join(dir, "model_quantized.onnx")
	if err := os.Symlink(cand, cand); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cfg := &config.ModelConfig{ONNX: filepath.Join(dir, "model.onnx")}
	if err := downloadModel(cfg, "loop"); err == nil {
		t.Fatal("downloadModel ignored an unreadable quantized candidate")
	}
}

// --- loadModel --------------------------------------------------------------

func TestLoadModelSurfacesEarlyFailures(t *testing.T) {
	t.Run("download", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadModel(config.ModelConfig{
			ModelRepo: "test/model",
			ONNX:      filepath.Join(parent, "model.onnx"),
			Quantize:  "off",
		}, "dl")
		if err == nil {
			t.Fatal("LoadModel accepted an unreadable weight path")
		}
	})

	t.Run("quantize", func(t *testing.T) {
		if _, err := LoadModel(config.ModelConfig{ONNX: "model.onnx", Quantize: "banana"}, "q"); err == nil {
			t.Fatal("LoadModel accepted an invalid quantize value")
		}
	})

	t.Run("validate", func(t *testing.T) {
		_, err := LoadModel(config.ModelConfig{
			ONNX:      filepath.Join(t.TempDir(), "missing.onnx"),
			Quantize:  "off",
			MaxLength: 8,
			Dim:       4,
			Pooling:   "mean",
		}, "v")
		if err == nil || !strings.Contains(err.Error(), "validating model") {
			t.Fatalf("LoadModel = %v, want the validation failure", err)
		}
	})

	t.Run("image plan", func(t *testing.T) {
		initORT(t)
		_, err := LoadModel(config.ModelConfig{
			ONNX:      parityModelPath,
			Tokenizer: parityTokenizerPath,
			Dim:       384,
			MaxLength: 8,
			Pooling:   "mean",
			Image: &config.ImageConfig{
				Input:   "pixel_values",
				Size:    4,
				Outputs: []config.ImageOutputConfig{{Name: "e", Tensor: "absent_tensor"}},
			},
		}, "img")
		if err == nil || !strings.Contains(err.Error(), `model "img"`) {
			t.Fatalf("LoadModel = %v, want the image-plan failure", err)
		}
	})
}

// --- calibration edge branches ----------------------------------------------

// covErrTok fails every Encode, as a broken tokenizer file would.
type covErrTok struct{ err error }

func (c covErrTok) Encode(string, int) ([]int64, []int64, error) { return nil, nil, c.err }
func (covErrTok) Close() error                                   { return nil }

// covShortMaskTok encodes ids without a matching mask.
type covShortMaskTok struct{}

func (covShortMaskTok) Encode(string, int) ([]int64, []int64, error) {
	return []int64{1, 2, 3}, nil, nil
}
func (covShortMaskTok) Close() error { return nil }

func TestCalibrationInputsReportsTokenizerFailures(t *testing.T) {
	want := errors.New("tokenizer broken")
	if _, err := calibrationInputs(covErrTok{err: want}, 32); !errors.Is(err, want) {
		t.Fatalf("calibrationInputs = %v, want the encode failure", err)
	}
	if _, err := calibrationInputs(covShortMaskTok{}, 32); err == nil || !strings.Contains(err.Error(), "invalid calibration shape") {
		t.Fatalf("calibrationInputs = %v, want the shape failure", err)
	}
}

func TestCalibrationDefaultsAnUnsetTrialBatch(t *testing.T) {
	withCalibrationSeams(t, liveCPU(), nil)
	factory := func(int) (onnx.Session, error) { return calFakeSession{}, nil }
	layout := calibrateLayout(factory, registryTok{}, 3, 32, 4, 4, 0, 0, true, 0)
	if layout.Source != "calibrated" {
		t.Fatalf("layout = %+v, want a calibrated choice with the default batch", layout)
	}
}

func TestCalibrationTruncatesALargeCandidateSearch(t *testing.T) {
	withCalibrationSeams(t, liveCPU(), nil)
	layout := runCalibration(t, func(int) calFakeSession { return calFakeSession{} }, 32, 32, 0, 0, false, 1)
	if layout.Source != "calibrated" {
		t.Fatalf("layout = %+v, want the truncated search to still pick a layout", layout)
	}
}

func TestCalibrationSkipsACandidateThatCannotBeOpened(t *testing.T) {
	withCalibrationSeams(t, liveCPU(), nil)
	want := errors.New("cannot open")
	factory := func(threads int) (onnx.Session, error) {
		if threads > 1 {
			return nil, want
		}
		return calFakeSession{}, nil
	}
	layout := calibrateLayout(factory, registryTok{}, 3, 32, 4, 4, 0, 0, true, 1)
	if layout.Threads != 1 || layout.Workers != 1 {
		t.Fatalf("layout = %+v, want the measured baseline after the candidate failure", layout)
	}
}

func TestChooseCalibratedLayoutPrefersFewerResourcesOnATie(t *testing.T) {
	fallback := calibratedLayout{Workers: 1, Threads: 1, Source: "fallback"}
	got, _ := chooseCalibratedLayout(map[[2]int]float64{
		{1, 4}: 100, {1, 2}: 104,
	}, [][2]int{{1, 4}, {1, 2}}, false, fallback)
	if got.Threads != 2 || got.Workers != 1 || got.Source != "calibrated" {
		t.Fatalf("layout = %+v, want the lower-resource width 2 inside the band", got)
	}
}

// covSequenceSession succeeds for a while, then starts erroring or returning
// short outputs, so the timed phase can be driven independently of the warmup.
type covSequenceSession struct {
	okRuns  int
	runs    int
	err     error
	short   bool
	outputs []float32
}

func (s *covSequenceSession) Run(_, _ []int64, _, _, _ int) ([]float32, error) {
	s.runs++
	if s.runs > s.okRuns {
		if s.err != nil {
			return nil, s.err
		}
		if s.short {
			return nil, nil
		}
	}
	return []float32{1, 2, 3}, nil
}

func (s *covSequenceSession) Close() error { return nil }

func TestRunCalibrationCandidateReportsConstructionFailures(t *testing.T) {
	inputs, err := calibrationInputs(registryTok{}, 32)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("cannot open")
	opened := 0
	factory := func(int) (onnx.Session, error) {
		opened++
		if opened == 2 {
			return nil, want
		}
		return &covSequenceSession{}, nil
	}
	if _, _, ok, cut := runCalibrationCandidate(factory, inputs, 3, 2, 1, 1, time.Now().Add(time.Minute)); ok || cut {
		t.Fatal("a partially constructed candidate was reported as measured")
	}
	if opened != 2 {
		t.Fatalf("factory calls = %d, want the failure on the second session", opened)
	}
}

func TestRunCalibrationCandidateReportsWarmupFailure(t *testing.T) {
	inputs, err := calibrationInputs(registryTok{}, 32)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("warmup failed")
	created := 0
	factory := func(int) (onnx.Session, error) {
		created++
		if created == 1 {
			return &covSequenceSession{}, nil
		}
		return &covSequenceSession{okRuns: -1, err: want}, nil
	}
	if _, _, ok, cut := runCalibrationCandidate(factory, inputs, 3, 2, 1, 1, time.Now().Add(time.Minute)); ok || cut {
		t.Fatal("a candidate whose second session failed to warm up was measured")
	}
}

func TestRunCalibrationCandidateDropsATruncatedTimedPhase(t *testing.T) {
	inputs, err := calibrationInputs(registryTok{}, 32)
	if err != nil {
		t.Fatal(err)
	}
	// Allow exactly the reference pass and one timed run, then fail: the
	// partial trials are not a measurement.
	sess := &covSequenceSession{okRuns: len(inputs) + 1, err: errors.New("timed run failed")}
	if _, _, ok, cut := runCalibrationCandidate(func(int) (onnx.Session, error) { return sess, nil }, inputs, 3, 1, 1, 1, time.Now().Add(time.Minute)); ok || cut {
		t.Fatal("an incomplete timed phase was reported as measured")
	}
}

func TestCalibrationOutputGuards(t *testing.T) {
	if calibrationOutputValid(nil) {
		t.Fatal("an empty output was accepted")
	}
	for _, out := range [][]float32{{float32(math.NaN())}, {float32(math.Inf(1))}, {float32(math.Inf(-1))}} {
		if calibrationOutputValid(out) {
			t.Fatalf("output %v was accepted", out)
		}
	}
	if !calibrationOutputValid([]float32{1, 2}) {
		t.Fatal("a finite output was rejected")
	}
	if calibrationOutputsMatch([][]float32{{1}}, [][]float32{{1}, {1}}) {
		t.Fatal("a candidate with a different fixture count matched")
	}
	if calibrationOutputsMatch([][]float32{{1}}, [][]float32{{1, 2}}) {
		t.Fatal("a candidate with a different row length matched")
	}
}

// --- remaining registry branches -------------------------------------------

func TestUnknownLayoutAndReadyPoolShortCircuits(t *testing.T) {
	if _, ok := (&ModelEntry{}).Layout(); ok {
		t.Fatal("an undecided model reported a layout")
	}
	e := &ModelEntry{Name: "ready"}
	e.poolReady.Store(true)
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool on a published pool = %v, want nil without a load", err)
	}
}

func TestEnsurePoolCalibrationWithoutAGate(t *testing.T) {
	cfg := modelConfigOnMinilm(1, 0)
	e := covPolicyEntry(t, cfg, nil, 4, func() (onnx.Session, error) { return &fakeSession{}, nil })
	t.Cleanup(func() { _ = e.closeResources() })
	if err := e.ensurePool(); err != nil {
		t.Fatalf("ensurePool: %v", err)
	}
	if outcome, ok := e.Layout(); !ok || outcome.Source == "" {
		t.Fatalf("layout = %+v (ok=%v), want a decided layout", outcome, ok)
	}
}

func TestScriptDispatchAndAutotuneViews(t *testing.T) {
	e := &ModelEntry{}
	if wait, run, runs, busy := e.ScriptDispatch(); wait != 0 || run != 0 || runs != 0 || busy != 0 {
		t.Fatalf("closed ScriptDispatch = %d/%d/%d/%d, want zeros", wait, run, runs, busy)
	}
	if class, inflight, current, target, active := e.ScriptAutotune(); class != string(permit.ClassIdle) || inflight != 0 || current != 0 || target != 0 || active {
		t.Fatalf("closed ScriptAutotune = %q/%d/%d/%d/%v, want idle zeros", class, inflight, current, target, active)
	}

	res := idleScriptResources(&fakeNamedSession{})
	res.cap = 3
	e.scriptRes = res
	e.scriptResPtr.Store(res)
	if wait, run, runs, busy := e.ScriptDispatch(); wait != 0 || run != 0 || runs != 0 || busy != 0 {
		t.Fatalf("open ScriptDispatch = %d/%d/%d/%d, want the resource counters", wait, run, runs, busy)
	}
	class, inflight, current, target, active := e.ScriptAutotune()
	if class != string(permit.ClassIdle) || inflight != 0 || current != 1 || target != 3 || active {
		t.Fatalf("open ScriptAutotune = %q/%d/%d/%d/%v, want the resource state", class, inflight, current, target, active)
	}
}

func TestOpenScriptResourcesHonoursParallelExecutionMode(t *testing.T) {
	covSwapSeams(t)
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return registryTok{}, nil }
	covGraphMeta(t, []string{"input_ids"}, map[string]onnx.OutputInfo{"out": {Rank: 3}}, nil)
	model := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(model, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mode int
	newNamedSession = func(_ []byte, _ string, _, _ []string, _ int, _ int, execMode int, _ bool, _ onnx.ProviderConfig) (onnx.NamedSession, error) {
		mode = execMode
		return &fakeNamedSession{}, nil
	}
	e := &ModelEntry{Name: "par", cfg: config.ModelConfig{ONNX: model, ExecutionMode: "parallel"}}
	if _, err := e.ScriptResources(); err != nil {
		t.Fatalf("ScriptResources: %v", err)
	}
	if mode != onnx.ExecModeParallel {
		t.Fatalf("script exec mode = %d, want parallel", mode)
	}
}

func TestLoadModelReportsPreloadFailure(t *testing.T) {
	covSwapSeams(t)
	want := errors.New("no tokenizer")
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) { return nil, want }
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	tok := filepath.Join(dir, "tokenizer.json")
	for _, path := range []string{model, tok} {
		if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := LoadModel(config.ModelConfig{
		ONNX:      model,
		Tokenizer: tok,
		Quantize:  "off",
		Dim:       4,
		MaxLength: 8,
		Pooling:   "mean",
		Preload:   true,
	}, "preload")
	if !errors.Is(err, want) {
		t.Fatalf("LoadModel = %v, want the preload failure", err)
	}
}

func TestDownloadModelReturnsWhenWeightsExist(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(model, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ModelConfig{ONNX: model, Quantize: "off"}
	if err := downloadModel(cfg, "cached"); err != nil {
		t.Fatalf("downloadModel = %v, want the early return", err)
	}
}

func TestDownloadModelSurfacesTokenizerStatErrors(t *testing.T) {
	dir := t.TempDir()
	tok := filepath.Join(dir, "tokenizer.json")
	if err := os.Symlink(tok, tok); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	covHubClient(t, http.StatusOK, http.StatusOK, nil)
	cfg := &config.ModelConfig{
		ModelRepo: "test/model",
		OnnxFile:  "model.onnx",
		ONNX:      filepath.Join(dir, "model.onnx"),
		Tokenizer: tok,
		Quantize:  "off",
	}
	if err := downloadModel(cfg, "tokstat"); err == nil || !strings.Contains(err.Error(), "checking") {
		t.Fatalf("downloadModel = %v, want the tokenizer stat failure", err)
	}
}

func TestProcessSamplersSurfaceLookupFailures(t *testing.T) {
	// The real seams reject a pid that cannot exist, which is the platform
	// fallback the samplers must survive.
	if _, err := processMemoryInfo(1 << 30); err == nil {
		t.Fatal("processMemoryInfo accepted an impossible pid")
	}
	if _, err := processTimes(1 << 30); err == nil {
		t.Fatal("processTimes accepted an impossible pid")
	}
}
