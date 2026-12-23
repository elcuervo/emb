package server

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestMultiDispatchAdjacentTexts(t *testing.T) {
	prefix := strings.Repeat("x", 256) + "\x00"
	a, b := prefix+"\xff", prefix+"\xfe"
	slots := []struct{ model, text, hit string }{
		{"left", "", "empty"},
		{"right", "", "other empty"},
		{"left", a, "first"},
		{"left", a, "first"},
		{"team:right", a, "second"},
		{"team:right", b, "different last byte"},
		{"left", "cold", "warm left"},
		{"test", "cold", ""},
		{"missing", "cold", ""},
		{"team:right", "cold", "warm right"},
		{"left", a, "first"},
	}
	for _, fanOut := range []int{1, 2, len(slots)} {
		t.Run(fmt.Sprintf("fanOut=%d", fanOut), func(t *testing.T) {
			s, entry := fillServer(t, idBasedSession{})
			s.fanOut = fanOut
			pairs := make([][]byte, 0, len(slots)*2)
			for _, slot := range slots {
				pairs = append(pairs, []byte(slot.model), []byte(slot.text))
				if slot.hit != "" {
					s.cache.Set(textCacheKey(slot.model, slot.text), []byte(slot.hit))
				}
			}
			results := make([][]byte, len(slots))
			s.dispatchMultiPairs(t.Context(), pairs, results)
			// Simulate reusing the command buffer after synchronous dispatch.
			for _, arg := range pairs {
				clear(arg)
			}
			st := s.cache.Stats()
			if st.Hits != int64(len(slots)-2) || st.Misses != 3 || entry.Pool.Stats().Runs != 1 {
				t.Fatalf("cache %+v, pool %+v", st, entry.Pool.Stats())
			}
			events := make(map[string]int)
			for _, e := range s.monitor.Since(0, len(slots)) {
				events[e.Model]++
			}
			for i, slot := range slots {
				events[slot.model]--
				if events[slot.model] < 0 {
					t.Fatalf("missing monitor event for %q at slot %d", slot.model, i)
				}
				switch slot.model {
				case "test":
					cached, ok := s.cache.Get(textCacheKey(slot.model, slot.text))
					if !ok || len(results[i]) != entry.Dim*4 || !bytes.Equal(cached, results[i]) {
						t.Fatalf("miss slot %d = %x, cached %x", i, results[i], cached)
					}
				case "missing":
					if results[i] != nil {
						t.Fatalf("unknown model slot %d = %x", i, results[i])
					}
				default:
					if string(results[i]) != slot.hit {
						t.Fatalf("hit slot %d = %q, want %q", i, results[i], slot.hit)
					}
				}
			}
		})
	}
}
