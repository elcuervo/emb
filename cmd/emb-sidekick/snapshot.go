package main

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/elcuervo/emb/internal/embtop"
)

type snapshot struct {
	At    time.Time      `json:"at"`
	Fleet fleetSnapshot  `json:"fleet"`
	Nodes []nodeSnapshot `json:"nodes"`
	Error string         `json:"error"`
}
type fleetSnapshot struct {
	Health      string           `json:"health"`
	Reason      string           `json:"reason"`
	ReqRate     *float64         `json:"req_rate"`
	TokRate     *float64         `json:"tok_rate"`
	ErrRate     *float64         `json:"err_rate,omitempty"`
	P95Us       *int64           `json:"p95_us"`
	Active      *int64           `json:"active,omitempty"`
	Conns       *int64           `json:"conns,omitempty"`
	Headroom    *fleetHeadroom   `json:"headroom,omitempty"`
	Saturation  *fleetSaturation `json:"saturation,omitempty"`
	Skew        *fleetSkew       `json:"skew,omitempty"`
	Bindings    []fleetBinding   `json:"bindings"`
	FirstNode   *fleetFirst      `json:"first_node,omitempty"`
	History     []fleetPoint     `json:"history"`
	Discovered  int              `json:"discovered"`
	ActiveNodes int              `json:"active_nodes"`
	Idle        int              `json:"idle"`
	Orphaned    int              `json:"orphaned"`
	Unreachable int              `json:"unreachable"`
	Stale       int              `json:"stale"`
	Advice      string           `json:"advice"`
}
type fleetHeadroom struct {
	Pct            *float64 `json:"pct,omitempty"`
	MinPct         *float64 `json:"min_pct,omitempty"`
	MinNode        string   `json:"min_node,omitempty"`
	UniformLow     bool     `json:"uniform_low"`
	NodesReporting int      `json:"nodes_reporting"`
}
type fleetSaturation struct {
	AdmissionWaiters  *int64 `json:"admission_waiters,omitempty"`
	AdmissionTimeouts *int64 `json:"admission_timeouts,omitempty"`
	SessionsBusy      *int64 `json:"sessions_busy,omitempty"`
	SessionsTotal     *int64 `json:"sessions_total,omitempty"`
	NodesReporting    int    `json:"nodes_reporting"`
}
type fleetSkew struct {
	Busiest  string   `json:"busiest,omitempty"`
	Ratio    *float64 `json:"ratio,omitempty"`
	MaxShare *float64 `json:"max_share,omitempty"`
	Settled  bool     `json:"settled"`
}
type fleetBinding struct {
	Resource string   `json:"resource"`
	Count    int      `json:"count"`
	Nodes    []string `json:"nodes"`
}
type fleetFirst struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Action string   `json:"action,omitempty"`
	Phase  string   `json:"phase,omitempty"`
	Share  *float64 `json:"share,omitempty"`
}
type fleetPoint struct {
	At               time.Time `json:"at"`
	ReqRate          *float64  `json:"req_rate"`
	TokRate          *float64  `json:"tok_rate"`
	ErrRate          *float64  `json:"err_rate,omitempty"`
	P95Us            *int64    `json:"p95_us"`
	Active           *int64    `json:"active,omitempty"`
	HeadroomPct      *float64  `json:"headroom_pct,omitempty"`
	AdmissionWaiters *int64    `json:"admission_waiters,omitempty"`
	SessionsBusy     *int64    `json:"sessions_busy,omitempty"`
	SessionsTotal    *int64    `json:"sessions_total,omitempty"`
	ImbalanceRatio   *float64  `json:"imbalance_ratio,omitempty"`
}
type nodeSnapshot struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Address     string           `json:"address"`
	State       string           `json:"state"`
	Health      string           `json:"health"`
	Reason      string           `json:"reason"`
	Orphaned    bool             `json:"orphaned"`
	LastOK      *time.Time       `json:"last_ok"`
	Point       *point           `json:"point"`
	History     []point          `json:"history"`
	Models      []modelSnapshot  `json:"models"`
	Events      []eventSnapshot  `json:"events"`
	Diagnostics *nodeDiagnostics `json:"diagnostics,omitempty"`
	HeadroomPct *float64         `json:"headroom_pct,omitempty"`
	Signals     []string         `json:"signals,omitempty"`
	P50Us       *int64           `json:"p50_us"`
	P95Us       *int64           `json:"p95_us"`
	P99Us       *int64           `json:"p99_us"`
	Advice      string           `json:"advice"`
}
type nodeDiagnostics struct {
	CPUBudgetEnabled     *bool    `json:"cpu_budget_enabled,omitempty"`
	CPUPeakTokens        *int64   `json:"cpu_peak_tokens,omitempty"`
	CPUAllowance         *float64 `json:"cpu_allowance,omitempty"`
	CPUAllowanceSrc      string   `json:"cpu_allowance_src,omitempty"`
	CPUAdmissionWaitUs   *int64   `json:"cpu_admission_wait_us,omitempty"`
	CPUAdmissionWaiters  *int64   `json:"cpu_admission_waiters,omitempty"`
	CPUAdmissionTimeouts *int64   `json:"cpu_admission_timeouts,omitempty"`
	CPUThrottlePeriods   *int64   `json:"cpu_throttle_periods,omitempty"`
	CPUThrottledPeriods  *int64   `json:"cpu_throttled_periods,omitempty"`
	CPUThrottleUs        *int64   `json:"cpu_throttle_us,omitempty"`
	CPUStealUs           *int64   `json:"cpu_steal_us,omitempty"`

	CacheBytes                *int64 `json:"cache_bytes,omitempty"`
	CacheRestoreLimitBytes    *int64 `json:"cache_restore_limit_bytes,omitempty"`
	CacheRestoreHeadroomBytes *int64 `json:"cache_restore_headroom_bytes,omitempty"`
	CacheRestoreSkipped       *int64 `json:"cache_restore_skipped,omitempty"`

	TruncatedTexts  *int64 `json:"truncated_texts,omitempty"`
	TruncatedPairs  *int64 `json:"truncated_pairs,omitempty"`
	TruncatedImages *int64 `json:"truncated_images,omitempty"`
	TruncatedWindow *int64 `json:"truncated_window,omitempty"`

	CachedPct          *float64 `json:"cached_pct,omitempty"`
	CachedRequests     *int     `json:"cached_requests,omitempty"`
	ReranRequests      *int     `json:"reran_requests,omitempty"`
	AttributedRequests *int     `json:"attributed_requests,omitempty"`
	TotalPathRequests  *int     `json:"total_path_requests,omitempty"`

	UncachedP50Us *int64 `json:"uncached_p50_us,omitempty"`
	UncachedP95Us *int64 `json:"uncached_p95_us,omitempty"`
	UncachedP99Us *int64 `json:"uncached_p99_us,omitempty"`
	UncachedN     *int64 `json:"uncached_n,omitempty"`
}
type point struct {
	At              time.Time `json:"at"`
	ReqRate         *float64  `json:"req_rate"`
	TokRate         *float64  `json:"tok_rate"`
	ErrRate         *float64  `json:"err_rate"`
	Active          int64     `json:"active"`
	Conns           int64     `json:"conns"`
	MemMB           int64     `json:"mem_mb"`
	CPUPct          *float64  `json:"cpu_pct"`
	CacheHitRate    *float64  `json:"cache_hit_rate"`
	CacheHitPS      *float64  `json:"cache_hit_ps"`
	CacheMissPS     *float64  `json:"cache_miss_ps"`
	CacheEvictPS    *float64  `json:"cache_evict_ps"`
	UptimeSecs      int64     `json:"uptime_secs"`
	CPUBudget       *int64    `json:"cpu_budget"`
	CPUActiveTokens *int64    `json:"cpu_active_tokens"`
	CPUPlanKnown    bool      `json:"cpu_plan_known"`
}
type modelSnapshot struct {
	Name         string            `json:"name"`
	Status       string            `json:"status"`
	Dim          int               `json:"dim"`
	Pooling      string            `json:"pooling"`
	Quantization string            `json:"quantization"`
	Point        *modelPoint       `json:"point"`
	History      []modelPoint      `json:"history"`
	Diagnostics  *modelDiagnostics `json:"diagnostics,omitempty"`
	P50Us        *int64            `json:"p50_us"`
	P95Us        *int64            `json:"p95_us"`
	P99Us        *int64            `json:"p99_us"`
	Advice       string            `json:"advice"`
}
type modelDiagnostics struct {
	CacheEntries        *int64 `json:"cache_entries,omitempty"`
	CacheBytes          *int64 `json:"cache_bytes,omitempty"`
	CacheMaxBytes       *int64 `json:"cache_max_bytes,omitempty"`
	CachedReqs          *int64 `json:"cached_reqs,omitempty"`
	CacheMisses         *int64 `json:"cache_misses,omitempty"`
	CacheEvictions      *int64 `json:"cache_evictions,omitempty"`
	Runs                *int64 `json:"runs,omitempty"`
	DispatchWaitMeanUs  *int64 `json:"dispatch_wait_mean_us,omitempty"`
	AdmissionWaitMeanUs *int64 `json:"admission_wait_mean_us,omitempty"`
	RunMeanUs           *int64 `json:"run_mean_us,omitempty"`
}
type modelPoint struct {
	At              time.Time `json:"at"`
	ReqRate         *float64  `json:"req_rate"`
	TokRate         *float64  `json:"tok_rate"`
	ErrRate         *float64  `json:"err_rate"`
	AvgLatencyUs    *int64    `json:"avg_latency_us"`
	CacheHitRate    *float64  `json:"cache_hit_rate"`
	Stale           bool      `json:"stale"`
	Runs            *int64    `json:"runs"`
	DispatchWaitUs  *int64    `json:"dispatch_wait_us"`
	AdmissionWaitUs *int64    `json:"admission_wait_us"`
	RunUs           *int64    `json:"run_us"`
	SessionsBusy    *int64    `json:"sessions_busy"`
	SessionsTotal   *int64    `json:"sessions_total"`
}
type eventSnapshot struct {
	AtUs         int64  `json:"at_us"`
	Model        string `json:"model"`
	Texts        *int   `json:"texts,omitempty"`
	LatencyUs    int64  `json:"latency_us"`
	Error        bool   `json:"error"`
	CachedTexts  *int   `json:"cached_texts"`
	Attributed   bool   `json:"attributed"`
	PreprocessUs *int64 `json:"preprocess_us,omitempty"`
	DispatchUs   *int64 `json:"dispatch_us"`
	AdmitUs      *int64 `json:"admit_us"`
	RunUs        *int64 `json:"run_us"`
}

