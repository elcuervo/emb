package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
	"github.com/tidwall/redcon"
)

type inferenceTestTimer struct{ start, stop func() }

func (t inferenceTestTimer) StartTimer() {
	if t.start != nil {
		t.start()
	}
}

func (t inferenceTestTimer) StopTimer() {
	if t.stop != nil {
		t.stop()
	}
}

func inferenceTestServer(t *testing.T, models []inferenceBenchModel) (string, *Server) {
	t.Helper()
	reg := registry.New()
	t.Cleanup(func() { _ = reg.Close() })
	for _, model := range models {
		pool, err := pipeline.NewPool(func() (onnx.Session, error) { return &mockSession{}, nil },
			mockTokenizer{}, 2, model.dim, 128, false, "mean", 0, 32, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		reg.Add(model.name, &registry.ModelEntry{Name: model.name, Dim: model.dim, Pool: pool})
	}
	srv := New("127.0.0.1:0", reg, "", "1MB", nil)
	return startTestServer(t, srv), srv
}

func TestInferenceBenchWorkloadAndWarmup(t *testing.T) {
	models := []inferenceBenchModel{{"a", 4}, {"b", 8}}
	type observed struct {
		args  []string
		timed bool
	}
	var mu sync.Mutex
	var commands []observed
	timed := false
	testHookBeforeHandler = func(_ redcon.Conn, cmd redcon.Command) {
		mu.Lock()
		defer mu.Unlock()
		o := observed{timed: timed}
		for _, arg := range cmd.Args {
			o.args = append(o.args, string(arg))
		}
		commands = append(commands, o)
	}
	t.Cleanup(func() { testHookBeforeHandler = nil })
	addr, srv := inferenceTestServer(t, models)
	seenIDs := make(map[string]bool)
	baseText := make(map[int]string)

	for _, tc := range []inferenceBenchCase{
		{"single", "single", models[:1]}, {"serial", "serial", models}, {"parallel", "parallel", models}, {"twin", "multi", models}, {"twin-repeat", "multi", models},
	} {
		for _, cache := range []string{"warm", "cold"} {
			t.Run(tc.name+"/"+cache, func(t *testing.T) {
				var atStart, atStop inferenceBenchCounters
				var commandsAtStart, commandsAtStop int
				mu.Lock()
				commands = commands[:0]
				mu.Unlock()
				timer := inferenceTestTimer{
					start: func() {
						atStart = inferenceCounterSnapshot(srv)
						mu.Lock()
						commandsAtStart, timed = len(commands), true
						mu.Unlock()
					},
					stop: func() {
						atStop = inferenceCounterSnapshot(srv)
						mu.Lock()
						commandsAtStop, timed = len(commands), false
						mu.Unlock()
					},
				}
				res := runInferenceBenchPass(t, addr, srv, models, tc, inferenceBenchOptions{
					cache: cache, load: "fixed", clients: 2, rate: 80, duration: 85 * time.Millisecond,
				}, timer)
				if !res.Valid || res.Completed == 0 || res.Completed+res.Dropped != res.Offered {
					t.Fatalf("unexpected pass: %+v", res)
				}
				if res.CacheHits != atStop.hits-atStart.hits || res.CacheMisses != atStop.misses-atStart.misses {
					t.Fatalf("counter window includes warmup: before=%+v after=%+v result=%+v", atStart, atStop, res)
				}
				for _, model := range models {
					start, stop := atStart.models[model.name], atStop.models[model.name]
					delta := res.ModelDeltas[model.name]
					if delta.Requests != stop.Requests-start.Requests || delta.Runs != stop.Runs-start.Runs || start.Requests < 3 {
						t.Fatalf("%s counter window includes warmup or failed readiness: before=%+v after=%+v delta=%+v", model.name, start, stop, delta)
					}
				}
				if cache == "warm" {
					if *res.Rows != 0 || *res.Runs != 0 || *res.CachedLegs != res.Completed*int64(len(tc.models)) || res.CPUSecondsRow != nil {
						t.Fatalf("warm pass did not exclusively hit cache: %+v", res)
					}
				} else if *res.Rows != res.Completed*int64(len(tc.models)) || res.CacheHits != 0 {
					t.Fatalf("cold pass did not infer every completed leg: %+v", res)
				}
				wantWarmup := 3 * len(models)
				if cache == "warm" {
					wantWarmup += inferenceWarmCorpus * tc.commands()
				}
				mu.Lock()
				defer mu.Unlock()
				if commandsAtStart != wantWarmup || commandsAtStop != len(commands) || len(commands)-wantWarmup != int(res.Completed)*tc.commands() {
					t.Fatalf("wrong timer boundaries: start=%d stop=%d observed=%d completed=%d", commandsAtStart, commandsAtStop, len(commands), res.Completed)
				}
				warmTexts := make(map[string]bool)
				measured := make(map[string]map[string]bool)
				for i, o := range commands {
					if o.timed != (i >= wantWarmup) {
						t.Fatalf("command %d on wrong side of timer: %v", i, o)
					}
					if i < 3*len(models) {
						if len(o.args) != 3 || o.args[0] != "EMB" || o.args[1] != models[i%len(models)].name || !strings.Contains(o.args[2], " ready") {
							t.Fatalf("wrong readiness command: %q", o.args)
						}
						continue
					}
					if tc.dispatch == "multi" {
						if len(o.args) != 5 || o.args[0] != "EMB.MULTI" || o.args[1] != "a" || o.args[3] != "b" || o.args[2] != o.args[4] {
							t.Fatalf("expected same-text EMB.MULTI on the wire, got %q", o.args)
						}
					} else if len(o.args) != 3 || o.args[0] != "EMB" {
						t.Fatalf("expected single-text EMB on the wire, got %q", o.args)
					}
					text := o.args[2]
					switch {
					case !o.timed:
						warmTexts[text] = true
					case cache == "warm" && !warmTexts[text]:
						t.Fatalf("unprimed measured text: %q", text)
					case cache == "cold":
						legs := measured[text]
						if legs == nil {
							legs = make(map[string]bool)
							measured[text] = legs
						}
						if legs[o.args[1]] {
							t.Fatalf("model %s got repeated cold text %q", o.args[1], text)
						}
						legs[o.args[1]] = true
					}
				}
				if cache == "warm" && len(warmTexts) != inferenceWarmCorpus {
					t.Fatalf("only %d warm texts were primed", len(warmTexts))
				}
				if cache == "cold" && int64(len(measured)) != res.Completed {
					t.Fatalf("got %d distinct cold texts across %d completed pairs", len(measured), res.Completed)
				}
				for text := range measured {
					stem, _, _ := strings.Cut(text, " cold")
					if seenIDs[text] || stem == text {
						t.Fatalf("cold text lacks a fresh namespace: %q", text)
					}
					seenIDs[text] = true
					words := len(strings.Fields(stem))
					if words != 8 && words != 40 && words != 160 {
						t.Fatalf("unexpected seeded word length %d", words)
					}
				}
				// Readiness always precedes measurements and distinct cold namespaces
				// should not change the seeded input for the first offer of a case.
				if cache == "cold" {
					first, _, _ := strings.Cut(commands[wantWarmup].args[2], " cold")
					words := len(strings.Fields(first))
					if old, ok := baseText[words]; ok && old != first {
						t.Fatalf("first cold text differs between controls: %q vs %q", old, first)
					}
					baseText[words] = first
				}
			})
		}
	}
}

func TestInferenceBenchInvalidRepliesAndDrops(t *testing.T) {
	models := []inferenceBenchModel{{"a", 1}, {"b", 2}}
	_, srv := inferenceTestServer(t, models)
	const goodA, goodB = "$4\r\nABCD\r\n", "$8\r\nabcdefgh\r\n"
	for _, tt := range []struct {
		name, dispatch, reply string
	}{
		{"failed-serial-leg", "serial", "-ERR failed\r\n"},
		{"failed-parallel-leg", "parallel", "-ERR failed\r\n"},
		{"invalid-single", "single", "$-1\r\n"},
		{"wrong-arity", "multi", "*1\r\n" + goodA},
		{"null-first", "multi", "*2\r\n$-1\r\n" + goodB},
		{"null-second", "multi", "*2\r\n" + goodA + "$-1\r\n"},
		{"resp-error", "multi", "-ERR failed\r\n"},
		{"nested-error", "multi", "*2\r\n" + goodA + "-ERR failed\r\n"},
		{"wrong-type", "multi", "*2\r\n" + goodA + "+OK\r\n"},
		{"truncated", "multi", "*2\r\n" + goodA + "$8\r\nabc"},
		{"missing-terminator", "multi", "*2\r\n" + goodA + "$8\r\nabcdefgh"},
		{"bad-terminator", "multi", "*2\r\n" + goodA + "$8\r\nabcdefgh!!"},
		{"wrong-dimensions", "multi", "*2\r\n" + goodA + goodA},
		{"wrong-slot-order", "multi", "*2\r\n" + goodB + goodA},
		{"transport-eof", "multi", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			addr := inferenceReplyFixture(t, func(cmd redcon.Command) (string, bool) {
				if string(cmd.Args[0]) == "EMB.MULTI" {
					return tt.reply, false
				}
				if string(cmd.Args[1]) == "a" {
					if tt.dispatch == "single" && strings.Contains(string(cmd.Args[2]), " cold") {
						return tt.reply, false
					}
					return goodA, true
				}
				if strings.Contains(string(cmd.Args[2]), " cold") {
					return tt.reply, false
				}
				return goodB, true
			})
			tc := inferenceBenchCase{dispatch: tt.dispatch, models: models}
			if tt.dispatch == "single" {
				tc.models = models[:1]
			}
			res := runInferenceBenchPass(t, addr, srv, models, tc, inferenceBenchOptions{
				cache: "cold", load: "fixed", clients: 1, rate: 100, duration: 35 * time.Millisecond,
			}, inferenceTestTimer{})
			if res.Valid || res.Offered != 4 || res.Completed != 0 || res.Dropped != 3 || res.Errors != 1 || res.FirstError == "" || res.Rows != nil || res.CompletedPerSec != nil {
				t.Fatalf("bad reply counted as work or retired client reused: %+v", res)
			}
			if (tt.dispatch == "serial" || tt.dispatch == "parallel") && res.Commands["EMB a"].Samples != 1 {
				t.Fatalf("successful leg should retain independent command latency: %+v", res.Commands)
			}
			if res.Pair.Samples != 0 {
				t.Fatalf("failed pair should not contribute to pair latency: %+v", res.Pair)
			}
		})
	}
}

