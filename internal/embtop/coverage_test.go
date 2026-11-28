package embtop

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// --- advice ---------------------------------------------------------------

func TestAdviseNamesMemoryAndGrowth(t *testing.T) {
	memHist := adviceWindow(6, func(i int, p *Point) {
		p.CacheRestoreLimitBytes = 1000
		p.CacheRestoreHeadroomBytes = 50
		p.CacheRestoreSkippedMemory = int64(i) * 10
	})
	adv := Advise(AdviceInput{Window: memHist, Split: PhaseSplit{}, Paths: busyPaths(10)})
	if adv.Action != ActionMemory {
		t.Fatalf("memory advice = %q (%s), want %q", adv.Action, adv.Text, ActionMemory)
	}

	growthHist := adviceWindow(6, func(i int, p *Point) {
		p.MemMB = int64(100 + i*20)
	})
	adv = Advise(AdviceInput{Window: growthHist, Split: PhaseSplit{}, Paths: busyPaths(10)})
	if adv.Action != ActionGrowth {
		t.Fatalf("growth advice = %q (%s), want %q", adv.Action, adv.Text, ActionGrowth)
	}
}

func TestModelTailingOn(t *testing.T) {
	model := func(run, dispatch, admission int64) map[string][]ModelPoint {
		return map[string][]ModelPoint{"a": {
			{At: time.Unix(0, 0)},
			{At: time.Unix(1, 0), RunUs: run, DispatchWaitUs: dispatch, AdmissionWaitUs: admission},
		}}
	}

	if dominated, _ := modelTailingOn(AdviceInput{Split: PhaseSplit{}}, PhaseRun, 0.5); dominated {
		t.Fatal("a split with no measured time named a model")
	}
	if dominated, _ := modelTailingOn(AdviceInput{Split: PhaseSplit{RunUs: 10}}, PhaseRun, 0); dominated {
		t.Fatal("a zero minimum share named a model")
	}
	if dominated, name := modelTailingOn(AdviceInput{
		Split: PhaseSplit{RunUs: 10}, Models: model(10, 0, 0),
	}, PhaseRun, 0.5); !dominated || name != "a" {
		t.Fatalf("run phase = %v %q, want a", dominated, name)
	}
	if dominated, name := modelTailingOn(AdviceInput{
		Split: PhaseSplit{DispatchWaitUs: 10}, Models: model(0, 10, 0),
	}, PhaseDispatch, 0.5); !dominated || name != "a" {
		t.Fatalf("dispatch phase = %v %q, want a", dominated, name)
	}
	if dominated, name := modelTailingOn(AdviceInput{
		Split: PhaseSplit{AdmissionWaitUs: 10}, Models: model(0, 0, 10),
	}, PhaseAdmission, 0.5); !dominated || name != "a" {
		t.Fatalf("admission phase = %v %q, want a", dominated, name)
	}

	// A model with no time for the phase is skipped; an all-zero set measures
	// nothing.
	if dominated, _ := modelTailingOn(AdviceInput{
		Split: PhaseSplit{RunUs: 10}, Models: model(0, 0, 0),
	}, PhaseRun, 0.5); dominated {
		t.Fatal("a model with no run time dominated")
	}

	// Below the minimum share, the tail is spread rather than one model's.
	split := map[string][]ModelPoint{
		"a": {{At: time.Unix(0, 0)}, {At: time.Unix(1, 0), RunUs: 50}},
		"b": {{At: time.Unix(0, 0)}, {At: time.Unix(1, 0), RunUs: 50}},
	}
	if dominated, _ := modelTailingOn(AdviceInput{
		Split: PhaseSplit{RunUs: 100}, Models: split,
	}, PhaseRun, 0.9); dominated {
		t.Fatal("a spread tail named one model")
	}
}

func TestShareOfHandlesAZeroWhole(t *testing.T) {
	if got := shareOf(5, 0); got != 0 {
		t.Fatalf("shareOf(5, 0) = %v, want 0", got)
	}
}

