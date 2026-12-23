package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/registry"
)

const (
	inferenceBenchSeed     = 20261012
	inferenceBenchPairRate = 10.0 // pairs/s, the reported production load shape
	inferenceBenchDuration = 2 * time.Second
	inferenceBenchClients  = 8
	inferenceBenchTimeout  = 30 * time.Second
	inferenceWarmCorpus    = 9    // an even mix of all three text classes
	inferenceColdPerSecond = 4096 // frame preparation budget, not an offered rate
)

var inferenceBenchWords = strings.Fields(`the quick brown fox jumps over a lazy dog while embedders summarize photographs of mountains rivers cities and people in long descriptive captions that vary in length`)
var inferenceBenchUnique atomic.Uint64

type inferenceBenchLatency struct {
	Samples int     `json:"samples"`
	P50     float64 `json:"p50_ms"`
	P95     float64 `json:"p95_ms"`
	P99     float64 `json:"p99_ms"`
}

type inferenceModelLayout struct {
	Model             string `json:"model"`
	Sessions          int    `json:"sessions"`
	IntraOp           int    `json:"intra_op_threads"`
	ThreadShare       int    `json:"cpu_thread_share"`
	Spinning          bool   `json:"allow_spinning"`
	BatchingTimeoutMS int    `json:"batching_timeout_ms"`
	BatchingMaxBatch  int    `json:"batching_max_batch"`
	BatchingMaxTokens int    `json:"batching_max_tokens"`
}

type inferenceModelCounters struct {
	PoolAvailable bool  `json:"pool_available"`
	Requests      int64 `json:"pool_requests"`
	Runs          int64 `json:"pool_runs"`
	Errors        int64 `json:"pool_errors"`
	Hits          int64 `json:"cache_hit_probes"`
	Misses        int64 `json:"cache_miss_probes"`
	Entries       int64 `json:"entry_delta"`
	Evictions     int64 `json:"evictions"`
	Tokens        int64 `json:"tokens"`
	Joined        int64 `json:"joined"`
}

type inferenceBenchCounters struct {
	hits, misses int64
	models       map[string]inferenceModelCounters
}

type inferenceBenchResult struct {
	Name            string                            `json:"name"`
	Sample          int                               `json:"sample"`
	Dispatch        string                            `json:"dispatch"`
	Cache           string                            `json:"cache"`
	Load            string                            `json:"load"`
	MaxInFlight     int                               `json:"max_in_flight"`
	Rate            *float64                          `json:"offered_pairs_per_second"`
	OfferSeconds    float64                           `json:"offer_window_seconds"`
	Seconds         float64                           `json:"seconds"`
	ColdCorpusSize  int                               `json:"cold_corpus_size,omitempty"`
	Offered         int64                             `json:"offered"`
	Completed       int64                             `json:"completed"`
	CompletedPerSec *float64                          `json:"completed_pairs_per_second"`
	Dropped         int64                             `json:"dropped"`
	Errors          int64                             `json:"errors"`
	FirstError      string                            `json:"first_error,omitempty"`
	Valid           bool                              `json:"valid"`
	InvalidReasons  []string                          `json:"invalid_reasons,omitempty"`
	Rows            *int64                            `json:"ort_rows"`
	Runs            *int64                            `json:"ort_runs"`
	CachedLegs      *int64                            `json:"cached_legs"`
	Commands        map[string]inferenceBenchLatency  `json:"command_latency"`
	Pair            inferenceBenchLatency             `json:"pair_latency"`
	CPUSeconds      *float64                          `json:"cpu_seconds"`
	CPUSecondsPair  *float64                          `json:"cpu_seconds_per_pair"`
	CPUSecondsRow   *float64                          `json:"cpu_seconds_per_ort_row"`
	RSSBeforeBytes  *uint64                           `json:"rss_before_bytes"`
	RSSBytes        *uint64                           `json:"rss_bytes"`
	AllocatedBytes  uint64                            `json:"go_allocated_bytes"`
	Allocations     uint64                            `json:"go_allocations"`
	CacheHits       int64                             `json:"cache_hits"`
	CacheMisses     int64                             `json:"cache_misses"`
	ModelDeltas     map[string]inferenceModelCounters `json:"model_deltas"`
	SelectedLayout  []inferenceModelLayout            `json:"selected_layout"`
	ProcessBudget   int                               `json:"process_budget"`
	ProcessCapacity int                               `json:"process_capacity"`
	CPUAllowance    float64                           `json:"cpu_allowance"`
}