func inferenceReplyFixture(t *testing.T, reply func(redcon.Command) (string, bool)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var handlers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() {
				defer conn.Close()
				r := redcon.NewReader(conn)
				for {
					cmd, err := r.ReadCommand()
					if err != nil || len(cmd.Args) == 0 {
						return
					}
					frame, keep := reply(cmd)
					if _, err := fmt.Fprint(conn, frame); err != nil || !keep {
						return
					}
				}
			})
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		handlers.Wait()
	})
	return ln.Addr().String()
}

func TestInferenceBenchAttribution(t *testing.T) {
	models := []inferenceBenchModel{{"a", 1}, {"b", 2}}
	cpu := 0.125
	before := inferenceBenchCounters{3, 20, map[string]inferenceModelCounters{
		"a": {PoolAvailable: true, Hits: 2, Misses: 10, Requests: 5, Runs: 4},
		"b": {PoolAvailable: true, Hits: 1, Misses: 10, Requests: 8, Runs: 8},
	}}
	for _, tt := range []struct {
		name, cache      string
		a, b             inferenceModelCounters
		offered, success int64
		errors           int64
		rows, runs, hits int64
		wantValid        bool
	}{
		{"coalesced-mixed", "mixed", inferenceModelCounters{Hits: 1, Misses: 4, Requests: 2, Runs: 1}, inferenceModelCounters{Hits: 3}, 3, 3, 0, 2, 1, 4, true},
		{"all-hit", "warm", inferenceModelCounters{Hits: 3}, inferenceModelCounters{Hits: 3}, 4, 3, 0, 0, 0, 6, true},
		{"zero-hit", "cold", inferenceModelCounters{Misses: 6, Requests: 3, Runs: 2}, inferenceModelCounters{Misses: 6, Requests: 3, Runs: 1}, 3, 3, 0, 6, 3, 0, true},
		{"missing-attribution", "cold", inferenceModelCounters{Misses: 7, Requests: 3, Runs: 2}, inferenceModelCounters{Misses: 6, Requests: 2, Runs: 1}, 3, 3, 0, -1, 0, 0, false},
		{"cancelling-model-deltas", "cold", inferenceModelCounters{Requests: 2, Runs: 1}, inferenceModelCounters{Requests: 4, Runs: 1}, 3, 3, 0, -1, 0, 0, false},
		{"pool-errors", "cold", inferenceModelCounters{Requests: 3, Runs: 2, Errors: 1}, inferenceModelCounters{Requests: 3, Runs: 1}, 3, 3, 0, -1, 0, 0, false},
		{"transport-error", "cold", inferenceModelCounters{Misses: 6, Requests: 3, Runs: 2}, inferenceModelCounters{Misses: 6, Requests: 3, Runs: 1}, 4, 3, 1, -1, 0, 0, false},
		{"unexpected-warm-miss", "warm", inferenceModelCounters{Hits: 2, Misses: 2, Requests: 1, Runs: 1}, inferenceModelCounters{Hits: 3}, 3, 3, 0, 1, 1, 5, false},
		{"unexpected-cold-hit", "cold", inferenceModelCounters{Hits: 1, Requests: 2, Runs: 1}, inferenceModelCounters{Requests: 3, Runs: 1}, 3, 3, 0, 5, 2, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			after := inferenceBenchCounters{hits: before.hits, misses: before.misses, models: make(map[string]inferenceModelCounters)}
			for model, add := range map[string]inferenceModelCounters{"a": tt.a, "b": tt.b} {
				start := before.models[model]
				after.models[model] = inferenceModelCounters{PoolAvailable: true, Hits: start.Hits + add.Hits, Misses: start.Misses + add.Misses,
					Requests: start.Requests + add.Requests, Runs: start.Runs + add.Runs, Errors: start.Errors + add.Errors}
				after.hits += add.Hits
				after.misses += add.Misses
			}
			res := inferenceBenchResult{Cache: tt.cache, Seconds: 1, Offered: tt.offered, Completed: tt.success, Errors: tt.errors,
				Dropped: tt.offered - tt.success - tt.errors, CPUSeconds: &cpu}
			res.attribute(before, after, models)
			if res.Valid != tt.wantValid || res.CacheMisses != tt.a.Misses+tt.b.Misses || res.ModelDeltas["a"].Misses != tt.a.Misses {
				t.Fatalf("wrong attribution validity or raw probe diagnostics: %+v", res)
			}
			if tt.rows < 0 {
				if res.Rows != nil || res.Runs != nil || res.CachedLegs != nil {
					t.Fatalf("uncertain attribution became numeric: %+v", res)
				}
			} else if res.Rows == nil || *res.Rows != tt.rows || *res.Runs != tt.runs || *res.CachedLegs != tt.hits {
				t.Fatalf("wrong row/run/hit attribution: %+v", res)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			metrics := make(map[string]float64)
			res.reportMetrics(func(value float64, unit string) { metrics[unit] = value })
			value, emitted := metrics["cpu_s/ort_row"]
			if tt.rows <= 0 {
				if jsonCPU, present := decoded["cpu_seconds_per_ort_row"]; !present || jsonCPU != nil || emitted {
					t.Fatalf("CPU/row should be JSON null and absent from Go metrics: %s, %v", raw, metrics)
				}
			} else if want := cpu / float64(tt.rows); decoded["cpu_seconds_per_ort_row"] != want || emitted != tt.wantValid || emitted && value != want {
				t.Fatalf("wrong CPU/row: %s, %v", raw, metrics)
			}
		})
	}
}

