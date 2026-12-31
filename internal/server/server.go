package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/contract"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
	"github.com/elcuervo/emb/internal/script"
	"github.com/elcuervo/emb/internal/telemetry"
)

type serverState int64

const (
	stateLoading serverState = iota
	stateReady
	stateDraining
)

type connState struct {
	authenticated bool
	// wrapped is the reply-counting connection, created once per connection
	// instead of once per command.
	wrapped redcon.Conn
	// inProgress counts the command currently executing on this connection.
	inProgress atomic.Int32
	// closeAfter makes the dispatch close the connection once the running
	// command's reply is out (shutdown with work in flight).
	closeAfter atomic.Bool
	// blocked marks a SHUTDOWN caller waiting for the sequence to end; such a
	// caller is excluded from the grace's connected-client count.
	blocked atomic.Bool
}

type Server struct {
	reg *registry.Registry
	// routes is the contract doc of every mux registration, for coverage tests.
	routes       []contract.Doc
	srv          *redcon.Server
	boundAddr    atomic.Value // string; the bound address, published by listen
	active       sync.WaitGroup
	panics       atomic.Int64
	admissionMu  sync.Mutex
	shuttingDown atomic.Bool
	// shutdownReqs is the entrypoint's shutdown-request loop (nil in tests that
	// never wire one); shutdownMu guards the sequence state, and the waiters are
	// the blocked SHUTDOWN callers.
	shutdownReqs      chan<- ShutdownRequest
	shutdownPending   *atomic.Bool
	shutdownMu        sync.Mutex
	shutdownRunning   bool
	stopping          atomic.Bool // clients are being stopped; ABORT no longer applies
	shutdownWaiters   []chan string
	shutdownCancel    chan struct{} // closed by SHUTDOWN ABORT
	shutdownTimeout   atomic.Int64
	drainTimeout      time.Duration
	shutdownOnSigterm atomic.Value // string, canonical ParseShutdownFlags form
	shutdownOnSigint  atomic.Value
	graceDeadline     atomic.Int64 // unix nanos; 0 when no grace runs
	// clientMu guards clients, the set of accepted, unclosed connections that
	// the shutdown closes.
	clientMu  sync.Mutex
	clients   map[redcon.Conn]struct{}
	gate      atomic.Pointer[gateListener]
	started   time.Time
	addr      string
	password  atomic.Value // string; live-updatable via CONFIG SET
	tlsConfig *tls.Config
	tlsCert   string
	tlsKey    string
	cache     *Cache
	fills     textFills
	// cacheConfig is the live cache size string (boot value, then each
	// CONFIG SET), reported by CONFIG GET.
	cacheConfig atomic.Value // string
	// scripts is the per-model script cache for EMB.SCRIPT/EMB.EVAL/EMB.EVSHA.
	scripts *scriptCache
	// compiler caches compiled script prototypes per (model, sha) so repeat
	// EVSHA executions skip Lua parsing/compiling; FLUSH invalidates it.
	compiler *script.Compiler
	// cacheFile/cacheSave are runtime-editable snapshot parameters (consumed by
	// the cache-snapshot save loop; stored here even before that change lands).
	cacheFile           string
	cacheSave           string
	cacheLoad           bool
	cacheSaveOnShutdown bool
	cacheRestoreLimit   string
	cacheRestoreReserve string
	cacheSaveRateLimit  string
	persistenceMu       sync.RWMutex
	persistenceCfg      *PersistenceConfig
	snapshot            *snapshotCoordinator

	// quarantine holds restored snapshot entries for configured-but-unloaded
	// (lazy) models until their first request loads and validates them. It is
	// bounded by the same restore budget and is never served directly.
	quarantineMu    sync.Mutex
	quarantine      map[string]restoreQuarantine
	quarantineBytes int64
	// version is the injected build version ("dev" when unset), reported by INFO.
	version string
	state   atomic.Int64
	// conns counts accepted, unclosed connections (incremented in the redcon
	// accept callback, decremented in the closed callback — rejected conns are
	// never counted, keeping the two balanced).
	conns atomic.Int64
	// activeReqs counts EMB/EMB.MULTI commands currently being processed, used
	// both for EMB.STATS and for the max_concurrent_requests gate.
	activeReqs        atomic.Int64
	idleTimeout       time.Duration
	maxConns          int
	maxConcurrentReqs int
	// admissionTimeout bounds how long an inference command may wait for
	// admission before the server answers busy (0 = unbounded).
	admissionTimeout time.Duration
	// busyRefusals counts inference commands refused because admission was
	// saturated or timed out.
	busyRefusals atomic.Int64
	// The max* caps below are runtime-editable via CONFIG SET, so they are
	// atomic: request handlers read them while a CONFIG SET writes them.
	// maxTexts bounds texts per EMB command (0 = unlimited; default 4096 via
	// New); overflow texts are not processed and their reply slots are null.
	maxTexts atomic.Int64
	// maxPairs bounds pairs per EMB.MULTI command (0 = unlimited; default
	// 4096); overflow pairs are not processed and their reply slots are null.
	maxPairs       atomic.Int64
	truncatedTexts atomic.Int64
	truncatedPairs atomic.Int64
	// maxImages bounds images per EMB.IMG/EMB.IMGMULTI command (0 = unlimited;
	// default 4096); overflow images are not decoded or inferred and their
	// reply slots are null.
	maxImages atomic.Int64
	// maxImageBytes/maxImagePixels bound one image argument's byte size and its
	// decoded pixel count (0 = unlimited).
	maxImageBytes  atomic.Int64
	maxImagePixels atomic.Int64
	// decodeBudget is shared by native and scripted image preprocessing.
	decodeBudget *permit.Budget
	// maxCommandBytes bounds the buffered bytes of a single command (0 =
	// unlimited).
	maxCommandBytes atomic.Int64
	// imageRequests counts processed image requests (one per EMB.IMG command, one
	// per EMB.IMGMULTI pair); truncatedImages counts overflow images.
	imageRequests   atomic.Int64
	truncatedImages atomic.Int64
	// fanOut bounds concurrent EMB.MULTI pair processing for a single command, so a
	// request storm cannot spawn unbounded goroutines competing for inference cores.
	// 0 resolves to the machine's GOMAXPROCS. Overridable for tests.
	fanOut int
	// scriptDeadline bounds each EMB.EVAL/EMB.EVSHA evaluation's wall-clock
	// execution; 0 resolves to script.DefaultDeadline.
	scriptDeadline time.Duration
	// netIn/netOut are aggregate RESP bytes received from and sent to all
	// connections since process start, exposed as INFO's
	// total_net_input_bytes/total_net_output_bytes. RX is counted from the raw
	// command bytes at dispatch; TX is counted by countingConn around every reply.
	netIn  atomic.Uint64
	netOut atomic.Uint64
	// monitor records completed-request events for MONITOR (bounded ring).
	monitor *Monitor
	// latency accumulates the per-model request-latency histogram the
	// telemetry exporter reports. It is fed by recordRequest, the same helper
	// that writes the ring, and its series are gated to the models the registry
	// is configured with.
	latency *telemetry.LatencyHistogram
	// scripted-evaluation counters (EMB.EVAL/EMB.EVSHA), reported by EMB.STATS
	// as script_requests/script_errors/script_avg_latency_us. Latency is
	// cumulative microseconds over completed evaluations.
	scriptRequests  atomic.Int64
	scriptErrors    atomic.Int64
	scriptLatencyUs atomic.Int64
	// telemetryCfg is the resolved OTLP/HTTP export configuration (reported by
	// CONFIG GET); telemetryOpts carries injected test seams, and
	// telemetryExport is the running exporter (nil when export is off).
	telemetryCfg    telemetry.Config
	telemetryOpts   []telemetry.Option
	telemetryExport *telemetry.Exporter
}

// ErrShutdownTimeout reports that accepted work outlived the shutdown
// deadline. Callers must not destroy native model resources in this case.
var ErrShutdownTimeout = errors.New("server shutdown deadline exceeded")

// inferenceCommandNames are compared case-insensitively against the raw
// command argument, avoiding the ToLower + string allocations per command.
var inferenceCommandNames = [][]byte{
	[]byte("emb"), []byte("emb.multi"), []byte("emb.img"),
	[]byte("emb.imgmulti"), []byte("emb.eval"), []byte("emb.evsha"),
}

func isInferenceCommandBytes(name []byte) bool {
	for _, candidate := range inferenceCommandNames {
		if bytes.EqualFold(name, candidate) {
			return true
		}
	}
	return false
}

// testHookBeforeHandler is a test seam: the fault-containment test panics in
// it to prove the dispatch boundary contains the panic.
var testHookBeforeHandler func(redcon.Conn, redcon.Command)

func (s *Server) recordPanic(cmd redcon.Command, r any) {
	s.panics.Add(1)
	name := ""
	if len(cmd.Args) > 0 {
		name = string(cmd.Args[0])
	}
	log.Printf("panic in command %q: %v", name, r)
}

// admitInference atomically checks the stop state and the concurrency cap and
// registers accepted work with the shutdown waiter. admitted is false once
// clients are stopped: the dispatcher then closes the connection without a
// reply. The returned release must be called once.
func (s *Server) admitInference() (release func(), replyErr string, admitted bool) {
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	if s.shuttingDown.Load() {
		return nil, "", false
	}
	if s.maxConcurrentReqs > 0 && s.activeReqs.Load() >= int64(s.maxConcurrentReqs) {
		// Counted with the admission refusals: both are the server declining
		// work it cannot serve in time.
		s.busyRefusals.Add(1)
		return nil, fmt.Sprintf("ERR busy: max concurrent requests exceeded (%d)", s.maxConcurrentReqs), true
	}
	s.activeReqs.Add(1)
	s.active.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.activeReqs.Add(-1)
			s.active.Done()
		})
	}, "", true
}

// admitCommand runs the inference admission gate for one dispatched command.
// It reports ok=false after closing the connection (clients stopped, no reply)
// or writing the busy error.
func (s *Server) admitCommand(conn redcon.Conn) (release func(), ok bool) {
	release, replyErr, admitted := s.admitInference()
	if !admitted {
		_ = conn.Close()
		return nil, false
	}
	if replyErr != "" {
		conn.WriteError(replyErr)
		return nil, false
	}
	return release, true
}

// acceptConn registers an accepted connection, refusing new ones once
// shutdown started or the connection cap is reached.
func (s *Server) acceptConn(conn redcon.Conn) bool {
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	if s.shuttingDown.Load() {
		return false
	}
	if s.maxConns > 0 && s.conns.Load() >= int64(s.maxConns) {
		// redcon closes refused conns without firing the closed handler,
		// so refusing before counting keeps the accounting balanced.
		return false
	}
	s.conns.Add(1)
	s.clientMu.Lock()
	s.clients[conn] = struct{}{}
	s.clientMu.Unlock()
	return true
}

