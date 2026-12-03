package embtop

import (
	"strings"
	"testing"
	"time"
)

// recPoint builds a Point at a fixed cadence, so a series' shape is what the
// rules see rather than its timestamps.
func recPoint(i int, mutate func(*Point)) Point {
	p := Point{
		At:        time.Unix(int64(i), 0),
		CPUBudget: 8, CPUActiveTokens: 2, CPUPlanKnown: true,
		MemMB: 100, ReqRate: 100, CacheBytes: 1 << 20,
	}
	if mutate != nil {
		mutate(&p)
	}
	return p
}

func recSeries(n int, mutate func(i int, p *Point)) []Point {
	out := make([]Point, 0, n)
	for i := range n {
		out = append(out, recPoint(i, func(p *Point) {
			if mutate != nil {
				mutate(i, p)
			}
		}))
	}
	return out
}

func TestRecommendNodeRules(t *testing.T) {
	cases := []struct {
		name string
		hist []Point
		want string // expected Kind, "" for quiet
		text []string
	}{
		{
			name: "quiet when nothing is near a threshold",
			hist: recSeries(6, nil),
			want: "",
		},
		{
			name: "too short a window says nothing",
			hist: recSeries(1, nil),
			want: "",
		},
		{
			name: "a held budget with timed-out waits is named",
			hist: recSeries(6, func(i int, p *Point) {
				p.CPUActiveTokens = 8
				p.CPUAdmissionTimeouts = int64(i * 4)
			}),
			want: ResourceCPU,
			text: []string{"cpu budget is the limit", "tokens 8/8", "20 admits timed out"},
		},
		{
			name: "a held budget without timeouts is not a recommendation",
			hist: recSeries(6, func(_ int, p *Point) { p.CPUActiveTokens = 8 }),
			want: "",
		},
		{
			name: "a starving host is told apart from a binding budget",
			hist: recSeries(6, func(i int, p *Point) {
				p.CPUActiveTokens = 2 // the budget is not held
				p.CPUThrottlePeriods = int64(i * 100)
				p.CPUThrottledPeriods = int64(i * 30)
				p.CPUThrottleUsec = int64(i) * 5_000_000
			}),
			want: ResourceHost,
			text: []string{"host is the constraint", "150/500 periods throttled", "25.00s throttled"},
		},
		{
			name: "a held budget is not blamed on the host",
			hist: recSeries(6, func(i int, p *Point) {
				p.CPUActiveTokens = 8
				p.CPUAdmissionTimeouts = int64(i)
				p.CPUThrottledPeriods = int64(i * 30)
			}),
			want: ResourceCPU,
			text: []string{"cpu budget is the limit"},
		},
		{
			name: "stolen time alone starves the host",
			hist: recSeries(6, func(i int, p *Point) {
				p.CPUStealUsec = int64(i) * 7_000_000
			}),
			want: ResourceHost,
			text: []string{"host is the constraint", "35.00s stolen"},
		},
		{
			name: "spent cache headroom names memory",
			hist: recSeries(6, func(i int, p *Point) {
				p.CacheRestoreLimitBytes = 1 << 30
				p.CacheRestoreHeadroomBytes = 1 << 26 // 6%: nearly spent
				p.CacheRestoreSkippedMemory = int64(i * 3)
			}),
			want: ResourceMemory,
			text: []string{"memory: cache-restore headroom", "64.0MiB of 1.0GiB", "15 entries skipped"},
		},
		{
			name: "spent headroom with nothing skipped yet is quiet",
			hist: recSeries(6, func(_ int, p *Point) {
				p.CacheRestoreLimitBytes = 1 << 30
				p.CacheRestoreHeadroomBytes = 1 << 26
			}),
			want: "",
		},
		{
			name: "healthy headroom is quiet however many entries were skipped",
			hist: recSeries(6, func(i int, p *Point) {
				p.CacheRestoreLimitBytes = 1 << 30
				p.CacheRestoreHeadroomBytes = 1 << 29 // 50%
				p.CacheRestoreSkippedMemory = int64(i * 3)
			}),
			want: "",
		},
		{
			name: "growth at flat load is reported, not bought",
			hist: recSeries(6, func(i int, p *Point) { p.MemMB = int64(100 + i*5) }),
			want: ResourceGrowth,
			text: []string{"memory rose 15 MB over the window", "unexplained growth, not a purchase"},
		},
		{
			name: "growth while the cache fills is not unexplained",
			hist: recSeries(6, func(i int, p *Point) {
				p.MemMB = int64(100 + i*5)
				p.CacheBytes = int64(i) << 20
			}),
			want: "",
		},
		{
			name: "growth while the load climbs is not unexplained",
			hist: recSeries(6, func(i int, p *Point) {
				p.MemMB = int64(100 + i*5)
				p.ReqRate = 100 + float64(i)*50
			}),
			want: "",
		},
		{
			name: "a memory dip ends the growth suspicion",
			hist: func() []Point {
				h := recSeries(6, func(i int, p *Point) { p.MemMB = int64(100 + i*5) })
				h[3].MemMB = 90
				return h
			}(),
			want: "",
		},
		{
			name: "too short a window cannot show growth",
			hist: recSeries(3, func(i int, p *Point) { p.MemMB = int64(100 + i*10) }),
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RecommendNode(tc.hist)
			if got.Kind != tc.want {
				t.Fatalf("Kind = %q (%s), want %q", got.Kind, got.Text, tc.want)
			}
			if tc.want == "" && got.Text != "" {
				t.Fatalf("quiet recommendation carried text %q", got.Text)
			}
			for _, want := range tc.text {
				if !strings.Contains(got.Text, want) {
					t.Errorf("text %q does not state %q", got.Text, want)
				}
			}
		})
	}
}

