package pipeline

import (
	"runtime"
	"sync/atomic"
	"testing"
)

// TestParallelRowsVisitsEveryRow covers the goroutine fan-out path: a batch
// large enough to cross the serial threshold must still touch each row once.
func TestParallelRowsVisitsEveryRow(t *testing.T) {
	n := runtime.GOMAXPROCS(0) * 4
	seen := make([]atomic.Int32, n)
	parallelRows(n, func(b int) { seen[b].Add(1) })
	for i := range n {
		if got := seen[i].Load(); got != 1 {
			t.Fatalf("row %d visited %d times, want 1", i, got)
		}
	}
}

func TestParallelRowsSerialPath(t *testing.T) {
	seen := 0
	parallelRows(2, func(int) { seen++ })
	if seen != 2 {
		t.Fatalf("rows visited = %d, want 2", seen)
	}
}
