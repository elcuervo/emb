package server

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/registry"
)

// cacheHitRate formats hits/(hits+misses) as "%.1f%%"; 0.0% when there is no
// cache activity. Shared semantics with EMB.INFO's cache_hit_rate.
func cacheHitRate(hits, misses int64) string {
	total := hits + misses
	if total <= 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(hits)/float64(total)*100)
}

// infoSnapshot is the immutable view the INFO builder renders. One snapshot
// struct feeds both the sectioned INFO and (via its fields) the existing
// EMB.STATS array writer, so the two cannot drift.
type infoSnapshot struct {
	version             string
	uptime              int
	process             int
	panics              int64
	totalReq            int64
	totalTok            int64
	totalErr            int64
	models              int
	active              int64
	cache               *CacheStats // nil when the cache is disabled at boot
	snapshot            *SnapshotStatus
	cacheFile           string
	cacheSave           string
	cacheSaveRate       string
	cacheLoad           bool
	cacheSaveOnShutdown bool
	byModel             []modelInfoLine
	// res holds the live process resource sample (memory/CPU/goroutines).
	res resourceStats
	// netIn/netOut are aggregate RESP bytes received/sent since start.
	netIn  uint64
	netOut uint64
	// shutdownInMillis is the grace deadline minus now; -1 when no grace runs.
	shutdownInMillis int64
	// hidePaths drops the two filesystem-path fields from the Cache section:
	// INFO is auth-exempt, so an unauthenticated probe must not read them.
	hidePaths bool
}

// resourceStats is one snapshot of the process resource samplers, gathered
// atomically-ish for a single INFO/EMB.STATS render so the sections agree.
type resourceStats struct {
	rssBytes    uint64
	heapBytes   uint64
	totalSysMem uint64
	goroutines  int64
	cpuUserUsec uint64
	cpuSysUsec  uint64
}

// resourceStats samples the live process resource usage. rssBytes is the
// resident set (incl. CGo/ONNX allocations); on platforms without an RSS
// source it falls back to the Go heap (registry.CurrentMemoryUsage semantics).
func (s *Server) resourceStats() resourceStats {
	rss, _ := registry.CurrentMemoryUsage()
	cpuUserUsec, cpuSysUsec := registry.ProcessCPUTimes()
	return resourceStats{
		rssBytes:    rss,
		heapBytes:   registry.HeapInUseBytes(),
		totalSysMem: registry.TotalSystemMemory(),
		goroutines:  registry.NumGoroutines(),
		cpuUserUsec: cpuUserUsec,
		cpuSysUsec:  cpuSysUsec,
	}
}

// modelInfoLine is one row of the Keyspace section (per-loaded-model cache
// activity). Cache activity absent for a model renders as zeros. req/tok/errs
// carry the per-model inference counters so the telemetry exporter can reuse
// this aggregation instead of re-gathering them; the timing/session fields do
// the same for the embedding and scripted paths.
type modelInfoLine struct {
	name               string
	dim                int
	hits, misses       int64
	evictions, entries int64
	req, tok, errs     int64
	// hasPool is false for models with no loaded embedding pool, whose timing
	// and session counters are not measured at all.
	hasPool           bool
	dispatchWaitUs    int64
	admissionWaitUs   int64
	runUs             int64
	runs              int64
	sessionsBusy      int64
	sessionsTotal     int64
	paddingEfficiency float64
	// scripted-evaluation counters, separate from the embedding path.
	scriptDispatchWaitUs int64
	scriptRunUs          int64
	scriptRuns           int64
}