func (s *Server) beginDraining() {
	s.admissionMu.Lock()
	s.shuttingDown.Store(true)
	s.state.Store(int64(stateDraining))
	s.admissionMu.Unlock()
}

// Option configures a Server.
type Option func(*Server)

// WithIdleTimeout closes connections that have not sent a command for the
// given duration. Zero (the default) never closes idle connections, matching
// Redis semantics.
func WithIdleTimeout(d time.Duration) Option {
	return func(s *Server) { s.idleTimeout = d }
}

// WithMaxConnections refuses and closes new connections beyond the cap.
// Zero (the default) is unlimited.
func WithMaxConnections(n int) Option {
	return func(s *Server) { s.maxConns = n }
}

// WithMaxConcurrentRequests answers EMB/EMB.MULTI commands with a busy error
// while this many are already in flight. Zero (the default) is unlimited.
// Control commands (PING, AUTH, EMB.READY, EMB.STATS, …) stay reachable.
func WithMaxConcurrentRequests(n int) Option {
	return func(s *Server) { s.maxConcurrentReqs = n }
}

// WithAdmissionTimeout bounds how long an inference command may wait for
// admission before the server answers busy. Zero leaves the wait unbounded.
func WithAdmissionTimeout(d time.Duration) Option {
	return func(s *Server) { s.admissionTimeout = d }
}

// WithMaxTexts bounds the texts processed per EMB command; commands beyond the
// cap are truncated to the first maxTexts texts (overflow reply slots are null).
// Zero disables the cap (unlimited, pre-change behavior). The default when
// unset is 4096.
func WithMaxTexts(n int) Option {
	return func(s *Server) { s.maxTexts.Store(int64(n)) }
}

// WithScriptDeadline bounds each EMB.EVAL/EMB.EVSHA script evaluation's
// wall-clock execution. Zero (the default) uses script.DefaultDeadline.
func WithScriptDeadline(d time.Duration) Option {
	return func(s *Server) { s.scriptDeadline = d }
}

// WithMaxPairs bounds the pairs processed per EMB.MULTI command; commands beyond
// the cap are truncated to the first maxPairs pairs (overflow reply slots are
// null). Zero disables the cap (unlimited, pre-change behavior). The default
// when unset is 4096.
func WithMaxPairs(n int) Option {
	return func(s *Server) { s.maxPairs.Store(int64(n)) }
}

// WithMaxImages bounds the images processed per EMB.IMG/EMB.IMGMULTI command;
// overflow images are not decoded or inferred and their reply slots are null.
// Zero disables the cap (unlimited). The default when unset is 4096.
func WithMaxImages(n int) Option {
	return func(s *Server) { s.maxImages.Store(int64(n)) }
}

// WithMaxImageBytes bounds one image argument's byte size. Zero disables the cap.
func WithMaxImageBytes(n int64) Option {
	return func(s *Server) { s.maxImageBytes.Store(n) }
}

// WithMaxImagePixels bounds one image's decoded pixel count (checked from the
// header before the full decode). Zero disables the cap.
func WithMaxImagePixels(n int64) Option {
	return func(s *Server) { s.maxImagePixels.Store(n) }
}

// WithMaxCommandBytes bounds the buffered bytes of a single command. Zero
// disables the cap.
func WithMaxCommandBytes(n int64) Option {
	return func(s *Server) { s.maxCommandBytes.Store(n) }
}

func WithPersistence(cfg PersistenceConfig) Option {
	return func(s *Server) {
		s.persistenceCfg = &cfg
		s.cacheFile = cfg.File
		s.cacheLoad = cfg.Load
		s.cacheSaveOnShutdown = cfg.SaveOnShutdown
		s.cacheRestoreLimit = cfg.RestoreLimit
		s.cacheRestoreReserve = cfg.RestoreReserve
		s.cacheSaveRateLimit = cfg.SaveRateRaw
		if cfg.SaveInterval > 0 {
			s.cacheSave = cfg.SaveInterval.String()
		}
	}
}

// WithTelemetry enables OTLP/HTTP metrics export with the resolved
// configuration. An empty endpoint (or a disabled configuration) leaves export
// off; the extra options override exporter seams (a custom Sender or clock) for
// tests.
func WithTelemetry(cfg telemetry.Config, opts ...telemetry.Option) Option {
	return func(s *Server) {
		s.telemetryCfg = cfg
		s.telemetryOpts = opts
	}
}

// fatalf is the startup-fatal seam: tests replace it to assert the message
// without exiting the process.
var fatalf = log.Fatalf

func New(addr string, reg *registry.Registry, password string, cacheConfig string, tlsConfig *tls.Config, opts ...Option) *Server {
	cacheBytes, err := parseCacheConfig(cacheConfig)
	if err != nil {
		fatalf("parsing cache config: %v", err)
	}
	var c *Cache
	if cacheBytes > 0 {
		c = NewCache(cacheBytes)
	}

	s := &Server{
		reg:                 reg,
		started:             time.Now(),
		addr:                addr,
		tlsConfig:           tlsConfig,
		cache:               c,
		decodeBudget:        newImageDecodeBudget(),
		scripts:             newScriptCache(0),
		compiler:            script.NewCompiler(),
		cacheLoad:           true,
		cacheSaveOnShutdown: true,
		version:             "dev",
		idleTimeout:         config.DefaultIdleTimeout,
		drainTimeout:        DefaultShutdownDrainTimeout,
		monitor:             NewMonitor(8192),
		clients:             make(map[redcon.Conn]struct{}),
		// Series are gated to the configured model set, so the histogram's
		// memory is bounded by configuration rather than by client traffic.
		latency: telemetry.NewLatencyHistogram(reg.HasModel),
	}
	s.cacheConfig.Store(cacheConfig)
	s.shutdownOnSigterm.Store(config.DefaultShutdownFlags)
	s.shutdownOnSigint.Store(config.DefaultShutdownFlags)
	s.maxTexts.Store(4096)
	s.maxPairs.Store(4096)
	s.maxImages.Store(4096)
	s.maxImageBytes.Store(config.DefaultMaxImageBytes)
	s.maxImagePixels.Store(config.DefaultMaxImagePixels)
	s.maxCommandBytes.Store(config.DefaultMaxCommandBytes)
	for _, o := range opts {
		o(s)
	}
	s.password.Store(password)
	if s.telemetryCfg.Enabled() {
		if s.telemetryCfg.ServiceVersion == "" {
			s.telemetryCfg.ServiceVersion = s.version
		}
		s.telemetryExport = telemetry.New(s.telemetryCfg, s.telemetrySnapshot, s.telemetryOpts...)
	}
	if s.persistenceCfg != nil && s.persistenceCfg.File != "" && s.cache != nil {
		s.snapshot = newSnapshotCoordinator(s.cache, s.reg, *s.persistenceCfg)
		if s.persistenceCfg.Load {
			s.restoreSnapshot(*s.persistenceCfg)
		}
	}

	mux := redcon.NewServeMux()
	s.route(mux, doc("PING"), s.handlePING)
	s.route(mux, doc("HELLO"), s.handleHELLO)
	s.route(mux, doc("CLIENT"), s.handleCLIENT)
	s.route(mux, doc("AUTH"), s.handleAUTH)
	s.route(mux, doc("EMB"), s.handleEMB)
	s.route(mux, doc("EMB.MODELS"), s.handleMODELS)
	s.route(mux, doc("EMB.INFO"), s.handleINFO)
	s.route(mux, doc("EMB.STATS"), s.handleSTATS)
	s.route(mux, doc("MONITOR"), s.handleMonitor)
	s.route(mux, doc("EMB.HELP"), s.handleHELP)
	s.route(mux, doc("EMB.MULTI"), s.handleEMBMULTI)
	s.route(mux, doc("EMB.IMG"), s.handleIMG)
	s.route(mux, doc("EMB.IMGMULTI"), s.handleIMGMULTI)
	s.route(mux, doc("EMB.READY"), s.handleREADY)
	s.route(mux, doc("EMB.EVAL"), s.handleEVAL)
	s.route(mux, doc("EMB.EVSHA"), s.handleEVSHA)
	s.route(mux, doc("EMB.SCRIPT"), s.handleSCRIPT)
	s.route(mux, doc("INFO"), s.handleInfo)
	s.route(mux, doc("CONFIG"), s.handleConfig)
	s.route(mux, doc("SHUTDOWN"), s.handleSHUTDOWN)
	s.route(mux, doc("EMB.CACHE.FLUSH"), s.handleCACHEFLUSH)
	s.route(mux, doc("EMB.SAVE"), s.handleSAVE)

	s.srv = redcon.NewServer(addr, func(conn redcon.Conn, cmd redcon.Command) {
		defer func() {
			if r := recover(); r != nil {
				s.recordPanic(cmd, r)
				conn.WriteError("ERR internal error")
			}
		}()
		// Account the received command: cmd.Raw is the full RESP bytes including
		// framing. Counted before auth so ALL traffic is reflected in INFO.
		if len(cmd.Raw) > 0 {
			s.netIn.Add(uint64(len(cmd.Raw)))
		}
		// Wrap the connection once so every reply written by any handler is
		// counted towards total_net_output_bytes without allocating per command.
		var st *connState
		if state, ok := conn.Context().(*connState); ok && state != nil {
			st = state
			if state.wrapped == nil {
				state.wrapped = s.wrapConn(conn)
			}
			conn = state.wrapped
		}

		// Clients stopped: no command is executed and the connection closes
		// without a reply, as when Redis exits. Pipelined commands behind a
		// running one land here too.
		if s.shuttingDown.Load() {
			_ = conn.Close()
			return
		}
		if st != nil {
			st.inProgress.Add(1)
		}
		var release func()
		// One exit path, so the ordering is explicit: the reply is flushed (and
		// a connection marked closeAfter is closed) before the admission release
		// lets the drain waiter proceed.
		defer func() {
			if st != nil {
				st.inProgress.Add(-1)
				if st.closeAfter.Load() {
					_ = conn.Close()
				}
			}
			if release != nil {
				release()
			}
		}()

		// Command-size guard: a command whose buffered bytes exceed the cap is
		// rejected without decode or inference. The per-bulk guard (SetMaxBulkSize
		// below) refuses an oversized declared bulk before its payload is read.
		if limit := s.maxCommandBytes.Load(); limit > 0 && int64(len(cmd.Raw)) > limit {
			conn.WriteError(fmt.Sprintf("ERR command of %d bytes exceeds max_command_bytes of %d", len(cmd.Raw), limit))
			return
		}

		if s.password.Load().(string) != "" && !isExempt(cmd) && !isAuthenticated(conn) {
			conn.WriteError("NOAUTH Authentication required.")
			return
		}
		// Bounded concurrency: only inference work goes through the gate; control
		// commands keep answering during saturation so operators can still
		// observe and probe. The counter increments for every EMB command so
		// EMB.STATS/INFO report live in-flight counts even when the cap is 0.
		if len(cmd.Args) > 0 && isInferenceCommandBytes(cmd.Args[0]) {
			var ok bool
			release, ok = s.admitCommand(conn)
			if !ok {
				return
			}
		}
		if testHookBeforeHandler != nil {
			testHookBeforeHandler(conn, cmd)
		}
		mux.ServeRESP(conn, cmd)
	},
		func(conn redcon.Conn) bool {
			conn.SetContext(&connState{})
			return s.acceptConn(conn)
		},
		func(conn redcon.Conn, err error) {
			s.conns.Add(-1)
			s.clientMu.Lock()
			delete(s.clients, conn)
			s.clientMu.Unlock()
		},
	)

	// Reap idle connections when configured; redcon applies a read deadline per
	// command read (idleClose), and a reaped connection flows through the closed
	// handler so `connections` stays accurate.
	if s.idleTimeout > 0 {
		s.srv.SetIdleClose(s.idleTimeout)
	}

	// Bound both a single declared bulk and the cumulative RESP bytes of one
	// command in the reader, before any payload is buffered. max_command_bytes is
	// an aggregate cap: without SetMaxCommandSize a command made of many sub-cap
	// bulks would be buffered in full and only rejected at dispatch.
	if limit := s.maxCommandBytes.Load(); limit > 0 {
		s.srv.SetMaxBulkSize(limit)
		s.srv.SetMaxCommandSize(limit)
	}

	return s
}

