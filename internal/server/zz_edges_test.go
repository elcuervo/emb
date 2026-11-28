package server

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
	"github.com/elcuervo/emb/internal/script"
)

// recConn is a recording redcon.Conn for unit-driving handlers that need
// protocol-3 or reply-shape observation.
type recConn struct {
	redcon.Conn
	proto      int
	addr       string
	state      *connState
	errs       []string
	status     []string
	closed     bool
	ints       []int
	nulls      int
	arraySizes []int
	mapSizes   []int
}

func (c *recConn) RemoteAddr() string           { return c.addr }
func (c *recConn) Context() interface{}         { return c.state }
func (c *recConn) SetContext(v interface{})     { c.state = v.(*connState) }
func (c *recConn) Close() error                 { c.closed = true; return nil }
func (c *recConn) WriteError(msg string)        { c.errs = append(c.errs, msg) }
func (c *recConn) WriteString(msg string)       { c.status = append(c.status, msg) }
func (c *recConn) WriteBulkString(string)       {}
func (c *recConn) WriteBulk([]byte)             {}
func (c *recConn) WriteInt(n int)               { c.ints = append(c.ints, n) }
func (c *recConn) WriteInt64(int64)             {}
func (c *recConn) WriteUint64(uint64)           {}
func (c *recConn) WriteArray(n int)             { c.arraySizes = append(c.arraySizes, n) }
func (c *recConn) WriteMap(n int)               { c.mapSizes = append(c.mapSizes, n) }
func (c *recConn) WriteNull()                   { c.nulls++ }
func (c *recConn) WriteRaw([]byte)              {}
func (c *recConn) WriteDouble(float64)          {}
func (c *recConn) WriteBool(bool)               {}
func (c *recConn) WriteBigNumber(string)        {}
func (c *recConn) WriteVerbatim(string, string) {}
func (c *recConn) WriteBlobError(string)        {}
func (c *recConn) WriteSet(int)                 {}
func (c *recConn) WritePush(int)                {}
func (c *recConn) WriteAttribute(int)           {}
func (c *recConn) WriteAny(interface{})         {}
func (c *recConn) SetProtocolVersion(v int)     { c.proto = v }
func (c *recConn) ProtocolVersion() int         { return c.proto }

func rawCmd(args ...string) redcon.Command {
	parsed := make([][]byte, len(args))
	for i, a := range args {
		parsed[i] = []byte(a)
	}
	return redcon.Command{Raw: respCommand(args...), Args: parsed}
}

// errSession always fails a run, so pipeline responses carry Err.
type errSession struct{}

func (errSession) Run([]int64, []int64, int, int, int) ([]float32, error) {
	return nil, errors.New("boom")
}
func (errSession) Close() error { return nil }