func TestInferenceBenchWarmSaturationRefillsEachClient(t *testing.T) {
	models := []inferenceBenchModel{{"a", 4}, {"b", 8}}
	var mu sync.Mutex
	var timed bool
	byClient := make(map[string]int)
	testHookBeforeHandler = func(conn redcon.Conn, _ redcon.Command) {
		mu.Lock()
		defer mu.Unlock()
		if timed {
			byClient[conn.RemoteAddr()]++
		}
	}
	t.Cleanup(func() { testHookBeforeHandler = nil })
	addr, srv := inferenceTestServer(t, models)
	toggle := func(active bool) func() {
		return func() {
			mu.Lock()
			timed = active
			mu.Unlock()
		}
	}
	res := runInferenceBenchPass(t, addr, srv, models, inferenceBenchCase{dispatch: "multi", models: models}, inferenceBenchOptions{
		cache: "warm", load: "saturation", clients: 4, rate: 1, duration: inferenceBenchTimeout, maxPerClient: 2,
	}, inferenceTestTimer{start: toggle(true), stop: toggle(false)})
	if !res.Valid || res.Rate != nil || res.Offered != res.Completed || res.Completed != 8 || res.Errors != 0 || res.Dropped != 0 ||
		*res.Rows != 0 || *res.Runs != 0 || *res.CachedLegs != 2*res.Completed {
		t.Fatalf("warm saturation failed to sustain successful work without pacing: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(byClient) != 4 {
		t.Fatalf("expected four sustained client connections, observed %v", byClient)
	}
	for addr, commands := range byClient {
		if commands != 2 {
			t.Fatalf("client %s did not refill after a reply: %v", addr, byClient)
		}
	}
}

func TestInferenceBenchSaturationDoesNotWrapColdCorpus(t *testing.T) {
	models := []inferenceBenchModel{{"a", 4}, {"b", 8}}
	addr, srv := inferenceTestServer(t, models)
	res := runInferenceBenchPass(t, addr, srv, models, inferenceBenchCase{dispatch: "multi", models: models}, inferenceBenchOptions{
		cache: "cold", load: "saturation", clients: 4, duration: time.Second, coldCapacity: 2,
	}, inferenceTestTimer{})
	if res.Valid || res.Rate != nil || res.Offered != 2 || res.Completed != 2 || res.Errors != 0 || res.Dropped != 0 || res.CacheHits != 0 ||
		len(res.InvalidReasons) != 1 || !strings.Contains(res.InvalidReasons[0], "corpus exhausted") {
		t.Fatalf("cold saturation silently paced or reused corpus: %+v", res)
	}
}

func TestInferenceBenchReplyConsumesExactlyOneFrame(t *testing.T) {
	models := []inferenceBenchModel{{"a", 1}, {"b", 2}}
	r := bufio.NewReader(strings.NewReader("*2\r\n$4\r\n\r\nxy\r\n$8\r\nabcdefgh\r\n$4\r\nABCD\r\n"))
	if err := readInferenceBenchReply(r, models); err != nil {
		t.Fatalf("valid ordered reply with CRLF payload rejected: %v", err)
	}
	if err := readInferenceBenchReply(r, models[:1]); err != nil {
		t.Fatalf("validation consumed bytes beyond the first reply: %v", err)
	}
}