func (s *Server) ListenAndServe() error {
	ln, err := s.listen()
	if err != nil {
		return err
	}
	s.startTelemetry()
	return s.serve(ln)
}

// Start binds synchronously, then serves in a goroutine. Binding before the
// caller waits for signals removes the startup race where shutdown could run
// before the listener existed.
func (s *Server) Start() (<-chan error, error) {
	ln, err := s.listen()
	if err != nil {
		return nil, err
	}
	s.startTelemetry()
	done := make(chan error, 1)
	go func() {
		done <- s.serve(ln)
	}()
	return done, nil
}

// Addr returns the address the server is listening on. Before Start it is the
// configured address; after a :0 bind it is the assigned port.
func (s *Server) Addr() string {
	if a, ok := s.boundAddr.Load().(string); ok {
		return a
	}
	return s.addr
}

func (s *Server) serve(ln net.Listener) error {
	if s.reg != nil {
		if stop := s.reg.StartCPUSampler(); stop != nil {
			defer stop()
		}
	}
	return s.srv.Serve(ln)
}

// startTelemetry launches the OTLP exporter once the listener is bound. It is
// a no-op when telemetry is not configured.
func (s *Server) startTelemetry() {
	if s.telemetryExport != nil {
		s.telemetryExport.Start(context.Background())
	}
}

func (s *Server) listen() (net.Listener, error) {
	var ln net.Listener
	var err error
	if s.tlsConfig != nil {
		ln, err = tls.Listen("tcp", s.addr, s.tlsConfig)
	} else {
		ln, err = net.Listen("tcp", s.addr)
	}
	if err != nil {
		return nil, fmt.Errorf("listening on %s: %w", s.addr, err)
	}
	s.boundAddr.Store(ln.Addr().String())
	gate := newGateListener(ln)
	s.gate.Store(gate)
	if s.tlsConfig != nil {
		log.Printf("emb listening on %s (TLS)", s.addr)
	} else {
		log.Printf("emb listening on %s", s.addr)
	}
	return gate, nil
}

func (s *Server) restoreSnapshot(cfg PersistenceConfig) {
	cacheBytes := s.cache.Stats().MaxBytes
	limit, rss, headroom, err := effectiveRestoreLimit(cacheBytes, cfg.RestoreLimit, cfg.RestoreReserve)
	status := SnapshotStatus{Enabled: true, RestoreLimitBytes: limit, RestoreRSSBytes: rss, RestoreHeadroomBytes: headroom}
	if err == nil && limit <= 0 {
		status.RestoreError = fmt.Sprintf("effective restore limit is zero (host headroom exhausted with cache_restore_reserve %q); snapshot not restored", cfg.RestoreReserve)
		log.Printf("cache snapshot restore skipped: %s", status.RestoreError)
	}
	if err == nil && limit > 0 {
		models := s.reg.FingerprintState()
		var restored snapshotRestoreResult
		restored, err = readSnapshot(cfg.File, limit, models)
		if err == nil && restored.Found {
			s.cache.replaceStorageFrom(restored.Cache)
			s.snapshot.lastGen.Store(s.cache.Stats().Generation)
			s.snapshot.savedOnce.Store(true)
			status.RestoredEntries = restored.Restored
			status.SkippedUnknown = restored.SkippedUnknown
			status.SkippedFingerprint = restored.SkippedFingerprint
			status.SkippedMemory = restored.SkippedMemory
			status.QuarantinedEntries = restored.QuarantinedCount
			s.quarantineMu.Lock()
			s.quarantine = restored.Quarantine
			s.quarantineBytes = restored.QuarantineBytes
			s.quarantineMu.Unlock()
		}
	}
	if err != nil {
		status.RestoreError = err.Error()
		log.Printf("cache snapshot restore skipped: %v", err)
	}
	s.snapshot.statusMu.Lock()
	s.snapshot.status = status
	s.snapshot.statusMu.Unlock()
}

// admitQuarantine publishes a lazy model's restored snapshot entries once the
// model has loaded and its fingerprint matches the snapshot's stored
// fingerprint. Incompatible or over-budget records are discarded; the
// quarantine bucket is removed either way so admission runs at most once per
// model per process.
func (s *Server) admitQuarantine(model string, entry *registry.ModelEntry) {
	s.quarantineMu.Lock()
	q, ok := s.quarantine[model]
	if !ok {
		s.quarantineMu.Unlock()
		return
	}
	delete(s.quarantine, model)
	s.quarantineBytes -= q.bytes
	s.quarantineMu.Unlock()

	fp, err := entry.Fingerprint()
	if err != nil || fp != q.fingerprint {
		// Model files changed since the snapshot was written (or became
		// unreadable): the restored entries no longer match and are unsafe
		// to serve, so they are discarded.
		log.Printf("snapshot: discarding %d quarantined entries for %q: fingerprint %q != snapshot %q (err=%v)", len(q.entries), model, fp, q.fingerprint, err)
		return
	}
	for _, e := range q.entries {
		s.cache.Set(e.Key, e.Value)
	}
}

// Close stops accepting work, waits up to the drain timeout for in-flight
// requests, then releases the listener, snapshot coordinator, and telemetry.
// It is safe to call more than once.
func (s *Server) Close() error {
	s.beginDraining()
	drainErr := s.waitActive()
	s.persistenceMu.RLock()
	coordinator := s.snapshot
	s.persistenceMu.RUnlock()
	if coordinator != nil {
		coordinator.Close()
	}
	if s.telemetryExport != nil {
		s.telemetryExport.Close()
	}
	if gate := s.gate.Load(); gate != nil {
		// Let a held Accept return, and close the bound listener directly: a
		// Close that races the first Serve has not reached redcon's registration
		// yet, so redcon would report "not serving" and leak the listener.
		gate.Release()
		_ = gate.Close()
	}
	return errors.Join(drainErr, s.closeRedcon())
}

// waitActive waits for admitted work, bounded by the drain timeout so a stuck
// request cannot hang Close forever.
func (s *Server) waitActive() error {
	done := make(chan struct{})
	go func() {
		s.active.Wait()
		close(done)
	}()
	timeout := s.drainTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return ErrShutdownTimeout
	}
}

// closeRedcon stops redcon's serve loop, tolerating a Close that races the
// first Serve: the listener is already closed by the gate, and redcon reports
// "not serving" until Serve registers it.
func (s *Server) closeRedcon() error {
	if err := s.srv.Close(); err != nil && err.Error() != "not serving" {
		return err
	}
	return nil
}

func (s *Server) SetReady() {
	s.state.Store(int64(stateReady))
}

func (s *Server) SetDraining() {
	s.state.Store(int64(stateDraining))
}

// SetVersion injects the build version (reported by INFO's redis_version /
// emb_version). The default is "dev", matching the -version flag default. The
// scripted surface reports and cache-keys the same value as emb.API_VERSION,
// so it moves with s.version rather than carrying a second version of its own.
func (s *Server) SetVersion(v string) {
	s.version = v
	script.SetVersion(v)
}

// SetTLSConfigPaths records the raw TLS cert/key paths for CONFIG GET. The
// loaded tls.Config is boot-only; the paths are informational.
func (s *Server) SetTLSConfigPaths(cert, key string) {
	s.tlsCert = cert
	s.tlsKey = key
}

// PreloadScript validates, caches, and precompiles a script for a model with
// no declared config, as EMB.SCRIPT LOAD does. A bad script (unknown model,
// oversized, invalid Lua) returns an error so the caller can fail fatally. The
// returned string is the script's SHA1.
func (s *Server) PreloadScript(model, src string) (string, error) {
	return s.PreloadScriptConfig(model, src, nil)
}

// PreloadScriptConfig is PreloadScript with the script's declared config: the
// checkpoint constants the script reads as emb.script.config. Boot-time config
// preloading uses this; a config change is folded into the reply-cache
// identity so cached replies computed under an older config are not served.
func (s *Server) PreloadScriptConfig(model, src string, scriptConfig map[string]any) (string, error) {
	if _, err := s.reg.Resolve(model); err != nil {
		return "", err
	}
	if len(src) > script.DefaultMaxScriptBytes {
		return "", script.ErrScriptTooLarge
	}
	if err := s.compiler.Precompile(model, src); err != nil {
		return "", fmt.Errorf("compiling script: %w", err)
	}
	sha, _ := s.scripts.Load(model, src, scriptConfig)
	return sha, nil
}

func (s *Server) handleREADY(conn redcon.Conn, cmd redcon.Command) {
	state := serverState(s.state.Load())
	if state == stateLoading && len(s.reg.List()) == 0 {
		conn.WriteError("no models")
		return
	}
	switch state {
	case stateReady:
		conn.WriteString("OK")
	case stateLoading:
		conn.WriteError("loading")
	case stateDraining:
		conn.WriteError("draining")
	}
}

func isExempt(cmd redcon.Command) bool {
	if len(cmd.Args) == 0 {
		return false
	}
	name := strings.ToLower(string(cmd.Args[0]))
	return name == "auth" || name == "ping" || name == "emb.ready" || name == "info"
}

func isAuthenticated(conn redcon.Conn) bool {
	state, ok := conn.Context().(*connState)
	return ok && state.authenticated
}