func errPool(t *testing.T) *pipeline.Pool {
	t.Helper()
	pool, err := pipeline.NewPool(
		func() (onnx.Session, error) { return errSession{}, nil },
		mockTokenizer{}, 1, 4, 128, true, "mean", 0, 32, 0, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func testRegWithErrPool(t *testing.T, name string) *registry.Registry {
	t.Helper()
	reg := registry.New()
	reg.Add(name, &registry.ModelEntry{Name: name, Dim: 4, Pool: errPool(t)})
	return reg
}

func TestIsLowerHexRejectsNonHex(t *testing.T) {
	if isLowerHex("deadbeef") != true {
		t.Fatal("lower hex accepted set rejected")
	}
	for _, s := range []string{"DEAD", "x0", "-1"} {
		if isLowerHex(s) {
			t.Fatalf("isLowerHex(%q) = true", s)
		}
	}
}

func TestEvictTailLockedEmptyIsNil(t *testing.T) {
	c := NewCache(1024)
	if got := c.evictTailLocked(); got != nil {
		t.Fatalf("evict on empty cache = %#v", got)
	}
}

func TestRestoreAppendMRURejections(t *testing.T) {
	if NewCache(0).restoreAppendMRU("k", []byte{1}) {
		t.Fatal("unbounded restore accepted")
	}
	small := NewCache(10)
	if small.restoreAppendMRU("k", make([]byte, 8)) {
		t.Fatal("over-budget restore accepted")
	}
	ok := NewCache(1024)
	if !ok.restoreAppendMRU("k", []byte{1}) {
		t.Fatal("restore rejected")
	}
	if ok.restoreAppendMRU("k", []byte{1}) {
		t.Fatal("duplicate restore accepted")
	}
}

func TestAutoTuneCacheBudgetChoices(t *testing.T) {
	original := totalSystemMemory
	t.Cleanup(func() { totalSystemMemory = original })

	totalSystemMemory = func() uint64 { return 0 }
	if got := autoTuneCache(); got != 100*1024*1024 {
		t.Fatalf("no-memory budget = %d", got)
	}

	totalSystemMemory = func() uint64 { return 1 << 20 }
	if got := autoTuneCache(); got != 1<<19 {
		t.Fatalf("tiny-host budget = %d, want the half-machine ceiling", got)
	}

	totalSystemMemory = func() uint64 { return 8 << 30 }
	if got := autoTuneCache(); got != int64(float64(8<<30-(8<<30)/10-(8<<30)/4)*0.2) {
		t.Fatalf("8GiB budget = %d", got)
	}
}

func TestParseCacheConfigRejectsZeroSize(t *testing.T) {
	if _, err := parseCacheConfig("0"); err == nil || !strings.Contains(err.Error(), "must be positive") {
		t.Fatalf("zero cache size = %v", err)
	}
}

func TestPersistenceValueBranches(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	s.persistenceMu.Lock()
	s.cacheFile, s.cacheSave = "f", "1s"
	s.cacheRestoreLimit, s.cacheRestoreReserve, s.cacheSaveRateLimit = "", "", ""
	s.persistenceMu.Unlock()

	if got := s.persistenceValue("file"); got != "f" {
		t.Fatalf("file = %q", got)
	}
	if got := s.persistenceValue("limit"); got != "auto" {
		t.Fatalf("limit = %q", got)
	}
	if got := s.persistenceValue("reserve"); got != "10%" {
		t.Fatalf("reserve = %q", got)
	}
	if got := s.persistenceValue("rate"); got != "0" {
		t.Fatalf("rate = %q", got)
	}
	if got := s.persistenceValue("bogus"); got != "" {
		t.Fatalf("unknown = %q", got)
	}
	s.persistenceMu.Lock()
	s.cacheRestoreLimit, s.cacheRestoreReserve, s.cacheSaveRateLimit = "64MB", "1%", "10MB"
	s.persistenceMu.Unlock()
	if s.persistenceValue("limit") != "64MB" || s.persistenceValue("reserve") != "1%" || s.persistenceValue("rate") != "10MB" {
		t.Fatal("configured persistence values were not reported")
	}
}

func TestConfigPasswordSetterRequiresLoopback(t *testing.T) {
	s := New("0.0.0.0:6379", registry.New(), "", "", nil)
	defer s.Close()
	var setter func(*Server, string) error
	for _, p := range s.configParams() {
		if p.name == "password" {
			setter = p.set
		}
	}
	if setter == nil {
		t.Fatal("password param missing")
	}
	if err := setter(s, "secret"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("exposed password set = %v", err)
	}

	loop := New("127.0.0.1:6379", registry.New(), "", "", nil)
	defer loop.Close()
	if err := setter(loop, "secret"); err != nil {
		t.Fatalf("loopback password set = %v", err)
	}
	if loop.password.Load().(string) != "secret" {
		t.Fatal("password not stored")
	}
}

func TestConfigSetValidationEdges(t *testing.T) {
	s := New("127.0.0.1:6379", registry.New(), "", "1MB", nil)
	defer s.Close()

	if err := s.setConfigCacheSave("-1s"); err == nil || !strings.Contains(err.Error(), "positive duration") {
		t.Fatalf("negative save interval = %v", err)
	}
	if err := s.setConfigCacheSave("1s"); err == nil || !strings.Contains(err.Error(), "requires cache_file") {
		t.Fatalf("save without file = %v", err)
	}
	if err := s.setConfigCacheSaveOnShutdown("sometimes"); err == nil || !strings.Contains(err.Error(), "true or false") {
		t.Fatalf("bad shutdown flag = %v", err)
	}
	if err := s.setConfigCacheSaveRate("bogus"); err == nil {
		t.Fatal("bad save rate accepted")
	}
	if err := s.setConfigCache("   "); err == nil || !strings.Contains(err.Error(), "cannot be disabled") {
		t.Fatalf("empty cache = %v", err)
	}
	var target atomic.Int64
	if err := int64CapSetter(&target, "cap")(nil, "x"); err == nil || !strings.Contains(err.Error(), "non-negative") {
		t.Fatalf("bad int64 cap = %v", err)
	}
	if err := int64CapSetter(&target, "cap")(nil, "-1"); err == nil {
		t.Fatal("negative int64 cap accepted")
	}
}

func TestHandleConfigUnknownSubcommand(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{}
	s.handleConfig(conn, rawCmd("CONFIG", "BOGUS"))
	if len(conn.errs) != 1 || !strings.Contains(conn.errs[0], "unknown CONFIG subcommand") {
		t.Fatalf("reply = %q", conn.errs)
	}
}

func TestShutdownCountdownPastDeadline(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	s.graceDeadline.Store(time.Now().Add(-time.Second).UnixNano())
	if got := s.shutdownCountdown(); got != 0 {
		t.Fatalf("past countdown = %d, want 0", got)
	}
}

func TestMonitorCapacityAndTruncation(t *testing.T) {
	m := NewMonitor(0)
	long := strings.Repeat("m", maxMonitorModelLen+10)
	m.Add(MonitorEvent{Model: long})
	events := m.Since(0, 0)
	if len(events) != 1 {
		t.Fatalf("Since(limit 0) = %d events, want 1", len(events))
	}
	if got := len(events[0].Model); got != maxMonitorModelLen {
		t.Fatalf("model retained %d chars, want %d", got, maxMonitorModelLen)
	}
}

func TestDocPanicsForUnknownCommand(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil || !strings.Contains(recovered.(string), "no contract doc") {
			t.Fatalf("panic = %v", recovered)
		}
	}()
	doc("NOT.A.COMMAND")
}

func TestTelemetrySnapshotReadsCacheStats(t *testing.T) {
	s := New("", registry.New(), "", "1MB", nil)
	defer s.Close()
	s.cache.Set("txt:m:abc", make([]byte, 8))
	if _, ok := s.cache.Get("txt:m:abc"); !ok {
		t.Fatal("cache get missed")
	}
	if got := s.telemetrySnapshot().CacheHits; got != 1 {
		t.Fatalf("telemetry cache hits = %d", got)
	}
}

func TestOptionSetters(t *testing.T) {
	s := New("", registry.New(), "", "", nil, WithMaxImagePixels(7))
	defer s.Close()
	if s.maxImagePixels.Load() != 7 {
		t.Fatalf("max image pixels = %d", s.maxImagePixels.Load())
	}

	path := filepath.Join(t.TempDir(), "cache.embcache")
	p := New("", registry.New(), "", "", nil, WithPersistence(PersistenceConfig{File: path, SaveInterval: 2 * time.Second}))
	defer p.Close()
	if p.cacheSave != "2s" {
		t.Fatalf("cacheSave = %q", p.cacheSave)
	}

	s.SetVersion("9.9.9")
	if s.version != "9.9.9" {
		t.Fatalf("version = %q", s.version)
	}
	s.SetTLSConfigPaths("cert", "key")
	if s.tlsCert != "cert" || s.tlsKey != "key" {
		t.Fatal("TLS paths not stored")
	}
}

func TestMultiPairFanOutClampsToPairs(t *testing.T) {
	s := &Server{fanOut: 2}
	if got := s.multiPairFanOut(5); got != 2 {
		t.Fatalf("fanOut = %d", got)
	}
	if got := s.multiPairFanOut(1); got != 1 {
		t.Fatalf("fanOut for one pair = %d", got)
	}
	s.fanOut = 0
	if got := s.multiPairFanOut(4); got < 1 {
		t.Fatalf("default fanOut = %d", got)
	}
}

func TestSignalShutdownFlagsSelectsSource(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	s.shutdownOnSigint.Store("now")
	if flags := s.SignalShutdownFlags("SIGINT"); !flags.Now {
		t.Fatalf("SIGINT flags = %#v", flags)
	}
	s.shutdownOnSigterm.Store("force")
	if flags := s.SignalShutdownFlags("SIGTERM"); !flags.Force {
		t.Fatalf("SIGTERM flags = %#v", flags)
	}
}

func TestWithShutdownConfigFallsBackOnInvalidFlags(t *testing.T) {
	s := New("", registry.New(), "", "", nil,
		WithShutdownConfig(30, "bogus", "save nosave"))
	defer s.Close()
	if got := s.shutdownOnSigterm.Load().(string); got != config.DefaultShutdownFlags {
		t.Fatalf("sigterm fallback = %q", got)
	}
	if got := s.shutdownOnSigint.Load().(string); got != config.DefaultShutdownFlags {
		t.Fatalf("sigint fallback = %q", got)
	}
}

func TestAdmitCommandRefusesAfterDraining(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{state: &connState{}}
	s.beginDraining()
	if _, ok := s.admitCommand(conn); ok {
		t.Fatal("admission succeeded while shutting down")
	}
	if !conn.closed {
		t.Fatal("refused connection was not closed")
	}
}

func TestAcceptConnRefusals(t *testing.T) {
	draining := New("", registry.New(), "", "", nil)
	defer draining.Close()
	draining.beginDraining()
	if draining.acceptConn(&recConn{state: &connState{}}) {
		t.Fatal("accept succeeded while shutting down")
	}

	capped := New("", registry.New(), "", "", nil, WithMaxConnections(1))
	defer capped.Close()
	first := &recConn{state: &connState{}}
	if !capped.acceptConn(first) {
		t.Fatal("first connection refused")
	}
	if capped.acceptConn(&recConn{state: &connState{}}) {
		t.Fatal("connection beyond the cap accepted")
	}
}

func TestShutdownAllowedRejectsUnparseableAddress(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	if s.shutdownAllowed(&recConn{addr: "not-an-address"}) {
		t.Fatal("unparseable remote address allowed")
	}
}

// closeErrListener fails its Close so closeRedcon propagates the error.
type closeErrListener struct {
	net.Listener
	accepted chan struct{}
	once     atomic.Bool
}

func (l *closeErrListener) Accept() (net.Conn, error) {
	if l.once.CompareAndSwap(false, true) {
		close(l.accepted)
	}
	return l.Listener.Accept()
}

func (l *closeErrListener) Close() error {
	_ = l.Listener.Close()
	return errors.New("injected listener close failure")
}

func TestCloseRedconPropagatesCloseError(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &closeErrListener{Listener: ln, accepted: make(chan struct{})}
	go func() { _ = s.srv.Serve(wrapped) }()
	<-wrapped.accepted
	if err := s.closeRedcon(); err == nil || !strings.Contains(err.Error(), "injected listener close") {
		t.Fatalf("closeRedcon = %v", err)
	}
}

func TestRestoreSnapshotReportsZeroEffectiveLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.embcache")
	s := New("", registry.New(), "", "1MB", nil, WithPersistence(PersistenceConfig{File: path}))
	defer s.Close()
	s.restoreSnapshot(PersistenceConfig{File: path, RestoreLimit: "auto", RestoreReserve: "100%"})
	status := s.snapshot.Status()
	if !strings.Contains(status.RestoreError, "zero") {
		t.Fatalf("restore error = %q", status.RestoreError)
	}
}

