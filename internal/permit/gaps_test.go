package permit

import (
	"context"
	"testing"
	"time"
)

func TestClassifyTreatsNonPositiveCoresAsOne(t *testing.T) {
	base := Sample{Runs: 100, RunUs: 10000}
	cur := Sample{Runs: 101, RunUs: 10100,
		CPUUserUsec: base.CPUUserUsec + uint64(time.Second.Microseconds())}
	if got := Classify(base, cur, time.Second, 0, 0.9, 0.25); got != ClassSaturated {
		t.Fatalf("class = %s, want saturation at one core", got)
	}
}

func TestNewControllerClampsItsBounds(t *testing.T) {
	c := NewController(0, 5, 1, 1)
	if a, _, _ := c.Observe(ClassIdle); a != 1 {
		t.Fatalf("allowance = %d, want the clamped cap of 1", a)
	}

	c = NewController(4, 0, 0, 0) // initial floors at 1; growAfter/shrinkAfter default to 2/3
	if a, ch, _ := c.Observe(ClassThroughput); a != 1 || ch {
		t.Fatalf("first throughput window = (%d, %v), want a held 1", a, ch)
	}
	if a, ch, _ := c.Observe(ClassThroughput); a != 4 || !ch {
		t.Fatalf("second throughput window = (%d, %v), want a jump to the cap", a, ch)
	}
	c.Observe(ClassLatency)
	c.Observe(ClassLatency)
	if a, ch, _ := c.Observe(ClassLatency); a != 2 || !ch {
		t.Fatalf("third latency window = (%d, %v), want a halved 2", a, ch)
	}
}

func TestNewBudgetFloorsCapacityAtOne(t *testing.T) {
	b := NewBudget(0)
	release := acquire(t, b, 1)
	defer release()
	if active, _ := b.Stats(); active != 1 {
		t.Fatalf("active = %d, want the single permit", active)
	}
}

func TestAcquireFloorsWidthAtOne(t *testing.T) {
	b := NewBudget(2)
	release, waited, err := b.AcquireContextWait(context.Background(), 0)
	if err != nil {
		t.Fatalf("AcquireContextWait: %v", err)
	}
	defer release()
	if waited != 0 {
		t.Fatalf("waited = %v, want an immediate grant", waited)
	}
	if active, _ := b.Stats(); active != 1 {
		t.Fatalf("active = %d, want a width of 1", active)
	}
}

// TestBudgetCancelAfterAdmissionStillGrants covers the select where the
// cancellation and the admission race: the waiter commits to the cancelled
// case, then finds itself admitted under the lock and must still own a real
// permit. Holding the budget lock across the release makes that ordering
// deterministic rather than a scheduling accident.
func TestBudgetCancelAfterAdmissionStillGrants(t *testing.T) {
	b := NewBudget(1)
	acquire(t, b, 1) // the permit the manual dispatch will free
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan acquireResult, 1)
	go func() {
		release, _, err := b.AcquireContextWait(ctx, 1)
		done <- acquireResult{release, err}
	}()
	waitBudgetQueue(t, b, 1)

	// The waiter is parked in the select. Cancel takes it to the lock, which
	// this goroutine holds, and the manual dispatch is the release it races.
	b.mu.Lock()
	cancel()
	b.used = 0
	b.dispatchLocked()
	b.mu.Unlock()

	res := <-done
	if res.err != nil {
		t.Fatalf("an admitted waiter reported %v", res.err)
	}
	if res.release == nil {
		t.Fatal("an admitted waiter was not granted a permit")
	}
	if active, _ := b.Stats(); active != 1 {
		t.Fatalf("active = %d, want the granted permit", active)
	}
	res.release()
	if active, _ := b.Stats(); active != 0 {
		t.Fatalf("active = %d after release", active)
	}
	if waiters := b.Pressure().Waiters; waiters != 0 {
		t.Fatalf("%d waiters left queued", waiters)
	}
}

func TestPoolRefusesAnEmptyItemSet(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New accepted zero items")
		}
	}()
	New[int](nil, 1, 1)
}

func TestPoolClampsBothCapacitiesAtOne(t *testing.T) {
	p := New([]int{1}, 0, 0)
	if p.Capacity() != 1 || p.Available() != 1 {
		t.Fatalf("capacity=%d available=%d, want 1/1", p.Capacity(), p.Available())
	}
}

func TestPoolSetCapacityGrows(t *testing.T) {
	p := New([]int{1}, 1, 4)
	p.SetCapacity(3)
	if p.Capacity() != 3 || p.Available() != 3 {
		t.Fatalf("after grow: capacity=%d available=%d, want 3/3", p.Capacity(), p.Available())
	}
}

// TestReleaseNeverDrivesUsageNegative covers the defensive clamp on a release
// that was not matched by an acquire: accounting returns to zero, not below it.
func TestReleaseNeverDrivesUsageNegative(t *testing.T) {
	b := NewBudget(2)
	b.releaseFunc(1, nil)()
	if active, _ := b.Stats(); active != 0 {
		t.Fatalf("active = %d, want 0", active)
	}
}