func (s *Server) handleAUTH(conn redcon.Conn, cmd redcon.Command) {
	if s.password.Load().(string) == "" {
		conn.WriteError("ERR Client sent AUTH, but no password is set")
		return
	}
	if len(cmd.Args) != 2 {
		conn.WriteError("ERR wrong number of arguments for 'AUTH' command")
		return
	}
	if string(cmd.Args[1]) != s.password.Load().(string) {
		conn.WriteError("ERR invalid password")
		return
	}
	conn.Context().(*connState).authenticated = true
	conn.WriteString("OK")
}

func (s *Server) handlePING(conn redcon.Conn, cmd redcon.Command) {
	conn.WriteString("PONG")
}

// handleCLIENT answers the small subset of CLIENT subcommands that RESP3 client
// handshakes send. SETINFO carries client library metadata and is acknowledged
// with OK; unknown subcommands get a NO such subcommand error. Without this,
// handshakes (e.g. redis-py's) error out right after HELLO 3.
func (s *Server) handleCLIENT(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) < 2 {
		conn.WriteError("ERR wrong number of arguments for 'CLIENT' command")
		return
	}
	switch strings.ToLower(string(cmd.Args[1])) {
	case "setinfo":
		if len(cmd.Args) != 4 {
			conn.WriteError("ERR wrong number of arguments for 'CLIENT SETINFO' command")
			return
		}
		conn.WriteString("OK")
	default:
		conn.WriteError(fmt.Sprintf("ERR unknown subcommand '%s' for 'CLIENT' command", cmd.Args[1]))
	}
}

// handleHELLO negotiates the RESP protocol version for the connection. A bare
// HELLO reports the current version; HELLO 2|3 switches the connection. The
// reply carries server metadata in the standard Redis HELLO shape (a map under
// RESP3, a flat array under RESP2) via the fork's WriteHello helper. HELLO is
// deliberately NOT auth-exempt, so on a password-protected server the mux gate
// rejects it with NOAUTH before this handler runs (see the spec's "HELLO
// respects authentication" scenario).
func (s *Server) handleHELLO(conn redcon.Conn, cmd redcon.Command) {
	ver := conn.ProtocolVersion()
	if len(cmd.Args) > 2 {
		conn.WriteError("ERR wrong number of arguments for 'HELLO' command")
		return
	}
	if len(cmd.Args) == 2 {
		v, err := strconv.Atoi(string(cmd.Args[1]))
		if err != nil || (v != 2 && v != 3) {
			conn.WriteError(fmt.Sprintf("NOPROTO unsupported protocol version: %d", v))
			return
		}
		ver = v
	}
	conn.SetProtocolVersion(ver)
	redcon.WriteHello(conn,
		"server", "redis",
		"version", s.version,
		"proto", strconv.Itoa(ver),
		"mode", "standalone",
		"role", "master",
	)
}

func (s *Server) handleCACHEFLUSH(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) > 2 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.CACHE.FLUSH' command")
		return
	}
	s.quarantineMu.Lock()
	if len(cmd.Args) == 1 {
		s.quarantine = nil
		s.quarantineBytes = 0
	} else {
		model := string(cmd.Args[1])
		if q, ok := s.quarantine[model]; ok {
			s.quarantineBytes -= q.bytes
			delete(s.quarantine, model)
		}
	}
	s.quarantineMu.Unlock()
	if s.cache == nil {
		conn.WriteInt(0)
		return
	}
	if len(cmd.Args) == 1 {
		conn.WriteInt(s.cache.Flush())
		return
	}
	model := string(cmd.Args[1])
	if !s.reg.HasModel(model) {
		conn.WriteError(fmt.Sprintf("ERR model '%s' not found", model))
		return
	}
	conn.WriteInt(s.cache.FlushModel(model))
}

func (s *Server) handleSAVE(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) != 1 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.SAVE' command")
		return
	}
	if !s.persistenceControlAllowed() {
		conn.WriteError("ERR EMB.SAVE requires a configured password or a loopback-only listener")
		return
	}
	s.persistenceMu.RLock()
	coordinator := s.snapshot
	s.persistenceMu.RUnlock()
	if coordinator == nil {
		conn.WriteError("ERR cache persistence is disabled (cache_file is empty)")
		return
	}
	if err := coordinator.Save(context.Background()); err != nil {
		conn.WriteError("ERR " + err.Error())
		return
	}
	conn.WriteString("OK")
}

// replyFormat selects the reply representation of an embedding query, mirroring
// RedisAI's AI.TENSORGET <key> [BLOB|VALUES]. BLOB is the default and keeps the
// compact binary wire; VALUES returns a self-describing envelope.
type replyFormat int

const (
	formatBLOB replyFormat = iota
	formatVALUES
)

// parseFormatArg recognizes the leading reply-format keyword at a fixed
// position. A keyword is only recognized when at least one payload argument
// follows it; otherwise the position is an ordinary text (or model) argument
// and the format defaults to BLOB. The keyword is never an end-of-command
// sentinel, so trailing free text can never shadow it.
// isKeyword reports whether arg equals kw case-insensitively (ASCII) without
// allocating — so the reply-format check on the default BLOB path adds no
// per-command allocation.
func isKeyword(arg []byte, kw string) bool {
	if len(arg) != len(kw) {
		return false
	}
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != kw[i] {
			return false
		}
	}
	return true
}

func parseFormatArg(args [][]byte, keywordPos int) (replyFormat, bool) {
	if len(args) <= keywordPos+1 {
		return formatBLOB, false
	}
	switch {
	case isKeyword(args[keywordPos], "blob"):
		return formatBLOB, true
	case isKeyword(args[keywordPos], "values"):
		return formatVALUES, true
	default:
		return formatBLOB, false
	}
}

// requestAttribution is what one command's texts cost: how many were answered
// from the reply cache, and what the rest waited for and spent running. Paths
// that infer outside the embedding pool leave attributed false.
type requestAttribution struct {
	cachedTexts   int
	attributed    bool
	preprocess    time.Duration
	dispatchWait  time.Duration
	admissionWait time.Duration
	run           time.Duration
}

// fromResponse returns the phases one pool or batcher response carried.
func fromResponse(cachedTexts int, resp pipeline.Response) requestAttribution {
	return requestAttribution{
		cachedTexts:   cachedTexts,
		attributed:    true,
		dispatchWait:  resp.DispatchWait,
		admissionWait: resp.AdmissionWait,
		run:           resp.Run,
	}
}

// embedTexts resolves embeddings for `texts` against `model` through the
// shared embedding path: cache lookups, one batched inference for the misses,
// and cache writes. It is the single entry point used by both the EMB command
// and the scripted `emb.embed` host, so embeddings produced by either path
// share cache entries and batcher admission. entry.Pool must already be
// resolved (see Registry.GetOrInit). The returned attribution describes this
// command's own texts: how many the cache answered, and what the rest paid.
func (s *Server) embedTexts(ctx context.Context, entry *registry.ModelEntry, model string, texts []string) ([][]byte, requestAttribution, error) {
	if s.cache == nil {
		resp, err := entry.Pool.EmbedContext(ctx, texts)
		if err != nil {
			return nil, requestAttribution{}, err
		}
		if resp.Err != nil {
			return nil, requestAttribution{}, resp.Err
		}
		return resp.Embeddings, fromResponse(0, resp), nil
	}

	results := make([][]byte, len(texts))
	// Admit any restored snapshot entries now that the model is loaded and its
	// fingerprint is verified, before the first cache lookup, so every embedding
	// path (EMB and scripted emb.embed) sees the recovered entries.
	s.admitQuarantine(model, entry)
	var misses []textMiss
	for i, text := range texts {
		key := textCacheKey(model, text)
		if emb, ok := s.cache.Get(key); ok {
			results[i] = emb
		} else {
			misses = append(misses, textMiss{index: i, key: key})
		}
	}
	if len(misses) == 0 {
		return results, requestAttribution{cachedTexts: len(texts), attributed: true}, nil
	}
	batch := textBatch{texts: texts, results: results, misses: misses}
	batch.attr.cachedTexts = len(texts) - len(misses)
	for i := range misses {
		batch.claim(s, entry, i)
	}
	if err := batch.complete(ctx, s, entry); err != nil {
		return nil, requestAttribution{}, err
	}
	return results, batch.attr, nil
}

// admissionContext bounds how long an inference command may wait for CPU
// admission. It bounds the wait only: a run admitted before the deadline
// completes even if it outlives it, and a client disconnect is not observed
// because redcon exposes no per-connection request context.
func (s *Server) admissionContext() (context.Context, context.CancelFunc) {
	if s.admissionTimeout <= 0 {
		return context.Background(), func() {}
	}
	return context.WithTimeout(context.Background(), s.admissionTimeout)
}

// admissionBusyMessage maps an admission failure to the busy reply shape: a
// refusal is the server declining work it cannot serve in time, not an internal
// error.
func admissionBusyMessage(err error) (string, bool) {
	switch {
	case errors.Is(err, permit.ErrBusy):
		return "ERR busy: admission queue full", true
	case errors.Is(err, context.DeadlineExceeded):
		return "ERR busy: admission timed out", true
	case errors.Is(err, context.Canceled):
		return "ERR busy: request abandoned", true
	}
	return "", false
}

// writeModelError maps a registry lookup error to its reply: a model whose
// layout is still undecided is a not-ready answer (the caller may retry), not an
// internal error. Every other failure is a model-load failure whose chain names
// host paths (ORT quotes the model directory), so it stays in the log and the
// client gets one stable message.
func writeModelError(conn redcon.Conn, err error) {
	if errors.Is(err, registry.ErrNotReady) || errors.Is(err, registry.ErrModelNotFound) {
		conn.WriteError("ERR " + err.Error())
		return
	}
	log.Printf("model request failed: %v", err)
	conn.WriteError("ERR model unavailable")
}