// infoSnapshot gathers the server's current statistics under one consistent
// view: pool stats aggregated across loaded models (guarding nil pools like
// handleSTATS does), plus cache stats with per-model breakdown.
func (s *Server) infoSnapshot() infoSnapshot {
	models := s.reg.List()
	names := make([]string, 0, len(models))
	byName := make(map[string]*registryEntrySnapshot, len(models))
	for _, m := range models {
		names = append(names, m.Name)
		res := &registryEntrySnapshot{dim: m.Dim}
		if pool := m.LoadedPool(); pool != nil {
			st := pool.Stats()
			res.req, res.tok, res.err = st.Requests, st.Tokens, st.Errors
			res.hasPool = true
			res.dispatchWaitUs = st.DispatchWaitUs
			res.admissionWaitUs = st.AdmissionWaitUs
			res.runUs = st.RunUs
			res.runs = st.Runs
			res.sessionsBusy = st.SessionsBusy
			res.sessionsTotal = st.SessionsTotal
			res.paddingEfficiency = st.PaddingEfficiency
		}
		res.scriptDispatchWaitUs, res.scriptRunUs, res.scriptRuns, _ = m.ScriptDispatch()
		byName[m.Name] = res
	}
	sort.Strings(names)

	var cacheStats *CacheStats
	var perModel map[string]CacheModelStats
	if s.cache != nil {
		cs := s.cache.Stats()
		cacheStats = &cs
		perModel = cs.ByModel
	}
	var snapshotStatus *SnapshotStatus
	s.persistenceMu.RLock()
	cacheFile, cacheSave, cacheSaveRate := s.cacheFile, s.cacheSave, s.cacheSaveRateLimit
	cacheLoad := s.cacheLoad
	cacheSaveOnShutdown := s.cacheSaveOnShutdown
	coordinator := s.snapshot
	s.persistenceMu.RUnlock()
	if coordinator != nil {
		status := coordinator.Status()
		snapshotStatus = &status
	}

	lines := make([]modelInfoLine, 0, len(names))
	var totalReq, totalTok int64
	for _, name := range names {
		res := byName[name]
		totalReq += res.req
		totalTok += res.tok
		var c CacheModelStats
		if perModel != nil {
			if v, ok := perModel[name]; ok {
				c = v
			}
		}
		lines = append(lines, modelInfoLine{
			name:      name,
			dim:       res.dim,
			hits:      c.Hits,
			misses:    c.Misses,
			evictions: c.Evictions,
			entries:   c.Entries,
			req:       res.req,
			tok:       res.tok,
			errs:      res.err,

			hasPool:           res.hasPool,
			dispatchWaitUs:    res.dispatchWaitUs,
			admissionWaitUs:   res.admissionWaitUs,
			runUs:             res.runUs,
			runs:              res.runs,
			sessionsBusy:      res.sessionsBusy,
			sessionsTotal:     res.sessionsTotal,
			paddingEfficiency: res.paddingEfficiency,

			scriptDispatchWaitUs: res.scriptDispatchWaitUs,
			scriptRunUs:          res.scriptRunUs,
			scriptRuns:           res.scriptRuns,
		})
	}

	return infoSnapshot{
		version:             s.version,
		uptime:              int(time.Since(s.started).Seconds()),
		process:             os.Getpid(),
		panics:              s.panics.Load(),
		totalReq:            totalReq,
		totalTok:            totalTok,
		totalErr:            s.reg.TotalErrors(),
		models:              len(models),
		active:              s.activeReqs.Load(),
		cache:               cacheStats,
		snapshot:            snapshotStatus,
		cacheFile:           cacheFile,
		cacheSave:           cacheSave,
		cacheSaveRate:       cacheSaveRate,
		cacheLoad:           cacheLoad,
		cacheSaveOnShutdown: cacheSaveOnShutdown,
		byModel:             lines,
		res:                 s.resourceStats(),
		netIn:               s.netIn.Load(),
		netOut:              s.netOut.Load(),
		shutdownInMillis:    s.shutdownCountdown(),
	}
}