func TestCachedShareOfWindowFallbacks(t *testing.T) {
	in := AdviceInput{Window: []Point{{}}, Paths: PathCounts{Total: 2, Cached: 1}}
	if got := cachedShareOfWindow(in); got != 50 {
		t.Fatalf("short-window cached share = %v, want the event window's 50%%", got)
	}

	in = AdviceInput{
		Window: []Point{{At: time.Unix(0, 0)}, {At: time.Unix(1, 0)}},
		Paths:  PathCounts{Total: 4, Cached: 1},
	}
	if got := cachedShareOfWindow(in); got != 25 {
		t.Fatalf("no-lookups cached share = %v, want the event window's 25%%", got)
	}
}

func TestAdviceRenderingFallbacksAndVocabulary(t *testing.T) {
	// An advice whose head renders empty still states the rival it rejects.
	if got := AdviceText(Advice{Action: "weird", Rejected: ActionCPUBudget, Why: "it would not help"}); got != "not more cpu: it would not help" {
		t.Fatalf("AdviceText = %q", got)
	}
	if got := AdviceHead(Advice{Text: "quiet"}); got != "quiet" {
		t.Fatalf("AdviceHead(empty) = %q", got)
	}
	if got := AdviceRejected(Advice{}); got != "" {
		t.Fatalf("AdviceRejected(empty) = %q", got)
	}

	names := map[string]string{
		ActionCPUBudget: "more cpu", ActionWorkers: "more workers", ActionBatch: "a wider batch window",
		ActionThreads: "a wider layout", ActionCache: "a bigger cache", ActionModel: "a different model",
		ActionHostCPU: "a host change", ActionNodes: "more nodes", ActionMemory: "more memory",
		ActionGrowth: "growth",
	}
	for action, want := range names {
		if got := ActionName(action); got != want {
			t.Fatalf("ActionName(%q) = %q, want %q", action, got, want)
		}
	}

	verbs := map[string]string{
		ActionCPUBudget: "raise cpu_budget: ", ActionHostCPU: "raise the node's CPU entitlement: ",
		ActionThreads: "lower intra_op_threads: ", ActionWorkers: "raise workers: ",
		ActionBatch: "widen the batch window: ", ActionCache: "grow the cache: ",
		ActionModel: "take work off the model for ", ActionMemory: "raise memory: ",
		ActionGrowth: "debug the growth: ",
	}
	for action, want := range verbs {
		if got := actionVerb(action); got != want {
			t.Fatalf("actionVerb(%q) = %q, want %q", action, got, want)
		}
	}
	if got := actionVerb("other"); got != "" {
		t.Fatalf("actionVerb(other) = %q, want empty", got)
	}
}

// --- attribution ----------------------------------------------------------

func TestPhaseSplitMeanUsEdges(t *testing.T) {
	if got := (PhaseSplit{RunUs: 5}).MeanUs(PhaseRun); got != 0 {
		t.Fatalf("MeanUs without runs = %v, want 0", got)
	}
	if got := (PhaseSplit{Runs: 2}).MeanUs(PhaseNone); got != 0 {
		t.Fatalf("MeanUs(unknown phase) = %v, want 0", got)
	}
}

func TestCachedSharesNeedTwoPoints(t *testing.T) {
	if pct, cached, lookups := ModelCachedShare(nil); pct != 0 || cached != 0 || lookups != 0 {
		t.Fatalf("ModelCachedShare(nil) = %v,%d,%d", pct, cached, lookups)
	}
	if pct, cached, lookups := CachedShare([]Point{{}}); pct != 0 || cached != 0 || lookups != 0 {
		t.Fatalf("CachedShare(short) = %v,%d,%d", pct, cached, lookups)
	}
}

func TestCPUUsPerRunIgnoresNonAdvancingPolls(t *testing.T) {
	at := time.Unix(0, 0)
	hist := []Point{{At: at, CPUPercent: 50}, {At: at, CPUPercent: 50}}
	if got := CPUUsPerRun(hist, 1); got != 0 {
		t.Fatalf("CPUUsPerRun with equal timestamps = %v, want 0", got)
	}
}