func TestRecommendFleetScenarios(t *testing.T) {
	cpuBound := func(i int, p *Point) {
		p.CPUActiveTokens = 8
		p.CPUAdmissionTimeouts = int64(i * 2)
	}
	memBound := func(i int, p *Point) {
		p.CacheRestoreLimitBytes = 1 << 30
		p.CacheRestoreHeadroomBytes = 1 << 26
		p.CacheRestoreSkippedMemory = int64(i * 3)
	}
	quiet := recSeries(6, nil)

	t.Run("different nodes bind on different resources", func(t *testing.T) {
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: recSeries(6, cpuBound)},
			{Label: "b", Hist: recSeries(6, cpuBound)},
			{Label: "c", Hist: recSeries(6, memBound)},
		})
		if strings.Join(got.Kinds, ",") != ResourceCPU+","+ResourceMemory {
			t.Fatalf("Kinds = %v, want cpu and memory reported separately", got.Kinds)
		}
		if got.First != "c" {
			t.Errorf("First = %q, want the memory-limited node c", got.First)
		}
		if !strings.Contains(got.Text, "memory") || !strings.Contains(got.Text, "cpu") {
			t.Errorf("text does not name both resources: %q", got.Text)
		}
	})

	t.Run("a fallen-behind peer is named first", func(t *testing.T) {
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: quiet, P95Us: 1000},
			{Label: "b", Hist: quiet, P95Us: 9000},
			{Label: "c", Hist: quiet, P95Us: 1000},
		})
		if got.First != "b" {
			t.Fatalf("First = %q, want the slow peer b", got.First)
		}
		if !strings.Contains(got.Text, "inspect b first") {
			t.Errorf("text does not name b ahead of the rest: %q", got.Text)
		}
	})

	t.Run("a slow node carrying no load is not the first suspect", func(t *testing.T) {
		low := func(_ int, p *Point) { p.ReqRate = 1 }
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: quiet, P95Us: 1000},
			{Label: "b", Hist: recSeries(6, low), P95Us: 9000},
			{Label: "c", Hist: quiet, P95Us: 1000},
		})
		if got.First == "b" {
			t.Fatalf("a node carrying no load was blamed for its latency: %+v", got)
		}
	})

	t.Run("uniform headroom recommends nodes", func(t *testing.T) {
		held := func(_ int, p *Point) { p.CPUActiveTokens = 8 } // 0% headroom, no timeouts
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: recSeries(6, held)},
			{Label: "b", Hist: recSeries(6, held)},
		})
		if len(got.Kinds) != 1 || got.Kinds[0] != ResourceNodes {
			t.Fatalf("Kinds = %v, want nodes", got.Kinds)
		}
		if !strings.Contains(got.Text, "add nodes") || !strings.Contains(got.Text, "headroom 0%") {
			t.Errorf("text does not name adding nodes and the headroom: %q", got.Text)
		}
	})

	t.Run("uniform headroom is also named beside a shared binding", func(t *testing.T) {
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: recSeries(6, cpuBound)},
			{Label: "b", Hist: recSeries(6, cpuBound)},
		})
		if !strings.Contains(got.Text, "add nodes") {
			t.Errorf("a uniformly cpu-limited fleet did not name capacity: %q", got.Text)
		}
	})

	t.Run("a quiet fleet recommends nothing", func(t *testing.T) {
		got := RecommendFleet([]FleetNodeRecInput{
			{Label: "a", Hist: quiet},
			{Label: "b", Hist: quiet},
		})
		if !got.Empty() {
			t.Fatalf("quiet fleet recommended %+v", got)
		}
	})

	t.Run("an empty fleet recommends nothing", func(t *testing.T) {
		if got := RecommendFleet(nil); !got.Empty() {
			t.Fatalf("empty fleet recommended %+v", got)
		}
	})
}