func healthName(status embtop.HealthStatus) string {
	return strings.ToLower(strings.ReplaceAll(status.String(), " ", "_"))
}

func pointOf(p embtop.Point, measured bool, hasCache bool) point {
	out := point{At: p.At, Active: p.Active, Conns: p.Conns, MemMB: p.MemMB, UptimeSecs: p.UptimeSecs, CPUPlanKnown: p.CPUPlanKnown}
	if measured {
		out.ReqRate, out.TokRate, out.ErrRate = &p.ReqRate, &p.TokRate, &p.ErrRate
		cpu := p.CPUPercent / float64(embtop.NodeParallelism(p.GoMaxProcs))
		out.CPUPct = &cpu
		if hasCache {
			out.CacheHitPS, out.CacheMissPS, out.CacheEvictPS = &p.CacheHitPS, &p.CacheMissPS, &p.CacheEvictPS
		}
	}
	if hasCache && p.CacheHits+p.CacheMisses > 0 {
		out.CacheHitRate = &p.CacheHitRate
	}
	if p.CPUPlanKnown {
		out.CPUBudget, out.CPUActiveTokens = &p.CPUBudget, &p.CPUActiveTokens
	}
	return out
}
func modelPointOf(p embtop.ModelPoint, measured, hasCache bool) modelPoint {
	out := modelPoint{At: p.At, Stale: p.Stale}
	if measured && !p.Stale {
		out.ReqRate, out.TokRate, out.ErrRate = &p.ReqRate, &p.TokRate, &p.ErrRate
	}
	if p.Requests > 0 && p.AvgLatencyUs > 0 {
		out.AvgLatencyUs = &p.AvgLatencyUs
	}
	if hasCache && p.CachedReqs+p.CacheMisses > 0 {
		out.CacheHitRate = &p.CacheHitRate
	}
	if p.PhasesKnown {
		out.Runs, out.DispatchWaitUs, out.AdmissionWaitUs, out.RunUs = &p.Runs, &p.DispatchWaitUs, &p.AdmissionWaitUs, &p.RunUs
		out.SessionsBusy, out.SessionsTotal = &p.SessionsBusy, &p.SessionsTotal
	}
	return out
}
func eventOf(e embtop.Event) eventSnapshot {
	out := eventSnapshot{AtUs: e.AtUs, Model: e.Model, LatencyUs: e.LatencyUs, Error: e.Err, Attributed: e.Attributed}
	if e.Texts > 0 {
		out.Texts = &e.Texts
	}
	if e.PreprocessUs > 0 {
		out.PreprocessUs = &e.PreprocessUs
	}
	if e.Attributed {
		out.CachedTexts, out.DispatchUs, out.AdmitUs, out.RunUs = &e.CachedTexts, &e.DispatchUs, &e.AdmitUs, &e.RunUs
	}
	return out
}

