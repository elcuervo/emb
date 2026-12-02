package main

import (
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/embtop"
)

// fleetAdviceSnapshot builds a one-node fleet snapshot whose sampler window is
// shaped by mutate, so Fleet.Advice is whatever the shared RecommendFleet says.
func fleetAdviceSnapshot(t *testing.T, mutate func(i int, r *embtop.PollResult)) snapshot {
	t.Helper()
	m := newMonitor(nil, "", false, "")
	at := time.Unix(1000, 0)
	m.now = func() time.Time { return at }
	s := embtop.NewSampler(historyPoints)
	s.SetClock(m.now)
	for i := range 6 {
		r := &embtop.PollResult{TotalRequests: int64(i * 100), CPUPlanKnown: true, CPUBudget: 8, CPUActiveTokens: 2, MemMB: 100}
		if mutate != nil {
			mutate(i, r)
		}
		s.Push(r)
		at = at.Add(time.Second)
	}
	n := &node{id: "node", key: "node", name: "node", address: "127.0.0.1:1", resolved: true, reachable: true, lastOK: at.Add(-time.Second), sampler: s, samples: 6}
	m.nodes = []*node{n}
	m.byKey[n.key] = n
	return m.buildSnapshot()
}

func TestFleetAdviceFromBindingAndQuietWindows(t *testing.T) {
	bound := fleetAdviceSnapshot(t, func(i int, r *embtop.PollResult) {
		r.CPUActiveTokens = 8
		r.CPUAdmissionTimeouts = int64(i * 4)
	})
	if !strings.Contains(bound.Fleet.Advice, "cpu bound on node") {
		t.Fatalf("fleet advice %q does not name the binding resource", bound.Fleet.Advice)
	}
	if quiet := fleetAdviceSnapshot(t, nil); quiet.Fleet.Advice != "" {
		t.Fatalf("quiet fleet rendered advice %q", quiet.Fleet.Advice)
	}
}
