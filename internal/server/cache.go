package server

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/docker/go-units"

	"github.com/elcuervo/emb/internal/registry"
)

type cacheEntry struct {
	key   string
	value []byte
	// seq orders entries across shards. It is the cache's global recency
	// clock: higher is more recent, so snapshots can merge shard-local lists
	// into one MRU-to-LRU order without a global lock on the hit path.
	seq uint64
}

// cacheModelStats tracks per-model cache activity for INFO's Keyspace section
// and for EMB.INFO's per-model counters. The counters are atomic because the
// shards update them concurrently; no lock is held on the hit path for them.
type cacheModelStats struct {
	hits, misses, evictions, entries, bytes atomic.Int64
	joined                                  atomic.Int64 // completed text followers; not cache hits or wire counters
}

type CacheModelStats struct {
	Hits      int64
	Misses    int64
	Evictions int64
	Entries   int64
	Bytes     int64
}

// cacheShardCount bounds lock contention without making the budget unworkable:
// the byte budget and eviction order stay global, only the maps and recency
// lists are split.
const cacheShardCount = 16

type cacheShard struct {
	mu      sync.Mutex
	ll      *list.List
	entries map[string]*list.Element
}

type cacheShards []*cacheShard

type Cache struct {
	// shards is swapped atomically when a restored staging cache is published;
	// readers keep using the snapshot they loaded, which stays valid.
	shards                  atomic.Pointer[cacheShards]
	maxBytes                atomic.Int64
	curBytes                atomic.Int64
	clock                   atomic.Uint64
	generation              atomic.Uint64
	snapshotAfterFirstShard func()
	hits                    atomic.Int64
	misses                  atomic.Int64
	evictions               atomic.Int64
	byModel                 sync.Map // model -> *cacheModelStats

	flushMu           sync.Mutex
	flushes           uint64
	flushedEntries    uint64
	lastFlushDuration time.Duration
	// budgetMu makes the add-and-evict pair atomic across shards. Reads (Get)
	// never take it, so hits are not serialized behind writes or snapshots.
	budgetMu sync.Mutex
	// restoreOrder records entries appended by restoreAppendMRU (MRU to LRU) so
	// publish can renumber their global sequence in that order.
	restoreOrder []*cacheEntry
	// restoreSeq counts restoreAppendMRU calls. Restored entries are numbered
	// downwards so the first appended (MRU) sorts first before publish.
	restoreSeq uint64
}

type CacheStats struct {
	Hits      int64
	Misses    int64
	Evictions int64
	Entries   int
	MaxBytes  int64
	CurBytes  int64
	// ByModel reports per-model hits/misses/evictions/entries. Callers must not
	// mutate the returned map.
	ByModel           map[string]CacheModelStats
	Generation        uint64
	Flushes           uint64
	FlushedEntries    uint64
	LastFlushDuration time.Duration
}

// CacheSnapshotEntry is a read-only view of one cache entry. Values published
// through Set are never mutated in place, so snapshot encoding can safely
// retain the slice after the cache lock is released; callers MUST NOT mutate
// Value, which would change live cache bytes.
type CacheSnapshotEntry struct {
	Key   string
	Value []byte
}

// CacheSnapshot is ordered most-recently-used to least-recently-used.
type CacheSnapshot struct {
	Entries         []CacheSnapshotEntry
	Generation      uint64
	CurBytes        int64
	CaptureDuration time.Duration
}

func NewCache(maxBytes int64) *Cache {
	c := &Cache{}
	c.maxBytes.Store(maxBytes)
	shards := make(cacheShards, cacheShardCount)
	for i := range shards {
		shards[i] = &cacheShard{ll: list.New(), entries: make(map[string]*list.Element)}
	}
	c.shards.Store(&shards)
	return c
}

func (c *Cache) shardFor(key string) *cacheShard {
	shards := c.shards.Load()
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return (*shards)[h%uint32(len(*shards))]
}