// flooredDelta is cur-prev floored at zero: a counter that reset must not read
// as a negative window.
func flooredDelta(prev, cur int64) int64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}
func percentiles(events []int64) *int64 {
	if len(events) == 0 {
		return nil
	}
	sort.Slice(events, func(i, j int) bool { return events[i] < events[j] })
	return &events[(len(events)*95+99)/100-1]
}

// nodeDiagnosticsOf projects the latest-only node evidence: gate and host
// pressure, cache occupancy and restore headroom, truncation counts, and the
// cached-versus-run latency split. Every block appears only when the node
// reported its counters, so an older server reads unavailable, not zero.
func nodeDiagnosticsOf(p embtop.Point, hist []embtop.Point, hasCache bool, paths embtop.PathCounts, p50, p95, p99 int64, uncachedN int, uncachedOK bool) *nodeDiagnostics {
	d := &nodeDiagnostics{}
	present := false
	if p.CPUPlanKnown {
		d.CPUBudgetEnabled, d.CPUPeakTokens = &p.CPUBudgetEnabled, &p.CPUPeakTokens
		if p.CPUAllowance > 0 {
			d.CPUAllowance = &p.CPUAllowance
		}
		d.CPUAllowanceSrc = p.CPUAllowanceSrc
		present = true
	}
	if p.CPUAdmissionKnown {
		timeouts := int64(0)
		if len(hist) >= 2 {
			timeouts = flooredDelta(hist[0].CPUAdmissionTimeouts, p.CPUAdmissionTimeouts)
		}
		d.CPUAdmissionWaitUs, d.CPUAdmissionWaiters, d.CPUAdmissionTimeouts =
			&p.CPUAdmissionWaitUs, &p.CPUAdmissionWaiters, &timeouts
		present = true
	}
	if p.CPUThrottlePeriods > 0 {
		d.CPUThrottlePeriods = &p.CPUThrottlePeriods
		present = true
	}
	if p.CPUThrottledPeriods > 0 {
		d.CPUThrottledPeriods = &p.CPUThrottledPeriods
		present = true
	}
	if p.CPUThrottleUsec > 0 {
		d.CPUThrottleUs = &p.CPUThrottleUsec
		present = true
	}
	if p.CPUStealUsec > 0 {
		d.CPUStealUs = &p.CPUStealUsec
		present = true
	}
	if hasCache {
		d.CacheBytes = &p.CacheBytes
		present = true
	}
	if p.CacheRestoreLimitBytes > 0 {
		d.CacheRestoreLimitBytes = &p.CacheRestoreLimitBytes
		d.CacheRestoreHeadroomBytes = &p.CacheRestoreHeadroomBytes
		d.CacheRestoreSkipped = &p.CacheRestoreSkippedMemory
		present = true
	}
	var window int64
	if len(hist) >= 2 {
		first, last := hist[0], hist[len(hist)-1]
		window = flooredDelta(first.TruncatedTexts, last.TruncatedTexts) +
			flooredDelta(first.TruncatedPairs, last.TruncatedPairs) +
			flooredDelta(first.TruncatedImages, last.TruncatedImages)
	}
	if p.TruncatedTexts > 0 || p.TruncatedPairs > 0 || p.TruncatedImages > 0 || window > 0 {
		d.TruncatedTexts, d.TruncatedPairs, d.TruncatedImages = &p.TruncatedTexts, &p.TruncatedPairs, &p.TruncatedImages
		d.TruncatedWindow = &window
		present = true
	}
	if paths.Attributed > 0 {
		pct := paths.Share()
		cached, reran, attributed, total := paths.Cached, paths.Reran, paths.Attributed, paths.Total
		d.CachedPct = &pct
		d.CachedRequests, d.ReranRequests, d.AttributedRequests, d.TotalPathRequests = &cached, &reran, &attributed, &total
		present = true
	}
	if uncachedOK {
		p50c, p95c, p99c, nc := p50, p95, p99, int64(uncachedN)
		d.UncachedP50Us, d.UncachedP95Us, d.UncachedP99Us, d.UncachedN = &p50c, &p95c, &p99c, &nc
		present = true
	}
	if !present {
		return nil
	}
	return d
}