func (s *Server) handleEMB(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) < 3 {
		conn.WriteError("ERR wrong number of arguments for 'EMB' command")
		return
	}

	// Start the MONITOR clock before argument parsing and conversion so the
	// recorded latency covers the whole request, not just inference.
	started := time.Now()

	modelName := string(cmd.Args[1])
	// Leading reply-format keyword (EMB <model> [BLOB|VALUES] <text>...):
	// recognized only at the fixed position right after the model, never in the
	// text tail.
	format, hasFormat := parseFormatArg(cmd.Args[1:], 1)
	textArgs := cmd.Args[2:]
	if hasFormat {
		textArgs = cmd.Args[3:]
	}
	texts := make([]string, len(textArgs))
	for i, arg := range textArgs {
		texts[i] = string(arg)
	}
	total := len(texts)

	// Record the request completion for MONITOR (bounded ring, no text
	// payloads). Latency spans argument parsing through reply writing.
	failed := false
	var attribution requestAttribution
	defer func() {
		s.recordRequest(MonitorEvent{
			AtUs:      started.UnixMicro(),
			Model:     modelName,
			Texts:     total,
			LatencyUs: time.Since(started).Microseconds(),
			Err:       failed,
		}.attributed(attribution))
	}()

	// Truncate oversized commands: process only the first maxTexts texts and
	// reply with null slots for the overflow. Truncation bounds the inference
	// work of a single command so the payload size cannot pin the task's cores.
	if limit := s.maxTexts.Load(); limit > 0 && int64(total) > limit {
		s.truncatedTexts.Add(int64(total) - limit)
		texts = texts[:int(limit)]
	}

	entry, err := s.reg.ResolveReady(modelName)
	if err != nil {
		failed = true
		writeModelError(conn, err)
		return
	}

	// One deadline for the whole command: it bounds the wait for CPU admission.
	// An admitted run completes; a client disconnect is not observed.
	ctx, cancel := s.admissionContext()
	defer cancel()

	results, attribution, err := s.embedTexts(ctx, entry, modelName, texts)
	if err != nil {
		failed = true
		if msg, busy := admissionBusyMessage(err); busy {
			s.busyRefusals.Add(1)
			conn.WriteError(msg)
			return
		}
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}

	// Single-text requests keep their single-bulk reply shape; multi-text
	// replies are arrays with null slots for truncated overflow texts.
	writeEmbResult(conn, format, results, total, entry.Dim)
}

// writeEmbResult routes an embedding reply to the requested format: the BLOB
// binary wire (unchanged shapes) or the RedisAI-style VALUES envelope.
func writeEmbResult(conn redcon.Conn, format replyFormat, results [][]byte, total, dim int) {
	if format == formatVALUES {
		writeValuesEmbReply(conn, results, dim)
		return
	}
	writeEmbReply(conn, results, total)
}

// writeEmbReply writes one reply slot per requested text: bulks for the results
// (the processed prefix) and nulls for truncated overflow texts after them. A
// single-text request keeps its single-bulk reply shape.
func writeEmbReply(conn redcon.Conn, results [][]byte, total int) {
	if total == 1 && len(results) == 1 {
		conn.WriteBulk(results[0])
		return
	}
	conn.WriteArray(total)
	for _, r := range results {
		conn.WriteBulk(r)
	}
	for i := len(results); i < total; i++ {
		conn.WriteNull()
	}
}

func (s *Server) handleMonitor(conn redcon.Conn, cmd redcon.Command) {
	after := uint64(0)
	limit := 500
	if len(cmd.Args) > 1 {
		if n, err := strconv.ParseUint(string(cmd.Args[1]), 10, 64); err == nil {
			after = n
		}
	}
	if len(cmd.Args) > 2 {
		if n, err := strconv.Atoi(string(cmd.Args[2])); err == nil {
			limit = n
		}
	}
	events := s.monitor.Since(after, limit)
	conn.WriteArray(len(events))
	for _, e := range events {
		if conn.ProtocolVersion() == 3 {
			// RESP3: a map per event, with the same field names as the
			// RESP2 flat array (see the resp3-protocol spec).
			conn.WriteMap(12)
			conn.WriteBulkString("seq")
			conn.WriteInt(int(e.Seq))
			conn.WriteBulkString("at_us")
			conn.WriteInt(int(e.AtUs))
			conn.WriteBulkString("model")
			conn.WriteBulkString(e.Model)
			conn.WriteBulkString("texts")
			conn.WriteInt(e.Texts)
			conn.WriteBulkString("latency_us")
			conn.WriteInt(int(e.LatencyUs))
			conn.WriteBulkString("err")
			if e.Err {
				conn.WriteInt(1)
			} else {
				conn.WriteInt(0)
			}
			conn.WriteBulkString("cached_texts")
			conn.WriteInt(e.CachedTexts)
			conn.WriteBulkString("attributed")
			if e.Attributed {
				conn.WriteInt(1)
			} else {
				conn.WriteInt(0)
			}
			conn.WriteBulkString("dispatch_us")
			conn.WriteInt(int(e.DispatchUs))
			conn.WriteBulkString("admit_us")
			conn.WriteInt(int(e.AdmitUs))
			conn.WriteBulkString("run_us")
			conn.WriteInt(int(e.RunUs))
			conn.WriteBulkString("preprocess_us")
			conn.WriteInt(int(e.PreprocessUs))
			continue
		}
		// The first six elements keep their order: a client reading the
		// original event positionally is unaffected by the appended fields.
		conn.WriteArray(12)
		conn.WriteInt(int(e.Seq))
		conn.WriteInt(int(e.AtUs))
		conn.WriteBulkString(e.Model)
		conn.WriteInt(e.Texts)
		conn.WriteInt(int(e.LatencyUs))
		if e.Err {
			conn.WriteInt(1)
		} else {
			conn.WriteInt(0)
		}
		conn.WriteInt(e.CachedTexts)
		if e.Attributed {
			conn.WriteInt(1)
		} else {
			conn.WriteInt(0)
		}
		conn.WriteInt(int(e.DispatchUs))
		conn.WriteInt(int(e.AdmitUs))
		conn.WriteInt(int(e.RunUs))
		conn.WriteInt(int(e.PreprocessUs))
	}
}

// writeValuesEmbReply writes the RedisAI META+VALUES envelope for an EMB
// VALUES reply: dtype, shape [m, dim] (m = processed texts, so a truncated
// tail is reflected by the shape), and a flat row-major values array. Under
// RESP3 the values are typed doubles; under RESP2 they are decimal bulk
// strings, exactly like RedisAI's reply.
func writeValuesEmbReply(conn redcon.Conn, results [][]byte, dim int) {
	writePairs(conn, 3)
	conn.WriteBulkString("dtype")
	conn.WriteBulkString("FLOAT")
	conn.WriteBulkString("shape")
	conn.WriteArray(2)
	conn.WriteInt(len(results))
	conn.WriteInt(dim)
	conn.WriteBulkString("values")
	writeValuesArray(conn, results, dim)
}

// writeValuesArray writes the flat values array for the given embedding blobs.
// Each float32 dimension is widened to float64 and serialized with the standard
// Redis double representation (typed RESP3 doubles, decimal bulk strings under
// RESP2) — the same widening RedisAI applies via RAI_TensorGetValueAsDouble.
func writeValuesArray(conn redcon.Conn, results [][]byte, dim int) {
	conn.WriteArray(len(results) * dim)
	for _, emb := range results {
		for i := 0; i < dim; i++ {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(emb[i*4 : i*4+4])))
			if conn.ProtocolVersion() == 3 {
				conn.WriteDouble(v)
			} else {
				conn.WriteBulkString(strconv.FormatFloat(v, 'g', -1, 64))
			}
		}
	}
}

// writePairs opens a flat key/value reply: a RESP3 map header when the
// connection negotiated protocol 3, and the RESP2 flat array header (2n
// elements) otherwise. The caller then writes the pairs with the usual
// Write* calls — the reply body is identical in both encodings.
func writePairs(conn redcon.Conn, n int) {
	if conn.ProtocolVersion() == 3 {
		conn.WriteMap(n)
	} else {
		conn.WriteArray(n * 2)

	}
}

func (s *Server) handleMODELS(conn redcon.Conn, cmd redcon.Command) {
	models := s.reg.List()
	if len(models) == 0 {
		if conn.ProtocolVersion() == 3 {
			conn.WriteMap(0)
		} else {
			conn.WriteArray(0)
		}
		return
	}
	if conn.ProtocolVersion() == 3 {
		// RESP3: a map keyed by model name whose values carry dim and status.
		conn.WriteMap(len(models))
		for _, m := range models {
			conn.WriteBulkString(m.Name)
			conn.WriteMap(2)
			conn.WriteBulkString("dim")
			conn.WriteInt(m.Dim)
			conn.WriteBulkString("status")
			conn.WriteBulkString(m.Status())
		}
		return
	}
	conn.WriteArray(len(models))
	for _, m := range models {
		conn.WriteArray(3)
		conn.WriteBulkString(m.Name)
		conn.WriteInt(m.Dim)
		conn.WriteBulkString(m.Status())
	}
}