// shutdownCountdown reports the grace deadline minus now in integer
// milliseconds, as Redis computes shutdown_in_milliseconds; -1 when no grace
// runs.
func (s *Server) shutdownCountdown() int64 {
	deadline := s.graceDeadline.Load()
	if deadline == 0 {
		return -1
	}
	ms := time.Until(time.Unix(0, deadline)).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

// registryEntrySnapshot is a lightweight per-model view used while assembling
// the snapshot (avoids keeping registry references past the gather).
type registryEntrySnapshot struct {
	dim      int
	req, tok int64
	err      int64
	// Embedding-pool timing and session counters; hasPool is false when the
	// model has no loaded pool, in which case the rest stay zero.
	hasPool           bool
	dispatchWaitUs    int64
	admissionWaitUs   int64
	runUs             int64
	runs              int64
	sessionsBusy      int64
	sessionsTotal     int64
	paddingEfficiency float64
	// Scripted-evaluation counters, measured independently of the pool.
	scriptDispatchWaitUs int64
	scriptRunUs          int64
	scriptRuns           int64
}

// buildInfoSections renders Redis-format INFO sections. An empty `which`
// selects all sections; named sections select subsets (case-insensitive);
// unknown names contribute nothing. Section order is fixed.
func buildInfoSections(which []string, snap infoSnapshot) string {
	selected := map[string]bool{}
	if len(which) == 0 {
		selected = map[string]bool{"server": true, "cache": true, "keyspace": true, "stats": true, "memory": true, "cpu": true, "clients": true}
	} else {
		for _, w := range which {
			selected[strings.ToLower(w)] = true
		}
	}

	var b strings.Builder
	if selected["server"] {
		b.WriteString("# Server\r\n")
		fmt.Fprintf(&b, "redis_version:%s\r\n", snap.version)
		fmt.Fprintf(&b, "emb_version:%s\r\n", snap.version)
		fmt.Fprintf(&b, "uptime_secs:%d\r\n", snap.uptime)
		fmt.Fprintf(&b, "process_id:%d\r\n", snap.process)
		fmt.Fprintf(&b, "panics:%d\r\n", snap.panics)
		// Redis reports the remaining grace only while a shutdown is pending.
		if snap.shutdownInMillis >= 0 {
			fmt.Fprintf(&b, "shutdown_in_milliseconds:%d\r\n", snap.shutdownInMillis)
		}
		b.WriteString("\r\n")
	}
	if selected["cache"] {
		b.WriteString("# Cache\r\n")
		hits, misses := int64(0), int64(0)
		if snap.cache != nil {
			hits, misses = snap.cache.Hits, snap.cache.Misses
		}
		fmt.Fprintf(&b, "cache_hits:%d\r\n", hits)
		fmt.Fprintf(&b, "cache_misses:%d\r\n", misses)
		fmt.Fprintf(&b, "cache_hit_rate:%s\r\n", cacheHitRate(hits, misses))
		evictions, entries := int64(0), 0
		maxBytes, curBytes := int64(0), int64(0)
		if snap.cache != nil {
			evictions, entries = snap.cache.Evictions, snap.cache.Entries
			maxBytes, curBytes = snap.cache.MaxBytes, snap.cache.CurBytes
		}
		fmt.Fprintf(&b, "cache_evictions:%d\r\n", evictions)
		fmt.Fprintf(&b, "cache_entries:%d\r\n", entries)
		fmt.Fprintf(&b, "cache_max_bytes:%d\r\n", maxBytes)
		fmt.Fprintf(&b, "cache_memory_bytes:%d\r\n", curBytes)
		flushes, flushedEntries, flushDuration := uint64(0), uint64(0), time.Duration(0)
		if snap.cache != nil {
			flushes, flushedEntries, flushDuration = snap.cache.Flushes, snap.cache.FlushedEntries, snap.cache.LastFlushDuration
		}
		fmt.Fprintf(&b, "cache_flushes:%d\r\n", flushes)
		fmt.Fprintf(&b, "cache_flushed_entries:%d\r\n", flushedEntries)
		fmt.Fprintf(&b, "cache_last_flush_duration_usec:%d\r\n", flushDuration.Microseconds())
		if !snap.hidePaths {
			fmt.Fprintf(&b, "cache_snapshot_file:%s\r\n", snap.cacheFile)
		}
		fmt.Fprintf(&b, "cache_snapshot_interval:%s\r\n", snap.cacheSave)
		fmt.Fprintf(&b, "cache_snapshot_rate_limit:%s\r\n", snap.cacheSaveRate)
		status := SnapshotStatus{}
		if snap.snapshot != nil {
			status = *snap.snapshot
		}
		fmt.Fprintf(&b, "cache_load:%t\r\n", snap.cacheLoad)
		fmt.Fprintf(&b, "cache_save_on_shutdown:%t\r\n", snap.cacheSaveOnShutdown)
		fmt.Fprintf(&b, "cache_snapshot_enabled:%t\r\n", status.Enabled)
		fmt.Fprintf(&b, "cache_snapshot_in_progress:%t\r\n", status.InProgress)
		fmt.Fprintf(&b, "cache_snapshot_successes:%d\r\n", status.Successes)
		fmt.Fprintf(&b, "cache_snapshot_failures:%d\r\n", status.Failures)
		fmt.Fprintf(&b, "cache_snapshot_skipped:%d\r\n", status.Skipped)
		fmt.Fprintf(&b, "cache_snapshot_last_success_unix:%d\r\n", status.LastSuccessUnix)
		fmt.Fprintf(&b, "cache_snapshot_last_duration_usec:%d\r\n", status.LastDuration.Microseconds())
		fmt.Fprintf(&b, "cache_snapshot_last_entries:%d\r\n", status.LastEntries)
		fmt.Fprintf(&b, "cache_snapshot_last_bytes:%d\r\n", status.LastBytes)
		fmt.Fprintf(&b, "cache_snapshot_capture_duration_usec:%d\r\n", status.LastCaptureDuration.Microseconds())
		fmt.Fprintf(&b, "cache_restore_limit_bytes:%d\r\n", status.RestoreLimitBytes)
		fmt.Fprintf(&b, "cache_restore_rss_bytes:%d\r\n", status.RestoreRSSBytes)
		fmt.Fprintf(&b, "cache_restore_headroom_bytes:%d\r\n", status.RestoreHeadroomBytes)
		fmt.Fprintf(&b, "cache_restore_entries:%d\r\n", status.RestoredEntries)
		fmt.Fprintf(&b, "cache_restore_skipped_unknown:%d\r\n", status.SkippedUnknown)
		fmt.Fprintf(&b, "cache_restore_skipped_fingerprint:%d\r\n", status.SkippedFingerprint)
		fmt.Fprintf(&b, "cache_restore_skipped_memory:%d\r\n", status.SkippedMemory)
		fmt.Fprintf(&b, "cache_restore_quarantined:%d\r\n", status.QuarantinedEntries)
		if snap.hidePaths {
			b.WriteString("\r\n")
		} else {
			fmt.Fprintf(&b, "cache_restore_error:%s\r\n\r\n", status.RestoreError)
		}
	}
	if selected["keyspace"] {
		b.WriteString("# Keyspace\r\n")
		if len(snap.byModel) == 0 {
			b.WriteString("\r\n")
		} else {
			for _, m := range snap.byModel {
				fmt.Fprintf(&b, "db0:model=%s,keys=%d,hits=%d,misses=%d,hit_rate=%s\r\n",
					m.name, m.entries, m.hits, m.misses, cacheHitRate(m.hits, m.misses))
			}
			b.WriteString("\r\n")
		}
	}
	if selected["stats"] {
		b.WriteString("# Stats\r\n")
		fmt.Fprintf(&b, "total_requests:%d\r\n", snap.totalReq)
		fmt.Fprintf(&b, "total_tokens:%d\r\n", snap.totalTok)
		fmt.Fprintf(&b, "total_errors:%d\r\n", snap.totalErr)
		fmt.Fprintf(&b, "models_loaded:%d\r\n", snap.models)
		fmt.Fprintf(&b, "total_net_input_bytes:%d\r\n", snap.netIn)
		fmt.Fprintf(&b, "total_net_output_bytes:%d\r\n\r\n", snap.netOut)
	}
	if selected["memory"] {
		b.WriteString("# Memory\r\n")
		fmt.Fprintf(&b, "used_memory_rss_bytes:%d\r\n", snap.res.rssBytes)
		fmt.Fprintf(&b, "used_memory_heap_bytes:%d\r\n", snap.res.heapBytes)
		fmt.Fprintf(&b, "goroutines:%d\r\n", snap.res.goroutines)
		fmt.Fprintf(&b, "total_system_memory_bytes:%d\r\n\r\n", snap.res.totalSysMem)
	}
	if selected["cpu"] {
		b.WriteString("# CPU\r\n")
		fmt.Fprintf(&b, "used_cpu_user_usec:%d\r\n", snap.res.cpuUserUsec)
		fmt.Fprintf(&b, "used_cpu_sys_usec:%d\r\n", snap.res.cpuSysUsec)
		fmt.Fprintf(&b, "gomaxprocs:%d\r\n\r\n", runtime.GOMAXPROCS(0))
	}
	if selected["clients"] {
		b.WriteString("# Clients\r\n")
		fmt.Fprintf(&b, "active_requests:%d\r\n", snap.active)
	}
	return b.String()
}

func (s *Server) handleInfo(conn redcon.Conn, cmd redcon.Command) {
	var which []string
	for _, a := range cmd.Args[1:] {
		which = append(which, string(a))
	}
	snap := s.infoSnapshot()
	// INFO is auth-exempt so a probe can read liveness before AUTH, so the
	// filesystem paths it would disclose stay behind a successful AUTH. On a
	// passwordless listener no connection ever authenticates and the fields
	// stay omitted.
	snap.hidePaths = !isAuthenticated(conn)
	conn.WriteBulkString(buildInfoSections(which, snap))
}
