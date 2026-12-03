package main

import (
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/embtop"
)

func approx(got, want float64) bool {
	diff := got - want
	return diff > -0.001 && diff < 0.001
}

func addTestNode(m *monitor, id string, at func() time.Time) *node {
	n := &node{id: id, key: id, name: id, address: "127.0.0.1:1", resolved: true, sampler: embtop.NewSampler(historyPoints)}
	n.sampler.SetClock(at)
	m.nodes = append(m.nodes, n)
	m.byKey[n.key] = n
	return n
}

func TestNodeDiagnosticsPresentAndAbsent(t *testing.T) {
	m := newMonitor(nil, "", false, "")
	at := time.Unix(10000, 0)
	m.now = func() time.Time { return at }
	n := addTestNode(m, "n", m.now)

	model := func() *embtop.ModelStats {
		return &embtop.ModelStats{CacheMaxBytes: 1000, CacheCurBytes: 400, CacheEntries: 2,
			EmbedPhasesKnown: true, EmbedRuns: 4, EmbedDispatchWaitUs: 40, EmbedAdmissionWaitUs: 80,
			EmbedRunUs: 400, EmbedSessionsBusy: 2, EmbedSessionsTotal: 4}
	}
	first := &embtop.PollResult{
		UptimeSecs: 10, CPUBudgetEnabled: true, CPUBudget: 10, CPUActiveTokens: 8, CPUPeakTokens: 9,
		CPUAllowance: 2.5, CPUAllowanceSrc: "cgroup", CPUPlanKnown: true, CPUAdmissionKnown: true,
		CPUAdmissionWaitUs: 1234, CPUAdmissionWaiters: 3, CPUAdmissionTimeouts: 0,
		CPUThrottlePeriods: 5, CPUThrottledPeriods: 1, CPUThrottleUsec: 500, CPUStealUsec: 200,
		CacheRestoreLimitBytes: 1000, CacheRestoreHeadroomBytes: 100, CacheRestoreSkippedMemory: 2,
		TruncatedTexts: 1,
		Models:         []embtop.ModelListEntry{{Name: "m", Dim: 8, Status: "ready"}},
		PerModel:       map[string]*embtop.ModelStats{"m": model()},
		Events:         []embtop.Event{{AtUs: at.UnixMicro(), Model: "m", Texts: 1, CachedTexts: 1, Attributed: true, LatencyUs: 100}},
	}
	m.applyPoll(pollResult{n: n, result: first})

	at = at.Add(time.Second)
	second := &embtop.PollResult{
		UptimeSecs: 11, TotalRequests: 10, CPUBudgetEnabled: true, CPUBudget: 10, CPUActiveTokens: 8,
		CPUPeakTokens: 9, CPUAllowance: 2.5, CPUAllowanceSrc: "cgroup", CPUPlanKnown: true, CPUAdmissionKnown: true,
		CPUAdmissionWaitUs: 2234, CPUAdmissionWaiters: 3, CPUAdmissionTimeouts: 1,
		CPUThrottlePeriods: 5, CPUThrottledPeriods: 1, CPUThrottleUsec: 500, CPUStealUsec: 200,
		CacheHits: 1, CacheRestoreLimitBytes: 1000, CacheRestoreHeadroomBytes: 100, CacheRestoreSkippedMemory: 2,
		TruncatedTexts: 3,
		Models:         []embtop.ModelListEntry{{Name: "m", Dim: 8, Status: "ready"}},
		PerModel:       map[string]*embtop.ModelStats{"m": model()},
		Events:         []embtop.Event{{AtUs: at.UnixMicro(), Model: "m", Texts: 2, Attributed: true, LatencyUs: 1000, PreprocessUs: 9}},
	}
	m.applyPoll(pollResult{n: n, result: second})

	v := m.buildSnapshot().Nodes[0]
	d := v.Diagnostics
	if d == nil {
		t.Fatal("reported node diagnostics were dropped")
	}
	if d.CPUAdmissionWaiters == nil || *d.CPUAdmissionWaiters != 3 ||
		d.CPUAdmissionTimeouts == nil || *d.CPUAdmissionTimeouts != 1 {
		t.Fatalf("gate pressure = %+v", d)
	}
	if d.CPUThrottleUs == nil || *d.CPUThrottleUs != 500 || d.CPUStealUs == nil || *d.CPUStealUs != 200 {
		t.Fatalf("host pressure = %+v", d)
	}
	if d.TruncatedWindow == nil || *d.TruncatedWindow != 2 {
		t.Fatalf("truncation window = %v, want 2", d.TruncatedWindow)
	}
	if d.CachedPct == nil || *d.CachedPct != 50 {
		t.Fatalf("cached share = %v, want 50", d.CachedPct)
	}
	if d.UncachedN == nil || *d.UncachedN != 1 || d.UncachedP50Us == nil || *d.UncachedP50Us != 1000 {
		t.Fatalf("uncached tail = %+v", d)
	}
	if v.HeadroomPct == nil || !approx(*v.HeadroomPct, 20) {
		t.Fatalf("headroom = %v, want 20", v.HeadroomPct)
	}
	if len(v.Signals) == 0 {
		t.Fatal("health signals were not projected")
	}
	md := v.Models[0].Diagnostics
	if md == nil || md.Runs == nil || *md.Runs != 4 || md.DispatchWaitMeanUs == nil || *md.DispatchWaitMeanUs != 10 {
		t.Fatalf("model diagnostics = %+v", md)
	}
	if md.CacheEntries == nil || *md.CacheEntries != 2 || md.CacheBytes == nil || *md.CacheBytes != 400 || md.CacheMaxBytes == nil || *md.CacheMaxBytes != 1000 {
		t.Fatalf("model cache diagnostics = %+v", md)
	}
	if len(v.Events) == 0 {
		t.Fatal("event projection missing")
	}
	lastEvent := v.Events[len(v.Events)-1]
	if lastEvent.Texts == nil || *lastEvent.Texts != 2 || lastEvent.PreprocessUs == nil || *lastEvent.PreprocessUs != 9 {
		t.Fatalf("event diagnostics = %+v", lastEvent)
	}

	quiet := newMonitor(nil, "", false, "")
	at = time.Unix(20000, 0)
	quiet.now = func() time.Time { return at }
	qn := addTestNode(quiet, "q", quiet.now)
	quiet.applyPoll(pollResult{n: qn, result: &embtop.PollResult{TotalRequests: 5, UptimeSecs: 3}})
	if qv := quiet.buildSnapshot().Nodes[0]; qv.Diagnostics != nil || qv.HeadroomPct != nil {
		t.Fatalf("unreported diagnostics fabricated: %+v", qv.Diagnostics)
	}
}