type inferenceBenchReport struct {
	Generated     time.Time              `json:"generated"`
	Method        string                 `json:"method"`
	Seed          int64                  `json:"seed"`
	TextWordMix   [3]int                 `json:"text_word_mix_before_id"`
	GoVersion     string                 `json:"go_version"`
	GOOS          string                 `json:"goos"`
	GOARCH        string                 `json:"goarch"`
	NumCPU        int                    `json:"num_cpu"`
	GOMAXPROCS    int                    `json:"gomaxprocs"`
	CacheMaxBytes int64                  `json:"cache_max_bytes"`
	CPUScope      string                 `json:"cpu_scope"`
	RSSScope      string                 `json:"rss_scope"`
	AllocScope    string                 `json:"allocation_scope"`
	Results       []inferenceBenchResult `json:"results"`
}

type inferenceBenchModel struct {
	name string
	dim  int
}

type inferenceBenchCase struct {
	name, dispatch string
	models         []inferenceBenchModel
}

func (tc inferenceBenchCase) commands() int {
	if tc.dispatch == "multi" {
		return 1
	}
	return len(tc.models)
}

func (tc inferenceBenchCase) commandName(i int) string {
	if tc.dispatch == "multi" {
		return "EMB.MULTI"
	}
	return "EMB " + tc.models[i].name
}

type inferenceBenchOptions struct {
	cache, load  string
	clients      int
	rate         float64
	duration     time.Duration
	coldCapacity int
	maxPerClient int64 // optional saturation bound for deterministic refill tests
}

func newInferenceReport(srv *Server, method string, lengths [3]int) inferenceBenchReport {
	return inferenceBenchReport{
		Generated:     time.Now().UTC(),
		Method:        method,
		Seed:          inferenceBenchSeed,
		TextWordMix:   lengths,
		GoVersion:     runtime.Version(),
		GOOS:          runtime.GOOS,
		GOARCH:        runtime.GOARCH,
		NumCPU:        runtime.NumCPU(),
		GOMAXPROCS:    runtime.GOMAXPROCS(0),
		CacheMaxBytes: srv.cache.Stats().MaxBytes,
		CPUScope:      "process user+system CPU, server and driver including native work, around the offer and drain window",
		RSSScope:      "process resident bytes, server and driver including native memory, sampled before offers and after drain (not peak)",
		AllocScope:    "process Go allocator only, server and driver, around the offer and drain window",
	}
}

// BenchmarkInferencePairs compares single EMB, serial and parallel EMB pairs,
// and actual EMB.MULTI twins. Fixed-rate load is open-loop; saturation keeps
// one pair in flight per client until the distinct saturation window ends.
func BenchmarkInferencePairs(b *testing.B) {
	rate, duration, loads, ceilings, coldCapacity := inferenceBenchSettings(b)
	addr, srv, models := serveInferencePairBench(b, "1GB", config.ModelConfig{})
	report := newInferenceReport(srv, "isolated-single-text-pairs-v1", inferenceBenchLengths)
	cases := []inferenceBenchCase{
		{"single-minilm", "single", models[:1]},
		{"paired-serial", "serial", models},
		{"paired-parallel", "parallel", models},
		{"paired-multi", "multi", models},
	}
	for _, tc := range cases {
		for _, cache := range []string{"warm", "cold"} {
			for _, load := range loads {
				for _, clients := range ceilings {
					name := fmt.Sprintf("%s/%s/%s/clients=%d", tc.name, cache, load, clients)
					opts := inferenceBenchOptions{
						cache: cache, load: load, clients: clients, rate: rate, duration: duration, coldCapacity: coldCapacity,
					}
					sample := 0
					b.Run(name, func(b *testing.B) {
						var res inferenceBenchResult
						for b.Loop() {
							b.StopTimer()
							res = runInferenceBenchPass(b, addr, srv, models, tc, opts, b)
							sample++
							res.Name, res.Sample = name, sample
							report.Results = append(report.Results, res)
							b.StartTimer() // B.Loop requires an active timer when it advances
						}
						b.ReportMetric(0, "ns/op") // each Go iteration is an entire pass, not a pair
						res.reportMetrics(b.ReportMetric)
					})
				}
			}
		}
	}
	writeInferenceBenchReport(b, report)
	for _, res := range report.Results {
		if !res.Valid {
			b.Errorf("%s sample %d invalid: %s", res.Name, res.Sample, strings.Join(res.InvalidReasons, "; "))
		}
	}
}

