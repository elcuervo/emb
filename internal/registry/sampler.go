package registry

import (
	"log"
	"time"

	"github.com/elcuervo/emb/internal/permit"
)

// Autotune sampling constants. They are deliberately not configurable: the
// values land inside the measured best band and keeping them fixed avoids a
// tuning matrix.
const (
	autotuneWindow    = time.Second
	autotuneCPUHigh   = 0.90
	autotuneWaitRatio = 0.25
	// Expand to the cap after one throughput window; contract only after
	// sustained (10 s) latency so a short serial lull never starves a burst.
	autotuneGrowAfter   = 1
	autotuneShrinkAfter = 10
)

// autotuneTick is the sampler window; a variable so tests can shorten it.
var autotuneTick = autotuneWindow

// sampleCPUTimes reads the process's cumulative CPU time. It is a package var
// so tests can drive the sampler's classification deterministically.
var sampleCPUTimes = ProcessCPUTimes

// The process gate lends one default reserve token, not another session.
// Count grants that needed it so removing the wait doesn't undo the loan.
type budgetSample struct {
	permit.Pressure
	at         time.Time
	cpuUs      uint64
	throttleUs uint64
}

func (r *Registry) budgetSample() budgetSample {
	user, sys := ProcessCPUTimes()
	return budgetSample{
		Pressure:   r.cpuGate.Pressure(),
		at:         time.Now(),
		cpuUs:      user + sys,
		throttleUs: readCgroupThrottle().ThrottleUs,
	}
}

type reserveLoan struct {
	active   bool
	quiet    int
	cooldown int
}

func (l *reserveLoan) observe(prev, cur budgetSample, capacity int) bool {
	elapsed := cur.at.Sub(prev.at).Microseconds()
	// Fall back on missing/reset accounting, sustained throttling, or CPU
	// saturation. Two quiet windows avoid cycling on a brief gap in traffic.
	switch {
	case elapsed <= 0 || prev.cpuUs == 0 || cur.cpuUs < prev.cpuUs ||
		cur.throttleUs < prev.throttleUs ||
		cur.throttleUs-prev.throttleUs >= uint64(elapsed)/10 ||
		float64(cur.cpuUs-prev.cpuUs) >= autotuneCPUHigh*float64(capacity)*float64(elapsed):
		l.active, l.quiet, l.cooldown = false, 0, 2
	case l.cooldown > 0:
		l.cooldown--
	case cur.WaitUs-prev.WaitUs >= elapsed/100 || cur.Waiters > 0 || cur.LoanUses > prev.LoanUses:
		l.active, l.quiet = true, 0
	case l.active:
		l.quiet++
		if l.quiet >= 2 {
			l.active = false
		}
	}
	return l.active
}

// StartCPUSampler returns a stop function for the serving lifetime, or nil
// for a fixed plan. Startup probes and calibration never drive the sampler.
func (r *Registry) StartCPUSampler() func() {
	if !r.cpuPlan.elastic {
		return nil
	}
	stop, done := make(chan struct{}), make(chan struct{})
	prev := r.budgetSample()
	go func() {
		defer close(done)
		t := time.NewTicker(autotuneWindow)
		defer t.Stop()
		var loan reserveLoan
		for {
			select {
			case <-stop:
				r.cpuGate.LendReserve(false)
				return
			case <-t.C:
				cur := r.budgetSample()
				active := loan.active
				if loan.observe(prev, cur, r.cpuPlan.Capacity) != active {
					r.cpuGate.LendReserve(loan.active)
				}
				prev = cur
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// startSampler starts the traffic sampler for a scripted model. It is a no-op
// once started.
func (r *ScriptResources) startSampler(cores int) {
	r.samplerOnce.Do(func() {
		r.samplerWG.Add(1)
		go r.runSampler(cores)
	})
}

// stopSampler stops the sampler (if any) and waits for it to exit, so callers
// can close the sessions without racing an in-flight classification.
func (r *ScriptResources) stopSampler() {
	if r.stop == nil {
		return
	}
	r.stopOnce.Do(func() { close(r.stop) })
	r.samplerWG.Wait()
}

// runSampler periodically classifies the script path's traffic and adapts the
// per-session concurrency allowance within the configured cap.
func (r *ScriptResources) runSampler(cores int) {
	defer r.samplerWG.Done()

	ctrl := permit.NewController(r.cap, int(r.allowance.Load()), autotuneGrowAfter, autotuneShrinkAfter)
	prev := r.sample()
	t := time.NewTicker(autotuneTick)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-t.C:
			cur := r.sample()
			class := permit.Classify(prev, cur, autotuneWindow, cores, autotuneCPUHigh, autotuneWaitRatio)
			prev = cur
			r.class.Store(class)

			allowance, changed, recommend := ctrl.Observe(class)
			if changed {
				r.allowance.Store(int64(allowance))
				r.pool.SetCapacity(allowance * len(r.sessions))
			}
			if recommend {
				log.Printf("  %s: script inference is CPU-saturated; consider raising script_workers or intra_op_threads", r.name)
			}
		}
	}
}

// sample reads the script path's counters and the process CPU times.
func (r *ScriptResources) sample() permit.Sample {
	wait, run, runs, _ := r.DispatchCounters()
	user, sys := sampleCPUTimes()
	return permit.Sample{
		Runs:           runs,
		DispatchWaitUs: wait,
		RunUs:          run,
		InFlight:       int64(r.pool.InFlight()),
		Sessions:       int64(len(r.sessions)),
		CPUUserUsec:    user,
		CPUSysUsec:     sys,
	}
}