// A slow peer named first must not inherit another node's repair action: the
// structured fields describe First, while the sentence still names the repair.
func TestRecommendFleetStructuredActionBelongsToFirst(t *testing.T) {
	repair := &AdviceInput{Window: recSeries(6, nil), Split: PhaseSplit{RunUs: 900, DispatchWaitUs: 100, Runs: 6}}
	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: recSeries(6, nil), P95Us: 1000, Advice: repair},
		{Label: "b", Hist: recSeries(6, nil), P95Us: 9000},
		{Label: "c", Hist: recSeries(6, nil), P95Us: 1000},
	})
	if got.First != "b" {
		t.Fatalf("First = %q, want the slow peer b", got.First)
	}
	if got.Action != "" || got.Phase != PhaseNone || got.Share != 0 {
		t.Fatalf("another node's repair was published under First: %+v", got)
	}
	if !strings.Contains(got.Text, "a: take work off the model") {
		t.Fatalf("the repair clause lost its node: %q", got.Text)
	}

	// With no First, the repair still owns its structured action.
	solo := RecommendFleet([]FleetNodeRecInput{{Label: "a", Hist: recSeries(6, nil), Advice: repair}})
	if solo.Action != ActionModel {
		t.Fatalf("a sole repair node lost its action: %+v", solo)
	}
}

// A slow peer with healthy headroom is still worth naming: the recommendation
// must not require the fleet to be out of capacity.
func TestRecommendFleetSlowPeerWithHealthyHeadroom(t *testing.T) {
	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: recSeries(6, nil), P95Us: 1000},
		{Label: "b", Hist: recSeries(6, nil), P95Us: 9000},
	})
	if got.First != "b" {
		t.Fatalf("First = %q, want b", got.First)
	}
	if !strings.HasPrefix(got.Text, "inspect b first") {
		t.Fatalf("the slow peer is not named ahead of everything else: %q", got.Text)
	}
	if strings.Contains(got.Text, "add nodes") {
		t.Fatalf("a fleet with headroom was told to add nodes: %q", got.Text)
	}
	if len(got.Kinds) != 0 {
		t.Fatalf("Kinds = %v, want none: nothing is binding", got.Kinds)
	}
}

// A fleet that recommends capacity must not also claim the headroom is fine.
func TestRecommendFleetHeadroomClaimIsConsistent(t *testing.T) {
	// Every node holds its budget: the headroom really is spent.
	held := func(_ int, p *Point) { p.CPUActiveTokens = 8 }
	spent := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: recSeries(6, held)},
		{Label: "b", Hist: recSeries(6, held)},
	})
	if !strings.Contains(spent.Text, "add nodes") || !strings.Contains(spent.Text, "headroom 0%") {
		t.Fatalf("spent headroom was not reported as capacity: %q", spent.Text)
	}

	// The same fleet idle: the headroom is untouched, so no capacity advice.
	idle := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: recSeries(6, nil)},
		{Label: "b", Hist: recSeries(6, nil)},
	})
	if !idle.Empty() {
		t.Fatalf("an idle fleet was told to add nodes: %+v", idle)
	}
}