func inferenceBenchSettings(b *testing.B) (float64, time.Duration, []string, []int, int) {
	b.Helper()
	rate, duration := inferenceBenchPairRate, inferenceBenchDuration
	if v := os.Getenv("EMB_BENCH_PAIR_RATE"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || !(f > 0 && f <= float64(time.Second)) {
			b.Fatalf("EMB_BENCH_PAIR_RATE must be positive and at most %.0f, got %q", float64(time.Second), v)
		}
		rate = f
	}
	if v := os.Getenv("EMB_BENCH_DURATION"); v != "" {
		d, err := time.ParseDuration(v + "s")
		if err != nil || d <= 0 {
			b.Fatalf("EMB_BENCH_DURATION must be positive seconds, got %q", v)
		}
		duration = d
	}
	loads := []string{"fixed"}
	switch v := os.Getenv("EMB_BENCH_LOAD"); v {
	case "", "fixed":
	case "saturation":
		loads = []string{"saturation"}
	case "both":
		loads = []string{"fixed", "saturation"}
	default:
		b.Fatalf("EMB_BENCH_LOAD must be fixed, saturation or both, got %q", v)
	}
	ceilings := []int{inferenceBenchClients}
	if v := os.Getenv("EMB_BENCH_IN_FLIGHT"); v != "" {
		ceilings = nil
		var seen [17]bool
		for _, part := range strings.Split(v, ",") {
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 || n > 16 || seen[n] {
				b.Fatalf("EMB_BENCH_IN_FLIGHT must be distinct comma-separated integers from 1 through 16, got %q", v)
			}
			seen[n] = true
			ceilings = append(ceilings, n)
		}
	}
	coldCapacity := int(math.Ceil(duration.Seconds() * inferenceColdPerSecond))
	if v := os.Getenv("EMB_BENCH_SATURATION_CORPUS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			b.Fatalf("EMB_BENCH_SATURATION_CORPUS must be a positive frame count, got %q", v)
		}
		coldCapacity = n
	}
	return rate, duration, loads, ceilings, coldCapacity
}

func serveInferencePairBench(b *testing.B, cache string, cfg config.ModelConfig) (string, *Server, []inferenceBenchModel) {
	b.Helper()
	if !ortOK {
		b.Skip("onnx runtime unavailable (run inside nix develop)")
	}
	models := []inferenceBenchModel{{"minilm", 384}, {"bge", 384}}
	reg := registry.New()
	b.Cleanup(func() { _ = reg.Close() })
	for _, model := range models {
		dir := "../../models/" + model.name + "/"
		for _, file := range []string{"model.onnx", "tokenizer.json"} {
			if _, err := os.Stat(dir + file); os.IsNotExist(err) {
				b.Skipf("benchmark fixture not present: %v (run: just download-model)", err)
			} else if err != nil {
				b.Fatal(err)
			}
		}
		cfg.ONNX, cfg.Tokenizer = dir+"model.onnx", dir+"tokenizer.json"
		cfg.Dim, cfg.MaxLength, cfg.Pooling = model.dim, 128, "mean"
		entry, err := registry.LoadModel(cfg, model.name)
		if err != nil {
			b.Fatalf("registering benchmark model %s: %v", model.name, err)
		}
		reg.Add(model.name, entry)
	}
	for _, model := range models {
		if err := reg.Initialize(model.name); err != nil {
			b.Fatalf("initializing benchmark model %s: %v", model.name, err)
		}
	}
	srv := New("127.0.0.1:0", reg, "", cache, nil)
	srv.SetReady()
	return startTestServer(b, srv), srv, models
}

type inferenceBenchFrame [2][]byte