func TestAdmitQuarantineDiscardsOnFingerprintError(t *testing.T) {
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	s := New("", reg, "", "1MB", nil)
	defer s.Close()
	entry, err := reg.Resolve("test")
	if err != nil {
		t.Fatal(err)
	}
	s.quarantine = map[string]restoreQuarantine{
		"test": {fingerprint: "stored", bytes: 56, entries: []pendingRestoreEntry{{Key: "txt:test:x", Value: make([]byte, 4)}}},
	}
	s.quarantineBytes = 56
	s.admitQuarantine("test", entry)
	if len(s.quarantine) != 0 || s.quarantineBytes != 0 {
		t.Fatalf("quarantine not cleared: %#v bytes=%d", s.quarantine, s.quarantineBytes)
	}
	if s.cache.Stats().Entries != 0 {
		t.Fatal("mismatched quarantined entries were admitted")
	}
}

func TestPreloadScriptRejectsOversizedSource(t *testing.T) {
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	s := New("", reg, "", "", nil)
	defer s.Close()
	_, err := s.PreloadScript("test", strings.Repeat("x", script.DefaultMaxScriptBytes+1))
	if !errors.Is(err, script.ErrScriptTooLarge) {
		t.Fatalf("oversized preload = %v", err)
	}
}

func TestIsExemptEmptyCommand(t *testing.T) {
	if isExempt(redcon.Command{}) {
		t.Fatal("empty command exempted")
	}
}

