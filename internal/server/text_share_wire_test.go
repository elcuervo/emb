package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

// Hold only the first row. A second worker can still process a group that
// overlaps it, including the very same row when sharing must be bypassed.
type textShareWireSession struct {
	idBasedSession
	started atomic.Bool
	gate    chan struct{}
	events  chan string
}

func (s *textShareWireSession) Run(ids, mask []int64, batch, seq, dim int) ([]float32, error) {
	first := !s.started.Swap(true)
	s.observe(string(rune(ids[1]))) // mockTokenizer: [CLS], text, [SEP]
	if first {
		<-s.gate
	}
	return s.idBasedSession.Run(ids, mask, batch, seq, dim)
}

func (s *textShareWireSession) observe(event string) {
	select {
	case s.events <- event:
	case <-s.gate:
	}
}

func (s *textShareWireSession) expect(t *testing.T, events ...string) {
	t.Helper()
	for _, want := range events {
		select {
		case got := <-s.events:
			if got != want {
				t.Fatalf("observed %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}

func serveTextShareWire(t *testing.T, verdict string, opts ...Option) (*Server, *textShareWireSession, func()) {
	t.Helper()
	// The script binding needs embedding metadata, not a downloaded model or
	// an ORT session. Use checked-in paths and supply the pool before Add.
	entry, err := registry.LoadModelDeferred(config.ModelConfig{
		ONNX: "../../testdata/laya/model.onnx", Tokenizer: "../../testdata/laya/tokenizer/tokenizer.json",
		OutputTensor: "last_hidden_state", Dim: 1, MaxLength: 16, Pooling: "cls",
	}, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess := &textShareWireSession{gate: make(chan struct{}), events: make(chan string)}
	entry.Pool, err = pipeline.NewPool(func() (onnx.Session, error) { return sess, nil },
		mockTokenizer{}, 2, 1, 16, false, "cls", 0, 32, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	entry.BatchDeterminism = verdict
	reg := registry.New()
	reg.Add("test", entry)
	t.Cleanup(func() { _ = reg.Close() })
	s := New("127.0.0.1:0", reg, "", "1MB", nil, opts...)
	s.fills.onJoin = func(model string) { sess.observe("join " + model) }
	startTestServer(t, s)
	release := sync.OnceFunc(func() { close(sess.gate) })
	t.Cleanup(release)
	return s, sess, release
}

func sendTextShareWire(t *testing.T, addr string, args ...string) func() respToken {
	t.Helper()
	c := dial(t, addr)
	if _, err := c.Write(respCommand(args...)); err != nil {
		t.Fatal(err)
	}
	return func() respToken { return parseRESP(t, readRESPComplete(t, c)) }
}

func TestTextShareWireCrossPath(t *testing.T) {
	s, sess, release := serveTextShareWire(t, "untested", WithMaxTexts(1), WithMaxPairs(2))
	addr := s.Addr()
	owner := sendTextShareWire(t, addr, "EMB", "test", "BLOB", "A", "overflow")
	sess.expect(t, "A")
	multi := sendTextShareWire(t, addr, "EMB.MULTI", "VALUES", "missing", "A", "test", "A", "test", "overflow")
	sess.expect(t, "join test")
	script := sendTextShareWire(t, addr, "EMB.EVAL", "test", embedPackScript, "1", "A")
	sess.expect(t, "join test")
	release()

	rows := arrayOf(t, owner())
	if len(rows) != 2 || rows[1].val != nil {
		t.Fatalf("EMB truncated reply = %+v", rows)
	}
	blob := bulkOf(t, rows[0])
	if got := bulkOf(t, script()); len(blob) != 4 || got != blob {
		t.Fatalf("emb.embed = %x, EMB = %x", got, blob)
	}
	pairs := arrayOf(t, multi())
	if len(pairs) != 3 || pairs[0].val != nil || pairs[2].val != nil {
		t.Fatalf("EMB.MULTI failed/success/truncated slots = %+v", pairs)
	}
	envelope := replyPairs(t, pairs[1])
	values := arrayOf(t, envelope["values"])
	if bulkOf(t, envelope["model"]) != "test" || len(values) != 1 || numOf(t, values[0]) != blobFloats([]byte(blob))[0] {
		t.Fatalf("EMB.MULTI VALUES = %+v, EMB BLOB = %x", envelope, blob)
	}

	// Only the owner has two requested texts, so phase attribution can be
	// checked without assuming the order in which clients completed.
	var owners, followers, failures int
	for _, e := range s.monitor.Since(0, 10) {
		switch {
		case e.Model == "missing" && e.Err:
			failures++
		case e.Model != "test" || e.Err || e.CachedTexts != 0:
			t.Fatalf("unexpected event: %+v", e)
		case e.Texts == 2 && e.Attributed && e.RunUs > 0:
			owners++
		case e.Texts == 1 && e.DispatchUs == 0 && e.AdmitUs == 0 && e.RunUs == 0:
			followers++
		default:
			t.Fatalf("incorrect phase attribution: %+v", e)
		}
	}
	if owners != 1 || followers != 2 || failures != 1 {
		t.Fatalf("logical owners/followers/failures = %d/%d/%d, want 1/2/1", owners, followers, failures)
	}
	info := statsFields(t, redisCmd(t, addr, "EMB.INFO", "test"))
	for field, want := range map[string]int{"requests": 1, "embed_runs": 1, "script_requests": 1, "cache_hits": 0} {
		if got := intOf(t, info[field]); got != want {
			t.Errorf("%s = %d, want %d", field, got, want)
		}
	}
	if got := s.cache.perModel("test").joined.Load(); got != 2 {
		t.Fatalf("completed joins = %d, want 2", got)
	}
	if got := bulkOf(t, redisCmd(t, addr, "EMB", "test", "A")); got != blob || s.cache.Stats().Hits != 1 {
		t.Fatalf("warm lookup = %x, want a hit for %x", got, blob)
	}
}

func TestTextShareWireGroupedMisses(t *testing.T) {
	for _, verdict := range []string{"passed", "untested", "failed"} {
		t.Run(verdict, func(t *testing.T) {
			s, sess, release := serveTextShareWire(t, verdict)
			s.cache.Set(textCacheKey("test", "H"), make([]byte, 4))
			owner := sendTextShareWire(t, s.Addr(), "EMB", "test", "A")
			sess.expect(t, "A")
			group := sendTextShareWire(t, s.Addr(), "EMB", "test", "VALUES", "B", "H", "A", "B", "C")
			wantRuns := 5
			if verdict == "passed" {
				sess.expect(t, "B", "C", "join test")
				wantRuns = 3
			} else {
				sess.expect(t, "B", "A", "B", "C")
			}
			release()
			blob := bulkOf(t, owner())
			values := valuesOf(t, group())
			// idBasedSession sums the token IDs, including both special tokens.
			const markers = 101 + 102
			want := []float64{markers + 'B', 0, blobFloats([]byte(blob))[0], markers + 'B', markers + 'C'}
			if len(values) != len(want) {
				t.Fatalf("group VALUES = %+v, want %v", values, want)
			}
			for i, v := range values {
				if got := numOf(t, v); got != want[i] {
					t.Errorf("slot %d = %g, want %g", i, got, want[i])
				}
			}
			// The unbatched worker counts one request per submission but one
			// run per row: all owned misses must still be submitted together.
			info := statsFields(t, redisCmd(t, s.Addr(), "EMB.INFO", "test"))
			if reqs, runs, hits := intOf(t, info["requests"]), intOf(t, info["embed_runs"]), intOf(t, info["cache_hits"]); reqs != 2 || runs != wantRuns || hits != 1 {
				t.Fatalf("requests/runs/hits = %d/%d/%d, want 2/%d/1", reqs, runs, hits, wantRuns)
			}
		})
	}
}