var inferenceBenchLengths = [3]int{8, 40, 160}

func inferenceBenchCorpus(tc inferenceBenchCase, size int, namespace string) []inferenceBenchFrame {
	// Reserve a disjoint set of identifiers even when this pass repeats a case or
	// shares its server with another case. The seeded words and lengths match by
	// absolute offer index; only the fixed-width identifier changes.
	first := inferenceBenchUnique.Add(uint64(size)) - uint64(size)
	rng := rand.New(rand.NewPCG(inferenceBenchSeed, 0))
	frames := make([]inferenceBenchFrame, size)
	for i := range frames {
		var text strings.Builder
		for range inferenceBenchLengths[i%len(inferenceBenchLengths)] {
			text.WriteString(inferenceBenchWords[rng.IntN(len(inferenceBenchWords))])
			text.WriteByte(' ')
		}
		fmt.Fprintf(&text, "%s%016x", namespace, first+uint64(i))
		s := text.String()
		if tc.dispatch == "multi" {
			frames[i][0] = respCommand("EMB.MULTI", tc.models[0].name, s, tc.models[1].name, s)
		} else {
			for j, model := range tc.models {
				frames[i][j] = respCommand("EMB", model.name, s)
			}
		}
	}
	return frames
}

type inferenceBenchConn struct {
	conn net.Conn
	r    *bufio.Reader
}

// exchange returns success only after the complete expected RESP2 BLOB reply
// was checked. On any error the caller retires the whole client, so an invalid
// or incomplete frame cannot desynchronize the next measurement.
func (c inferenceBenchConn) exchange(frame []byte, models []inferenceBenchModel) error {
	if err := c.conn.SetDeadline(time.Now().Add(inferenceBenchTimeout)); err != nil {
		return err
	}
	if _, err := c.conn.Write(frame); err != nil {
		return err
	}
	return readInferenceBenchReply(c.r, models)
}

func readInferenceBenchReply(r *bufio.Reader, models []inferenceBenchModel) error {
	if len(models) > 1 {
		if err := readInferenceBenchLength(r, '*', len(models)); err != nil {
			return err
		}
	}
	for _, model := range models {
		if err := readInferenceBenchLength(r, '$', model.dim*4); err != nil {
			return fmt.Errorf("%s: %w", model.name, err)
		}
		if _, err := r.Discard(model.dim * 4); err != nil {
			return fmt.Errorf("%s: reading embedding payload: %w", model.name, err)
		}
		tail, err := r.Peek(2)
		if err != nil {
			return fmt.Errorf("%s: reading embedding terminator: %w", model.name, err)
		}
		if tail[0] != '\r' || tail[1] != '\n' {
			return fmt.Errorf("%s: invalid embedding terminator %q", model.name, tail)
		}
		_, _ = r.Discard(2)
	}
	return nil
}

func readInferenceBenchLength(r *bufio.Reader, kind byte, expected int) error {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("reading RESP header: %w", err)
	}
	if len(line) >= 4 && line[0] == kind && line[1] >= '0' && line[1] <= '9' && line[len(line)-2] == '\r' {
		if n, err := strconv.Atoi(string(line[1 : len(line)-2])); err == nil && n == expected {
			return nil
		}
	}
	return fmt.Errorf("expected RESP %c%d, got %q", kind, expected, line)
}

type inferenceBenchClient struct {
	conns      [2]inferenceBenchConn
	pairs      []time.Duration
	commands   [2][]time.Duration
	firstError error
	offered    int64
}

func (c *inferenceBenchClient) close() {
	for _, leg := range c.conns {
		if leg.conn != nil {
			_ = leg.conn.Close()
		}
	}
}

func (c *inferenceBenchClient) run(tc inferenceBenchCase, frame inferenceBenchFrame) bool {
	c.offered++
	start := time.Now()
	var errs [2]error
	call := func(i int, models []inferenceBenchModel) {
		started := time.Now()
		errs[i] = c.conns[i].exchange(frame[i], models)
		if errs[i] == nil {
			c.commands[i] = append(c.commands[i], time.Since(started))
		}
	}
	switch tc.dispatch {
	case "multi":
		call(0, tc.models)
	case "parallel":
		var wg sync.WaitGroup
		wg.Go(func() { call(1, tc.models[1:]) })
		call(0, tc.models[:1])
		wg.Wait()
	default:
		for i := range tc.models {
			call(i, tc.models[i:i+1])
		}
	}
	for i, err := range errs {
		if err != nil {
			c.firstError = fmt.Errorf("%s: %w", tc.commandName(i), err)
			c.close()
			return false
		}
	}
	c.pairs = append(c.pairs, time.Since(start))
	return true
}

