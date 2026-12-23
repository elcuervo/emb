package server

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/config"
)

const (
	collisionClients = 8
	collisionCount   = 128
)

// Each connection replays one contiguous range, not a share of a global
// queue. Thus the eight-way cell starts all readers on the same cold key.
func collisionCorpus(tc inferenceBenchCase, order string, namespace uint64) []inferenceBenchFrame {
	const perClient = collisionCount / collisionClients
	prefix := strings.Repeat("river ", 40)
	frames := make([]inferenceBenchFrame, collisionCount)
	for i := range frames {
		key := i
		switch order {
		case "eight", "disabled":
			key = i % perClient
		case "two":
			key = i/(2*perClient)*perClient + i%perClient
		case "partitioned", "shuffled":
			key = i / 2
		case "unique", "warm":
		default:
			panic("unknown collision order: " + order)
		}
		// Separate letters keep WordPiece token counts independent of key.
		text := fmt.Sprintf("%s%016d %c %c", prefix, namespace, 'a'+key/16, 'a'+key%16)
		frames[i][0] = respCommand("EMB.MULTI", tc.models[0].name, text, tc.models[1].name, text)
	}
	if order == "shuffled" {
		rng := rand.New(rand.NewPCG(inferenceBenchSeed, 0))
		rng.Shuffle(len(frames), func(i, j int) { frames[i], frames[j] = frames[j], frames[i] })
	}
	return frames
}

func validCollisionDelta(order string, d inferenceModelCounters) bool {
	if d.Evictions != 0 || (d.Requests > 0 && d.Tokens <= 0) {
		return false
	}
	switch order {
	case "eight":
		return d.Entries == 16 && d.Requests >= 16
	case "two", "shuffled":
		return d.Entries == 64 && d.Requests >= 64
	case "partitioned":
		return d.Entries == 64 && d.Requests == 64 && d.Hits == 64
	case "unique":
		return d.Entries == collisionCount && d.Requests == collisionCount
	case "warm":
		return d.Entries == 0 && d.Requests == 0 && d.Runs == 0 && d.Hits == collisionCount
	case "disabled":
		return d.Entries == 0 && d.Requests == collisionCount && d.Misses == 0
	}
	return false
}

func TestCollisionReconciliation(t *testing.T) {
	models := []inferenceBenchModel{{"a", 1}, {"b", 1}}
	before := inferenceBenchCounters{models: map[string]inferenceModelCounters{"a": {PoolAvailable: true}, "b": {PoolAvailable: true}}}
	for _, tc := range []struct {
		name        string
		left, right int64
		valid       bool
	}{
		{"all accounted", 112, 112, true},
		{"missing join", 111, 112, false},
		{"offsetting model errors", 111, 113, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delta := func(joined int64) inferenceModelCounters {
				return inferenceModelCounters{PoolAvailable: true, Requests: 16, Entries: 16, Runs: 15, Tokens: 16 * 52, Joined: joined}
			}
			after := inferenceBenchCounters{models: map[string]inferenceModelCounters{"a": delta(tc.left), "b": delta(tc.right)}}
			r := inferenceBenchResult{Load: "replay", Cache: "eight", Seconds: 1, Offered: 128, Completed: 128}
			r.attribute(before, after, models)
			if r.Valid != tc.valid || (r.Rows != nil) != tc.valid || (r.Valid && (*r.Rows != 32 || *r.Runs != 30 || *r.CachedLegs != 0)) {
				t.Fatalf("unexpected accounting: %+v", r)
			}
		})
	}
}

func BenchmarkCacheCollisions(b *testing.B) {
	spin := false
	addr, srv, models := serveInferencePairBench(b, "64MB", config.ModelConfig{Workers: 1, IntraOpThreads: 8, AllowSpinning: &spin})
	uncached := New("127.0.0.1:0", srv.reg, "", "", nil)
	uncached.SetReady()
	other := startTestServer(b, uncached)
	report := newInferenceReport(srv, "cache-collisions-v1", [3]int{40, 40, 40})
	tc := inferenceBenchCase{name: "paired-multi", dispatch: "multi", models: models}
	for _, order := range []string{"eight", "two", "shuffled", "partitioned", "unique", "warm", "disabled"} {
		b.Run(order, func(b *testing.B) {
			endpoint, server := addr, srv
			if order == "disabled" {
				endpoint, server = other, uncached
			}
			opts := inferenceBenchOptions{cache: order, load: "replay", clients: collisionClients}
			for sample := 1; b.Loop(); sample++ {
				b.StopTimer()
				res := runInferenceBenchPass(b, endpoint, server, models, tc, opts, b)
				res.Name, res.Sample = order, sample
				report.Results = append(report.Results, res)
				if !res.Valid || res.Completed != collisionCount {
					b.Fatalf("invalid collision replay: %+v", res)
				}
				res.reportMetrics(b.ReportMetric)
				b.StartTimer()
			}
			b.ReportMetric(0, "ns/op")
		})
	}
	writeInferenceBenchReport(b, report)
}

func TestCollisionCorpus(t *testing.T) {
	tc := inferenceBenchCase{models: []inferenceBenchModel{{"left", 1}, {"right", 2}}}
	for order, repeat := range map[string]int{"eight": 8, "two": 2, "partitioned": 2, "shuffled": 2, "unique": 1, "warm": 1, "disabled": 8} {
		t.Run(order, func(t *testing.T) {
			frames := collisionCorpus(tc, order, 1)
			if len(frames) != 128 {
				t.Fatalf("got %d commands", len(frames))
			}
			byKey := map[string][]int{}
			for i, f := range frames {
				parts := strings.Split(string(f[0]), "\r\n")
				if len(parts) != 12 || parts[2] != "EMB.MULTI" || parts[4] != "left" || parts[8] != "right" || parts[6] != parts[10] {
					t.Fatalf("invalid twin %q", f[0])
				}
				byKey[parts[6]] = append(byKey[parts[6]], i)
			}
			for _, slots := range byKey {
				if len(slots) != repeat {
					t.Fatalf("multiplicity %v", slots)
				}
				for _, idx := range slots {
					if (order == "two" || order == "eight") && idx%16 != slots[0]%16 {
						t.Fatalf("misaligned collision %v", slots)
					}
					if order == "partitioned" && idx/16 != slots[0]/16 {
						t.Fatalf("overlapping partitions %v", slots)
					}
				}
			}
			for _, f := range collisionCorpus(tc, order, 2) {
				if _, exists := byKey[strings.Split(string(f[0]), "\r\n")[6]]; exists {
					t.Fatal("namespace reused")
				}
			}
		})
	}
}