func TestAUTHAndHELLOArityErrors(t *testing.T) {
	s := New("", registry.New(), "secret", "", nil)
	defer s.Close()
	auth := &recConn{state: &connState{}}
	s.handleAUTH(auth, rawCmd("AUTH", "a", "b"))
	if len(auth.errs) != 1 || !strings.Contains(auth.errs[0], "wrong number") {
		t.Fatalf("AUTH reply = %q", auth.errs)
	}
	hello := &recConn{state: &connState{}}
	s.handleHELLO(hello, rawCmd("HELLO", "2", "3"))
	if len(hello.errs) != 1 || !strings.Contains(hello.errs[0], "wrong number") {
		t.Fatalf("HELLO reply = %q", hello.errs)
	}
}

func TestSAVERequiresPersistenceControl(t *testing.T) {
	s := New("0.0.0.0:6379", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{}
	s.handleSAVE(conn, rawCmd("EMB.SAVE"))
	if len(conn.errs) != 1 || !strings.Contains(conn.errs[0], "requires a configured password") {
		t.Fatalf("SAVE reply = %q", conn.errs)
	}
}

func TestCacheFlushDropsModelQuarantine(t *testing.T) {
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	s := New("", reg, "", "", nil)
	defer s.Close()
	s.quarantine = map[string]restoreQuarantine{"test": {bytes: 56}}
	s.quarantineBytes = 56
	s.handleCACHEFLUSH(&recConn{}, rawCmd("EMB.CACHE.FLUSH", "test"))
	if len(s.quarantine) != 0 || s.quarantineBytes != 0 {
		t.Fatalf("quarantine survived flush: %#v bytes=%d", s.quarantine, s.quarantineBytes)
	}
}

func TestEmbedTextsErrorSurfaces(t *testing.T) {
	entry := &registry.ModelEntry{Name: "test", Dim: 4, Pool: errPool(t)}

	noCache := New("", registry.New(), "", "", nil)
	defer noCache.Close()
	if _, _, err := noCache.embedTexts(context.Background(), entry, "test", []string{"x"}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("session error = %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := noCache.embedTexts(canceled, entry, "test", []string{"x"}); err == nil {
		t.Fatal("canceled embed succeeded")
	}

	withCache := New("", registry.New(), "", "1MB", nil)
	defer withCache.Close()
	if _, _, err := withCache.embedTexts(context.Background(), entry, "test", []string{"x"}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("cached-path session error = %v", err)
	}

	closedPool := errPool(t)
	closedEntry := &registry.ModelEntry{Name: "closed", Dim: 4, Pool: closedPool}
	closedPool.Close()
	if _, _, err := withCache.embedTexts(context.Background(), closedEntry, "closed", []string{"x"}); err == nil || !errors.Is(err, pipeline.ErrClosed) {
		t.Fatalf("closed pool error = %v", err)
	}
}

func TestListenErrors(t *testing.T) {
	t.Run("ListenAndServe", func(t *testing.T) {
		s := New("127.0.0.1:-1", registry.New(), "", "", nil)
		defer s.Close()
		if err := s.ListenAndServe(); err == nil || !strings.Contains(err.Error(), "listening on") {
			t.Fatalf("ListenAndServe = %v", err)
		}
	})
	t.Run("Start", func(t *testing.T) {
		s := New("127.0.0.1:-1", registry.New(), "", "", nil)
		defer s.Close()
		if _, err := s.Start(); err == nil || !strings.Contains(err.Error(), "listening on") {
			t.Fatalf("Start = %v", err)
		}
	})
}

func TestHandleEMBReportsInferenceError(t *testing.T) {
	s := New("", testRegWithErrPool(t, "test"), "", "", nil)
	defer s.Close()
	conn := &recConn{state: &connState{}}
	s.handleEMB(conn, rawCmd("EMB", "test", "hello"))
	if len(conn.errs) != 1 || !strings.Contains(conn.errs[0], "boom") {
		t.Fatalf("EMB reply = %q", conn.errs)
	}
}

func TestMonitorRESP3ErrAndAttribution(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	s.monitor.Add(MonitorEvent{Model: "m", Err: true, Attributed: false})
	conn := &recConn{proto: 3}
	s.handleMonitor(conn, rawCmd("MONITOR"))
	if len(conn.mapSizes) != 1 || conn.mapSizes[0] != 12 {
		t.Fatalf("event map size = %v", conn.mapSizes)
	}
	if len(conn.ints) < 7 {
		t.Fatalf("event ints = %v", conn.ints)
	}
	if conn.ints[4] != 1 || conn.ints[6] != 0 {
		t.Fatalf("err/attributed ints = %v", conn.ints)
	}
}

func TestMODELSReportsEmptyShape(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()

	resp3 := &recConn{proto: 3}
	s.handleMODELS(resp3, rawCmd("EMB.MODELS"))
	if len(resp3.mapSizes) != 1 || resp3.mapSizes[0] != 0 {
		t.Fatalf("RESP3 empty MODELS = %v", resp3.mapSizes)
	}
	resp2 := &recConn{proto: 2}
	s.handleMODELS(resp2, rawCmd("EMB.MODELS"))
	if len(resp2.arraySizes) != 1 || resp2.arraySizes[0] != 0 {
		t.Fatalf("RESP2 empty MODELS = %v", resp2.arraySizes)
	}
}

func TestINFOHandlerErrors(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	bare := &recConn{}
	s.handleINFO(bare, rawCmd("EMB.INFO"))
	if len(bare.errs) != 1 || !strings.Contains(bare.errs[0], "wrong number") {
		t.Fatalf("bare INFO = %q", bare.errs)
	}
	unknown := &recConn{}
	s.handleINFO(unknown, rawCmd("EMB.INFO", "ghost"))
	if len(unknown.errs) != 1 || !strings.Contains(unknown.errs[0], "ghost") {
		t.Fatalf("unknown INFO = %q", unknown.errs)
	}
}

func TestWriteMultiResultValuesResolveError(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{}
	pairs := [][]byte{[]byte("ghost"), []byte("text")}
	results := [][]byte{{1, 2, 3, 4}}
	writeMultiResult(conn, s, formatVALUES, pairs, results, 1, 1)
	if conn.nulls != 1 {
		t.Fatalf("nulls = %d, want 1", conn.nulls)
	}
}

func TestCommandSizeGuardRejectsOversizedCommand(t *testing.T) {
	addr, srv := serveTestWithServer(t)
	srv.maxCommandBytes.Store(10)
	c := dial(t, addr)
	c.Write([]byte("*1\r\n$4\r\nPING\r\n"))
	resp := readRESP(t, c)
	if !strings.Contains(resp, "exceeds max_command_bytes") {
		t.Fatalf("oversized command reply = %q", resp)
	}
}

func TestAdmissionBusyMessage(t *testing.T) {
	cases := []struct {
		err  error
		want string
		busy bool
	}{
		{errors.New("other"), "", false},
		{permit.ErrBusy, "ERR busy: admission queue full", true},
		{context.Canceled, "ERR busy: request abandoned", true},
	}
	for _, tc := range cases {
		got, busy := admissionBusyMessage(tc.err)
		if got != tc.want || busy != tc.busy {
			t.Fatalf("admissionBusyMessage(%v) = %q,%v", tc.err, got, busy)
		}
	}
}

func TestAccountedCloseOfRejectedConnection(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{state: &connState{}}
	s.beginDraining()
	if s.acceptConn(conn) {
		t.Fatal("accept after drain")
	}
	if s.conns.Load() != 0 {
		t.Fatalf("refused connection counted: %d", s.conns.Load())
	}
}

// gateErrListener fails Accept without being closed.
type gateErrListener struct{}

func (gateErrListener) Accept() (net.Conn, error) { return nil, errors.New("accept failed") }
func (gateErrListener) Close() error              { return nil }
func (gateErrListener) Addr() net.Addr            { return &net.TCPAddr{} }

func TestGateListenerPassesThroughUnclosedAcceptError(t *testing.T) {
	g := newGateListener(gateErrListener{})
	if _, err := g.Accept(); err == nil || !strings.Contains(err.Error(), "accept failed") {
		t.Fatalf("Accept error = %v", err)
	}
}

func TestShutdownAbortedAfterGraceWindow(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	// shutdownRunning true with a cleared cancel models an ABORT landing
	// between Shutdown marking the sequence and its post-grace check.
	s.shutdownMu.Lock()
	s.shutdownRunning = true
	s.shutdownCancel = nil
	s.shutdownMu.Unlock()
	s.shutdownTimeout.Store(0)
	err := s.Shutdown(context.Background(), config.ShutdownFlags{})
	if !errors.Is(err, ErrShutdownAborted) {
		t.Fatalf("Shutdown = %v, want ErrShutdownAborted", err)
	}
}

func TestShutdownMarksPending(t *testing.T) {
	var pending atomic.Bool
	s := New("", registry.New(), "", "", nil, WithShutdownRequests(nil, &pending))
	defer s.Close()
	s.shutdownTimeout.Store(0)
	if err := s.Shutdown(context.Background(), config.ShutdownFlags{}); err != nil {
		t.Fatalf("Shutdown = %v", err)
	}
	if !pending.Load() {
		t.Fatal("shutdown pending flag not set")
	}
}

func TestShutdownForceFlagAndAbortRelease(t *testing.T) {
	requests := make(chan ShutdownRequest, 1)
	s := New("", registry.New(), "", "", nil, WithShutdownRequests(requests, nil))
	defer s.Close()
	conn := &recConn{addr: "127.0.0.1:1234", state: &connState{}}
	done := make(chan struct{})
	go func() {
		s.handleSHUTDOWN(conn, shutdownCmd("FORCE"))
		close(done)
	}()
	req := <-requests
	if !req.Flags.Force {
		t.Fatalf("flags = %#v", req.Flags)
	}
	if !s.abortShutdown() {
		t.Fatal("abort refused")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SHUTDOWN caller not released by ABORT")
	}
	if len(conn.errs) != 1 || conn.errs[0] != errShutdownAbortedText {
		t.Fatalf("ABORT reply = %q", conn.errs)
	}
}

func TestShutdownWithoutRequestLoopRunsInline(t *testing.T) {
	s := New("", registry.New(), "", "", nil)
	defer s.Close()
	conn := &recConn{addr: "127.0.0.1:1234", state: &connState{}}
	done := make(chan struct{})
	go func() {
		s.handleSHUTDOWN(conn, shutdownCmd("NOW"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inline SHUTDOWN did not finish")
	}
	if !s.shuttingDown.Load() {
		t.Fatal("inline SHUTDOWN did not stop clients")
	}
}

func TestOpenSnapshotFileSeamRestores(t *testing.T) {
	// Guard that the snapshot read seam defaults to the real filesystem.
	original := openSnapshotFile
	t.Cleanup(func() { openSnapshotFile = original })
	path := filepath.Join(t.TempDir(), "missing.embcache")
	result, err := readSnapshot(path, 1024, testFingerprints())
	if err != nil || result.Found {
		t.Fatalf("missing snapshot = %#v, %v", result, err)
	}
	_ = os.Remove(path)
}