// modelOf extracts the model prefix from a cache key. Every key format ends in
// a fixed-width lowercase-hex digest, and model names may themselves contain
// colons, so the model is parsed positionally rather than up to the first
// colon:
//
//	text:   "txt:<model>:<sha256>"
//	image:  "img:<model>:<sha256>"
//	script: "<model>:<sha1(script)>:<sha256(args|text)>:<text>"
//
// Keys that do not match a known shape fall back to the first colon.
func modelOf(key string) string {
	for _, prefix := range []string{"txt:", "img:"} {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		if i := len(rest) - (sha256HexLen + 1); i >= 0 && rest[i] == ':' && isHexDigest(rest[i+1:]) {
			return rest[:i]
		}
		// An image key carries an output name after its digest
		// (img:<model>:<sha>:<output>), so the model is everything before the
		// digest rather than before the last segment.
		for i := 1; i+sha256HexLen < len(rest); i++ {
			if rest[i-1] == ':' && rest[i+sha256HexLen] == ':' && isHexDigest(rest[i:i+sha256HexLen]) {
				return rest[:i-1]
			}
		}
		return rest
	}
	for i := 0; i+sha1HexLen+2 <= len(key); i++ {
		if key[i] == ':' && key[i+sha1HexLen+1] == ':' && isLowerHex(key[i+1:i+sha1HexLen+1]) {
			return key[:i]
		}
	}
	if i := strings.IndexByte(key, ':'); i >= 0 {
		return key[:i]
	}
	return key
}

// embeddingCacheKey reports whether a cache key addresses a float32 embedding
// vector. Script replies (any other key shape) share the same cache map with
// arbitrary-length JSON values, so they cannot be length-checked against a
// dimension.
//
// A text entry holds exactly one dim-wide row; an image entry holds one row per
// emitted vector, so it can hold a whole patch grid (rows*dim*4 bytes). Its
// length is checked for that shape rather than for a single row.
func embeddingCacheKey(key string) bool {
	return strings.HasPrefix(key, "txt:") || strings.HasPrefix(key, "img:")
}

// validCacheValueLength reports whether a snapshot value has the byte length its
// key shape promises for a model of dimension dim: one row for a text entry, a
// whole number of rows for an image output, anything for a script reply.
func validCacheValueLength(key string, value []byte, dim int) bool {
	rowBytes := dim * 4
	if rowBytes <= 0 || !embeddingCacheKey(key) {
		return true
	}
	if strings.HasPrefix(key, "img:") {
		return len(value) > 0 && len(value)%rowBytes == 0
	}
	return len(value) == rowBytes
}

const (
	sha1HexLen   = 40
	sha256HexLen = 64
)

// isHexDigest reports whether s is a 64-character lowercase hex SHA-256 digest.
func isHexDigest(s string) bool { return isLowerHex(s) && len(s) == sha256HexLen }

// isLowerHex reports whether s consists solely of lowercase hex digits.
func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// textCacheKey namespaces text embeddings under "txt:" so a text can never
// collide with an image entry ("img:<model>:<sha256>") or a script reply-cache
// entry ("<model>:<sha>:..."), which share the same cache map. The text is
// hashed so keys stay bounded in length instead of embedding the payload.
func textCacheKey(model, text string) string {
	var digest textDigest
	digest.hash([]byte(text))
	return digest.key(model)
}

// Only the digest is independent of the model. Keep it in a fixed buffer so
// building a key needs no intermediate hex string.
type textDigest [sha256HexLen]byte

func (d *textDigest) hash(text []byte) {
	sum := sha256.Sum256(text)
	hex.Encode(d[:], sum[:])
}

func (d *textDigest) key(model string) string {
	return "txt:" + model + ":" + string(d[:])
}

// perModel returns (creating on demand) the stats bucket for a model.
func (c *Cache) perModel(model string) *cacheModelStats {
	if ms, ok := c.byModel.Load(model); ok {
		return ms.(*cacheModelStats)
	}
	ms, _ := c.byModel.LoadOrStore(model, &cacheModelStats{})
	return ms.(*cacheModelStats)
}

func (c *Cache) Get(key string) ([]byte, bool) {
	return c.lookup(key, true)
}