// --- fleet ----------------------------------------------------------------

func TestMatchMemberFallsBackToTheRowKey(t *testing.T) {
	members := []Member{{Key: "row", Spec: "old.internal", Addr: "10.0.0.1:6379"}}
	got, ok := MatchMember(ResolvedNode{Key: "row", Spec: "new.internal", Addr: "10.0.0.2:6379"}, members)
	if !ok || got != "row" {
		t.Fatalf("MatchMember key fallback = %q,%v", got, ok)
	}
	if _, ok := MatchMember(ResolvedNode{Key: "other", Addr: "10.9.9.9:1"}, members); ok {
		t.Fatal("MatchMember matched a row it shares nothing with")
	}
}

// --- health ---------------------------------------------------------------

func TestHealthFlagsCpuDegraded(t *testing.T) {
	st, sigs := Health(HealthInput{Connected: true, Polls: 2, CPUPct: 90})
	if st != HealthDegraded {
		t.Fatalf("cpu 90%% status = %v, want degraded", st)
	}
	found := false
	for _, s := range sigs {
		if strings.HasPrefix(s.Text, "cpu") && s.Level == HealthDegraded {
			found = true
		}
	}
	if !found {
		t.Fatalf("no degraded cpu chip in %+v", sigs)
	}
}

func TestFleetHealthNamesANodeReasonAndHandlesNoPeers(t *testing.T) {
	st, sigs := FleetHealth([]FleetNodeInput{{Label: "a", Health: HealthInput{Connected: true, Polls: 2, CPUPct: 90}}})
	if st != HealthDegraded {
		t.Fatalf("fleet status = %v, want degraded", st)
	}
	var reason string
	for _, s := range sigs {
		if strings.HasPrefix(s.Text, "a ") {
			reason = s.Text
		}
	}
	if !strings.Contains(reason, "cpu") {
		t.Fatalf("fleet reason = %q, want the node's cpu chip", reason)
	}

	// A restarted node with a cache but no established peers has nothing to be
	// colder than.
	st, _ = FleetHealth([]FleetNodeInput{{
		Label: "a", Health: HealthInput{Connected: true, Polls: 2}, HasCache: true, CachePct: 1, UptimeSecs: 10,
	}})
	if st != HealthHealthy {
		t.Fatalf("lone restarted node status = %v, want healthy", st)
	}

	if st, sigs := FleetHealth(nil); st != HealthNoData || sigs != nil {
		t.Fatalf("FleetHealth(nil) = %v, %+v", st, sigs)
	}
}

func TestRaiseSlowPeerWithoutPeers(t *testing.T) {
	raised := false
	raiseSlowPeer([]FleetNodeInput{{Label: "a", Health: HealthInput{Connected: true, P95Us: 1000}}},
		func(HealthStatus, string) { raised = true })
	if raised {
		t.Fatal("a node with no peers was raised as slow")
	}
}

func TestMediansOfEmptySlices(t *testing.T) {
	if got := MedianInt64(nil); got != 0 {
		t.Fatalf("MedianInt64(nil) = %d", got)
	}
	if got := medianFloat64(nil); got != 0 {
		t.Fatalf("medianFloat64(nil) = %v", got)
	}
}

// --- recommend ------------------------------------------------------------

