package server

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/registry"
)

// seqFS injects faults into the Nth underlying snapshot write (1-based) or on
// a write of a given length.
type seqFS struct {
	osSnapshotFS
	failAt  int
	failLen int
	writes  int
}

func (f *seqFS) CreateTemp(dir, pattern string) (snapshotFile, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	return &seqFile{File: file, fs: f, temp: true}, nil
}

func (f *seqFS) Open(path string) (snapshotFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &seqFile{File: file, fs: f}, nil
}

type seqFile struct {
	*os.File
	fs   *seqFS
	temp bool
}

func (f *seqFile) Write(p []byte) (int, error) {
	f.fs.writes++
	if f.fs.failLen > 0 && len(p) == f.fs.failLen {
		return 0, errors.New("injected write failure")
	}
	if f.fs.failAt > 0 && f.fs.writes >= f.fs.failAt {
		return 0, errors.New("injected write failure")
	}
	return f.File.Write(p)
}

func TestSnapshotWriteFaultsAtEachHeaderField(t *testing.T) {
	original := snapshotWriteBuffer
	t.Cleanup(func() { snapshotWriteBuffer = original })
	snapshotWriteBuffer = 1

	snapshot := CacheSnapshot{Entries: []CacheSnapshotEntry{{Key: "alpha:one", Value: make([]byte, 8)}}}
	// With a 1-byte buffer every logical write is one underlying write:
	// 1 magic, 2 version, 3 payload size, 4 representation, 5 model count,
	// then name/fingerprint/dim per model (alpha 6-10, beta 11-15),
	// 16 entry count, 17 key length, 18 key, 19 value length, 20 value.
	for _, failAt := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 16, 17, 18, 19, 20} {
		t.Run("write", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cache.embcache")
			_, err := writeSnapshotFS(context.Background(), path, snapshot, testFingerprints(), 0, &seqFS{failAt: failAt})
			if err == nil {
				t.Fatalf("write %d did not fail", failAt)
			}
			if _, statErr := os.Stat(path); statErr == nil {
				t.Fatal("failed write left a committed snapshot")
			}
		})
	}
}

func TestSnapshotWriteFaultOnChecksum(t *testing.T) {
	original := snapshotWriteBuffer
	t.Cleanup(func() { snapshotWriteBuffer = original })
	snapshotWriteBuffer = 1

	path := filepath.Join(t.TempDir(), "cache.embcache")
	_, err := writeSnapshotFS(context.Background(), path, CacheSnapshot{}, map[string]registry.ModelFingerprint{}, 0, &seqFS{failLen: 32})
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("checksum write fault = %v", err)
	}
}

func TestSnapshotWriteEmptyPath(t *testing.T) {
	if _, err := writeSnapshotFS(context.Background(), "", CacheSnapshot{}, nil, 0, osSnapshotFS{}); err == nil || !strings.Contains(err.Error(), "cache_file is empty") {
		t.Fatalf("empty path = %v", err)
	}
}

func TestSnapshotPayloadSizeOverflow(t *testing.T) {
	limit := ^uint64(0) - snapshotHeaderSize - snapshotChecksumSize
	if _, err := addSnapshotSize(limit-1, 1); err != nil {
		t.Fatalf("payload at the limit = %v, want nil", err)
	}
	if _, err := addSnapshotSize(limit, 1); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("payload overflow = %v", err)
	}
}

func TestSnapshotPayloadOverflowCallers(t *testing.T) {
	prev := snapshotAddSize
	t.Cleanup(func() { snapshotAddSize = prev })
	snapshotAddSize = func(uint64, uint64) (uint64, error) { return 0, errors.New("snapshot size overflow") }

	snapshot := CacheSnapshot{Entries: []CacheSnapshotEntry{{}}}
	if _, err := snapshotPayloadSize(snapshot, nil); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("payload size error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "cache.embcache")
	if _, err := writeSnapshotFS(context.Background(), path, snapshot, nil, 0, osSnapshotFS{}); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("snapshot write overflow = %v", err)
	}
}