// A miss rechecked while registering a fill is not a new cache probe.
func (c *Cache) lookup(key string, countMiss bool) ([]byte, bool) {
	sh := c.shardFor(key)
	model := modelOf(key)
	ms := c.perModel(model)

	sh.mu.Lock()
	elem, ok := sh.entries[key]
	if !ok {
		sh.mu.Unlock()
		if countMiss {
			ms.misses.Add(1)
			c.misses.Add(1)
		}
		return nil, false
	}
	sh.ll.MoveToFront(elem)
	entry := elem.Value.(*cacheEntry)
	entry.seq = c.clock.Add(1)
	val := entry.value
	sh.mu.Unlock()

	ms.hits.Add(1)
	c.hits.Add(1)
	return val, true
}

func (c *Cache) Set(key string, value []byte) {
	entryBytes := int64(len(key) + len(value) + 48)
	if max := c.maxBytes.Load(); max > 0 && entryBytes > max {
		return
	}

	// Copy the value: callers pass sub-slices of a larger buffer (one row of a
	// batch-wide embedding buffer), and retaining one row would pin the batch.
	value = append([]byte(nil), value...)
	model := modelOf(key)
	sh := c.shardFor(key)

	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()

	sh.mu.Lock()
	if elem, ok := sh.entries[key]; ok {
		sh.ll.MoveToFront(elem)
		entry := elem.Value.(*cacheEntry)
		delta := int64(len(value) - len(entry.value))
		entry.value = value
		entry.seq = c.clock.Add(1)
		sh.mu.Unlock()
		c.curBytes.Add(delta)
		c.perModel(model).bytes.Add(delta)
	} else {
		elem := sh.ll.PushFront(&cacheEntry{key: key, value: value, seq: c.clock.Add(1)})
		sh.entries[key] = elem
		sh.mu.Unlock()
		c.curBytes.Add(entryBytes)
		ms := c.perModel(model)
		ms.entries.Add(1)
		ms.bytes.Add(entryBytes)
	}
	c.generation.Add(1)
	c.evict()
}

// evict removes least-recently-used entries across all shards until the global
// budget holds. Each shard's tail is its local LRU, so the globally oldest
// entry is the tail with the smallest sequence number.
func (c *Cache) evict() {
	for {
		max := c.maxBytes.Load()
		if max <= 0 || c.curBytes.Load() <= max {
			return
		}
		// Accounting can say over budget while no entry remains; stop rather
		// than spin on an empty cache.
		if !c.evictGlobalTail() {
			return
		}
	}
}

func (c *Cache) evictGlobalTail() bool {
	return c.evictTailLocked() != nil
}

// evictTailLocked removes the globally least-recently-used entry and returns it
// (nil when every shard is empty). The name keeps the historical white-box
// seam; the shards take their own locks, so no caller-held lock is required.
func (c *Cache) evictTailLocked() *cacheEntry {
	shards := c.shards.Load()
	var chosen *cacheShard
	chosenSeq := ^uint64(0)
	for _, sh := range *shards {
		sh.mu.Lock()
		if back := sh.ll.Back(); back != nil {
			seq := back.Value.(*cacheEntry).seq
			if seq < chosenSeq {
				chosenSeq = seq
				chosen = sh
			}
		}
		sh.mu.Unlock()
	}
	if chosen == nil {
		return nil
	}
	chosen.mu.Lock()
	back := chosen.ll.Back()
	removed := back.Value.(*cacheEntry)
	removedBytes := int64(len(removed.key) + len(removed.value) + 48)
	chosen.ll.Remove(back)
	delete(chosen.entries, removed.key)
	chosen.mu.Unlock()

	c.curBytes.Add(-removedBytes)
	c.evictions.Add(1)
	ms := c.perModel(modelOf(removed.key))
	ms.evictions.Add(1)
	ms.entries.Add(-1)
	ms.bytes.Add(-removedBytes)
	c.generation.Add(1)
	return removed
}

// SetMaxBytes resizes the cache budget immediately, evicting the LRU tail as
// needed so the cache never exceeds the new budget.
func (c *Cache) SetMaxBytes(maxBytes int64) {
	c.budgetMu.Lock()
	c.maxBytes.Store(maxBytes)
	c.evict()
	c.budgetMu.Unlock()
}