type inferenceBenchTimer interface {
	StartTimer()
	StopTimer()
}

func runInferenceBenchPass(tb testing.TB, addr string, srv *Server, models []inferenceBenchModel, tc inferenceBenchCase, opts inferenceBenchOptions, timer inferenceBenchTimer) inferenceBenchResult {
	tb.Helper()
	clients := make([]inferenceBenchClient, opts.clients)
	defer func() {
		for i := range clients {
			clients[i].close()
		}
	}()
	for i := range clients {
		for j := range tc.commands() {
			conn, err := net.DialTimeout("tcp", addr, inferenceBenchTimeout)
			if err != nil {
				tb.Fatalf("opening benchmark client: %v", err)
			}
			clients[i].conns[j] = inferenceBenchConn{conn, bufio.NewReader(conn)}
		}
	}
	// Every pass starts from the same cache state. Readiness inference exercises
	// every model with all three lengths, even for a one-model measurement.
	if srv.cache != nil {
		srv.cache.Flush()
	}
	firstConn := clients[0].conns[0]
	preflight := inferenceBenchCase{dispatch: "serial", models: models}
	for _, frame := range inferenceBenchCorpus(preflight, len(inferenceBenchLengths), "ready") {
		for i := range models {
			if err := firstConn.exchange(frame[i], models[i:i+1]); err != nil {
				tb.Fatalf("warming benchmark model %s: %v", models[i].name, err)
			}
		}
	}
	res := inferenceBenchResult{Dispatch: tc.dispatch, Cache: opts.cache, Load: opts.load, MaxInFlight: opts.clients, OfferSeconds: opts.duration.Seconds()}
	var fixedCount int64
	var available chan *inferenceBenchClient
	if opts.load == "fixed" {
		res.Rate = &opts.rate
		// Compute the count and offsets from the original rate, not a
		// truncated interval: e.g. 3/s for 2s is six slots, not seven.
		fixedCount = int64(math.Ceil(opts.duration.Seconds() * opts.rate))
		available = make(chan *inferenceBenchClient, len(clients))
		for i := range clients {
			available <- &clients[i]
		}
	}
	corpusSize := inferenceWarmCorpus
	if opts.cache == "cold" {
		corpusSize = opts.coldCapacity
		if fixedCount != 0 {
			corpusSize = int(fixedCount)
		}
		res.ColdCorpusSize = corpusSize
	}
	var frames []inferenceBenchFrame
	if opts.load == "replay" {
		frames = collisionCorpus(tc, opts.cache, inferenceBenchUnique.Add(1))
	} else {
		frames = inferenceBenchCorpus(tc, corpusSize, opts.cache)
	}
	if opts.cache == "warm" {
		for i, frame := range frames {
			if tc.dispatch == "multi" {
				if err := firstConn.exchange(frame[0], tc.models); err != nil {
					tb.Fatalf("priming twin corpus at index %d: %v", i, err)
				}
			} else {
				for j, model := range tc.models {
					if err := firstConn.exchange(frame[j], tc.models[j:j+1]); err != nil {
						tb.Fatalf("priming %s corpus at index %d: %v", model.name, i, err)
					}
				}
			}
		}
	}

	before := inferenceCounterSnapshot(srv)
	res.RSSBeforeBytes = inferenceRSS()
	allocSamples := [2]metrics.Sample{{Name: "/gc/heap/allocs:bytes"}, {Name: "/gc/heap/allocs:objects"}}
	timer.StartTimer()
	metrics.Read(allocSamples[:])
	bytesBefore, allocsBefore := allocSamples[0].Value.Uint64(), allocSamples[1].Value.Uint64()
	userBefore, sysBefore := registry.ProcessCPUTimes()
	started := time.Now()
	deadline := started.Add(opts.duration)
	var wg sync.WaitGroup
	var exhausted atomic.Bool
	if opts.load == "replay" {
		res.Offered = int64(len(frames))
		for i := range clients {
			wg.Go(func() {
				for _, frame := range frames[i*len(frames)/len(clients) : (i+1)*len(frames)/len(clients)] {
					if !clients[i].run(tc, frame) {
						return
					}
				}
			})
		}
	} else if opts.load == "fixed" {
		res.Offered = fixedCount
		for i := int64(0); i < fixedCount; i++ {
			offset := time.Duration(float64(i) * float64(time.Second) / opts.rate)
			if wait := time.Until(started.Add(offset)); wait > 0 {
				time.Sleep(wait)
			}
			if !time.Now().Before(deadline) {
				res.Dropped += fixedCount - i
				break
			}
			select {
			case cl := <-available:
				frame := frames[i%int64(len(frames))]
				wg.Go(func() {
					if cl.run(tc, frame) {
						available <- cl
					}
				})
			default:
				res.Dropped++
			}
		}
		// A paced observation includes the whole configured offer window, not
		// only the first-to-last launch gap at low rates.
		if wait := time.Until(deadline); wait > 0 {
			time.Sleep(wait)
		}
	} else {
		var next atomic.Int64
		for i := range clients {
			cl := &clients[i]
			wg.Go(func() {
				for time.Now().Before(deadline) && (opts.maxPerClient == 0 || cl.offered < opts.maxPerClient) {
					idx := next.Add(1) - 1
					if opts.cache == "cold" && idx >= int64(len(frames)) {
						exhausted.Store(true)
						return
					}
					if !cl.run(tc, frames[idx%int64(len(frames))]) {
						return
					}
				}
			})
		}
	}
	wg.Wait()
	for i := range clients {
		if clients[i].firstError != nil {
			// A failed transport might not acknowledge server work. Drain any
			// admitted commands before collecting best-effort diagnostics.
			if err := srv.waitActive(); err != nil {
				res.InvalidReasons = append(res.InvalidReasons, "server drain: "+err.Error())
			}
			break
		}
	}
	res.Seconds = time.Since(started).Seconds()
	userAfter, sysAfter := registry.ProcessCPUTimes()
	metrics.Read(allocSamples[:])
	timer.StopTimer()
	res.RSSBytes = inferenceRSS()
	res.AllocatedBytes = allocSamples[0].Value.Uint64() - bytesBefore
	res.Allocations = allocSamples[1].Value.Uint64() - allocsBefore
	res.CPUSeconds = inferenceCPUSeconds(userBefore, sysBefore, userAfter, sysAfter)

	var pairs []time.Duration
	var commands [2][]time.Duration
	for i := range clients {
		cl := &clients[i]
		if opts.load == "saturation" {
			res.Offered += cl.offered
		}
		if cl.firstError != nil {
			res.Errors++ // failed clients are retired immediately, never reused
			if res.FirstError == "" {
				res.FirstError = cl.firstError.Error()
			}
		}
		pairs = append(pairs, cl.pairs...)
		for j := range tc.commands() {
			commands[j] = append(commands[j], cl.commands[j]...)
		}
	}
	res.Completed = int64(len(pairs))
	res.Pair = inferenceLatencySummary(pairs)
	res.Commands = make(map[string]inferenceBenchLatency, tc.commands())
	for i := range tc.commands() {
		res.Commands[tc.commandName(i)] = inferenceLatencySummary(commands[i])
	}
	if exhausted.Load() {
		res.InvalidReasons = append(res.InvalidReasons, "cold saturation corpus exhausted; increase EMB_BENCH_SATURATION_CORPUS")
	}
	res.attribute(before, inferenceCounterSnapshot(srv), tc.models)
	res.SelectedLayout, res.ProcessBudget, res.ProcessCapacity, res.CPUAllowance = inferenceLayout(srv)
	return res
}