func (m *monitor) nodeView(n *node, now time.Time) (nodeSnapshot, embtop.FleetNodeInput) {
	name := n.name
	if name == "" {
		name = n.address
	}
	v := nodeSnapshot{ID: n.id, Name: name, Address: n.address, State: "starting", Health: "no_data", Orphaned: !n.resolved,
		History: make([]point, 0), Models: make([]modelSnapshot, 0), Events: make([]eventSnapshot, 0)}
	if !n.lastOK.IsZero() {
		v.LastOK = &n.lastOK
	}
	n.sampler.TrimEventsSince(now.Add(-historyPoints * pollEvery))
	p, hist, models := n.sampler.Snapshot()
	current := n.reachable && !n.lastOK.IsZero() && now.Sub(n.lastOK) <= 2*pollEvery
	switch {
	case n.failure == "authentication rejected":
		v.State = "auth_failed"
		v.Reason = n.failure
	case !n.lastOK.IsZero() && !current && now.Sub(n.lastOK) <= 10*pollEvery:
		v.State = "stale"
		v.Reason = n.failure
	case !n.unreachableSince.IsZero() || !n.lastOK.IsZero() && !current:
		v.State = "disconnected"
		v.Reason = n.failure
	case current && len(hist) >= 2 && p.ReqRate <= 0 && p.TokRate <= 0:
		v.State = "idle"
	case current:
		v.State = "connected"
	}
	if v.State == "stale" && v.Reason == "" {
		v.Reason = "Sample overdue"
	}
	if v.State == "disconnected" && v.Reason == "" {
		v.Reason = "No recent sample"
	}
	if v.State == "starting" {
		v.Reason = "Waiting for first sample"
	}
	if v.State == "idle" {
		v.Reason = "Connected; no recent traffic"
	}
	if v.State == "connected" {
		v.Reason = "Connected"
	}
	if v.Orphaned && current {
		v.Reason = "Answering but absent from DNS"
	}
	if n.failure == "TLS verification failed" {
		v.Reason = n.failure
	}
	rawModels := n.sampler.RawModels()
	hasCache := p.CacheHits+p.CacheMisses > 0
	for _, ms := range rawModels {
		if ms.CacheMaxBytes > 0 {
			hasCache = true
			break
		}
	}
	for i, past := range hist {
		v.History = append(v.History, pointOf(past, i > 0 || len(hist) == historyPoints, hasCache))
	}
	if current && len(v.History) > 0 {
		v.Point = &v.History[len(v.History)-1]
	}
	if p50, p95, p99, ok := n.sampler.Latency(); ok {
		v.P50Us, v.P95Us, v.P99Us = &p50, &p95, &p99
	}
	input := embtop.HealthInput{Connected: current, Polls: n.samples, CPUPct: p.CPUPercent / float64(embtop.NodeParallelism(p.GoMaxProcs)), HasCache: hasCache, CachePct: p.CacheHitRate, BaselineUs: n.p95Base}
	if p.ReqRate > 0 {
		input.ErrRatio = p.ErrRate / p.ReqRate
	}
	if v.P95Us != nil {
		input.P95Us = *v.P95Us
	}
	status, signals := embtop.Health(input)
	if v.State == "auth_failed" || v.State == "disconnected" {
		status = embtop.HealthCritical
	}
	if v.State == "stale" || v.Orphaned && current {
		if status < embtop.HealthDegraded {
			status = embtop.HealthDegraded
		}
	}
	v.Health = healthName(status)
	for _, sig := range signals {
		v.Signals = append(v.Signals, sig.Text)
	}
	if current && status >= embtop.HealthDegraded {
		for _, sig := range signals {
			if sig.Driving && sig.Level == status {
				v.Reason = sig.Text
				break
			}
		}
	}
	if p.CPUPlanKnown && p.CPUBudget > 0 {
		headroom := (1 - float64(p.CPUActiveTokens)/float64(p.CPUBudget)) * 100
		v.HeadroomPct = &headroom
	}
	uncached50, uncached95, uncached99, uncachedN, uncachedOK := n.sampler.UncachedLatency()
	v.Diagnostics = nodeDiagnosticsOf(p, hist, hasCache, n.sampler.PathCounts(), uncached50, uncached95, uncached99, uncachedN, uncachedOK)
	for _, modelName := range n.modelOrder {
		model, loaded := n.models[modelName]
		if !loaded {
			continue
		}
		ms := rawModels[model.Name]
		mv := modelSnapshot{Name: model.Name, Status: model.Status, Dim: model.Dim, History: make([]modelPoint, 0)}
		if ms != nil {
			mv.Pooling, mv.Quantization = ms.Pooling, ms.Quantization
		}
		for i, past := range models[model.Name] {
			mv.History = append(mv.History, modelPointOf(past, i > 0 || len(models[model.Name]) == historyPoints, ms != nil && ms.CacheMaxBytes > 0))
		}
		if current && len(mv.History) > 0 {
			mv.Point = &mv.History[len(mv.History)-1]
		}
		if modelHist := models[model.Name]; len(modelHist) > 0 {
			last := modelHist[len(modelHist)-1]
			md := &modelDiagnostics{}
			mpresent := false
			if ms != nil && ms.CacheMaxBytes > 0 {
				entries, cached, misses, evictions := last.CacheEntries, last.CachedReqs, last.CacheMisses, last.CacheEvictions
				cur, max := ms.CacheCurBytes, ms.CacheMaxBytes
				md.CacheEntries, md.CachedReqs, md.CacheMisses, md.CacheEvictions = &entries, &cached, &misses, &evictions
				md.CacheBytes, md.CacheMaxBytes = &cur, &max
				mpresent = true
			}
			if last.PhasesKnown {
				runs := last.Runs
				md.Runs = &runs
				mpresent = true
				if runs > 0 {
					dispatch, admission, run := last.DispatchWaitUs/runs, last.AdmissionWaitUs/runs, last.RunUs/runs
					md.DispatchWaitMeanUs, md.AdmissionWaitMeanUs, md.RunMeanUs = &dispatch, &admission, &run
				}
			}
			if mpresent {
				mv.Diagnostics = md
			}
		}
		if p50, p95, p99, ok := n.sampler.ModelLatency(model.Name); ok {
			mv.P50Us, mv.P95Us, mv.P99Us = &p50, &p95, &p99
		}
		v.Models = append(v.Models, mv)
	}
	events := n.sampler.Events
	if len(events) > 128 {
		events = events[len(events)-128:]
	}
	for _, e := range events {
		v.Events = append(v.Events, eventOf(e))
	}
	if current {
		v.Advice = embtop.AdviceText(embtop.Advise(embtop.SamplerAdviceInput(n.sampler)))
		if v.Advice == "" {
			v.Advice = embtop.RecommendNode(hist).Text
		}
	}
	return v, embtop.FleetNodeInput{Label: name, Health: input, ReqRate: p.ReqRate, Idle: v.State == "idle", Orphaned: !n.resolved, Unreachable: !n.reachable && !n.unreachableSince.IsZero(), UptimeSecs: p.UptimeSecs, HasCache: hasCache, CachePct: p.CacheHitRate}
}

