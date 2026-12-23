package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

func fillServer(t *testing.T, session onnx.Session, opts ...Option) (*Server, *registry.ModelEntry) {
	t.Helper()
	pool, err := pipeline.NewPool(func() (onnx.Session, error) { return session, nil }, mockTokenizer{}, 2, 4, 128, false, "mean", 0, 32, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	entry := &registry.ModelEntry{Name: "test", Pool: pool, Dim: 4, BatchDeterminism: "passed"}
	reg := registry.New()
	reg.Add(entry.Name, entry)
	return New("127.0.0.1:0", reg, "", "1MB", nil, opts...), entry
}

func TestTextFillClaim(t *testing.T) {
	s, entry := fillServer(t, idBasedSession{})
	key := textCacheKey(entry.Name, "shared")
	if _, ok := s.cache.Get(key); ok {
		t.Fatal("unexpected hit")
	}
	first := textMiss{key: key}
	s.reserveText(entry, &first, true)
	other := &registry.ModelEntry{Name: entry.Name}
	second := textMiss{key: key}
	s.reserveText(other, &second, true)
	if !first.owner || !second.owner || first.fill == second.fill {
		t.Fatal("two model generations shared an owner")
	}
	s.finishText(other, second, nil, pipeline.ErrClosed, false)
	// A reader paused after its miss resumes once the successful owner has retired.
	s.finishText(entry, first, []byte("winner"), nil, false)
	got, attr, err := s.resolveTextMiss(t.Context(), entry, "shared", key)
	st := s.cache.Stats()
	if err != nil || string(got) != "winner" || attr.cachedTexts != 1 || st.Hits != 1 || st.Misses != 1 || entry.Pool.Stats().Runs != 0 || len(s.fills.active) != 0 {
		t.Fatalf("late resolution = %q %v, cache %+v, attribution %+v", got, err, st, attr)
	}
}

func TestTextFillCapacity(t *testing.T) {
	s, entry := fillServer(t, idBasedSession{})
	slots := make([]textMiss, maxTextFills)
	for i := range slots {
		slots[i].key = textCacheKey(entry.Name, fmt.Sprint(i))
		s.reserveText(entry, &slots[i], true)
	}
	m := textMiss{key: slots[0].key}
	s.reserveText(entry, &m, true)
	if m.owner || m.fill == nil || m.fill != slots[0].fill {
		t.Fatal("existing key not joinable at capacity")
	}
	got, _, err := s.embedTexts(t.Context(), entry, entry.Name, []string{"extra"})
	if err != nil || len(got[0]) != 16 || entry.Pool.Stats().Runs != 1 || len(s.fills.active) != maxTextFills {
		t.Fatalf("capacity bypass: %v, runs %+v", err, entry.Pool.Stats())
	}
	for _, slot := range slots {
		s.finishText(entry, slot, nil, permit.ErrBusy, false)
	}
	if _, retry, err := s.awaitText(t.Context(), entry, m); retry || !errors.Is(err, permit.ErrBusy) || len(s.fills.active) != 0 {
		t.Fatalf("retirement: retry %t, err %v", retry, err)
	}
}

func TestTextFillReversedOwners(t *testing.T) {
	s, entry := fillServer(t, idBasedSession{})
	a := textBatch{texts: []string{"a", "b", "a"}, results: make([][]byte, 3), misses: make([]textMiss, 3)}
	b := textBatch{texts: []string{"b", "a"}, results: make([][]byte, 2), misses: make([]textMiss, 2)}
	// Interleave actual claims, forcing split ownership instead of relying on scheduling.
	for i := range a.texts {
		for _, batch := range []*textBatch{&a, &b} {
			if i < len(batch.texts) {
				batch.misses[i] = textMiss{key: textCacheKey(entry.Name, batch.texts[i]), index: i}
				batch.claim(s, entry, i)
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for _, batch := range []*textBatch{&a, &b} {
		go func() { done <- batch.complete(ctx, s, entry) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Equal(a.results[0], a.results[1]) || !bytes.Equal(a.results[0], a.results[2]) || !bytes.Equal(a.results[0], b.results[1]) || !bytes.Equal(a.results[1], b.results[0]) || entry.Pool.Stats().Runs != 2 || len(s.fills.active) != 0 {
		t.Fatalf("reversed responses: %x, %x, stats %+v", a.results, b.results, entry.Pool.Stats())
	}
}

// Stop the first call just before the CPU gate. Later calls can make
// progress independently, including an isolated retry of a failed group.
type fillGateSession struct {
	idBasedSession
	calls   atomic.Int32
	entered chan struct{}
	resume  chan struct{}
	budget  *permit.Budget
	fail    error
}

func (g *fillGateSession) RunContext(ctx context.Context, ids, mask []int64, n, l, d int) ([]float32, error) {
	first := g.calls.Add(1) == 1
	if first {
		close(g.entered)
		<-g.resume
	}
	release, err := g.budget.AcquireContext(ctx, 1)
	if err != nil {
		return nil, err
	}
	defer release()
	if first && g.fail != nil {
		return nil, g.fail
	}
	return g.Run(ids, mask, n, l, d)
}

func fillReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("shared request did not progress")
	}
	panic("unreachable")
}

func TestTextFillOwnerFailure(t *testing.T) {
	bad := errors.New("malformed input")
	for _, tc := range []struct {
		name    string
		group   bool
		failure error
		retry   bool
	}{
		{"prior owner cancelled", false, context.Canceled, true},
		{"deadline", false, context.DeadlineExceeded, true},
		{"queue full", true, permit.ErrBusy, false},
		{"closing", true, pipeline.ErrClosed, false},
		{"single failure", false, bad, false},
		{"bad sibling", true, bad, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fillGateSession{entered: make(chan struct{}), resume: make(chan struct{}), budget: permit.NewBudget(1), fail: tc.failure}
			s, entry := fillServer(t, g)
			resume := sync.OnceFunc(func() { close(g.resume) })
			t.Cleanup(resume)
			joined := make(chan struct{}, 1)
			s.fills.onJoin = func(string) { joined <- struct{}{} }
			call := func(ctx context.Context, texts ...string) <-chan error {
				done := make(chan error, 1)
				go func() { _, _, err := s.embedTexts(ctx, entry, entry.Name, texts); done <- err }()
				return done
			}
			var ctx context.Context
			var cancel context.CancelFunc
			if tc.failure == context.DeadlineExceeded {
				ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
			} else {
				ctx, cancel = context.WithCancel(t.Context())
			}
			defer cancel()
			texts := []string{"good"}
			if tc.group {
				texts = []string{"bad", "good"}
			}
			owner := call(ctx, texts...)
			fillReceive(t, g.entered)
			waiter := call(t.Context(), "good")
			fillReceive(t, joined)
			if tc.failure == context.Canceled {
				cancel()
			}
			if tc.failure == context.DeadlineExceeded {
				<-ctx.Done()
			}
			resume()
			if err := fillReceive(t, owner); !errors.Is(err, tc.failure) {
				t.Fatalf("owner error %v", err)
			}
			want, expected := tc.failure, int32(1)
			if tc.retry {
				want, expected = nil, 2
			}
			if err := fillReceive(t, waiter); !errors.Is(err, want) || g.calls.Load() != expected {
				t.Fatalf("waiter error %v, calls %d", err, g.calls.Load())
			}
			if st := s.cache.Stats(); st.Entries != int(expected-1) || len(s.fills.active) != 0 {
				t.Fatalf("leaked or cached failure: %+v", st)
			}
			if err := fillReceive(t, call(t.Context(), "good")); err != nil || g.calls.Load() != 2 {
				t.Fatalf("fresh lookup: %v, calls %d", err, g.calls.Load())
			}
			if active, _ := g.budget.Stats(); active != 0 || g.budget.Pressure().Waiters != 0 {
				t.Fatal("leaked permit")
			}
		})
	}
}

func TestTextFillRetryAfterReplacement(t *testing.T) {
	for _, scenario := range []string{"active", "published", "waiter canceled"} {
		t.Run(scenario, func(t *testing.T) {
			s, entry := fillServer(t, idBasedSession{})
			key := textCacheKey(entry.Name, "shared")
			a, c := textMiss{key: key}, textMiss{key: key}
			s.reserveText(entry, &a, true)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			// B has joined A but hasn't read its outcome. Retire A and install
			// C before B can retry. If B joins C, it inherits a second timeout.
			s.fills.onJoin = func(string) {
				if c.owner {
					s.finishText(entry, c, nil, context.DeadlineExceeded, true)
					return
				}
				s.finishText(entry, a, nil, context.DeadlineExceeded, true)
				s.reserveText(entry, &c, true)
				switch scenario {
				case "published":
					s.finishText(entry, c, []byte("winner"), nil, false)
				case "waiter canceled":
					cancel()
				}
			}
			got, attr, err := s.embedTexts(ctx, entry, entry.Name, []string{"shared"})
			st, pool := s.cache.Stats(), entry.Pool.Stats()
			if st.Misses != 1 || s.cache.perModel(entry.Name).joined.Load() != 0 {
				t.Fatalf("failed fill counted as another miss or a join: %+v", st)
			}
			if scenario == "published" {
				if err != nil || string(got[0]) != "winner" || attr.cachedTexts != 1 || !attr.attributed || st.Hits != 1 || pool.Requests != 0 || len(s.fills.active) != 0 {
					t.Fatalf("published result: %q, %v, %+v, %+v, %+v", got, err, attr, st, pool)
				}
				return
			}
			if s.fills.active[fillKey{entry, key}] != c.fill || c.fill == nil {
				t.Fatal("retry displaced or retired the replacement owner")
			}
			s.finishText(entry, c, nil, context.DeadlineExceeded, true)
			if scenario == "waiter canceled" {
				if !errors.Is(err, context.Canceled) || pool.Requests != 0 || st.Entries != 0 || st.Hits != 0 {
					t.Fatalf("canceled waiter: %v, %+v, %+v", err, st, pool)
				}
				return
			}
			if err != nil || len(got[0]) != 16 || !attr.attributed || attr.cachedTexts != 0 || pool.Requests != 1 || pool.Runs != 1 || st.Hits != 0 || st.Entries != 1 {
				t.Fatalf("independent retry: %x, %v, %+v, %+v, %+v", got, err, attr, st, pool)
			}
			if cached, ok := s.cache.Get(key); !ok || !bytes.Equal(cached, got[0]) {
				t.Fatal("replacement timeout lost the successful retry")
			}
		})
	}
}

func TestTextFillRetryHitWithJoinedSibling(t *testing.T) {
	s, entry := fillServer(t, idBasedSession{})
	a := textMiss{key: textCacheKey(entry.Name, "retry")}
	b := textMiss{key: textCacheKey(entry.Name, "joined")}
	s.reserveText(entry, &a, true)
	s.reserveText(entry, &b, true)
	publish := sync.OnceFunc(func() {
		s.finishText(entry, a, nil, context.DeadlineExceeded, true)
		s.cache.Set(a.key, []byte("cached"))
		s.finishText(entry, b, []byte("shared"), nil, false)
	})
	s.fills.onJoin = func(string) { publish() }
	got, attr, err := s.embedTexts(t.Context(), entry, entry.Name, []string{"retry", "joined"})
	if err != nil || string(got[0]) != "cached" || string(got[1]) != "shared" || attr != (requestAttribution{cachedTexts: 1, attributed: true}) {
		t.Fatalf("mixed resolution: %q, %+v, %v", got, attr, err)
	}
	if st := s.cache.Stats(); st.Hits != 1 || st.Misses != 2 || s.cache.perModel(entry.Name).joined.Load() != 1 || entry.Pool.Stats().Requests != 0 {
		t.Fatalf("mixed resolution accounting: %+v, pool %+v", st, entry.Pool.Stats())
	}
}

func TestTextFillRetryFailsOnce(t *testing.T) {
	g := &fillGateSession{entered: make(chan struct{}), resume: make(chan struct{}), budget: permit.NewBudget(1), fail: context.DeadlineExceeded}
	close(g.resume)
	s, entry := fillServer(t, g)
	owner := textMiss{key: textCacheKey(entry.Name, "shared")}
	s.reserveText(entry, &owner, true)
	s.fills.onJoin = func(string) { s.finishText(entry, owner, nil, context.Canceled, true) }
	_, _, err := s.embedTexts(t.Context(), entry, entry.Name, []string{"shared"})
	if !errors.Is(err, context.DeadlineExceeded) || g.calls.Load() != 1 || len(s.fills.active) != 0 || s.cache.Stats().Entries != 0 {
		t.Fatalf("retry error %v, calls %d, active %d, cache %+v", err, g.calls.Load(), len(s.fills.active), s.cache.Stats())
	}
}

func TestTextFillWaiterDeadline(t *testing.T) {
	entered, run := make(chan struct{}, 1), make(chan struct{})
	s, entry := fillServer(t, &blockingSession{entered: entered, gate: run}, WithAdmissionTimeout(50*time.Millisecond))
	addr := startTestServer(t, s)
	release := sync.OnceFunc(func() { close(run) })
	t.Cleanup(release)
	conn := dial(t, addr)
	if _, err := conn.Write(respCommand("EMB", "test", "held")); err != nil {
		t.Fatal(err)
	}
	fillReceive(t, entered)
	client := dial(t, addr)
	if got := doCmd(t, client, "EMB", "test", "held"); got != "-ERR busy: admission timed out\r\n" {
		t.Fatalf("plain wait: %q", got)
	}
	s.cache.Set(textCacheKey(entry.Name, "ready"), []byte("cached"))
	got := respArrayElements(t, doCmd(t, client, "EMB.MULTI", "test", "ready", "test", "held", "test", "ready"))
	if len(got) != 3 || got[0] != "cached" || got[1] != "<null>" || got[2] != "cached" {
		t.Fatalf("ordered replies %v", got)
	}
	release()
	if reply := respBulk(t, readRESP(t, conn)); len(reply) != 16 || entry.Pool.Stats().Runs != 1 || s.cache.perModel(entry.Name).joined.Load() != 0 {
		t.Fatalf("admitted run lost: %x, %+v", reply, entry.Pool.Stats())
	}
}

func TestTextFillEightReaders(t *testing.T) {
	s, sess, release := serveTextShareWire(t, "passed")
	var replies []func() respToken
	for i := range 8 {
		replies = append(replies, sendTextShareWire(t, s.Addr(), "EMB", "test", "A"))
		if i == 0 {
			sess.expect(t, "A")
		} else {
			sess.expect(t, "join test")
		}
	}
	release()
	want := bulkOf(t, replies[0]())
	for _, read := range replies[1:] {
		if got := bulkOf(t, read()); got != want {
			t.Fatalf("shared %x, owner %x", got, want)
		}
	}
	st := inferenceCounterSnapshot(s).models["test"]
	if st.Hits != 0 || st.Joined != 7 || st.Requests != 1 || st.Runs != 1 || st.Misses != 8 || len(s.monitor.Since(0, 10)) != 8 {
		t.Fatalf("logical vs physical work: %+v", st)
	}
}