func TestFleetCapacityProjection(t *testing.T) {
	m := newMonitor(nil, "", false, "")
	at := time.Unix(30000, 0)
	m.now = func() time.Time { return at }

	type spec struct {
		id                                    string
		reqs, activeTokens, waiters, timeouts int64
	}
	nodes := []*node{
		addTestNode(m, "a", m.now),
		addTestNode(m, "b", m.now),
		addTestNode(m, "c", m.now),
	}
	specs := []spec{{"a", 10, 10, 0, 0}, {"b", 10, 10, 0, 0}, {"c", 20, 95, 4, 1}}
	models := func() map[string]*embtop.ModelStats {
		return map[string]*embtop.ModelStats{"m": {EmbedPhasesKnown: true, EmbedSessionsBusy: 1, EmbedSessionsTotal: 4}}
	}
	for i, n := range nodes {
		s := specs[i]
		m.applyPoll(pollResult{n: n, result: &embtop.PollResult{
			UptimeSecs: 10, CPUBudgetEnabled: true, CPUBudget: 100, CPUActiveTokens: s.activeTokens,
			CPUPlanKnown: true, CPUAdmissionKnown: true, CPUAdmissionWaiters: s.waiters, ActiveRequests: 2, Connections: 3,
			Models:   []embtop.ModelListEntry{{Name: "m", Status: "ready"}},
			PerModel: models(),
		}})
	}
	at = at.Add(time.Second)
	for i, n := range nodes {
		s := specs[i]
		m.applyPoll(pollResult{n: n, result: &embtop.PollResult{
			UptimeSecs: 11, TotalRequests: s.reqs, CPUBudgetEnabled: true, CPUBudget: 100,
			CPUActiveTokens: s.activeTokens, CPUPlanKnown: true, CPUAdmissionKnown: true, CPUAdmissionWaiters: s.waiters,
			CPUAdmissionTimeouts: s.timeouts, ActiveRequests: 2, Connections: 3,
			Models:   []embtop.ModelListEntry{{Name: "m", Status: "ready"}},
			PerModel: models(),
		}})
	}

	f := m.buildSnapshot().Fleet
	if f.Headroom == nil || f.Headroom.Pct == nil || f.Headroom.MinPct == nil ||
		f.Headroom.MinNode != "c" || !approx(*f.Headroom.MinPct, 5) || f.Headroom.NodesReporting != 3 {
		t.Fatalf("headroom = %+v", f.Headroom)
	}
	if *f.Headroom.Pct < 61 || *f.Headroom.Pct > 62 {
		t.Fatalf("aggregate headroom = %v", *f.Headroom.Pct)
	}
	if f.Saturation == nil || f.Saturation.AdmissionWaiters == nil || *f.Saturation.AdmissionWaiters != 4 ||
		*f.Saturation.AdmissionTimeouts != 1 || *f.Saturation.SessionsBusy != 3 || *f.Saturation.SessionsTotal != 12 ||
		f.Saturation.NodesReporting != 3 {
		t.Fatalf("saturation = %+v", f.Saturation)
	}
	if f.Skew == nil || !f.Skew.Settled || f.Skew.Busiest != "c" ||
		f.Skew.Ratio == nil || !approx(*f.Skew.Ratio, 1.5) || f.Skew.MaxShare == nil || !approx(*f.Skew.MaxShare, 0.5) {
		t.Fatalf("skew = %+v", f.Skew)
	}
	if len(f.Bindings) != 1 || f.Bindings[0].Resource != embtop.ResourceCPU ||
		f.Bindings[0].Count != 1 || len(f.Bindings[0].Nodes) != 1 || f.Bindings[0].Nodes[0] != "c" {
		t.Fatalf("bindings = %+v", f.Bindings)
	}
	if f.ErrRate == nil || f.Active == nil || *f.Active != 6 || f.Conns == nil || *f.Conns != 9 {
		t.Fatalf("fleet totals = err %v active %v conns %v", f.ErrRate, f.Active, f.Conns)
	}

	m.record()
	hist := m.buildSnapshot().Fleet.History
	last := hist[len(hist)-1]
	if last.HeadroomPct == nil || last.AdmissionWaiters == nil || *last.AdmissionWaiters != 4 ||
		last.SessionsBusy == nil || *last.SessionsBusy != 3 || last.ImbalanceRatio == nil || !approx(*last.ImbalanceRatio, 1.5) {
		t.Fatalf("fleet series = %+v", last)
	}

	quiet := newMonitor(nil, "", false, "")
	at = time.Unix(40000, 0)
	quiet.now = func() time.Time { return at }
	qn := addTestNode(quiet, "q", quiet.now)
	quiet.applyPoll(pollResult{n: qn, result: &embtop.PollResult{TotalRequests: 5, UptimeSecs: 3}})
	addTestNode(quiet, "lost", quiet.now)
	qf := quiet.buildSnapshot().Fleet
	if qf.Headroom != nil || qf.Saturation != nil || len(qf.Bindings) != 0 || qf.FirstNode != nil {
		t.Fatalf("quiet fleet fabricated capacity: %+v", qf)
	}
	if qf.Skew == nil || qf.Skew.Settled || qf.Skew.Ratio != nil {
		t.Fatalf("unsettled skew = %+v", qf.Skew)
	}
	if qf.Unreachable != 1 || qf.Stale != 0 {
		t.Fatalf("membership = unreachable %d stale %d", qf.Unreachable, qf.Stale)
	}
}