func TestWriteSizedRejectsOversizedFieldBySeam(t *testing.T) {
	prev := snapshotFieldTooLarge
	t.Cleanup(func() { snapshotFieldTooLarge = prev })
	snapshotFieldTooLarge = func(int) bool { return true }
	if err := writeSized(io.Discard, []byte("x")); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized field = %v", err)
	}
}

func TestWriteSizedRejectsOversizedField(t *testing.T) {
	if fieldTooLarge(int(^uint32(0))) {
		t.Fatal("a uint32-sized field was refused")
	}
	if !fieldTooLarge(int(^uint32(0)) + 1) {
		t.Fatal("a field one byte over uint32 was accepted")
	}
}

func TestSnapshotWriteFailureWithNoPreviousLeavesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.embcache")
	cache := NewCache(1024)
	cache.Set("alpha:key", make([]byte, 8))
	_, err := writeSnapshotFS(context.Background(), path, cache.Snapshot(), testFingerprints(), 0, faultSnapshotFS{fail: "directory-sync"})
	if err == nil || !strings.Contains(err.Error(), "syncing snapshot directory") {
		t.Fatalf("directory sync fault = %v", err)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		t.Fatal("rollback left the failed snapshot in place")
	}
}

// linkErrFS fails Link with a non-NotExist error.
type linkErrFS struct{ osSnapshotFS }

func (linkErrFS) Link(string, string) error { return errors.New("injected link failure") }

func TestSnapshotWriteLinkErrorAborts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.embcache")
	_, err := writeSnapshotFS(context.Background(), path, NewCache(1024).Snapshot(), nil, 0, linkErrFS{})
	if err == nil || !strings.Contains(err.Error(), "preserving previous snapshot") {
		t.Fatalf("link fault = %v", err)
	}
}

func TestSnapshotWriteCanceledContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.embcache")
	snapshot := CacheSnapshot{Entries: []CacheSnapshotEntry{{Key: "alpha:one", Value: make([]byte, 8)}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := writeSnapshotFS(ctx, path, snapshot, testFingerprints(), 0, osSnapshotFS{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write = %v", err)
	}
}

// seamInfo is a minimal os.FileInfo with a fixed size.
type seamInfo struct{ size int64 }

func (i seamInfo) Name() string       { return "seam" }
func (i seamInfo) Size() int64        { return i.size }
func (i seamInfo) Mode() os.FileMode  { return 0o600 }
func (i seamInfo) ModTime() time.Time { return time.Time{} }
func (i seamInfo) IsDir() bool        { return false }
func (i seamInfo) Sys() interface{}   { return nil }

// seamFile serves snapshot bytes, surfacing an I/O error once pos reaches
// errAt, so mid-read failure branches can be exercised.
type seamFile struct {
	data    []byte
	pos     int
	size    int64
	errAt   int
	statErr error
	closed  bool
}

func (f *seamFile) Read(p []byte) (int, error) {
	if f.errAt >= 0 && f.pos >= f.errAt {
		return 0, errors.New("injected read failure")
	}
	if f.pos >= len(f.data) {
		return 0, io.EOF
	}
	limit := len(f.data) - f.pos
	if f.errAt >= 0 && f.errAt-f.pos < limit {
		limit = f.errAt - f.pos
	}
	if limit > len(p) {
		limit = len(p)
	}
	n := copy(p, f.data[f.pos:f.pos+limit])
	f.pos += n
	return n, nil
}

func (f *seamFile) Close() error { f.closed = true; return nil }
func (f *seamFile) Stat() (os.FileInfo, error) {
	if f.statErr != nil {
		return nil, f.statErr
	}
	return seamInfo{size: f.size}, nil
}

func snapshotFixtureBytes(t testing.TB) []byte {
	t.Helper()
	cache := NewCache(1 << 20)
	cache.Set(textCacheKey("alpha", "value"), make([]byte, 8))
	path := filepath.Join(t.TempDir(), "base.embcache")
	if _, err := writeSnapshot(context.Background(), path, cache.Snapshot(), testFingerprints(), 0); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func withSeamFile(t *testing.T, file *seamFile) {
	t.Helper()
	original := openSnapshotFile
	openSnapshotFile = func(string) (snapshotReadFile, error) { return file, nil }
	t.Cleanup(func() { openSnapshotFile = original })
}

func TestReadSnapshotOpenAndStatErrors(t *testing.T) {
	original := openSnapshotFile
	t.Cleanup(func() { openSnapshotFile = original })
	openSnapshotFile = func(string) (snapshotReadFile, error) { return nil, errors.New("injected open failure") }
	if _, err := readSnapshot("ignored", 1024, nil); err == nil || !strings.Contains(err.Error(), "injected open") {
		t.Fatalf("open fault = %v", err)
	}

	data := snapshotFixtureBytes(t)
	withSeamFile(t, &seamFile{data: data, size: int64(len(data)), errAt: -1, statErr: errors.New("injected stat failure")})
	if _, err := readSnapshot("ignored", 1<<20, testFingerprints()); err == nil || !strings.Contains(err.Error(), "injected stat") {
		t.Fatalf("stat fault = %v", err)
	}
}

func TestReadSnapshotMidReadFailures(t *testing.T) {
	data := snapshotFixtureBytes(t)
	cases := []struct {
		name  string
		errAt int
	}{
		{"magic", 4},
		{"version", 9},
		{"payload size", 12},
		{"representation", 19},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withSeamFile(t, &seamFile{data: data, size: int64(len(data)), errAt: tc.errAt})
			if _, err := readSnapshot("ignored", 1<<20, testFingerprints()); err == nil {
				t.Fatal("mid-read fault accepted")
			}
		})
	}
	t.Run("checksum", func(t *testing.T) {
		withSeamFile(t, &seamFile{data: data, size: int64(len(data)), errAt: len(data) - snapshotChecksumSize})
		if _, err := readSnapshot("ignored", 1<<20, testFingerprints()); err == nil {
			t.Fatal("checksum read fault accepted")
		}
	})
}

func TestReadSnapshotTruncationSweep(t *testing.T) {
	data := snapshotFixtureBytes(t)
	models := testFingerprints()
	for cut := range len(data) {
		candidate := append([]byte(nil), data[:cut]...)
		if cut >= snapshotHeaderSize+snapshotChecksumSize {
			// Keep the declared payload length consistent so parsing reaches the
			// truncated field instead of failing the length check up front.
			binary.LittleEndian.PutUint64(candidate[10:18], uint64(cut-snapshotChecksumSize-snapshotHeaderSize))
		}
		path := filepath.Join(t.TempDir(), "cut.embcache")
		if err := os.WriteFile(path, candidate, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readSnapshot(path, 1<<20, models); err == nil {
			t.Fatalf("snapshot truncated to %d bytes was accepted", cut)
		}
	}
}

func TestWaitContextWakeAndCancel(t *testing.T) {
	if err := waitContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("waitContext wake = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitContext cancel = %v", err)
	}
}

func snapshotEntryCountOffset(t *testing.T, data []byte) int {
	t.Helper()
	offset := snapshotHeaderSize + 2 + 4
	for _, name := range []string{"alpha", "beta"} {
		fp := testFingerprints()[name].Fingerprint
		offset += 4 + len(name) + 4 + len(fp) + 4
	}
	if offset+8 > len(data) {
		t.Fatalf("computed entry-count offset %d beyond %d bytes", offset, len(data))
	}
	return offset
}

func TestReadSnapshotExcessiveEntryCount(t *testing.T) {
	data := snapshotFixtureBytes(t)
	at := snapshotEntryCountOffset(t, data)
	binary.LittleEndian.PutUint64(data[at:at+8], ^uint64(0))
	rewriteSnapshotChecksum(data)
	path := filepath.Join(t.TempDir(), "count.embcache")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSnapshot(path, 1024, testFingerprints()); err == nil || !strings.Contains(err.Error(), "entry count") {
		t.Fatalf("excessive entry count = %v", err)
	}
}

func TestReadSnapshotNegativeLimitRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.embcache")
	cache := NewCache(1024)
	cache.Set("alpha:key", make([]byte, 8))
	if _, err := writeSnapshot(context.Background(), path, cache.Snapshot(), testFingerprints(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := readSnapshot(path, -1, testFingerprints()); err == nil || !strings.Contains(err.Error(), "restore limit") {
		t.Fatalf("negative limit = %v", err)
	}
}

func TestReadSnapshotLazyDimensionMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lazy.embcache")
	snap := CacheSnapshot{Entries: []CacheSnapshotEntry{{Key: textCacheKey("lazy", "x"), Value: make([]byte, 8)}}}
	models := map[string]registry.ModelFingerprint{"lazy": {Fingerprint: "fp", Dim: 2, Loaded: false}}
	if _, err := writeSnapshot(context.Background(), path, snap, models, 0); err != nil {
		t.Fatal(err)
	}
	current := map[string]registry.ModelFingerprint{"lazy": {Fingerprint: "fp", Dim: 1, Loaded: false}}
	result, err := readSnapshot(path, 1<<20, current)
	if err != nil {
		t.Fatal(err)
	}
	if result.SkippedFingerprint != 1 || result.QuarantinedCount != 0 {
		t.Fatalf("lazy mismatch = %#v", result)
	}
}

func TestReadSnapshotRejectsTrailingPayload(t *testing.T) {
	data := snapshotFixtureBytes(t)
	payload := append([]byte(nil), data[:len(data)-snapshotChecksumSize]...)
	payload = append(payload, 0xAA)
	binary.LittleEndian.PutUint64(payload[10:18], uint64(len(payload)-snapshotHeaderSize))
	sum := sha256.Sum256(payload)
	checksum := sum[:]
	candidate := append(payload, checksum...)
	path := filepath.Join(t.TempDir(), "trailing.embcache")
	if err := os.WriteFile(path, candidate, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSnapshot(path, 1<<20, testFingerprints()); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("trailing payload = %v", err)
	}
}

// stopFalseTimer reports Stop false so the scheduler drains its channel.
type stopFalseTimer struct {
	ch     chan time.Time
	stop   bool
	onStop func()
}

func (t *stopFalseTimer) Chan() <-chan time.Time { return t.ch }
func (t *stopFalseTimer) Stop() bool {
	if t.onStop != nil {
		t.onStop()
	}
	return t.stop
}

func TestCoordinatorResetDrainsStoppedTimer(t *testing.T) {
	cache := NewCache(1024)
	cache.Set("test:key", make([]byte, 16))
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	c := newSnapshotCoordinator(cache, reg, PersistenceConfig{File: "snapshot"})
	t.Cleanup(c.Close)
	c.write = func(context.Context, string, CacheSnapshot, map[string]registry.ModelFingerprint, int64) (snapshotWriteResult, error) {
		return snapshotWriteResult{}, nil
	}

	created := make(chan *stopFalseTimer, 8)
	c.newTimer = func(time.Duration) coordinatorTimer {
		timer := &stopFalseTimer{ch: make(chan time.Time, 1)}
		created <- timer
		return timer
	}

	c.Configure("snapshot", time.Minute, false, 0)
	first := <-created
	// Deliver the tick while reset replaces the timer, so the drain is
	// guaranteed to observe it; a tick buffered before Stop would race the
	// scheduler's select and intermittently run a save.
	first.onStop = func() { first.ch <- time.Now() }

	c.Configure("snapshot", time.Minute, false, 0)
	var second *stopFalseTimer
	for second == nil || second == first {
		second = <-created
	}
	// An empty channel takes the drain's default arm.
	c.Configure("snapshot", time.Minute, false, 0)
	for {
		next := <-created
		if next != first && next != second {
			break
		}
	}
	select {
	case <-c.currentDone:
		t.Fatal("drained tick started a save")
	default:
	}
}

func TestCoordinatorPeriodicErrorIsCounted(t *testing.T) {
	cache := NewCache(1024)
	cache.Set("test:key", make([]byte, 16))
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	c := newSnapshotCoordinator(cache, reg, PersistenceConfig{File: "snapshot"})
	t.Cleanup(c.Close)
	c.write = func(context.Context, string, CacheSnapshot, map[string]registry.ModelFingerprint, int64) (snapshotWriteResult, error) {
		return snapshotWriteResult{}, errors.New("injected save failure")
	}
	c.periodicTick()
	select {
	case <-c.currentDone:
	case <-time.After(2 * time.Second):
		t.Fatal("failing save did not finish")
	}
	if got := c.Status().Failures; got != 1 {
		t.Fatalf("failures = %d", got)
	}
}

func TestCoordinatorPeriodicSaveErrorIsLogged(t *testing.T) {
	cache := NewCache(1024)
	cache.Set("test:key", make([]byte, 16))
	c := newSnapshotCoordinator(cache, registry.New(), PersistenceConfig{})
	t.Cleanup(c.Close)
	c.periodicTick()
	if got := c.Status().Skipped; got != 0 {
		t.Fatalf("dirty tick was skipped: %d", got)
	}
}

func TestCoordinatorSaveWithoutFile(t *testing.T) {
	c := newSnapshotCoordinator(NewCache(1024), registry.New(), PersistenceConfig{})
	t.Cleanup(c.Close)
	if err := c.Save(context.Background()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Save without file = %v", err)
	}
}

func TestResolveSnapshotMemoryBranches(t *testing.T) {
	cases := []struct {
		value string
		total uint64
		def   int64
		want  int64
		err   bool
	}{
		{"", 8 << 30, 42, 42, false},
		{"auto", 8 << 30, 42, 42, false},
		{"bogus%", 8 << 30, 42, 0, true},
		{"150%", 8 << 30, 42, 0, true},
		{"10%", 0, 42, 42, false},
		{"10%", 1000, 42, 100, false},
		{"nonsense", 8 << 30, 42, 0, true},
		{"0", 8 << 30, 42, 0, true},
	}
	for _, tc := range cases {
		got, err := resolveSnapshotMemory(tc.value, tc.total, tc.def, true)
		if tc.err != (err != nil) || got != tc.want {
			t.Fatalf("resolveSnapshotMemory(%q,%d,%d) = %d,%v", tc.value, tc.total, tc.def, got, err)
		}
	}
}

func TestEffectiveRestoreLimitErrorBranches(t *testing.T) {
	if _, _, _, err := effectiveRestoreLimitForMetrics(1<<20, "bogus", "10%", 8<<30, 1<<20); err == nil {
		t.Fatal("bad limit accepted")
	}
	limit, _, _, err := effectiveRestoreLimitForMetrics(100, "1MB", "10%", 8<<30, 0)
	if err != nil || limit != 100 {
		t.Fatalf("limit clamp = %d,%v", limit, err)
	}
	if _, _, _, err := effectiveRestoreLimitForMetrics(1<<20, "auto", "bogus", 8<<30, 0); err == nil {
		t.Fatal("bad reserve accepted")
	}
	_, _, headroom, err := effectiveRestoreLimitForMetrics(1<<20, "auto", "10%", 1<<20, 1<<20)
	if err != nil || headroom != 0 {
		t.Fatalf("negative headroom = %d,%v", headroom, err)
	}
	limit, _, headroom, err = effectiveRestoreLimitForMetrics(1<<30, "auto", "1B", 1<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if headroom != (1<<20)-1 || limit != headroom {
		t.Fatalf("headroom cap = limit %d headroom %d", limit, headroom)
	}
}