// TestRecommendNodeIgnoresAllocatorCreep guards the growth rule's magnitude
// floor: a steady load that drifts a little must not be reported as a leak on
// every run, or the advice becomes noise.
func TestRecommendNodeIgnoresAllocatorCreep(t *testing.T) {
	creep := recSeries(12, func(i int, p *Point) { p.MemMB = int64(100 + i/4) }) // +2MB, 2%
	if got := RecommendNode(creep); got.Kind != "" {
		t.Fatalf("a 2MB drift was reported as growth: %+v", got)
	}
	// The same drift on a tiny process is still under the absolute floor.
	tiny := recSeries(12, func(i int, p *Point) { p.MemMB = int64(20 + i/3) }) // +3MB
	if got := RecommendNode(tiny); got.Kind != "" {
		t.Fatalf("a 3MB drift was reported as growth: %+v", got)
	}
	// A rise that clears both floors is reported.
	real := recSeries(12, func(i int, p *Point) { p.MemMB = int64(100 + i*3) }) // +33MB, 33%
	if got := RecommendNode(real); got.Kind != ResourceGrowth {
		t.Fatalf("a 33MB rise was not reported: %+v", got)
	}
}

// TestRecommendNodeSeesALeakThroughASawtooth guards the half-means comparison:
// RSS dips as the allocator returns pages, so a leak that goes up and down must
// still be reported. A rule that required every step to rise would miss it.
func TestRecommendNodeSeesALeakThroughASawtooth(t *testing.T) {
	// +10 MB per pair of polls with a 4 MB giveback in between: the series is
	// never monotonic, but the second half sits well above the first.
	sawtooth := recSeries(12, func(i int, p *Point) {
		p.MemMB = int64(100 + i*5 - (i%2)*4)
	})
	if got := RecommendNode(sawtooth); got.Kind != ResourceGrowth {
		t.Fatalf("a sawtoothing leak was not reported: %+v", got)
	}
}

// TestRecommendFleetPrefersARepairOverCapacity covers the ordering the fleet
// line has to get right: entries the cache dropped are work no amount of
// capacity has to buy, so a reservable fix is named instead of more nodes or a
// wider budget.
func TestRecommendFleetPrefersARepairOverCapacity(t *testing.T) {
	// Both nodes hold their whole budget, so the fleet's headroom is spent and
	// capacity is the standing answer.
	// Both nodes hold their whole budget with nobody refused: the fleet's
	// standing answer is capacity.
	held := func(i int, p *Point) {
		p.CPUActiveTokens = 8
		p.TotalRequests = int64(i) * 80
		p.CacheHits = int64(i) * 16
	}
	hist := recSeries(6, held)

	// b's window also shows its cache dropping entries it should have served.
	bHist := recSeries(6, held)
	cacheEvidence := &AdviceInput{
		Window: bHist,
		Split:  PhaseSplit{RunUs: 900_000, Runs: 8},
		Paths:  PathCounts{Total: 40, Cached: 8, Reran: 32, Attributed: 40},
		Models: map[string][]ModelPoint{"b": {
			{At: time.Unix(0, 0), Runs: 1},
			{At: time.Unix(5, 0), Runs: 9, Requests: 400, CachedReqs: 80, CacheEvictions: 90},
		}},
	}

	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: hist},
		{Label: "b", Hist: bHist, Advice: cacheEvidence},
	})
	if got.Action != ActionCache {
		t.Fatalf("fleet action = %q, want %q: %s", got.Action, ActionCache, got.Text)
	}
	if strings.Contains(got.Text, "add nodes") {
		t.Errorf("a reservable fix did not outrank capacity: %q", got.Text)
	}
	if !strings.Contains(got.Text, "b:") {
		t.Errorf("the fleet line does not name the node to fix: %q", got.Text)
	}
	if strings.Contains(got.Text, ResourceNodes) {
		t.Errorf("the fleet still named node capacity beside a reservable fix: %q", got.Text)
	}
}