func TestHostStarvedAndCarriedWorkEdges(t *testing.T) {
	at := time.Unix(10, 0)
	if got := hostStarvedShare([]Point{{At: at}, {At: at}}, 10); got != 0 {
		t.Fatalf("hostStarvedShare with no wall time = %v, want 0", got)
	}
	if hostCarriedWork([]Point{{TotalRequests: 1}}) {
		t.Fatal("hostCarriedWork accepted a single point")
	}
	idle := []Point{{At: at}, {At: at}}
	if hostCarriedWork(idle) {
		t.Fatal("hostCarriedWork claimed work on an idle window")
	}
	busy := []Point{{At: at, TotalRequests: 0}, {At: at, TotalRequests: 10, CacheHits: 5}}
	if !hostCarriedWork(busy) {
		t.Fatal("hostCarriedWork missed requests that ran")
	}
	cached := []Point{{At: at, TotalRequests: 0, CacheHits: 0}, {At: at, TotalRequests: 10, CacheHits: 10}}
	if hostCarriedWork(cached) {
		t.Fatal("hostCarriedWork counted cache-answered requests as work")
	}
}

func TestSlowPeerNeedsPeersWithLoad(t *testing.T) {
	nodes := []FleetNodeRecInput{
		{Label: "a", P95Us: 100, Hist: []Point{{ReqRate: 0}}},
		{Label: "b", P95Us: 100, Hist: []Point{{ReqRate: 0}}},
	}
	if got := slowPeerNode(nodes); got != "" {
		t.Fatalf("slowPeerNode with no peer load = %q, want none", got)
	}
}

func TestFleetCPUHeadroomWithoutHistory(t *testing.T) {
	if _, _, known := fleetCPUHeadroom([]FleetNodeRecInput{{}}); known {
		t.Fatal("a node with no history reported a known headroom")
	}
}

func TestMeanOfEmptyAndFlatSeriesEdges(t *testing.T) {
	if got := meanOf(nil, func(Point) float64 { return 1 }); got != 0 {
		t.Fatalf("meanOf(nil) = %v", got)
	}
	// A zero mean with a non-zero sample is not a flat idle series.
	hist := []Point{{CPUPercent: -1}, {CPUPercent: 1}}
	if flatSeries(hist, func(p Point) float64 { return p.CPUPercent }) {
		t.Fatal("flatSeries called a non-zero, zero-mean series flat")
	}
}

// --- node -----------------------------------------------------------------

func TestNodeSpecErrors(t *testing.T) {
	if _, err := ParseNodeSpec(":6379"); err == nil || !strings.Contains(err.Error(), "no host") {
		t.Fatalf("ParseNodeSpec(:6379) = %v, want a no-host error", err)
	}
	if _, _, err := splitSpec("a:b:c"); err == nil {
		t.Fatal("splitSpec(a:b:c) accepted a malformed specification")
	}
}

func TestNetResolverLooksUpLocalhost(t *testing.T) {
	addrs, err := (NetResolver{}).LookupHost(context.Background(), "localhost")
	if err != nil || len(addrs) == 0 {
		t.Fatalf("LookupHost(localhost) = %v, %v", addrs, err)
	}
}

func TestResolveSpecsWithoutSpecs(t *testing.T) {
	if _, err := ResolveSpecs(context.Background(), &fakeResolver{}, nil); err == nil {
		t.Fatal("ResolveSpecs(nil) returned no error")
	}
}

func TestWaitForSpecsStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	specs, _ := BuildSpecs("", nil, "late.internal")
	r := &fakeResolver{errs: map[string]error{"late.internal": notFound("late.internal")}}
	if _, err := WaitForSpecs(ctx, r, specs, 5*time.Second); err == nil {
		t.Fatal("WaitForSpecs ignored a cancelled context")
	}
}

func TestDedupeStrings(t *testing.T) {
	got := dedupeStrings([]string{"", "a", "a", "b"})
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("dedupeStrings = %v", got)
	}
}

func TestIsLoopbackWithoutAPort(t *testing.T) {
	if !IsLoopback("localhost") {
		t.Fatal("IsLoopback(localhost) = false")
	}
}

