// Package bounded provides a per-bucket, bounded map with deterministic
// eviction. The server's script-source cache and the script compiler's
// prototype cache need the same policy (independent buckets per model, a cap
// per bucket, evict the lexicographically smallest key), so it lives here once.
package bounded

import (
	"fmt"
	"sync"
)

// pendingCall is one in-flight create for a bucket/key. Waiters share the
// result, so a cache miss compiles once without holding the map lock.
type pendingCall[V any] struct {
	done chan struct{}
	v    V
	err  error
}

// testHookWaiter, when set, runs after a caller finds an in-flight create and
// before it blocks on it. Tests use it to handshake a waiter's arrival instead
// of sleeping.
var testHookWaiter func(bucket, key string)

// Map is a concurrency-safe cache of string-keyed values grouped into
// independent buckets (a bucket per model, in both call sites). Each bucket
// holds at most maxPerBucket entries; inserting into a full bucket evicts the
// lexicographically smallest key, which is arbitrary but deterministic (Go
// map iteration order is not).
type Map[V any] struct {
	mu           sync.Mutex
	by           map[string]map[string]V
	pending      map[string]map[string]*pendingCall[V]
	maxPerBucket int
}

// New returns a Map whose buckets hold at most maxPerBucket entries (floored
// at 1).
func New[V any](maxPerBucket int) *Map[V] {
	if maxPerBucket < 1 {
		maxPerBucket = 1
	}
	return &Map[V]{by: make(map[string]map[string]V), maxPerBucket: maxPerBucket}
}

// Get returns the value stored at bucket/key.
func (m *Map[V]) Get(bucket, key string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var zero V
	per := m.by[bucket]
	if per == nil {
		return zero, false
	}
	v, ok := per[key]
	return v, ok
}

// GetOrCreate returns the value at bucket/key, calling create to produce it on
// a miss. A single create runs per key: concurrent callers for the same key
// wait for the first, while different keys compile concurrently. create errors
// store nothing.
func (m *Map[V]) GetOrCreate(bucket, key string, create func() (V, error)) (V, bool, error) {
	m.mu.Lock()
	if per := m.by[bucket]; per != nil {
		if v, ok := per[key]; ok {
			m.mu.Unlock()
			return v, true, nil
		}
	}
	if p := m.pending[bucket][key]; p != nil {
		m.mu.Unlock()
		if testHookWaiter != nil {
			testHookWaiter(bucket, key)
		}
		<-p.done
		var zero V
		if p.err != nil {
			return zero, false, p.err
		}
		return p.v, true, nil
	}
	// Bound the in-flight map: past the cap, compile without registering. The
	// result is still stored; the rare duplicate compile is the price of the
	// bound.
	if len(m.pending[bucket]) >= m.maxPerBucket {
		m.mu.Unlock()
		v, err := create()
		if err != nil {
			var zero V
			return zero, false, err
		}
		m.mu.Lock()
		m.storeLocked(bucket, key, v)
		m.mu.Unlock()
		return v, false, nil
	}
	if m.pending == nil {
		m.pending = make(map[string]map[string]*pendingCall[V])
	}
	if m.pending[bucket] == nil {
		m.pending[bucket] = make(map[string]*pendingCall[V])
	}
	p := &pendingCall[V]{done: make(chan struct{})}
	m.pending[bucket][key] = p
	m.mu.Unlock()

	v, err := safeCreate(create)

	m.mu.Lock()
	p.v, p.err = v, err
	delete(m.pending[bucket], key)
	if len(m.pending[bucket]) == 0 {
		delete(m.pending, bucket)
	}
	if err == nil {
		m.storeLocked(bucket, key, v)
	}
	m.mu.Unlock()
	close(p.done)

	if err != nil {
		var zero V
		return zero, false, err
	}
	return v, false, nil
}

// safeCreate runs create, converting a panic into an error: an escaping panic
// would skip the publication that completes the pending entry and wedge every
// later caller waiting on the same key.
func safeCreate[V any](create func() (V, error)) (v V, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("bounded: create panicked: %v", r)
		}
	}()
	return create()
}

// storeLocked inserts v, evicting the lexicographically smallest key when the
// bucket is full. Caller holds m.mu.
func (m *Map[V]) storeLocked(bucket, key string, v V) {
	per := m.by[bucket]
	if per == nil {
		per = make(map[string]V)
		m.by[bucket] = per
	}
	if len(per) >= m.maxPerBucket {
		oldest := ""
		for k := range per {
			if oldest == "" || k < oldest {
				oldest = k
			}
		}
		if oldest != "" {
			delete(per, oldest)
		}
	}
	per[key] = v
}

// Put stores v at bucket/key, overwriting any existing value. It does not
// evict, since it replaces a key rather than adding one.
func (m *Map[V]) Put(bucket, key string, v V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	per := m.by[bucket]
	if per == nil {
		per = make(map[string]V)
		m.by[bucket] = per
	}
	per[key] = v
}

// Clear drops one bucket, or every bucket when bucket is "".
func (m *Map[V]) Clear(bucket string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bucket == "" {
		m.by = make(map[string]map[string]V)
		m.pending = nil
		return
	}
	delete(m.by, bucket)
	delete(m.pending, bucket)
}

// Len returns the number of entries in one bucket.
func (m *Map[V]) Len(bucket string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.by[bucket])
}