// A node that reports a CPU plan but predates the admission fields must not
// contribute fabricated zero admission pressure, and a sessions-only node must
// not fabricate an admission group.
func TestFleetSaturationKeepsGroupsIndependent(t *testing.T) {
	m := newMonitor(nil, "", false, "")
	at := time.Unix(50000, 0)
	m.now = func() time.Time { return at }
	planOnly := addTestNode(m, "plan", m.now)
	both := addTestNode(m, "both", m.now)
	m.applyPoll(pollResult{n: planOnly, result: &embtop.PollResult{
		TotalRequests: 10, CPUBudgetEnabled: true, CPUBudget: 10, CPUPlanKnown: true,
	}})
	model := &embtop.ModelStats{EmbedPhasesKnown: true, EmbedSessionsBusy: 3, EmbedSessionsTotal: 4}
	m.applyPoll(pollResult{n: both, result: &embtop.PollResult{
		TotalRequests: 10, CPUAdmissionKnown: true, CPUAdmissionWaiters: 2,
		Models:   []embtop.ModelListEntry{{Name: "m", Status: "ready"}},
		PerModel: map[string]*embtop.ModelStats{"m": model},
	}})

	s := m.buildSnapshot()
	sat := s.Fleet.Saturation
	if sat == nil || sat.AdmissionWaiters == nil || *sat.AdmissionWaiters != 2 {
		t.Fatalf("reported admission group missing: %+v", sat)
	}
	if sat.SessionsBusy == nil || *sat.SessionsBusy != 3 || sat.SessionsTotal == nil || *sat.SessionsTotal != 4 {
		t.Fatalf("reported session group missing: %+v", sat)
	}
	if sat.NodesReporting != 1 {
		t.Fatalf("nodes reporting = %d, want only the node with a satellite group", sat.NodesReporting)
	}
	if plan := s.Nodes[0].Diagnostics; plan == nil || plan.CPUBudgetEnabled == nil {
		t.Fatalf("plan-only node lost its budget rows: %+v", plan)
	} else if plan.CPUAdmissionWaiters != nil {
		t.Fatalf("plan-only node fabricated admission pressure: %+v", plan)
	}
}
