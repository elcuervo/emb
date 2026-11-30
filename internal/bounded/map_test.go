package bounded

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCapAndDeterministicEviction(t *testing.T) {
	m := New[string](2)
	for _, k := range []string{"c", "a", "b"} {
		key := k
		m.GetOrCreate("b", key, func() (string, error) { return key, nil })
	}
	if _, ok := m.Get("b", "a"); ok {
		t.Fatal("a (lexicographically smallest) should have been evicted")
	}
	for _, k := range []string{"b", "c"} {
		if _, ok := m.Get("b", k); !ok {
			t.Fatalf("%q missing after eviction", k)
		}
	}
	if n := m.Len("b"); n != 2 {
		t.Fatalf("Len = %d, want 2", n)
	}
}

func TestExistingKeyDoesNotEvict(t *testing.T) {
	m := New[string](2)
	m.GetOrCreate("b", "a", func() (string, error) { return "a", nil })
	m.GetOrCreate("b", "c", func() (string, error) { return "c", nil })
	// Refreshing an existing key must not trigger the eviction path.
	if _, existed, _ := m.GetOrCreate("b", "a", func() (string, error) { return "a2", nil }); !existed {
		t.Fatal("second insert of a should report existed")
	}
	if v, _ := m.Get("b", "a"); v != "a" {
		t.Fatalf("cached value = %q, want the original a (create must not run)", v)
	}
	if _, ok := m.Get("b", "c"); !ok {
		t.Fatal("c should not have been evicted")
	}
}

func TestBucketsIndependent(t *testing.T) {
	m := New[int](1)
	m.GetOrCreate("x", "k", func() (int, error) { return 1, nil })
	m.GetOrCreate("y", "k", func() (int, error) { return 2, nil })
	if v, _ := m.Get("x", "k"); v != 1 {
		t.Fatalf("x/k = %d, want 1", v)
	}
	if v, _ := m.Get("y", "k"); v != 2 {
		t.Fatalf("y/k = %d, want 2", v)
	}
}

func TestCreateOnceUnderConcurrency(t *testing.T) {
	m := New[string](4)
	var calls atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.GetOrCreate("b", "k", func() (string, error) {
				calls.Add(1)
				return "v", nil
			})
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("create ran %d times, want 1", got)
	}
}

func TestCreateErrorStoresNothing(t *testing.T) {
	m := New[string](4)
	boom := errors.New("boom")
	if _, _, err := m.GetOrCreate("b", "k", func() (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if _, ok := m.Get("b", "k"); ok {
		t.Fatal("failed create must not store a value")
	}
}

func TestClear(t *testing.T) {
	m := New[int](4)
	m.GetOrCreate("x", "k", func() (int, error) { return 1, nil })
	m.GetOrCreate("y", "k", func() (int, error) { return 2, nil })
	m.Clear("x")
	if _, ok := m.Get("x", "k"); ok {
		t.Fatal("x should be cleared")
	}
	if _, ok := m.Get("y", "k"); !ok {
		t.Fatal("y should survive clearing x")
	}
	m.Clear("")
	if m.Len("y") != 0 {
		t.Fatal("Clear(\"\") should drop every bucket")
	}
}

func TestPutCreatesAndOverwrites(t *testing.T) {
	m := New[string](2)
	// A Put into an absent bucket creates it, and a second Put overwrites the
	// value without evicting.
	m.Put("b", "a", "first")
	if v, ok := m.Get("b", "a"); !ok || v != "first" {
		t.Fatalf("Get after Put = %q, %v; want first, true", v, ok)
	}
	m.Put("b", "a", "second")
	if v, _ := m.Get("b", "a"); v != "second" {
		t.Fatalf("Put did not overwrite: got %q, want second", v)
	}
	if n := m.Len("b"); n != 1 {
		t.Fatalf("Len = %d, want 1", n)
	}
}

// TestDistinctKeysCompileConcurrently pins the reason the map lock is not held
// across create: different keys must not serialize.
func TestDistinctKeysCompileConcurrently(t *testing.T) {
	m := New[string](4)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for _, key := range []string{"a", "b"} {
		key := key
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.GetOrCreate("bucket", key, func() (string, error) {
				started <- struct{}{}
				<-release
				return key, nil
			})
		}()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("distinct keys serialized on the map lock")
		}
	}
	close(release)
	wg.Wait()
	m.mu.Lock()
	pending := len(m.pending)
	m.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d in-flight entries left after completion", pending)
	}
}

func TestPendingOverflowCompilesInline(t *testing.T) {
	m := New[string](1)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.GetOrCreate("b", "a", func() (string, error) {
			close(started)
			<-release
			return "a", nil
		})
	}()
	<-started
	// The bucket's in-flight cap is one, so the second key must not wait on it.
	if v, _, err := m.GetOrCreate("b", "b", func() (string, error) { return "b", nil }); err != nil || v != "b" {
		t.Fatalf("inline create = %q, %v", v, err)
	}
	close(release)
	<-done
	m.mu.Lock()
	pending := len(m.pending)
	m.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d in-flight entries left", pending)
	}
}

func TestPendingErrorIsSharedWithWaiters(t *testing.T) {
	m := New[int](4)
	boom := errors.New("boom")
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = m.GetOrCreate("b", "k", func() (int, error) {
			close(started)
			<-release
			return 0, boom
		})
	}()
	<-started
	errs := make(chan error, 1)
	go func() {
		_, _, err := m.GetOrCreate("b", "k", func() (int, error) {
			t.Error("waiter ran create")
			return 0, nil
		})
		errs <- err
	}()
	time.Sleep(10 * time.Millisecond)
	close(release)
	<-done
	if err := <-errs; !errors.Is(err, boom) {
		t.Fatalf("waiter err = %v, want the creator's error", err)
	}
}

func TestPendingSuccessIsSharedWithWaiters(t *testing.T) {
	m := New[string](4)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = m.GetOrCreate("b", "k", func() (string, error) {
			close(started)
			<-release
			return "v", nil
		})
	}()
	<-started
	values := make(chan string, 1)
	go func() {
		v, existed, err := m.GetOrCreate("b", "k", func() (string, error) {
			t.Error("waiter ran create")
			return "", nil
		})
		if err != nil {
			t.Error(err)
		}
		if !existed {
			t.Error("waiter did not report the created value")
		}
		values <- v
	}()
	time.Sleep(10 * time.Millisecond)
	close(release)
	<-done
	if v := <-values; v != "v" {
		t.Fatalf("waiter value = %q", v)
	}
}

func TestPendingOverflowCreateError(t *testing.T) {
	m := New[int](1)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = m.GetOrCreate("b", "a", func() (int, error) {
			close(started)
			<-release
			return 1, nil
		})
	}()
	<-started
	boom := errors.New("boom")
	if _, _, err := m.GetOrCreate("b", "b", func() (int, error) { return 0, boom }); !errors.Is(err, boom) {
		t.Fatalf("inline create err = %v", err)
	}
	close(release)
	<-done
}