func inferenceCounterSnapshot(srv *Server) inferenceBenchCounters {
	var cache CacheStats
	if srv.cache != nil {
		cache = srv.cache.Stats()
	}
	entries := srv.reg.List()
	out := inferenceBenchCounters{cache.Hits, cache.Misses, make(map[string]inferenceModelCounters, len(entries))}
	for _, entry := range entries {
		cacheModel := cache.ByModel[entry.Name]
		m := inferenceModelCounters{Hits: cacheModel.Hits, Misses: cacheModel.Misses, Entries: cacheModel.Entries, Evictions: cacheModel.Evictions}
		if srv.cache != nil {
			m.Joined = srv.cache.perModel(entry.Name).joined.Load()
		}
		if pool := entry.LoadedPool(); pool != nil {
			st := pool.Stats()
			m.PoolAvailable, m.Requests, m.Runs, m.Errors, m.Tokens = true, st.Requests, st.Runs, st.Errors, st.Tokens
		}
		out.models[entry.Name] = m
	}
	return out
}

// attribute counts pool requests as inferred rows only for an isolated,
// completely successful pass with exactly one text per model per offer. Cache
// misses count probes (EMB.MULTI can probe twice), not inferred rows.
func (res *inferenceBenchResult) attribute(before, after inferenceBenchCounters, models []inferenceBenchModel) {
	res.CacheHits, res.CacheMisses = after.hits-before.hits, after.misses-before.misses
	res.ModelDeltas = make(map[string]inferenceModelCounters, len(after.models))
	expected := make(map[string]int64, len(models))
	for _, model := range models {
		expected[model.name] = res.Completed
	}
	consistent := len(before.models) == len(after.models)
	var rows, runs, hits, misses int64
	for name, end := range after.models {
		start, present := before.models[name]
		delta := inferenceModelCounters{
			PoolAvailable: start.PoolAvailable && end.PoolAvailable,
			Requests:      end.Requests - start.Requests, Runs: end.Runs - start.Runs, Errors: end.Errors - start.Errors,
			Hits: end.Hits - start.Hits, Misses: end.Misses - start.Misses,
			Entries: end.Entries - start.Entries, Evictions: end.Evictions - start.Evictions, Tokens: end.Tokens - start.Tokens,
			Joined: end.Joined - start.Joined,
		}
		res.ModelDeltas[name] = delta
		if !present || !delta.PoolAvailable || delta.Requests < 0 || delta.Runs < 0 || delta.Hits < 0 || delta.Misses < 0 ||
			delta.Errors != 0 || delta.Runs > delta.Requests || (delta.Requests == 0) != (delta.Runs == 0) ||
			delta.Joined < 0 || (res.Load != "replay" && delta.Joined != 0) ||
			delta.Requests+delta.Hits+delta.Joined != expected[name] {
			consistent = false
		}
		if res.Load == "replay" && !validCollisionDelta(res.Cache, delta) {
			res.InvalidReasons = append(res.InvalidReasons, "unexpected collision counts for "+name)
		}
		delete(expected, name)
		rows, runs, hits, misses = rows+delta.Requests, runs+delta.Runs, hits+delta.Hits, misses+delta.Misses
	}
	consistent = consistent && len(expected) == 0 && hits == res.CacheHits && misses == res.CacheMisses
	if res.Completed > 0 && res.CPUSeconds != nil {
		seconds := *res.CPUSeconds / float64(res.Completed)
		res.CPUSecondsPair = &seconds
	}
	if res.Offered != res.Completed+res.Dropped+res.Errors {
		res.InvalidReasons = append(res.InvalidReasons, "offered pairs do not reconcile")
		consistent = false
	}
	switch {
	case res.Errors > 0:
		res.InvalidReasons = append(res.InvalidReasons, "failed pairs: "+res.FirstError)
	case res.Completed == 0:
		res.InvalidReasons = append(res.InvalidReasons, "no successful pairs")
	case !consistent:
		res.InvalidReasons = append(res.InvalidReasons, "pool requests, runs, shared replies and cache hits do not reconcile per model")
	default:
		res.Rows, res.Runs, res.CachedLegs = &rows, &runs, &hits
		if rows > 0 && res.CPUSeconds != nil {
			seconds := *res.CPUSeconds / float64(rows)
			res.CPUSecondsRow = &seconds
		}
		if res.Cache == "warm" && (rows != 0 || misses != 0) {
			res.InvalidReasons = append(res.InvalidReasons, "warm corpus was not served entirely from cache")
		} else if res.Cache == "cold" && hits != 0 {
			res.InvalidReasons = append(res.InvalidReasons, "cold requests hit cache")
		}
	}
	res.Valid = len(res.InvalidReasons) == 0
	if res.Valid {
		throughput := float64(res.Completed) / res.Seconds
		res.CompletedPerSec = &throughput
	}
}