// A fleet with room to spare and no node standing out still carries the one
// node whose own advice names a repair: the action is that node's, not a fleet
// capacity claim, so the quiet exit must not swallow it.
func TestRecommendFleetCarriesARepairWithNothingBinding(t *testing.T) {
	// Every node holds the plan and leaves most of its budget free, so the
	// fleet's headroom is not uniformly small and no capacity answer applies.
	roomy := func(i int, p *Point) {
		p.CPUPlanKnown = true
		p.CPUBudget = 8
		p.CPUActiveTokens = 1
		p.TotalRequests = int64(i) * 80
		p.CacheHits = int64(i) * 16
	}
	hist := recSeries(6, roomy)
	cacheEvidence := &AdviceInput{
		Window: hist,
		Split:  PhaseSplit{RunUs: 900_000, Runs: 8},
		Paths:  PathCounts{Total: 40, Cached: 8, Reran: 32, Attributed: 40},
		Models: map[string][]ModelPoint{"b": {
			{At: time.Unix(0, 0), Runs: 1},
			{At: time.Unix(5, 0), Runs: 9, Requests: 400, CachedReqs: 80, CacheEvictions: 90},
		}},
	}
	if a := Advise(*cacheEvidence); a.Action != ActionCache {
		t.Fatalf("the fixture's own advice = %q, want %q", a.Action, ActionCache)
	}

	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: hist},
		{Label: "b", Hist: hist, Advice: cacheEvidence},
	})
	if len(got.Kinds) != 0 || got.First != "" {
		t.Fatalf("the fixture binds a resource or names a peer, so it cannot show what the quiet exit drops: %+v", got)
	}
	if got.Action != ActionCache {
		t.Fatalf("fleet action = %q, want the node's own %q: %q", got.Action, ActionCache, got.Text)
	}
	if !strings.Contains(got.Text, "b:") {
		t.Errorf("the fleet line does not name the node to fix: %q", got.Text)
	}
}

// The same fleet without the cache evidence keeps its capacity answer.
func TestRecommendFleetStillNamesCapacityWithoutARepair(t *testing.T) {
	held := func(_ int, p *Point) { p.CPUActiveTokens = 8 }
	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: recSeries(6, held)},
		{Label: "b", Hist: recSeries(6, held)},
	})
	if got.Action != ActionNodes {
		t.Fatalf("fleet action = %q, want %q: %s", got.Action, ActionNodes, got.Text)
	}
	if !strings.Contains(got.Text, "add nodes") {
		t.Errorf("a uniformly spent fleet did not name capacity: %q", got.Text)
	}
}

// TestRecommendFleetNamesTheFirstNodesPhase points the fleet line at a phase
// rather than only at a hostname.
func TestRecommendFleetNamesTheFirstNodesPhase(t *testing.T) {
	quiet := recSeries(6, nil)
	slow := recSeries(6, func(_ int, p *Point) {
		p.CPUActiveTokens = 8
		p.GoMaxProcs = 4
	})
	got := RecommendFleet([]FleetNodeRecInput{
		{Label: "a", Hist: quiet, P95Us: 1000},
		{
			Label: "b", Hist: slow, P95Us: 9000,
			Advice: &AdviceInput{
				Window: slow,
				Split:  PhaseSplit{AdmissionWaitUs: 1_800_000, RunUs: 200_000, Runs: 8},
				Paths:  PathCounts{Total: 40, Cached: 32, Reran: 8, Attributed: 40},
				Models: map[string][]ModelPoint{"m": {
					{At: time.Unix(0, 0), Runs: 1},
					{At: time.Unix(5, 0), Runs: 9, RunUs: 200_000, AdmissionWaitUs: 1_800_000},
				}},
			},
		},
		{Label: "c", Hist: quiet, P95Us: 1000},
	})
	if got.First != "b" {
		t.Fatalf("First = %q, want the slow peer b", got.First)
	}
	if got.Phase != PhaseAdmission || got.Share < 0.5 {
		t.Fatalf("fleet phase = %q at %.2f, want the gate wait behind b", got.Phase, got.Share)
	}
	if !strings.Contains(got.Text, "admission wait") {
		t.Errorf("the fleet line does not name the phase behind b: %q", got.Text)
	}
	if got.Action != ActionThreads {
		t.Errorf("fleet action = %q, want the node's own %q", got.Action, ActionThreads)
	}
}