func (c *Cache) Stats() CacheStats {
	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()
	shards := c.shards.Load()
	entries := 0
	for _, sh := range *shards {
		sh.mu.Lock()
		entries += sh.ll.Len()
		sh.mu.Unlock()
	}
	byModel := make(map[string]CacheModelStats)
	c.byModel.Range(func(k, v any) bool {
		ms := v.(*cacheModelStats)
		byModel[k.(string)] = CacheModelStats{
			Hits:      ms.hits.Load(),
			Misses:    ms.misses.Load(),
			Evictions: ms.evictions.Load(),
			Entries:   ms.entries.Load(),
			Bytes:     ms.bytes.Load(),
		}
		return true
	})
	c.flushMu.Lock()
	flushes := c.flushes
	flushedEntries := c.flushedEntries
	lastFlushDuration := c.lastFlushDuration
	c.flushMu.Unlock()
	return CacheStats{
		Hits:              c.hits.Load(),
		Misses:            c.misses.Load(),
		Evictions:         c.evictions.Load(),
		Entries:           entries,
		MaxBytes:          c.maxBytes.Load(),
		CurBytes:          c.curBytes.Load(),
		ByModel:           byModel,
		Generation:        c.generation.Load(),
		Flushes:           flushes,
		FlushedEntries:    flushedEntries,
		LastFlushDuration: lastFlushDuration,
	}
}

// Flush removes all entries, preserving the budget and cumulative
// hit/miss/eviction counters. It returns the number of removed entries.
func (c *Cache) Flush() int {
	start := time.Now()
	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()
	shards := c.shards.Load()
	n := 0
	for _, sh := range *shards {
		sh.mu.Lock()
		n += sh.ll.Len()
		sh.ll = list.New()
		sh.entries = make(map[string]*list.Element)
		sh.mu.Unlock()
	}
	c.curBytes.Store(0)
	c.byModel.Range(func(_, v any) bool {
		ms := v.(*cacheModelStats)
		ms.entries.Store(0)
		ms.bytes.Store(0)
		return true
	})
	if n > 0 {
		c.generation.Add(1)
	}
	c.flushMu.Lock()
	c.flushes++
	c.flushedEntries += uint64(n)
	c.lastFlushDuration = time.Since(start)
	c.flushMu.Unlock()
	return n
}

// FlushModel removes entries for model while preserving the relative LRU
// order of all remaining entries. It returns the number removed.
func (c *Cache) FlushModel(model string) int {
	start := time.Now()
	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()
	shards := c.shards.Load()
	n := 0
	var removedBytes int64
	for _, sh := range *shards {
		sh.mu.Lock()
		for elem := sh.ll.Front(); elem != nil; {
			next := elem.Next()
			entry := elem.Value.(*cacheEntry)
			if modelOf(entry.key) == model {
				removedBytes += int64(len(entry.key) + len(entry.value) + 48)
				delete(sh.entries, entry.key)
				sh.ll.Remove(elem)
				n++
			}
			elem = next
		}
		sh.mu.Unlock()
	}
	if n > 0 {
		c.curBytes.Add(-removedBytes)
		stats := c.perModel(model)
		stats.entries.Add(int64(-n))
		stats.bytes.Add(-removedBytes)
		c.generation.Add(1)
	}
	c.flushMu.Lock()
	c.flushes++
	c.flushedEntries += uint64(n)
	c.lastFlushDuration = time.Since(start)
	c.flushMu.Unlock()
	return n
}

// Snapshot captures immutable descriptors from each shard under that shard's
// lock only, then merges them by sequence number. A hit on another shard never
// waits for the traversal, and no lock is held for the merge or the encoding.
func (c *Cache) Snapshot() CacheSnapshot {
	start := time.Now()
	shards := c.shards.Load()
	type sequenced struct {
		entry CacheSnapshotEntry
		seq   uint64
	}
	var all []sequenced
	generation := c.generation.Load()
	for i, sh := range *shards {
		sh.mu.Lock()
		for elem := sh.ll.Front(); elem != nil; elem = elem.Next() {
			entry := elem.Value.(*cacheEntry)
			all = append(all, sequenced{
				entry: CacheSnapshotEntry{Key: entry.key, Value: entry.value},
				seq:   entry.seq,
			})
		}
		sh.mu.Unlock()
		if i == 0 && c.snapshotAfterFirstShard != nil {
			c.snapshotAfterFirstShard()
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq > all[j].seq })
	entries := make([]CacheSnapshotEntry, len(all))
	for i := range all {
		entries[i] = all[i].entry
	}
	snapshot := CacheSnapshot{
		Entries:    entries,
		Generation: generation,
		CurBytes:   c.curBytes.Load(),
	}
	snapshot.CaptureDuration = time.Since(start)
	return snapshot
}

