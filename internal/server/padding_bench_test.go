package server

import (
	"bufio"
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"testing"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/registry"
)

// BenchmarkPaddingReplay is the server half of bench/padding.rb. The driver
// controls two independent binaries over inherited sockets. There is no
// diagnostic command on the wire or instrumentation in the timed run loop.
func BenchmarkPaddingReplay(b *testing.B) {
	if os.Getenv("EMB_PADDING_FD") != "3" {
		b.Skip("run via bench/padding.rb with -test.benchtime=1x")
	}
	if !ortOK {
		b.Fatal("ONNX Runtime unavailable")
	}
	control := os.NewFile(3, "padding-control")
	defer control.Close()
	limit, err := strconv.Atoi(os.Getenv("EMB_PADDING_LIMIT"))
	if err != nil || limit <= 0 {
		b.Fatal("need a positive token budget")
	}
	spin := false
	models := make(map[string]config.ModelConfig)
	for _, name := range []string{"minilm", "bge"} {
		dir := "../../models/" + name + "/"
		models[name] = config.ModelConfig{
			ONNX: dir + "model.onnx", Tokenizer: dir + "tokenizer.json",
			Dim: 384, MaxLength: 128, Pooling: "mean", ExecutionProvider: "cpu",
			Preload: true, Workers: 1, IntraOpThreads: 8, AllowSpinning: &spin,
			Batching: config.BatchingConfig{MaxBatchTokens: &limit},
		}
	}
	reg, err := registry.NewWithConfig(&config.Config{CPUBudget: "16", Models: models})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = reg.Close() })
	for _, name := range embSortedNames(models) {
		entry, err := registry.LoadModelDeferred(models[name], name)
		if err != nil {
			b.Fatal(err)
		}
		reg.Add(name, entry)
		if err := entry.Preload(); err != nil {
			b.Fatal(err)
		}
		_, provider, _, _ := entry.ProviderStatus()
		if provider != "cpu" || entry.BatchDeterminism != "passed" {
			b.Fatalf("%s provider=%s determinism=%s", name, provider, entry.BatchDeterminism)
		}
	}
	reg.SetModelCount(len(models))
	srv := New("127.0.0.1:0", reg, "", "", nil)
	srv.SetReady()
	addr := startTestServer(b, srv)
	layout, budget, _, _ := inferenceLayout(srv)
	if srv.cache != nil || budget != 16 || len(layout) != 2 {
		b.Fatalf("unexpected budget, cache or models: %d %v %+v", budget, srv.cache, layout)
	}
	for _, m := range layout {
		if m.Sessions != 1 || m.IntraOp != 8 || m.Spinning || m.BatchingTimeoutMS != 1 || m.BatchingMaxBatch != 32 || m.BatchingMaxTokens != limit {
			b.Fatalf("unexpected layout: %+v", m)
		}
	}
	enc := json.NewEncoder(control)
	if err := enc.Encode(map[string]any{"addr": addr, "layout": layout, "cpu_budget": budget, "ort": ort.GetVersion()}); err != nil {
		b.Fatal(err)
	}
	// Snapshot only between fully drained passes, never while dispatching.
	scan := bufio.NewScanner(control)
	for scan.Scan() {
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		user, sys := registry.ProcessCPUTimes()
		rss := inferenceRSS()
		if rss == nil || user+sys == 0 {
			b.Fatal("process measurements unavailable")
		}
		snap := map[string]uint64{"cpu_us": user + sys, "alloc_bytes": mem.TotalAlloc, "allocs": mem.Mallocs, "rss": *rss}
		for _, entry := range reg.List() {
			st := entry.LoadedPool().Stats()
			if st.Errors != 0 || st.SessionsBusy != 0 {
				b.Fatalf("failed or undrained replay: %+v", st)
			}
			snap[entry.Name+"_requests"] = uint64(st.Requests)
			snap[entry.Name+"_runs"] = uint64(st.Runs)
			snap[entry.Name+"_tokens"] = uint64(st.Tokens)
			snap[entry.Name+"_slots"] = uint64(st.ProcessedSlots)
		}
		if err := enc.Encode(snap); err != nil {
			b.Fatal(err)
		}
	}
	if err := scan.Err(); err != nil {
		b.Fatal(err)
	}
}
