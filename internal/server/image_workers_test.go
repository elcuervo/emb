package server

import (
	"runtime"
	"testing"
)

// TestImageWorkersMeasured pins the measured sizing cases on a 10-CPU host.
func TestImageWorkersMeasured(t *testing.T) {
	old := runtime.GOMAXPROCS(10)
	defer runtime.GOMAXPROCS(old)

	budget := int64(imageDecodeBudgetPerCPU) * 10
	cases := []struct {
		name   string
		pixels int64
		images int
		want   int
	}{
		{"2 MP keeps full concurrency", 2_000_000, 64, 10},
		{"33.5 MP drops to 3", 33_500_000, 64, 3},
		{"one oversized image runs alone", 33_500_000, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageWorkers(tc.pixels, budget, tc.images); got != tc.want {
				t.Fatalf("imageWorkers(%d, %d, %d) = %d, want %d", tc.pixels, budget, tc.images, got, tc.want)
			}
		})
	}
	// A failed memory probe must not degrade every chunk to serial decodes.
	if got := imageWorkers(2_000_000, 0, 64); got != 10 {
		t.Fatalf("unknown budget = %d workers, want the CPU-derived 10", got)
	}
}

// TestImageWorkersThroughputParity checks that VGA and 2 MP chunks keep the
// pre-change worker count (GOMAXPROCS, capped by the chunk) on the test host,
// while a 33.5 MP chunk gets a lower one.
func TestImageWorkersThroughputParity(t *testing.T) {
	cpus := runtime.GOMAXPROCS(0)
	budget := int64(imageDecodeBudgetPerCPU) * int64(cpus)

	for _, pixels := range []int64{640 * 480, 2_000_000} {
		if got := imageWorkers(pixels, budget, 64); got != cpus {
			t.Fatalf("imageWorkers(%d px) = %d, want the pre-change %d workers", pixels, got, cpus)
		}
	}
	if got, plain := imageWorkers(33_500_000, budget, 64), cpus; got >= plain && cpus > 1 {
		t.Fatalf("33.5 MP got %d workers, want fewer than %d", got, plain)
	}
}
