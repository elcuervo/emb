package server

import (
	"context"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

// Hold the owner inside inference and the follower just after it joins. Each
// returned function opens one gate and reads that client's complete reply.
func gatedLifecycleFill(t *testing.T) (s *Server, finishOwner, finishFollower func() string) {
	t.Helper()
	entered, joined := make(chan struct{}, 1), make(chan struct{}, 1)
	run, consume := make(chan struct{}), make(chan struct{})
	pool, err := pipeline.NewPool(func() (onnx.Session, error) {
		return &blockingSession{gate: run, entered: entered}, nil
	}, mockTokenizer{}, 1, 4, 128, true, "mean", 0, 32, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Pool: pool, Dim: 4})
	s = New("127.0.0.1:0", reg, "", "1MB", nil)
	s.fills.onJoin = func(string) {
		joined <- struct{}{}
		<-consume
	}
	addr := startTestServer(t, s)
	start := func(stage string, ready, gate chan struct{}) func() string {
		t.Helper()
		c := dial(t, addr)
		release := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(release)
		if _, err := c.Write(respCommand("EMB", "test", "shared")); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", stage)
		}
		return func() string {
			t.Helper()
			release()
			value := respBulk(t, readRESP(t, c))
			if len(value) != 16 {
				t.Fatalf("%s returned %d bytes, want 4 floats", stage, len(value))
			}
			return value
		}
	}
	return s, start("owner inference", entered, run), start("follower join", joined, consume)
}

func checkLifecycleFollower(t *testing.T, s *Server, finish func() string, want string) {
	t.Helper()
	before := s.cache.Stats()
	if got := finish(); got != want {
		t.Fatalf("follower returned %x, owner returned %x", got, want)
	}
	if after := s.cache.Stats(); !reflect.DeepEqual(after, before) {
		t.Fatalf("follower changed cache: %+v -> %+v", before, after)
	}
	if st := s.reg.List()[0].LoadedPool().Stats(); st.Runs != 1 || st.Requests != 1 {
		t.Fatalf("want one inference for both clients: %+v", st)
	}
}

func TestTextShareLifecyclePublication(t *testing.T) {
	key := textCacheKey("test", "shared")
	entryBytes := int64(len(key) + 16 + 48)
	for _, action := range []string{"global flush", "model flush", "eviction", "resize", "replacement"} {
		t.Run(action, func(t *testing.T) {
			s, owner, follower := gatedLifecycleFill(t)
			c := s.cache
			c.SetMaxBytes(entryBytes)
			flush := c.Flush
			if action == "model flush" {
				flush = func() int { return c.FlushModel("test") }
			}
			if action == "global flush" || action == "model flush" {
				c.Set(textCacheKey("test", "old"), make([]byte, 16))
				if flush() != 1 {
					t.Fatal("flush during inference did not remove the old entry")
				}
			}

			before := c.Stats()
			value := owner()
			published := c.Snapshot()
			if published.Generation != before.Generation+1 || len(published.Entries) != 1 || published.Entries[0].Key != key || string(published.Entries[0].Value) != value {
				t.Fatalf("want one post-miss insertion of %x: %+v", value, published)
			}
			want := CacheModelStats{Misses: 2, Entries: 1, Bytes: entryBytes}
			if st := c.Stats(); st.ByModel["test"] != want || st.CurBytes != entryBytes || st.Hits != 0 || st.Misses != 2 {
				t.Fatalf("bad shared fill accounting: %+v", st)
			}

			// Remove or supersede the published value before the waiter can read it.
			other := make([]byte, 16)
			switch action {
			case "global flush", "model flush":
				if flush() != 1 || c.Stats().Entries != 0 {
					t.Fatal("flush did not remove the shared entry")
				}
			case "eviction":
				c.Set(textCacheKey("test", "new"), other)
				want.Evictions++
				if st := c.Stats(); st.ByModel["test"] != want || st.Evictions != 1 || st.CurBytes != entryBytes {
					t.Fatalf("bad eviction accounting: %+v", st)
				}
			case "resize":
				c.SetMaxBytes(entryBytes - 1)
				if st := c.Stats(); st.Entries != 0 || st.Evictions != 1 || st.CurBytes != 0 {
					t.Fatalf("resize did not evict the shared entry: %+v", st)
				}
				c.SetMaxBytes(entryBytes) // a waiter reinsertion would now fit
			case "replacement":
				c.Set(key, other)
			}
			checkLifecycleFollower(t, s, follower, value)
			if string(published.Entries[0].Value) != value {
				t.Fatal("published snapshot bytes changed")
			}
		})
	}
}

func TestTextShareLifecycleOversize(t *testing.T) {
	s, owner, follower := gatedLifecycleFill(t)
	c := s.cache
	c.SetMaxBytes(1)
	before := c.Stats()
	value := owner()
	if after := c.Stats(); !reflect.DeepEqual(after, before) {
		t.Fatalf("oversized fill changed cache: %+v -> %+v", before, after)
	}
	c.SetMaxBytes(1 << 20)
	checkLifecycleFollower(t, s, follower, value)
	if got := respBulk(t, doCmd(t, dial(t, s.Addr()), "EMB", "test", "shared")); got != value {
		t.Fatalf("independent request returned %x, want %x", got, value)
	}
	if st := c.Stats(); st.Misses != 3 || st.Hits != 0 || st.Generation != 1 || s.reg.List()[0].LoadedPool().Stats().Runs != 2 {
		t.Fatalf("independent request did not infer a fresh cache entry: %+v", st)
	}
}

func TestTextShareLifecycleSnapshot(t *testing.T) {
	s, owner, follower := gatedLifecycleFill(t)
	// Publish between shard captures. Regardless of which shard holds the key,
	// the in-progress snapshot must not mark this fill as saved.
	var value string
	s.cache.snapshotAfterFirstShard = func() { value = owner() }
	partial := s.cache.Snapshot()
	s.cache.snapshotAfterFirstShard = nil
	checkLifecycleFollower(t, s, follower, value)
	current := s.cache.Snapshot()
	if current.Generation != partial.Generation+1 || len(current.Entries) != 1 || string(current.Entries[0].Value) != value {
		t.Fatalf("concurrent fill not captured as a new generation: %+v -> %+v", partial, current)
	}
}

func TestTextShareLifecycleShutdown(t *testing.T) {
	s, owner, follower := gatedLifecycleFill(t)
	// An idle connection closes when admission stops, before shutdown drains
	// the two clients already blocked in this fill.
	idle := dial(t, s.Addr())
	if got := doCmd(t, idle, "PING"); got != "+PONG\r\n" {
		t.Fatalf("PING = %q", got)
	}
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(context.Background(), config.ShutdownFlags{Now: true}) }()
	_ = idle.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := idle.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("waiting for shutdown to stop idle clients: %v", err)
	}
	value := owner()
	select {
	case err := <-done:
		t.Fatalf("shutdown returned before follower drained: %v", err)
	default:
	}
	checkLifecycleFollower(t, s, follower, value)
	select {
	case err := <-done:
		if err != nil || s.activeReqs.Load() != 0 {
			t.Fatalf("shutdown: %v, active requests: %d", err, s.activeReqs.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not drain shared requests")
	}
}