func (m *monitor) buildSnapshot() snapshot {
	now := m.now()
	s := snapshot{At: now, Nodes: make([]nodeSnapshot, 0, len(m.nodes)), Error: m.resolveError}
	f := fleetSnapshot{History: append([]fleetPoint(nil), m.fleetHistory...), Bindings: make([]fleetBinding, 0)}
	var total embtop.FleetTotals
	measuredRates, anyReachable := false, false
	inputs := make([]embtop.FleetNodeInput, 0, len(m.nodes))
	recs := make([]embtop.FleetNodeRecInput, 0, len(m.nodes))
	var latencies []int64
	ids := make(map[string]string, len(m.nodes))
	type nodeStat struct {
		name    string
		rate    float64
		samples int
	}
	stats := make([]nodeStat, 0, len(m.nodes))
	kindIndex := map[string]int{}
	var minHeadroom *float64
	minNode := ""
	headroomNodes := 0
	var waiters, timeouts, busy, sessions int64
	admissionNodes, sessionNodes, saturationNodes := 0, 0, 0
	for _, n := range m.nodes {
		v, in := m.nodeView(n, now)
		s.Nodes = append(s.Nodes, v)
		inputs = append(inputs, in)
		ids[v.Name] = v.ID
		if n.resolved {
			f.Discovered++
		} else {
			f.Orphaned++
		}
		if v.State == "idle" {
			f.Idle++
		}
		if v.State == "connected" {
			f.ActiveNodes++
		}
		if !n.reachable {
			f.Unreachable++
		} else if v.State == "stale" {
			f.Stale++
		}
		reachable := v.State == "connected" || v.State == "idle"
		total.Add(n.sampler.Latest, reachable)
		if !reachable {
			continue
		}
		anyReachable = true
		p := n.sampler.Latest
		stats = append(stats, nodeStat{name: v.Name, rate: p.ReqRate, samples: n.samples})
		if n.samples >= 2 {
			measuredRates = true
		}
		if v.HeadroomPct != nil {
			headroomNodes++
			if minHeadroom == nil || *v.HeadroomPct < *minHeadroom {
				minHeadroom, minNode = v.HeadroomPct, v.Name
			}
		}
		reported := false
		if p.CPUAdmissionKnown {
			waiters += p.CPUAdmissionWaiters
			if window := n.sampler.Window; len(window) >= 2 {
				timeouts += flooredDelta(window[0].CPUAdmissionTimeouts, window[len(window)-1].CPUAdmissionTimeouts)
			}
			admissionNodes++
			reported = true
		}
		sessionReported := false
		for _, mp := range n.sampler.LatestModels {
			if mp.PhasesKnown {
				busy += mp.SessionsBusy
				sessions += mp.SessionsTotal
				sessionReported = true
			}
		}
		if sessionReported {
			sessionNodes++
			reported = true
		}
		if reported {
			saturationNodes++
		}
		recs = append(recs, embtop.SamplerFleetRecInput(v.Name, n.sampler))
		for _, e := range n.sampler.Events {
			if !e.Err && e.LatencyUs > 0 {
				latencies = append(latencies, e.LatencyUs)
			}
		}
		if r := embtop.RecommendNode(n.sampler.Window); !r.Empty() {
			if i, ok := kindIndex[r.Kind]; ok {
				f.Bindings[i].Count++
				f.Bindings[i].Nodes = append(f.Bindings[i].Nodes, v.Name)
			} else {
				kindIndex[r.Kind] = len(f.Bindings)
				f.Bindings = append(f.Bindings, fleetBinding{Resource: r.Kind, Count: 1, Nodes: []string{v.Name}})
			}
		}
	}
	if measuredRates {
		f.ReqRate, f.TokRate, f.ErrRate = &total.ReqRate, &total.TokRate, &total.ErrRate
	}
	if anyReachable {
		f.Active, f.Conns = &total.Active, &total.Conns
	}
	if pct, uniform, known := embtop.FleetCPUHeadroom(recs); known {
		headroom := &fleetHeadroom{Pct: &pct, UniformLow: uniform, NodesReporting: headroomNodes}
		if minHeadroom != nil {
			headroom.MinPct, headroom.MinNode = minHeadroom, minNode
		}
		f.Headroom = headroom
	}
	if saturationNodes > 0 {
		sat := &fleetSaturation{NodesReporting: saturationNodes}
		if admissionNodes > 0 {
			w, t := waiters, timeouts
			sat.AdmissionWaiters, sat.AdmissionTimeouts = &w, &t
		}
		if sessionNodes > 0 {
			b, st := busy, sessions
			sat.SessionsBusy, sat.SessionsTotal = &b, &st
		}
		f.Saturation = sat
	}
	settled := len(stats) > 0
	var fleetRate float64
	active := 0
	for _, st := range stats {
		if st.samples < 2 {
			settled = false
		}
		fleetRate += st.rate
		if st.rate > 0 {
			active++
		}
	}
	settled = settled && fleetRate > 0 && active >= 2
	if len(stats) > 0 {
		skew := &fleetSkew{Settled: settled}
		if settled {
			mean := fleetRate / float64(active)
			busiest, maxRate := "", 0.0
			for _, st := range stats {
				if st.rate > maxRate {
					busiest, maxRate = st.name, st.rate
				}
			}
			ratio, share := maxRate/mean, maxRate/fleetRate
			skew.Busiest, skew.Ratio, skew.MaxShare = busiest, &ratio, &share
		}
		f.Skew = skew
	}
	f.P95Us = percentiles(latencies)
	status, signals := embtop.FleetHealth(inputs)
	f.Health = healthName(status)
	switch {
	case len(signals) > 0:
		f.Reason = signals[0].Text
	case status == embtop.HealthNoData:
		f.Reason = "Waiting for node samples"
	default:
		f.Reason = "All nodes responding"
	}
	rec := embtop.RecommendFleet(recs)
	f.Advice = rec.Text
	if rec.First != "" {
		if id, ok := ids[rec.First]; ok {
			first := &fleetFirst{ID: id, Name: rec.First, Action: rec.Action, Phase: string(rec.Phase)}
			if rec.Share > 0 {
				first.Share = &rec.Share
			}
			f.FirstNode = first
		}
	}
	s.Fleet = f
	return s
}