func (s *Server) handleINFO(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) < 2 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.INFO' command")
		return
	}

	modelName := string(cmd.Args[1])
	// Observation never initializes a model: an undecided layout reports its
	// status and zeros instead of being loaded by a stats read.
	entry, err := s.reg.Resolve(modelName)
	if err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}

	stats := pipeline.Stats{}
	var verdict, reason string
	if pool := entry.LoadedPool(); pool != nil {
		stats = pool.Stats()
		verdict, reason = entry.BatchDeterminism, entry.BatchDeterminismReason
	}
	if verdict == "" {
		verdict, reason = "untested", "untested"
	}

	if s.cache != nil {
		writePairs(conn, 64)
	} else {
		writePairs(conn, 57)
	}
	conn.WriteBulkString("dim")
	conn.WriteInt(entry.Dim)
	conn.WriteBulkString("max_length")
	conn.WriteInt(stats.MaxLen)
	conn.WriteBulkString("workers")
	conn.WriteInt(stats.NumWorkers)
	conn.WriteBulkString("requests")
	conn.WriteInt(int(stats.Requests))
	conn.WriteBulkString("avg_latency_us")
	conn.WriteInt(int(stats.AvgLatency))
	conn.WriteBulkString("tokens")
	conn.WriteInt(int(stats.Tokens))
	conn.WriteBulkString("errors")
	conn.WriteInt(int(stats.Errors))
	conn.WriteBulkString("pooling")
	conn.WriteBulkString(stats.Pooling)
	conn.WriteBulkString("normalize")
	if stats.Normalize {
		conn.WriteBulkString("true")
	} else {
		conn.WriteBulkString("false")
	}
	conn.WriteBulkString("batching_timeout_ms")
	conn.WriteInt(stats.BatchingTimeout)
	conn.WriteBulkString("batching_max_batch")
	conn.WriteInt(stats.BatchingMaxBatch)
	conn.WriteBulkString("batching_max_tokens")
	conn.WriteInt(stats.BatchingMaxTokens)
	conn.WriteBulkString("batch_determinism")
	conn.WriteBulkString(verdict)
	conn.WriteBulkString("batch_determinism_reason")
	conn.WriteBulkString(reason)
	configuredProvider, resolvedProvider, providerReason, cudaDeviceID := entry.ProviderStatus()
	conn.WriteBulkString("execution_provider")
	conn.WriteBulkString(configuredProvider)
	conn.WriteBulkString("execution_provider_resolved")
	conn.WriteBulkString(resolvedProvider)
	conn.WriteBulkString("execution_provider_reason")
	conn.WriteBulkString(providerReason)
	conn.WriteBulkString("cuda_device_id")
	conn.WriteInt(cudaDeviceID)
	conn.WriteBulkString("batch_determinism_tolerance")
	conn.WriteBulkString(fmt.Sprintf("%g", entry.BatchDeterminismTolerance()))
	conn.WriteBulkString("padding_efficiency")
	conn.WriteBulkString(fmt.Sprintf("%.4f", stats.PaddingEfficiency))
	conn.WriteBulkString("quantization")
	conn.WriteBulkString(entry.Quantization)
	conn.WriteBulkString("model_bytes")
	conn.WriteInt(int(entry.ModelSize))
	cpuEnabled, cpuBudget, cpuShare, intraThreads, spinning := entry.CPUSettings()
	conn.WriteBulkString("cpu_budget_enabled")
	conn.WriteInt(boolInt(cpuEnabled))
	conn.WriteBulkString("cpu_budget")
	conn.WriteInt(cpuBudget)
	conn.WriteBulkString("cpu_thread_share")
	conn.WriteInt(cpuShare)
	conn.WriteBulkString("cpu_share_reclaimed")
	conn.WriteInt(boolInt(entry.ShareReclaimed()))
	conn.WriteBulkString("intra_op_threads")
	conn.WriteInt(intraThreads)
	conn.WriteBulkString("allow_spinning")
	conn.WriteInt(boolInt(spinning))
	// How the layout was chosen: a calibrated layout is distinguishable from a
	// policy-derived, fallback or unresolved one, and an unresolved trial
	// carries its reason. "none" until the model's layout is decided.
	layoutSource, layoutReason := "none", ""
	if outcome, ok := entry.Layout(); ok {
		layoutSource, layoutReason = outcome.Source, outcome.Reason
	}
	conn.WriteBulkString("calibration_source")
	conn.WriteBulkString(layoutSource)
	conn.WriteBulkString("calibration_reason")
	conn.WriteBulkString(layoutReason)
	// Scripted-evaluation counters and resource footprint, distinct from the
	// embedding pool's requests/errors above.
	scriptReqs, scriptErrs := entry.ScriptStats()
	scriptSessions, scriptTokenizer := entry.ScriptFootprint()
	conn.WriteBulkString("script_requests")
	conn.WriteInt(int(scriptReqs))
	conn.WriteBulkString("script_errors")
	conn.WriteInt(int(scriptErrs))
	conn.WriteBulkString("script_sessions")
	conn.WriteInt(int(scriptSessions))
	conn.WriteBulkString("script_tokenizer")
	conn.WriteInt(boolInt(scriptTokenizer))
	conn.WriteBulkString("image_sessions")
	conn.WriteInt(int(entry.ImageFootprint()))
	// Every configured image product, with the shape one image yields. The list
	// is read without opening a session, and it has no notion of a default:
	// a bare EMB.IMG serves all of them.
	imageOutputs, _ := entry.ImageOutputs()
	conn.WriteBulkString("image_outputs")
	writePairs(conn, len(imageOutputs))
	for _, o := range imageOutputs {
		conn.WriteBulkString(o.Name)
		fields := 4
		if o.Select == "tokens" {
			fields = 5
		}
		writePairs(conn, fields)
		conn.WriteBulkString("tensor")
		conn.WriteBulkString(o.Tensor)
		conn.WriteBulkString("select")
		conn.WriteBulkString(o.Select)
		conn.WriteBulkString("rows")
		conn.WriteInt(o.Rows)
		conn.WriteBulkString("dim")
		conn.WriteInt(o.Dim)
		if o.Select == "tokens" {
			conn.WriteBulkString("grid")
			conn.WriteArray(2)
			conn.WriteInt(o.Grid)
			conn.WriteInt(o.Grid)
		}
	}
	// Per-model dispatch observability, split into the script and embedding
	// paths. Averages come from deltas between two EMB.INFO/EMB.STATS reads.
	scriptWaitUs, scriptRunUs, scriptRuns, scriptBusy := entry.ScriptDispatch()
	conn.WriteBulkString("script_dispatch_wait_us")
	conn.WriteInt(int(scriptWaitUs))
	conn.WriteBulkString("script_run_us")
	conn.WriteInt(int(scriptRunUs))
	conn.WriteBulkString("script_runs")
	conn.WriteInt(int(scriptRuns))
	conn.WriteBulkString("script_sessions_busy")
	conn.WriteInt(int(scriptBusy))
	// Autotune state for the script path: traffic class, in-flight count, the
	// current per-session allowance, its cap, and whether the controller runs.
	scriptClass, scriptInflight, scriptCurrent, scriptTarget, scriptActive := entry.ScriptAutotune()
	conn.WriteBulkString("script_traffic_class")
	conn.WriteBulkString(scriptClass)
	conn.WriteBulkString("script_inflight")
	conn.WriteInt(int(scriptInflight))
	conn.WriteBulkString("script_concurrency_current")
	conn.WriteInt(int(scriptCurrent))
	conn.WriteBulkString("script_concurrency_target")
	conn.WriteInt(int(scriptTarget))
	conn.WriteBulkString("script_autotune_active")
	conn.WriteInt(boolInt(scriptActive))
	conn.WriteBulkString("embed_dispatch_wait_us")
	conn.WriteInt(int(stats.DispatchWaitUs))
	conn.WriteBulkString("embed_admission_wait_us")
	conn.WriteInt(int(stats.AdmissionWaitUs))
	conn.WriteBulkString("embed_run_us")
	conn.WriteInt(int(stats.RunUs))
	conn.WriteBulkString("embed_runs")
	conn.WriteInt(int(stats.Runs))
	conn.WriteBulkString("embed_sessions_busy")
	conn.WriteInt(int(stats.SessionsBusy))
	conn.WriteBulkString("embed_sessions_total")
	conn.WriteInt(int(stats.SessionsTotal))
	// Image phase totals, kept apart from the text and script counters above.
	// Read without opening the image session pool: an unloaded image model
	// reports zeros, never a session. The session total is the image_sessions
	// field above (ImageFootprint), not a second counter.
	imgPreUs, imgDispUs, imgAdmitUs, imgRunUs, imgRuns, imgBusy := entry.ImageDispatch()
	conn.WriteBulkString("image_preprocess_us")
	conn.WriteInt(int(imgPreUs))
	conn.WriteBulkString("image_dispatch_wait_us")
	conn.WriteInt(int(imgDispUs))
	conn.WriteBulkString("image_admission_wait_us")
	conn.WriteInt(int(imgAdmitUs))
	conn.WriteBulkString("image_run_us")
	conn.WriteInt(int(imgRunUs))
	conn.WriteBulkString("image_runs")
	conn.WriteInt(int(imgRuns))
	conn.WriteBulkString("image_sessions_busy")
	conn.WriteInt(int(imgBusy))
	if s.cache != nil {
		// The counters are the requested model's own entries, so two models
		// render their own cache behaviour instead of the process's. The byte
		// budget belongs to the cache and is reported as the limit the model's
		// entries share.
		cs := s.cache.Stats()
		modelCache := cs.ByModel[modelName]
		hitRate := 0.0
		total := modelCache.Hits + modelCache.Misses
		if total > 0 {
			hitRate = float64(modelCache.Hits) / float64(total) * 100
		}
		conn.WriteBulkString("cache_hits")
		conn.WriteInt(int(modelCache.Hits))
		conn.WriteBulkString("cache_misses")
		conn.WriteInt(int(modelCache.Misses))
		conn.WriteBulkString("cache_hit_rate")
		conn.WriteBulkString(fmt.Sprintf("%.1f%%", hitRate))
		conn.WriteBulkString("cache_evictions")
		conn.WriteInt(int(modelCache.Evictions))
		conn.WriteBulkString("cache_entries")
		conn.WriteInt(int(modelCache.Entries))
		conn.WriteBulkString("cache_max_bytes")
		conn.WriteInt(int(cs.MaxBytes))
		conn.WriteBulkString("cache_memory_bytes")
		conn.WriteInt(int(modelCache.Bytes))
	}
}