func TestBuildSpecsExplicitAndInvalid(t *testing.T) {
	specs, err := BuildSpecs("10.0.0.1:6379", nil, "")
	if err != nil || len(specs) != 1 || specs[0].Addr() != "10.0.0.1:6379" {
		t.Fatalf("BuildSpecs(explicit) = %+v, %v", specs, err)
	}
	specs, err = BuildSpecs("", nil, "")
	if err != nil || len(specs) != 1 || specs[0].Addr() != DefaultAddr {
		t.Fatalf("BuildSpecs(default) = %+v, %v, want %s", specs, err, DefaultAddr)
	}
	if _, err := BuildSpecs("", nil, "host:bad"); err == nil {
		t.Fatal("BuildSpecs accepted an invalid node")
	}
}

// --- stats ----------------------------------------------------------------

func TestCPUPlanTextVariants(t *testing.T) {
	if got := CPUPlanText(Point{}); got != "" {
		t.Fatalf("unknown plan text = %q, want empty", got)
	}
	if got := CPUPlanText(Point{CPUPlanKnown: true}); got != "cpu budget off (legacy sizing)" {
		t.Fatalf("legacy plan text = %q", got)
	}
	p := Point{
		CPUPlanKnown: true, CPUBudgetEnabled: true, CPUBudget: 8, CPUActiveTokens: 3,
		CPUPeakTokens: 5, CPUAllowance: 4.5, CPUAllowanceSrc: "cgroup",
		CPUAdmissionWaiters: 2, CPUAdmissionTimeouts: 1,
	}
	got := CPUPlanText(p)
	for _, want := range []string{"cpu budget 8", "tokens 3/8", "peak 5", "4.50 cores", "(cgroup)", "queued 2", "timeouts 1"} {
		if !strings.Contains(got, want) {
			t.Fatalf("CPUPlanText = %q, missing %q", got, want)
		}
	}
}

func TestLastEvent(t *testing.T) {
	if _, ok := (&Sampler{}).LastEvent(); ok {
		t.Fatal("LastEvent on an empty window reported one")
	}
	s := NewSampler(2)
	s.PushEvents([]Event{{Seq: 1}, {Seq: 2}})
	ev, ok := s.LastEvent()
	if !ok || ev.Seq != 2 {
		t.Fatalf("LastEvent = %+v,%v, want the newest", ev, ok)
	}
}

func TestPercentileIdxClamps(t *testing.T) {
	if got := percentileIdx(3, 0); got != 0 {
		t.Fatalf("percentileIdx(3, 0) = %d, want 0", got)
	}
	if got := percentileIdx(3, 2); got != 2 {
		t.Fatalf("percentileIdx(3, 2) = %d, want the last index", got)
	}
}

// --- once -----------------------------------------------------------------

// failingWriter fails every write, standing in for a closed output pipe.
type failingWriter struct{ wrote int }

func (w *failingWriter) Write(p []byte) (int, error) {
	w.wrote++
	return 0, errors.New("pipe closed")
}

func fullNodeResponder(cacheHits int64, perModelCacheBytes int64, withEvents bool) func([]string, int) []byte {
	round := 0
	return func(cmd []string, _ int) []byte {
		switch strings.ToUpper(cmd[0]) {
		case "EMB.MODELS":
			return modelsReply([]string{"m", "384"})
		case "EMB.INFO":
			return infoReply(nil, map[string]int64{"requests": int64(round), "cache_max_bytes": perModelCacheBytes})
		case "EMB.STATS":
			round++
			return statsReply(map[string]int64{
				"uptime_secs": int64(round), "total_requests": int64(round),
				"cache_hits": cacheHits, "cpu_user_usec": int64(round) * 1000,
			})
		case "INFO":
			return encodeBulk("gomaxprocs:2\r\n")
		case "MONITOR":
			if !withEvents {
				return encodeArray()
			}
			return encodeArray(encodeArray(
				encodeInt(int64(round)), encodeInt(1_700_000_000_000_000), encodeBulk("m"),
				encodeInt(1), encodeInt(400), encodeInt(0),
			))
		default:
			return encodeError("ERR unknown " + cmd[0])
		}
	}
}