// restoreAppendMRU appends an entry read in MRU-to-LRU order without eviction.
// It is used only by an unpublished staging cache during startup restore.
func (c *Cache) restoreAppendMRU(key string, value []byte) bool {
	entryBytes := int64(len(key) + len(value) + 48)
	if max := c.maxBytes.Load(); max <= 0 || entryBytes > max-c.curBytes.Load() {
		return false
	}
	sh := c.shardFor(key)
	sh.mu.Lock()
	if _, exists := sh.entries[key]; exists {
		sh.mu.Unlock()
		return false
	}
	c.restoreSeq++
	entry := &cacheEntry{key: key, value: value, seq: ^uint64(0) - c.restoreSeq}
	sh.entries[key] = sh.ll.PushBack(entry)
	c.restoreOrder = append(c.restoreOrder, entry)
	sh.mu.Unlock()
	c.curBytes.Add(entryBytes)
	c.perModel(modelOf(key)).entries.Add(1)
	return true
}

// replaceStorageFrom atomically publishes a validated staging cache while
// preserving this process's cumulative counters and configured byte budget.
func (c *Cache) replaceStorageFrom(staging *Cache) {
	// Restored entries were appended MRU to LRU; number them LRU to MRU so the
	// MRU entry carries the highest sequence and future writes outrank them all.
	for i := len(staging.restoreOrder) - 1; i >= 0; i-- {
		staging.restoreOrder[i].seq = c.clock.Add(1)
	}
	c.shards.Store(staging.shards.Load())
	c.curBytes.Store(staging.curBytes.Load())
	staging.byModel.Range(func(k, v any) bool {
		c.byModel.Store(k, v)
		return true
	})
	c.generation.Add(1)
}

// totalSystemMemory is a test seam for the auto-tuned cache budget.
var totalSystemMemory = registry.TotalSystemMemory

func autoTuneCache() int64 {
	mem := totalSystemMemory()
	if mem == 0 {
		return 100 * 1024 * 1024
	}

	safetyMargin := mem / 10
	modelEstimate := mem / 4
	remaining := mem - safetyMargin - modelEstimate
	budget := int64(float64(remaining) * 0.2)
	if budget < 64*1024*1024 {
		budget = 64 * 1024 * 1024
	}

	// Ceiling of half the machine: never binds at the current constants
	// (auto is ~13% of RAM) but keeps a future formula change from pushing
	// the cache past half of total memory.
	ceiling := mem / 2
	if budget > int64(ceiling) {
		budget = int64(ceiling)
	}
	return budget
}

// percentCacheBudget converts a percentage of total system memory into a byte
// budget. pct must already be validated to (0, 100]; mem == 0 means the
// platform could not report system memory.
func percentCacheBudget(pct float64, mem uint64) (int64, error) {
	if mem == 0 {
		return 0, fmt.Errorf("cannot determine system memory for a percentage cache size")
	}
	return int64(pct / 100 * float64(mem)), nil
}

func parseCacheConfig(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if strings.EqualFold(s, "auto") {
		return autoTuneCache(), nil
	}
	if strings.HasSuffix(s, "%") {
		pct, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
		if err != nil || pct <= 0 || pct > 100 {
			return 0, fmt.Errorf("invalid cache percentage %q: must be a number greater than 0 and at most 100", s)
		}
		return percentCacheBudget(pct, registry.TotalSystemMemory())
	}
	bytes, err := units.FromHumanSize(s)
	if err != nil {
		return 0, fmt.Errorf("invalid cache size %q: %w", s, err)
	}
	if bytes <= 0 {
		return 0, fmt.Errorf("cache size must be positive, got %q", s)
	}
	return bytes, nil
}