func (m *monitor) publish() { m.publishSnapshot(m.buildSnapshot()) }

func (m *monitor) record() {
	s := m.buildSnapshot()
	pt := fleetPoint{At: s.At, ReqRate: s.Fleet.ReqRate, TokRate: s.Fleet.TokRate, P95Us: s.Fleet.P95Us,
		ErrRate: s.Fleet.ErrRate, Active: s.Fleet.Active}
	if s.Fleet.Headroom != nil {
		pt.HeadroomPct = s.Fleet.Headroom.Pct
	}
	if s.Fleet.Saturation != nil {
		pt.AdmissionWaiters = s.Fleet.Saturation.AdmissionWaiters
		pt.SessionsBusy = s.Fleet.Saturation.SessionsBusy
		pt.SessionsTotal = s.Fleet.Saturation.SessionsTotal
	}
	if s.Fleet.Skew != nil {
		pt.ImbalanceRatio = s.Fleet.Skew.Ratio
	}
	m.fleetHistory = append(m.fleetHistory, pt)
	if len(m.fleetHistory) > historyPoints {
		m.fleetHistory = m.fleetHistory[len(m.fleetHistory)-historyPoints:]
	}
	s.Fleet.History = append([]fleetPoint(nil), m.fleetHistory...)
	m.publishSnapshot(s)
}