func TestRunOnceReportsDialAndPollFailures(t *testing.T) {
	if err := RunOnce(NewClient("127.0.0.1:1", "", false), time.Millisecond, 1, &bytes.Buffer{}); err == nil {
		t.Fatal("RunOnce accepted an unreachable node")
	}

	_, addr := startScripted(t, func([]string, int) []byte { return []byte("?bad\r\n") })
	err := RunOnce(NewClient(addr, "", false), time.Millisecond, 1, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "poll 1") {
		t.Fatalf("RunOnce poll failure = %v", err)
	}
}

func TestRunOnceReportsAWriteFailure(t *testing.T) {
	_, addr := startScripted(t, fullNodeResponder(0, 0, false))
	err := RunOnce(NewClient(addr, "", false), time.Millisecond, 1, &failingWriter{})
	if err == nil || !strings.Contains(err.Error(), "poll 1") {
		t.Fatalf("RunOnce write failure = %v", err)
	}
}

func TestRunOnceFleetRejectsMismatchedLabels(t *testing.T) {
	if err := RunOnceFleet([]*Client{NewClient("127.0.0.1:1", "", false)}, nil, time.Millisecond, 1, &bytes.Buffer{}); err == nil {
		t.Fatal("RunOnceFleet accepted mismatched clients and labels")
	}
}

func TestRunOnceFleetSkipsAnUnreachableNode(t *testing.T) {
	_, addr := startScripted(t, fullNodeResponder(0, 0, false))
	good := NewClient(addr, "", false)
	bad := NewClient("127.0.0.1:1", "", false)
	var out bytes.Buffer
	if err := RunOnceFleet([]*Client{good, bad}, []string{"good", "bad"}, time.Millisecond, 1, &out); err != nil {
		t.Fatalf("RunOnceFleet: %v", err)
	}
	if !strings.Contains(out.String(), "node:good") || strings.Contains(out.String(), "node:bad") {
		t.Fatalf("fleet line = %q, want only the reachable node", out.String())
	}
}

func TestRunOnceFleetFailsWhenEveryPollFails(t *testing.T) {
	_, addr := startScripted(t, func([]string, int) []byte { return []byte("?bad\r\n") })
	err := RunOnceFleet([]*Client{NewClient(addr, "", false)}, []string{"a"}, time.Millisecond, 1, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no node produced a sample") {
		t.Fatalf("RunOnceFleet = %v, want the no-sample failure", err)
	}
}

func TestRunOnceFleetReportsAWriteFailure(t *testing.T) {
	_, addr := startScripted(t, fullNodeResponder(0, 0, false))
	if err := RunOnceFleet([]*Client{NewClient(addr, "", false)}, []string{"a"}, time.Millisecond, 1, &failingWriter{}); err == nil {
		t.Fatal("RunOnceFleet ignored a write failure")
	}
}

func TestFleetLineOmitsAHitRateWithoutLookups(t *testing.T) {
	_, addrA := startScripted(t, fullNodeResponder(0, 1<<20, false))
	_, addrB := startScripted(t, fullNodeResponder(5, 0, true))
	ca, cb := NewClient(addrA, "", false), NewClient(addrB, "", false)
	var out bytes.Buffer
	if err := RunOnceFleet([]*Client{ca, cb}, []string{"a", "b"}, time.Millisecond, 1, &out); err != nil {
		t.Fatalf("RunOnceFleet: %v", err)
	}
	line := out.String()
	startA := strings.Index(line, "node:a")
	startB := strings.Index(line, "node:b")
	sectionA := line[startA:startB]
	sectionB := line[startB:]
	if strings.Contains(sectionA, "cache_hit_rate") {
		t.Fatalf("node a reported a hit rate with no lookups: %q", sectionA)
	}
	if !strings.Contains(sectionB, "cache_hit_rate") {
		t.Fatalf("node b omitted its hit rate: %q", sectionB)
	}
	if !strings.Contains(sectionB, "lat_p50_us") {
		t.Fatalf("node b omitted its latency with events present: %q", sectionB)
	}
}