func inferenceCPUSeconds(userBefore, sysBefore, userAfter, sysAfter uint64) *float64 {
	// The registry sampler returns (0, 0) when sampling fails; do not turn
	// unavailable samples or decreasing counters into a numeric CPU estimate.
	if (userBefore == 0 && sysBefore == 0) || userAfter < userBefore || sysAfter < sysBefore {
		return nil
	}
	seconds := float64((userAfter-userBefore)+(sysAfter-sysBefore)) / 1e6
	return &seconds
}

func inferenceRSS() *uint64 {
	bytes, fromRSS := registry.CurrentMemoryUsage()
	if !fromRSS {
		return nil
	}
	return &bytes
}

func (res inferenceBenchResult) reportMetrics(report func(float64, string)) {
	report(float64(res.Dropped), "dropped")
	report(float64(res.Errors), "errors")
	if !res.Valid {
		return
	}
	report(*res.CompletedPerSec, "completed_pairs/s")
	report(float64(res.AllocatedBytes)/float64(res.Completed), "go_B/pair")
	report(float64(res.Allocations)/float64(res.Completed), "go_allocs/pair")
	if res.CPUSecondsPair != nil {
		report(*res.CPUSecondsPair, "cpu_s/pair")
	}
	if res.CPUSecondsRow != nil {
		report(*res.CPUSecondsRow, "cpu_s/ort_row")
	}
	if res.RSSBytes != nil {
		report(float64(*res.RSSBytes)/(1<<20), "rss_MiB")
	}
}