func (s *Server) handleSTATS(conn redcon.Conn, cmd redcon.Command) {
	models := s.reg.List()
	uptime := int(time.Since(s.started).Seconds())
	totalReqs := int64(0)
	totalToks := int64(0)

	perModel := make([]string, 0, len(models))
	perModelScripts := make([]string, 0, len(models))
	perModelImages := make([]string, 0, len(models))
	for _, m := range models {
		sreq, serr := m.ScriptStats()
		sessions, tokenizer := m.ScriptFootprint()
		scriptWaitUs, scriptRunUs, scriptRuns, scriptBusy := m.ScriptDispatch()
		scriptClass, scriptInflight, scriptCurrent, scriptTarget, scriptActive := m.ScriptAutotune()
		if sreq > 0 {
			perModelScripts = append(perModelScripts, fmt.Sprintf("%s: req=%d err=%d sessions=%d tokenizer=%t wait=%dus run=%dus runs=%d busy=%d/%d class=%s inflight=%d conc=%d/%d autotune=%t",
				m.Name, sreq, serr, sessions, tokenizer, scriptWaitUs, scriptRunUs, scriptRuns, scriptBusy, sessions,
				scriptClass, scriptInflight, scriptCurrent, scriptTarget, scriptActive))
		}
		// Image phase totals, reported only for a model with image traffic or
		// an opened image pool. Reading them never opens sessions.
		imgPreUs, imgDispUs, imgAdmitUs, imgRunUs, imgRuns, imgBusy := m.ImageDispatch()
		imgTotal := m.ImageFootprint()
		if imgRuns > 0 || imgPreUs > 0 || imgTotal > 0 {
			perModelImages = append(perModelImages, fmt.Sprintf("%s: preprocess=%dus dispatch=%dus admit=%dus run=%dus runs=%d busy=%d/%d",
				m.Name, imgPreUs, imgDispUs, imgAdmitUs, imgRunUs, imgRuns, imgBusy, imgTotal))
		}
		if pool := m.LoadedPool(); pool != nil {
			st := pool.Stats()
			totalReqs += st.Requests
			totalToks += st.Tokens
			batchInfo := ""
			if st.BatchingTimeout > 0 {
				batchInfo = fmt.Sprintf(" batch=%d/%d budget=%d eff=%.3f",
					st.BatchingTimeout, st.BatchingMaxBatch, st.BatchingMaxTokens, st.PaddingEfficiency)
			}
			det := "untested"
			if v := m.BatchDeterminism; v != "" && v != "untested" {
				det = v
			}
			// Always surface the verdict, reason, effective timeout (0 when
			// batching is off or degraded), resolved provider, and effective
			// tolerance: the batch-determinism spec requires these in EMB.STATS
			// regardless of gating outcome.
			_, resolvedProvider, _, _ := m.ProviderStatus()
			perModel = append(perModel, fmt.Sprintf("%s: req=%d avg=%dus tok=%d err=%d pool=%s norm=%t det=%s/%s timeout=%d tolerance=%g provider=%s%s wait=%dus admit=%dus run=%dus runs=%d busy=%d/%d",
				m.Name, st.Requests, int(st.AvgLatency), st.Tokens, st.Errors, st.Pooling, st.Normalize,
				det, m.BatchDeterminismReason, st.BatchingTimeout, m.BatchDeterminismTolerance(), resolvedProvider, batchInfo,
				st.DispatchWaitUs, st.AdmissionWaitUs, st.RunUs, st.Runs, st.SessionsBusy, st.SessionsTotal))
		}
	}

	totalErrors := s.reg.TotalErrors()

	totalCacheHits := int64(0)
	totalCacheMisses := int64(0)
	totalCacheEvictions := int64(0)
	cacheStats := CacheStats{}
	if s.cache != nil {
		cacheStats = s.cache.Stats()
		totalCacheHits = cacheStats.Hits
		totalCacheMisses = cacheStats.Misses
		totalCacheEvictions = cacheStats.Evictions
	}
	snapshotStatus := SnapshotStatus{}
	s.persistenceMu.RLock()
	coordinator := s.snapshot
	saveOnShutdown := s.cacheSaveOnShutdown
	s.persistenceMu.RUnlock()
	if coordinator != nil {
		snapshotStatus = coordinator.Status()
	}

	writePairs(conn, 68)
	conn.WriteBulkString("uptime_secs")
	conn.WriteInt(uptime)
	conn.WriteBulkString("total_requests")
	conn.WriteInt(int(totalReqs))
	conn.WriteBulkString("active_requests")
	conn.WriteInt(int(s.activeReqs.Load()))
	conn.WriteBulkString("truncated_texts")
	conn.WriteInt(int(s.truncatedTexts.Load()))
	conn.WriteBulkString("truncated_pairs")
	conn.WriteInt(int(s.truncatedPairs.Load()))
	conn.WriteBulkString("image_requests")
	conn.WriteInt(int(s.imageRequests.Load()))
	conn.WriteBulkString("truncated_images")
	conn.WriteInt(int(s.truncatedImages.Load()))
	conn.WriteBulkString("total_tokens")
	conn.WriteInt(int(totalToks))
	conn.WriteBulkString("total_errors")
	conn.WriteInt(int(totalErrors))
	conn.WriteBulkString("models_loaded")
	conn.WriteInt(len(models))
	conn.WriteBulkString("per_model")
	conn.WriteBulkString(strings.Join(perModel, " | "))
	conn.WriteBulkString("script_requests")
	conn.WriteInt(int(s.scriptRequests.Load()))
	conn.WriteBulkString("script_errors")
	conn.WriteInt(int(s.scriptErrors.Load()))
	conn.WriteBulkString("script_avg_latency_us")
	conn.WriteInt(avgLatencyUs(s.scriptLatencyUs.Load(), s.scriptRequests.Load()))
	conn.WriteBulkString("per_model_scripts")
	conn.WriteBulkString(strings.Join(perModelScripts, " | "))
	conn.WriteBulkString("per_model_images")
	conn.WriteBulkString(strings.Join(perModelImages, " | "))
	conn.WriteBulkString("connections")
	conn.WriteInt(int(s.conns.Load()))
	conn.WriteBulkString("idle_timeout_ms")
	conn.WriteInt(int(s.idleTimeout.Milliseconds()))
	conn.WriteBulkString("max_connections")
	conn.WriteInt(s.maxConns)
	conn.WriteBulkString("max_concurrent_requests")
	conn.WriteInt(s.maxConcurrentReqs)
	conn.WriteBulkString("admission_refusals")
	conn.WriteInt64(s.busyRefusals.Load())
	conn.WriteBulkString("admission_timeout_ms")
	conn.WriteInt64(s.admissionTimeout.Milliseconds())
	// Process resource usage: mem is process RSS in MB (heap fallback on
	// platforms without RSS), and CPU/goroutines are live runtime values.
	res := s.resourceStats()
	conn.WriteBulkString("mem")
	conn.WriteInt(int(res.rssBytes / (1024 * 1024)))
	conn.WriteBulkString("cpu_user_usec")
	conn.WriteInt(int(res.cpuUserUsec))
	conn.WriteBulkString("cpu_sys_usec")
	conn.WriteInt(int(res.cpuSysUsec))
	conn.WriteBulkString("goroutines")
	conn.WriteInt(int(res.goroutines))
	conn.WriteBulkString("cache_hits")
	conn.WriteInt(int(totalCacheHits))
	conn.WriteBulkString("cache_misses")
	conn.WriteInt(int(totalCacheMisses))
	conn.WriteBulkString("cache_evictions")
	conn.WriteInt(int(totalCacheEvictions))
	conn.WriteBulkString("cache_flushes")
	conn.WriteInt(int(cacheStats.Flushes))
	conn.WriteBulkString("cache_flushed_entries")
	conn.WriteInt(int(cacheStats.FlushedEntries))
	conn.WriteBulkString("cache_last_flush_duration_usec")
	conn.WriteInt(int(cacheStats.LastFlushDuration.Microseconds()))
	conn.WriteBulkString("cache_snapshot_enabled")
	conn.WriteInt(boolInt(snapshotStatus.Enabled))
	conn.WriteBulkString("cache_load")
	conn.WriteInt(boolInt(s.cacheLoad))
	conn.WriteBulkString("cache_save_on_shutdown")
	conn.WriteInt(boolInt(saveOnShutdown))
	conn.WriteBulkString("cache_snapshot_in_progress")
	conn.WriteInt(boolInt(snapshotStatus.InProgress))
	conn.WriteBulkString("cache_snapshot_successes")
	conn.WriteInt(int(snapshotStatus.Successes))
	conn.WriteBulkString("cache_snapshot_failures")
	conn.WriteInt(int(snapshotStatus.Failures))
	conn.WriteBulkString("cache_snapshot_skipped")
	conn.WriteInt(int(snapshotStatus.Skipped))
	conn.WriteBulkString("cache_snapshot_last_success_unix")
	conn.WriteInt(int(snapshotStatus.LastSuccessUnix))
	conn.WriteBulkString("cache_snapshot_last_duration_usec")
	conn.WriteInt(int(snapshotStatus.LastDuration.Microseconds()))
	conn.WriteBulkString("cache_snapshot_last_entries")
	conn.WriteInt(int(snapshotStatus.LastEntries))
	conn.WriteBulkString("cache_snapshot_last_bytes")
	conn.WriteInt(int(snapshotStatus.LastBytes))
	conn.WriteBulkString("cache_snapshot_capture_duration_usec")
	conn.WriteInt(int(snapshotStatus.LastCaptureDuration.Microseconds()))
	conn.WriteBulkString("cache_restore_limit_bytes")
	conn.WriteInt(int(snapshotStatus.RestoreLimitBytes))
	conn.WriteBulkString("cache_restore_rss_bytes")
	conn.WriteInt(int(snapshotStatus.RestoreRSSBytes))
	conn.WriteBulkString("cache_restore_headroom_bytes")
	conn.WriteInt(int(snapshotStatus.RestoreHeadroomBytes))
	conn.WriteBulkString("cache_restore_entries")
	conn.WriteInt(int(snapshotStatus.RestoredEntries))
	conn.WriteBulkString("cache_restore_skipped_unknown")
	conn.WriteInt(int(snapshotStatus.SkippedUnknown))
	conn.WriteBulkString("cache_restore_skipped_fingerprint")
	conn.WriteInt(int(snapshotStatus.SkippedFingerprint))
	conn.WriteBulkString("cache_restore_skipped_memory")
	conn.WriteInt(int(snapshotStatus.SkippedMemory))
	conn.WriteBulkString("cache_restore_quarantined")
	conn.WriteInt(int(snapshotStatus.QuarantinedEntries))
	conn.WriteBulkString("cache_restore_error")
	conn.WriteBulkString(snapshotStatus.RestoreError)
	cpu := s.reg.CPUStatus()
	conn.WriteBulkString("cpu_budget_enabled")
	conn.WriteInt(boolInt(cpu.Enabled))
	conn.WriteBulkString("cpu_allowance")
	conn.WriteBulkString(fmt.Sprintf("%.2f", cpu.Allowance.CPUs))
	conn.WriteBulkString("cpu_allowance_source")
	conn.WriteBulkString(cpu.Allowance.Source)
	conn.WriteBulkString("cpu_capacity")
	conn.WriteInt(cpu.Capacity)
	conn.WriteBulkString("cpu_reserve")
	conn.WriteInt(cpu.Reserve)
	conn.WriteBulkString("cpu_budget")
	conn.WriteInt(cpu.Budget)
	conn.WriteBulkString("cpu_active_tokens")
	conn.WriteInt(cpu.Active)
	conn.WriteBulkString("cpu_peak_tokens")
	conn.WriteInt(cpu.Peak)
	// Admission pressure: what callers waited at the CPU gate, how many are
	// waiting now, and the waits that ended without a grant. Separate from
	// cpu_active_tokens/cpu_peak_tokens, which count admitted runs.
	conn.WriteBulkString("cpu_admission_wait_us")
	conn.WriteInt(int(cpu.AdmissionWaitUs))
	conn.WriteBulkString("cpu_admission_waiters")
	conn.WriteInt(cpu.AdmissionWaiters)
	conn.WriteBulkString("cpu_admission_timeouts")
	conn.WriteInt(cpu.AdmissionTimeouts)
	// The kernel's own view of CPU we could not use: cgroup throttling and
	// stolen time, cumulative. This is what separates "the budget is the limit"
	// from "the host is starving us" — a throttled group cannot be fixed by
	// tuning the layout, and the counters stay zero on an unthrottled host.
	throttle := registry.ReadCPUThrottle()
	conn.WriteBulkString("cpu_throttle_periods")
	conn.WriteInt64(int64(throttle.Periods))
	conn.WriteBulkString("cpu_throttled_periods")
	conn.WriteInt64(int64(throttle.Throttled))
	conn.WriteBulkString("cpu_throttle_usec")
	conn.WriteInt64(int64(throttle.ThrottleUs))
	conn.WriteBulkString("cpu_steal_usec")
	conn.WriteInt64(int64(throttle.StealUs))
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// avgLatencyUs returns the mean latency in microseconds, or 0 when no request
// has completed (avoids a divide-by-zero on a freshly started server).
func avgLatencyUs(totalUs, count int64) int {
	if count <= 0 {
		return 0
	}
	return int(totalUs / count)
}

func (s *Server) handleEMBMULTI(conn redcon.Conn, cmd redcon.Command) {
	pairs := cmd.Args[1:]
	// Leading reply-format keyword (EMB.MULTI [BLOB|VALUES] <model> <text>...):
	// recognized only at the fixed first position, never among the pairs.
	format, hasFormat := parseFormatArg(cmd.Args[1:], 0)
	if hasFormat {
		pairs = cmd.Args[2:]
	}
	if len(pairs) < 2 || len(pairs)%2 != 0 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.MULTI' command")
		return
	}

	// Truncate oversized commands: process only the first maxPairs pairs and
	// reply with null slots for the overflow. Truncation bounds the inference
	// work of a single command so the payload size cannot pin the task's cores.
	total := len(pairs) / 2
	n := total
	if limit := s.maxPairs.Load(); limit > 0 && int64(n) > limit {
		s.truncatedPairs.Add(int64(n) - limit)
		n = int(limit)
		pairs = pairs[:n*2]
	}
	results := make([][]byte, n)

	// Bound the whole command's admission like EMB does: one deadline shared by
	// every pair, so a pair that cannot be admitted in time fails its slot
	// instead of waiting without limit at the CPU gate.
	ctx, cancel := s.admissionContext()
	defer cancel()
	s.dispatchMultiPairs(ctx, pairs, results)
	writeMultiResult(conn, s, format, pairs, results, n, total)
}