const maxFrameBytes = 8 << 20

func (m *monitor) publishSnapshot(s snapshot) { m.storeSnapshot(s, true) }

// refreshLatest keeps GET /api/snapshot current without pushing a stream frame:
// every connected viewer rebuilds its whole view per frame, so the stream is one
// frame per second and poll results only refresh the retained snapshot.
func (m *monitor) refreshLatest() { m.storeSnapshot(m.buildSnapshot(), false) }

func (m *monitor) storeSnapshot(s snapshot, fanout bool) {
	data, err := json.Marshal(s)
	if err != nil {
		return
	}
	for len(data) > maxFrameBytes {
		shortened := false
		shrink := func(n int) int {
			if n < 2 {
				return n
			}
			return n / 2
		}
		if n := len(s.Fleet.History); n > 1 {
			s.Fleet.History = s.Fleet.History[shrink(n):]
			shortened = true
		}
		for i := range s.Nodes {
			node := &s.Nodes[i]
			if n := len(node.History); n > 1 {
				node.History = node.History[shrink(n):]
				shortened = true
			}
			if n := len(node.Events); n > 1 {
				node.Events = node.Events[shrink(n):]
				shortened = true
			}
			for j := range node.Models {
				model := &node.Models[j]
				if n := len(model.History); n > 1 {
					model.History = model.History[shrink(n):]
					shortened = true
				}
			}
		}
		if !shortened {
			s = snapshot{At: s.At, Fleet: fleetSnapshot{Health: "critical", Reason: "Snapshot exceeds frame limit", History: []fleetPoint{}}, Nodes: []nodeSnapshot{}, Error: "Snapshot exceeds frame limit"}
		}
		data, err = json.Marshal(s)
		if err != nil {
			return
		}
	}
	m.mu.Lock()
	m.latest = data
	if !fanout {
		m.mu.Unlock()
		return
	}
	for ch := range m.viewers {
		select {
		case ch <- data:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- data:
			default:
			}
		}
	}
	m.mu.Unlock()
}