func inferenceLatencySummary(latencies []time.Duration) inferenceBenchLatency {
	if len(latencies) == 0 {
		return inferenceBenchLatency{}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	ms := func(p int) float64 {
		return float64(latencies[(len(latencies)*p+99)/100-1]) / float64(time.Millisecond)
	}
	return inferenceBenchLatency{Samples: len(latencies), P50: ms(50), P95: ms(95), P99: ms(99)}
}

func inferenceLayout(srv *Server) ([]inferenceModelLayout, int, int, float64) {
	status := srv.reg.CPUStatus()
	entries := srv.reg.List()
	layout := make([]inferenceModelLayout, 0, len(entries))
	for _, entry := range entries {
		_, _, share, threads, spinning := entry.CPUSettings()
		m := inferenceModelLayout{Model: entry.Name, IntraOp: threads, ThreadShare: share, Spinning: spinning}
		if pool := entry.LoadedPool(); pool != nil {
			st := pool.Stats()
			m.Sessions, m.BatchingTimeoutMS, m.BatchingMaxBatch, m.BatchingMaxTokens = st.NumWorkers, st.BatchingTimeout, st.BatchingMaxBatch, st.BatchingMaxTokens
		}
		layout = append(layout, m)
	}
	sort.Slice(layout, func(i, j int) bool { return layout[i].Model < layout[j].Model })
	return layout, status.Budget, status.Capacity, status.Allowance.CPUs
}

func writeInferenceBenchReport(b *testing.B, report inferenceBenchReport) {
	b.Helper()
	dir := os.Getenv("EMB_BENCH_OUT")
	if dir == "" {
		dir = filepath.Join("..", "..", "bench-out", "inference")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatalf("creating result directory: %v", err)
	}
	path := filepath.Join(dir, "inference.json")
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		b.Fatalf("encoding report: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		b.Fatalf("writing report: %v", err)
	}
	for _, res := range report.Results {
		b.Logf("%s sample=%d valid=%t offered=%d completed=%d dropped=%d errors=%d pair_p95=%.2fms hits=%d miss_probes=%d",
			res.Name, res.Sample, res.Valid, res.Offered, res.Completed, res.Dropped, res.Errors, res.Pair.P95, res.CacheHits, res.CacheMisses)
	}
	b.Logf("wrote %s", path)
}
