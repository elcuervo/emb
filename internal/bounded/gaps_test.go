package bounded

import "testing"

// TestNewFloorsBucketAtOne covers the clamp that keeps a configured cap of zero
// (or less) usable: a bucket still holds one entry rather than none.
func TestNewFloorsBucketAtOne(t *testing.T) {
	m := New[int](0)
	m.GetOrCreate("b", "b", func() (int, error) { return 2, nil })
	m.GetOrCreate("b", "a", func() (int, error) { return 1, nil })
	if n := m.Len("b"); n != 1 {
		t.Fatalf("Len = %d, want 1 (cap floored at 1)", n)
	}
	if _, ok := m.Get("b", "b"); ok {
		t.Fatal("b should have been evicted as the smallest key")
	}
	if v, ok := m.Get("b", "a"); !ok || v != 1 {
		t.Fatalf("Get(b/a) = %d, %v; want 1, true", v, ok)
	}
}