func (s *Server) dispatchMultiPairs(ctx context.Context, pairs, results [][]byte) {
	n := len(results)
	fanOut := s.multiPairFanOut(n)
	if s.cache != nil && (fanOut == n || fanOut == 1) {
		// When every pair fits, answer hits inline and launch only misses.
		// The caller takes the last slot (or all slots with serial dispatch).
		var pending *sync.WaitGroup
		var digest textDigest
		for i := range n {
			p := multiPair{model: string(pairs[2*i]), started: time.Now()}
			text := pairs[2*i+1]
			if i == 0 || !bytes.Equal(text, pairs[2*i-1]) {
				digest.hash(text)
			}
			p.key = digest.key(p.model)
			if s.probeMultiPair(p, results, i) {
				continue
			}
			// Only a miss needs an owned copy for inference.
			p.text = string(text)
			if fanOut == 1 || i == n-1 {
				results[i] = s.resolveMultiPair(ctx, p)
				continue
			}
			if pending == nil {
				pending = new(sync.WaitGroup)
			}
			pending.Go(func() { results[i] = s.resolveMultiPair(ctx, p) })
		}
		if pending != nil {
			pending.Wait()
		}
		return
	}

	// Keep the same scheduling for cacheless inference and large commands.
	// Each slot has one writer, regardless of completion order.
	type job struct {
		index  int
		shared *textDigest
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	for range fanOut {
		wg.Go(func() {
			for j := range jobs {
				i := j.index
				p := multiPair{model: string(pairs[2*i]), started: time.Now()}
				text := pairs[2*i+1]
				if s.cache != nil {
					digest := j.shared
					if digest == nil {
						digest = new(textDigest)
						digest.hash(text)
					}
					p.key = digest.key(p.model)
					if s.probeMultiPair(p, results, i) {
						continue
					}
				}
				p.text = string(text)
				results[i] = s.resolveMultiPair(ctx, p)
			}
		})
	}
	// Only repeated texts need a digest shared by workers. Publish one
	// immutable digest per run; unrelated texts still hash in parallel.
	var shared *textDigest
	for i := range n {
		sameNext := s.cache != nil && i+1 < n && bytes.Equal(pairs[2*i+1], pairs[2*i+3])
		if sameNext && shared == nil {
			shared = new(textDigest)
			shared.hash(pairs[2*i+1])
		}
		jobs <- job{i, shared}
		if !sameNext {
			shared = nil
		}
	}
	close(jobs)
	wg.Wait()
}

// writeMultiResult writes the EMB.MULTI reply: an ordered array with one slot
// per requested pair — bulk/null slots under BLOB, per-pair VALUE envelopes
// (with a model key, since dims are ragged across models) or nulls under
// VALUES. Truncated overflow pairs stay null in both formats.
func writeMultiResult(conn redcon.Conn, s *Server, format replyFormat, pairs [][]byte, results [][]byte, n, total int) {
	conn.WriteArray(total)
	if format == formatVALUES {
		for i, r := range results {
			if r == nil {
				conn.WriteNull()
				continue
			}
			model := string(pairs[i*2])
			entry, err := s.reg.Resolve(model)
			if err != nil {
				conn.WriteNull()
				continue
			}
			writePairs(conn, 4)
			conn.WriteBulkString("model")
			conn.WriteBulkString(model)
			conn.WriteBulkString("dtype")
			conn.WriteBulkString("FLOAT")
			conn.WriteBulkString("shape")
			conn.WriteArray(2)
			conn.WriteInt(1)
			conn.WriteInt(entry.Dim)
			conn.WriteBulkString("values")
			writeValuesArray(conn, [][]byte{r}, entry.Dim)
		}
		for i := n; i < total; i++ {
			conn.WriteNull()
		}
		return
	}
	for _, r := range results {
		if r == nil {
			conn.WriteNull()
		} else {
			conn.WriteBulk(r)
		}
	}
	for i := n; i < total; i++ {
		conn.WriteNull()
	}
}

// multiPairFanOut returns how many goroutines may process pairs of one command
// concurrently: the configured fanOut, or the machine's GOMAXPROCS, capped at the
// number of pairs.
func (s *Server) multiPairFanOut(n int) int {
	cap := s.fanOut
	if cap <= 0 {
		// runtime.GOMAXPROCS is never below 1.
		cap = runtime.GOMAXPROCS(0)
	}
	if cap > n {
		cap = n
	}
	return cap
}

type multiPair struct {
	model, text, key string
	started          time.Time
}

func (s *Server) recordMultiPair(p multiPair, attribution requestAttribution, failed bool) {
	s.recordRequest(MonitorEvent{
		AtUs:      p.started.UnixMicro(),
		Model:     p.model,
		Texts:     1,
		LatencyUs: time.Since(p.started).Microseconds(),
		Err:       failed,
	}.attributed(attribution))
}

// A miss carries its key and start time through dispatch: don't repeat the
// first probe or lose its latency when a worker takes over.
func (s *Server) probeMultiPair(p multiPair, results [][]byte, i int) bool {
	if emb, ok := s.cache.Get(p.key); ok {
		results[i] = emb
		s.recordMultiPair(p, requestAttribution{cachedTexts: 1, attributed: true}, false)
		return true
	}
	return false
}

func (s *Server) resolveMultiPair(ctx context.Context, p multiPair) []byte {
	entry, err := s.reg.ResolveReady(p.model)
	if err != nil {
		s.recordMultiPair(p, requestAttribution{}, true)
		return nil
	}
	s.admitQuarantine(p.model, entry)
	// Admission may have published a restored entry for this exact text, so
	// re-check before paying for inference.
	if s.cache != nil {
		if emb, ok := s.cache.Get(p.key); ok {
			s.recordMultiPair(p, requestAttribution{cachedTexts: 1, attributed: true}, false)
			return emb
		}
		emb, attribution, err := s.resolveTextMiss(ctx, entry, p.text, p.key)
		s.recordMultiPair(p, attribution, err != nil)
		return emb
	}

	resp, err := entry.Pool.EmbedContext(ctx, []string{p.text})
	if err != nil || resp.Err != nil {
		s.recordMultiPair(p, requestAttribution{}, true)
		return nil
	}
	s.recordMultiPair(p, fromResponse(0, resp), false)
	return resp.Embeddings[0]
}

func (s *Server) handleHELP(conn redcon.Conn, cmd redcon.Command) {
	help := strings.Join([]string{
		"EMB <model> [BLOB|VALUES] <text> [text...] - Generate embeddings (default BLOB: float32 binary; VALUES: dtype/shape/values envelope with decimal values)",
		"EMB.IMG <model> [BLOB|VALUES] [OUTPUTS <name>[,<name>...]] <image-bytes> [<image-bytes>...] - Embed one or more raw images (JPEG/PNG/GIF/WebP bytes; no URLs — the client fetches); replies a map of output name to value per image",
		"EMB.IMGMULTI [BLOB|VALUES] [OUTPUTS <name>[,<name>...]] <model> <image-bytes> [<model> <image-bytes>...] - Multi-model image embedding, one keyed map per pair, with MGET-style per-pair nulls",
		"EMB.IMG keywords: BLOB|VALUES then OUTPUTS <name>[,<name>...], both before the first image; no OUTPUTS serves every output the model configures",
		"EMB.MODELS - List available models and their dimensions",
		"EMB.INFO <model> - Show model details and statistics (includes cache stats)",
		"EMB.MULTI [BLOB|VALUES] <model> <text> [<model> <text>...] - Multi-model embedding with MGET-style partial failures",
		"EMB.STATS - Show server statistics (requests, connections, mem/cpu, goroutines)",
		"MONITOR [seq] [limit] - Recent completed request events (model, latency, errors; no text)",
		"EMB.READY - Check server readiness (OK/loading/draining)",
		"EMB.EVAL <model> <script> <numtexts> <text...> <arg...> - Evaluate a Lua script against a model (KEYS=texts, ARGV=args)",
		"EMB.EVSHA <model> <sha> <numtexts> <text...> <arg...> - Evaluate a cached script by SHA (see EMB.SCRIPT LOAD)",
		"EMB.SCRIPT LOAD <model> <script> - Compile, cache and return the script SHA1 (scripts can also be preloaded from config at boot)",
		"EMB.SCRIPT EXISTS <model> <sha...> - Check which scripts are cached (1/0 per sha)",
		"EMB.SCRIPT FLUSH [<model>] - Clear cached scripts (all models when omitted)",
		"EMB.HELP - Show this help message",
		"EMB.CACHE.FLUSH [model] - Invalidate all cached embeddings or one model",
		"EMB.SAVE - Asynchronously save the embedding cache snapshot",
		"INFO [section ...] - Redis-style server info (version, stats, memory, cpu, cache hit ratios)",
		"CONFIG GET [pattern] - List runtime configuration parameters",
		"CONFIG SET <param> <value> - Change a runtime configuration parameter",
		"SHUTDOWN [NOSAVE|SAVE] [NOW] [FORCE] [ABORT] - Stop the server (the caller blocks with no reply; ABORT cancels a pending shutdown)",
		"AUTH <password> - Authenticate with the server",
		"HELLO [2|3] - Report or negotiate the RESP protocol version",
		"CLIENT SETINFO <name> <value> - Report client metadata (Redis compatibility)",
		"PING - Redis compatibility",
		"Script replies: string→bulk, list→array, string-keyed table→hash (flat field/value pairs), nil→null, {err=...}→error",
		"Script input specs: {shape, data|fill|bytes, dtype} - fill builds a constant tensor host-side (no Lua data table); bytes packs little-endian elements; data/fill/bytes are mutually exclusive",
		"Script blocks: emb.run / emb.run_batch(named tensors) emb.embed / emb.image.{embed,preprocess,info} emb.tokenize.{encode,encode_pair,words,pretokenized} emb.similarity / emb.distance emb.math.{sigmoid,softmax,argmax,float32_bytes,dot,cosine,l2,norm,mean_pool,cls,topk,gather,slice,scale,add} json.{encode,decode,null} emb.API_VERSION",
	}, "\n")
	conn.WriteBulkString(help)
}
