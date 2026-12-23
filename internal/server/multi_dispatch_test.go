package server

import (
	"fmt"
	"sync"
	"testing"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/registry"
)

// Encode the actual BLOB response without measuring a socket round trip.
type multiDispatchConn struct {
	redcon.Conn
	buf []byte
}

func (c *multiDispatchConn) WriteArray(n int)   { c.buf = redcon.AppendArray(c.buf, n) }
func (c *multiDispatchConn) WriteBulk(b []byte) { c.buf = redcon.AppendBulk(c.buf, b) }
func (c *multiDispatchConn) WriteNull()         { c.buf = redcon.AppendNull(c.buf) }

func TestMultiDispatchMixed(t *testing.T) {
	for _, fanOut := range []int{1, 2, 4} {
		t.Run(fmt.Sprintf("fanOut=%d", fanOut), func(t *testing.T) {
			s, entry := fillServer(t, idBasedSession{}, WithMaxPairs(4))
			s.fanOut = fanOut
			s.cache.Set(textCacheKey("test", "first"), []byte("left"))
			s.cache.Set(textCacheKey("test", "last"), []byte("right"))
			cmd := redcon.Command{Args: [][]byte{
				[]byte("EMB.MULTI"), []byte("test"), []byte("first"), []byte("test"), []byte("new"),
				[]byte("unknown"), []byte("bad"), []byte("test"), []byte("last"), []byte("test"), []byte("first"),
			}}
			var c multiDispatchConn
			s.handleEMBMULTI(&c, cmd)
			got := respArrayElements(t, string(c.buf))
			if len(got) != 5 || got[0] != "left" || len(got[1]) != entry.Dim*4 || got[2] != "<null>" || got[3] != "right" || got[4] != "<null>" {
				t.Fatalf("slots %q", got)
			}
			// Two hits, two probes for a ready miss, one for an unknown model,
			// and no probe or monitor record for the truncated hit.
			if st := s.cache.Stats(); st.Hits != 2 || st.Misses != 3 || entry.Pool.Stats().Runs != 1 {
				t.Fatalf("cache %+v, pool %+v", st, entry.Pool.Stats())
			}
			var hits, runs, failed int
			for _, e := range s.monitor.Since(0, 10) {
				switch {
				case e.Model == "unknown" && e.Err && !e.Attributed:
					failed++
				case e.Model == "test" && !e.Err && e.Attributed && e.CachedTexts == 1:
					hits++
				case e.Model == "test" && !e.Err && e.Attributed && e.CachedTexts == 0:
					runs++
				default:
					t.Fatalf("unexpected monitor event %+v", e)
				}
			}
			if hits != 2 || runs != 1 || failed != 1 {
				t.Fatalf("monitor hits=%d runs=%d failed=%d", hits, runs, failed)
			}
		})
	}
}

func TestMultiDispatchConcurrentMisses(t *testing.T) {
	gate, entered := make(chan struct{}), make(chan struct{}, 2)
	s, _ := fillServer(t, &blockingSession{entered: entered, gate: gate})
	s.fanOut = 2
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	done := make(chan string, 1)
	go func() {
		var c multiDispatchConn
		s.handleEMBMULTI(&c, redcon.Command{Args: [][]byte{
			[]byte("EMB.MULTI"), []byte("test"), []byte("one"), []byte("test"), []byte("two"),
		}})
		done <- string(c.buf)
	}()
	// Neither inference can finish until both have entered.
	fillReceive(t, entered)
	fillReceive(t, entered)
	release()
	got := respArrayElements(t, fillReceive(t, done))
	if len(got) != 2 || len(got[0]) != 16 || len(got[1]) != 16 {
		t.Fatalf("slots %q", got)
	}
}

func BenchmarkMultiDispatchCached(b *testing.B) {
	for _, tc := range []struct {
		name  string
		texts []string
	}{
		{"pairs=1", []string{"benchmark"}},
		{"pairs=2", []string{"benchmark", "benchmark"}},
		{"pairs=4", []string{"benchmark", "benchmark", "benchmark", "benchmark"}},
		{"long-identical", []string{fmt.Sprintf("%0512d", 1), fmt.Sprintf("%0512d", 1)}},
		{"long-different", []string{fmt.Sprintf("%0512d", 1), fmt.Sprintf("%0512d", 2)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			n := len(tc.texts)
			reg := registry.New()
			s := New("127.0.0.1:0", reg, "", "1MB", nil)
			cmd := redcon.Command{Args: [][]byte{[]byte("EMB.MULTI")}}
			for i, text := range tc.texts {
				model := fmt.Sprintf("model-%d", i)
				reg.Add(model, &registry.ModelEntry{Name: model, Dim: 384})
				s.cache.Set(textCacheKey(model, text), make([]byte, 384*4))
				cmd.Args = append(cmd.Args, []byte(model), []byte(text))
			}
			var c multiDispatchConn
			b.ReportAllocs()
			for b.Loop() {
				c.buf = c.buf[:0]
				s.handleEMBMULTI(&c, cmd)
			}
			if st := s.cache.Stats(); st.Misses != 0 || int(st.Hits) != n*b.N || len(c.buf) < n*384*4 {
				b.Fatalf("cache %+v, response bytes %d", st, len(c.buf))
			}
		})
	}
}
