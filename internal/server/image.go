package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/registry"
)

// imageCachePrefix namespaces image entries in the shared cache. The full key is
// img:<model>:<sha256(bytes)>:<output>, so changed bytes are always a different
// key (never stale), each output of one image is addressable on its own, and
// model-scoped flush still works.
const imageCachePrefix = "img:"

// imageDecodeBudgetPerCPU is the decoded-pixel memory one effective CPU may
// keep in flight. Live footprint is ~8 B/px (decoded source plus NRGBA copy);
// 96 MiB is the measured footprint of a 12 MP image, so images that size keep
// the full CPU-derived concurrency and only larger ones are throttled.
const imageDecodeBudgetPerCPU = 96 << 20

func imageDecodeBudgetCapacity(cpus int, memoryLimit uint64) int64 {
	capacity := min(imageDecodeBudgetPerCPU*int64(cpus), int64(memoryLimit/4))
	if capacity < 1 {
		return imageDecodeBudgetPerCPU
	}
	return capacity
}

func newImageDecodeBudget() *permit.Budget {
	capacity := imageDecodeBudgetCapacity(registry.EffectiveNumCPU(), registry.EffectiveMemoryLimit())
	budget := permit.NewBudget(int(capacity))
	budget.SetQueueBound(max(1, 2*registry.EffectiveNumCPU()))
	return budget
}

func imageDecodeWeight(pixels int64, capacity int) int {
	if pixels <= 0 {
		return 1
	}
	maxInt := int(^uint(0) >> 1)
	if pixels > int64(maxInt/8) {
		return capacity
	}
	weight := int(pixels * 8)
	if weight > capacity && capacity < maxInt {
		return capacity + 1
	}
	return weight
}

func (s *Server) preprocessImage(ctx context.Context, plan imageproc.Plan, data []byte, pixels int64) ([]float32, error) {
	release, err := s.decodeBudget.AcquireContext(ctx, imageDecodeWeight(pixels, s.decodeBudget.Capacity()))
	if err != nil {
		return nil, err
	}
	defer release()
	return plan.Tensor(data)
}

// imageWorkers sizes decode concurrency from the largest declared image in a
// chunk: budget/(largestPixels*8) images fit in the memory budget. The result
// is floored at 1 (an image larger than the budget still decodes, one at a
// time) and capped by GOMAXPROCS and the chunk length.
func imageWorkers(largestPixels, budget int64, images int) int {
	workers := runtime.GOMAXPROCS(0)
	if largestPixels > 0 && budget > 0 {
		if per := budget / (largestPixels * 8); per < int64(workers) {
			workers = int(max(per, 1))
		}
	}
	if workers > images {
		workers = images
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

// Image batch chunk bounds. Peak memory for one command is proportional to a
// chunk, not to the number of images: an image expands to exactly 3*size*size
// float32 values regardless of its encoded size, so a command carrying thousands
// of tiny valid PNGs would otherwise hold gigabytes of decoded tensors (plus one
// equally large contiguous inference batch) before any inference runs. The
// element budget bounds large image sizes; the image count bounds per-run latency
// and session scratch for small ones.
const (
	maxImageBatchImages   = 64
	maxImageBatchElements = 16 << 20 // float32 elements (~64 MiB per tensor set)
)

func imageCacheKeyPrefix(model string, data []byte) string {
	sum := sha256.Sum256(data)
	return imageCachePrefix + model + ":" + hex.EncodeToString(sum[:]) + ":"
}

func imageCacheKey(model string, data []byte, output string) string {
	return imageCacheKeyPrefix(model, data) + output
}

// isURLArg reports whether an image argument looks like a URL (or a data: URI)
// rather than raw image bytes. emb deliberately never fetches remote data, so
// these are rejected with guidance instead of being decoded.
func isURLArg(arg []byte) bool {
	for _, prefix := range []string{"http://", "https://", "data:"} {
		if len(arg) >= len(prefix) && strings.EqualFold(string(arg[:len(prefix)]), prefix) {
			return true
		}
	}
	return false
}

// imageKeywords is what the fixed leading keywords of an image command carry:
// the reply format, the requested output names (nil = every configured output),
// and how many arguments they consumed.
type imageKeywords struct {
	format   replyFormat
	names    []string
	consumed int
}

// parseImageKeywords parses the fixed leading keywords of EMB.IMG/EMB.IMGMULTI
// starting at args[pos]: the reply format first, then `OUTPUTS <name>[,<name>...]`.
// A keyword counts only when at least one payload argument follows it, so a
// trailing `VALUES` stays an image argument and never shadows a slot.
func parseImageKeywords(args [][]byte, pos int) (imageKeywords, error) {
	var kw imageKeywords
	format, hasFormat := parseFormatArg(args, pos)
	kw.format = format
	if hasFormat {
		kw.consumed = 1
		pos++
	}
	if len(args) > pos+2 && isKeyword(args[pos], "outputs") {
		list := string(args[pos+1])
		if list == "" {
			return kw, fmt.Errorf("ERR OUTPUTS requires a comma-separated list of output names")
		}
		kw.names = strings.Split(list, ",")
		kw.consumed += 2
	}
	return kw, nil
}

// selectImageOutputs narrows a model's configured outputs to the requested
// names, keeping the configured order and dropping repeats. No names means every
// configured output; a name the model does not configure is an error naming the
// configured set. It is the one place an image command's projection is decided.
func selectImageOutputs(configured []registry.ImageOutput, names []string) ([]registry.ImageOutput, error) {
	if len(names) == 0 {
		return configured, nil
	}
	known := make(map[string]struct{}, len(configured))
	available := make([]string, 0, len(configured))
	for _, o := range configured {
		known[o.Name] = struct{}{}
		available = append(available, o.Name)
	}
	wanted := make(map[string]struct{}, len(names))
	for _, n := range names {
		if _, ok := known[n]; !ok {
			return nil, fmt.Errorf("unknown image output %q; configured outputs: %s", n, strings.Join(available, ", "))
		}
		wanted[n] = struct{}{}
	}
	selected := make([]registry.ImageOutput, 0, len(wanted))
	for _, o := range configured {
		if _, ok := wanted[o.Name]; ok {
			selected = append(selected, o)
		}
	}
	return selected, nil
}

// mapUnderValues refuses a map output asked for as VALUES. A map is a 2-D
// tensor with one number per element — 70 756 of them for a 266-pixel depth
// map — so its only reply form is the packed float32 bulk. The check runs
// before the cache and before any inference, so a refused request costs
// nothing.
func mapUnderValues(format replyFormat, outputs []registry.ImageOutput) error {
	if format != formatVALUES {
		return nil
	}
	for _, o := range outputs {
		if o.Select == "map" {
			return fmt.Errorf("image output %q is a map; request it with BLOB (%d float32 values)", o.Name, o.Rows*o.Dim)
		}
	}
	return nil
}

// handleIMG implements EMB.IMG <model> [BLOB|VALUES] [OUTPUTS <name>[,...]]
// <bytes> [<bytes>...]. Each trailing argument is the raw encoded content of an
// image; the reply is one map from output name to value per image (a map of
// name/value pairs, which RESP3 renders as a map), or several maps in request
// order, with null for a failed or truncated slot.
func (s *Server) handleIMG(conn redcon.Conn, cmd redcon.Command) {
	if len(cmd.Args) < 3 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.IMG' command")
		return
	}

	started := time.Now()
	modelName := string(cmd.Args[1])
	kw, err := parseImageKeywords(cmd.Args[1:], 1)
	if err != nil {
		conn.WriteError(err.Error())
		return
	}
	imgArgs := cmd.Args[2+kw.consumed:]
	total := len(imgArgs)

	failed := false
	// The image path is attributed from embedImages on: preprocessing and the
	// image-session phases are measured there. A request that fails before it
	// reaches embedImages keeps the absent attribution.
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

	for _, arg := range imgArgs {
		if isURLArg(arg) {
			failed = true
			conn.WriteError("ERR image argument is a URL; emb does not fetch images — fetch the image client-side and send its raw bytes")
			return
		}
	}

	entry, err := s.reg.Resolve(modelName)
	if err != nil {
		failed = true
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	res, err := entry.ImageResources()
	if err != nil {
		failed = true
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	if res == nil {
		failed = true
		conn.WriteError(fmt.Sprintf("ERR model '%s' has no image configuration; add an image: block to enable EMB.IMG", modelName))
		return
	}
	outputs, err := selectImageOutputs(res.Outputs, kw.names)
	if err != nil {
		failed = true
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	if err := mapUnderValues(kw.format, outputs); err != nil {
		failed = true
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	s.imageRequests.Add(1)

	// Truncate oversized commands: only the first maxImages are decoded and
	// inferred; the overflow slots stay null.
	n := total
	if limit := s.maxImages.Load(); limit > 0 && int64(n) > limit {
		s.truncatedImages.Add(int64(n) - limit)
		n = int(limit)
	}
	images := imgArgs[:n]

	// One deadline for the whole command: it bounds each image's wait for CPU
	// admission. An admitted run completes; a client disconnect is not observed.
	ctx, cancel := s.admissionContext()
	defer cancel()

	results, attribution, errs := s.embedImages(ctx, modelName, res, outputs, images)
	for _, e := range errs {
		if e == nil {
			continue
		}
		failed = true
		if msg, busy := admissionBusyMessage(e); busy {
			s.busyRefusals.Add(1)
			conn.WriteError(msg)
			return
		}
	}
	writeIMGResult(conn, kw.format, outputs, results, n, total)
}

// writeIMGResult emits the EMB.IMG reply: one keyed map for a single image, or a
// total-length array of maps (null for failures/overflow) in request order.
func writeIMGResult(conn redcon.Conn, format replyFormat, outputs []registry.ImageOutput, results []map[string][]byte, n, total int) {
	if total == 1 && n == 1 {
		if results[0] == nil {
			conn.WriteNull()
			return
		}
		writeImageMap(conn, format, outputs, results[0])
		return
	}
	conn.WriteArray(total)
	for _, r := range results {
		if r == nil {
			conn.WriteNull()
			continue
		}
		writeImageMap(conn, format, outputs, r)
	}
	for i := n; i < total; i++ {
		conn.WriteNull()
	}
}

// writeImageMap writes one image's products as a map from output name to value,
// in configured order: a bulk of raw little-endian float32 bytes under BLOB, a
// dtype/shape/values envelope (plus grid for a token output) under VALUES.
func writeImageMap(conn redcon.Conn, format replyFormat, outputs []registry.ImageOutput, values map[string][]byte) {
	writePairs(conn, len(outputs))
	for _, o := range outputs {
		conn.WriteBulkString(o.Name)
		writeImageOutputValue(conn, format, o, values[o.Name])
	}
}

// writeImageOutputValue writes one output's value: raw float32 bytes under BLOB,
// or a self-describing envelope under VALUES.
func writeImageOutputValue(conn redcon.Conn, format replyFormat, o registry.ImageOutput, blob []byte) {
	if format == formatBLOB {
		conn.WriteBulk(blob)
		return
	}
	pairs := 3
	if o.Select == "tokens" {
		pairs = 4
	}
	writePairs(conn, pairs)
	conn.WriteBulkString("dtype")
	conn.WriteBulkString("FLOAT")
	conn.WriteBulkString("shape")
	conn.WriteArray(2)
	conn.WriteInt(o.Rows)
	conn.WriteInt(o.Dim)
	conn.WriteBulkString("values")
	// One blob of rows*dim float32 values: the row width is the whole vector.
	writeValuesArray(conn, [][]byte{blob}, o.Rows*o.Dim)
	if o.Select == "tokens" {
		conn.WriteBulkString("grid")
		conn.WriteArray(2)
		conn.WriteInt(o.Grid)
		conn.WriteInt(o.Grid)
	}
}

// embedImages resolves raw image bytes to their requested outputs for one model:
// each output's cache entry is consulted and populated independently, misses are
// preprocessed (in parallel) and run in bounded batched inferences that compute
// every still-missing output from one run per chunk. results[i] is nil when
// images[i] failed and errs[i] carries its error. A single bad image never fails
// the others.
//
// The returned attribution describes this request: attributed true (the request
// reached the image path), how many images the reply cache answered completely,
// preprocessing time measured around each plan.Tensor call, and the summed
// dispatch/admission/run timings of its image-session runs.
//
// Work is chunked by a fixed tensor budget: an image expands to exactly
// 3*size*size float32 values regardless of its encoded size, so a command
// carrying thousands of tiny valid PNGs would otherwise hold gigabytes of
// decoded tensors (plus one equally large contiguous batch) before any inference
// runs. Chunking keeps peak memory proportional to the budget, not to the number
// of images.
// imageChunkSize bounds one inference chunk by the images left, the
// configured count cap, the static graph batch cap, and the float32 element
// budget. A single image larger than the element budget still runs alone.
func imageChunkSize(misses, batchCap, elem int) int {
	size := min(misses, maxImageBatchImages)
	if batchCap > 0 && batchCap < size {
		size = batchCap
	}
	if elem > 0 && maxImageBatchElements/elem < size {
		size = maxImageBatchElements / elem
		if size < 1 {
			size = 1
		}
	}
	return size
}

func (s *Server) embedImages(ctx context.Context, modelName string, res *registry.ImageResources, outputs []registry.ImageOutput, images [][]byte) ([]map[string][]byte, requestAttribution, []error) {
	results := make([]map[string][]byte, len(images))
	errs := make([]error, len(images))
	if len(images) == 0 {
		return results, requestAttribution{attributed: true}, errs
	}

	var keyPrefixes []string
	if s.cache != nil {
		keyPrefixes = make([]string, len(images))
		for i, data := range images {
			keyPrefixes[i] = imageCacheKeyPrefix(modelName, data)
		}
	}
	cached := 0
	misses := make([]int, 0, len(images))
	for i := range images {
		values := make(map[string][]byte, len(outputs))
		complete := true
		for _, o := range outputs {
			if s.cache != nil {
				if emb, ok := s.cache.Get(keyPrefixes[i] + o.Name); ok {
					values[o.Name] = emb
					continue
				}
			}
			complete = false
		}
		if complete {
			results[i] = values
			cached++
			continue
		}
		if len(values) > 0 {
			results[i] = values
		}
		misses = append(misses, i)
	}
	if len(misses) == 0 {
		// Every image was cache-answered: an attributed request with no phases,
		// because nothing ran.
		return results, requestAttribution{cachedTexts: cached, attributed: true}, errs
	}

	// Per-request plan copy carries the server's live byte/pixel caps without
	// mutating the shared immutable plan.
	plan := res.Plan
	plan.MaxBytes = s.maxImageBytes.Load()
	plan.MaxPixels = s.maxImagePixels.Load()

	chunkSize := imageChunkSize(len(misses), res.BatchCap, plan.ElementCount())

	type preprocessed struct {
		slot   int
		tensor []float32
		err    error
	}
	var (
		preprocessTotal time.Duration
		dispatchTotal   time.Duration
		admissionTotal  time.Duration
		runTotal        time.Duration
	)
	for start := 0; start < len(misses); start += chunkSize {
		end := start + chunkSize
		if end > len(misses) {
			end = len(misses)
		}
		chunk := misses[start:end]

		// The outputs still missing for any image in this chunk: one session run
		// computes all of them. Repeats are impossible because the projection is
		// command-wide and deduped by selectImageOutputs.
		need := make([]registry.ImageOutput, 0, len(outputs))
		for _, o := range outputs {
			for _, slot := range chunk {
				if _, ok := results[slot][o.Name]; !ok {
					need = append(need, o)
					break
				}
			}
		}
		out := make([]preprocessed, len(chunk))
		// Size decode concurrency from the largest declared image in the chunk,
		// not from max_image_pixels: the cap is 33.5 MP even when the images are
		// small, so sizing by it would throttle every default-config request. One
		// header-only pass (no pixel allocation) supplies the declared size; a
		// header error is left to plan.Tensor, which fails only that slot.
		var largestPixels int64
		pixels := make([]int64, len(chunk))
		for j, slot := range chunk {
			cfg, _, err := imageproc.DecodeConfig(images[slot], plan.MaxPixels)
			if err != nil {
				continue
			}
			pixels[j] = int64(cfg.Width) * int64(cfg.Height)
			if pixels[j] > largestPixels {
				largestPixels = pixels[j]
			}
		}
		budget := min(imageDecodeBudgetPerCPU*int64(registry.EffectiveNumCPU()), int64(registry.EffectiveMemoryLimit()/4))
		workers := imageWorkers(largestPixels, budget, len(chunk))
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		var preprocessNs atomic.Int64
		for j, slot := range chunk {
			wg.Add(1)
			sem <- struct{}{}
			go func(j, slot int) {
				defer wg.Done()
				defer func() { <-sem }()
				t0 := time.Now()
				t, err := s.preprocessImage(ctx, plan, images[slot], pixels[j])
				preprocessNs.Add(int64(time.Since(t0)))
				out[j] = preprocessed{slot: slot, tensor: t, err: err}
			}(j, slot)
		}
		wg.Wait()
		preprocessTotal += time.Duration(preprocessNs.Load())

		tensors := make([][]float32, 0, len(out))
		slots := make([]int, 0, len(out))
		for _, p := range out {
			if p.err != nil {
				errs[p.slot] = p.err
				continue
			}
			tensors = append(tensors, p.tensor)
			slots = append(slots, p.slot)
		}
		if len(tensors) == 0 {
			continue
		}

		// A graph with a static batch axis accepts exactly that many images: pad an
		// undersized run with a tensor of the same shape and drop the padded
		// results, so a request shorter than the declared batch still runs.
		padded := len(tensors)
		if limit := res.BatchCap; limit > 0 && limit > padded {
			for len(tensors) < limit {
				tensors = append(tensors, tensors[0])
			}
		}
		computed, timing, err := res.Embed(ctx, tensors, need)
		// A failed or refused run still paid its waits; only its results are lost.
		dispatchTotal += timing.DispatchWait
		admissionTotal += timing.AdmissionWait
		runTotal += timing.Run
		if err != nil {
			for _, slot := range slots {
				errs[slot] = err
			}
			continue
		}
		computed = computed[:padded]
		for k, slot := range slots {
			for _, o := range need {
				blob := computed[k][o.Name]
				if s.cache != nil {
					s.cache.Set(keyPrefixes[slot]+o.Name, blob)
				}
			}
			if results[slot] == nil {
				results[slot] = computed[k]
				continue
			}
			for name, blob := range computed[k] {
				results[slot][name] = blob
			}
		}
	}
	// A slot whose miss failed must not keep the map a partial cache hit filled:
	// the writers emit one value per configured output, so an incomplete map
	// would answer a zero-byte product under BLOB and slice a nil blob under
	// VALUES. A failed image is a null, which is what the reply already says for
	// one that failed before anything was cached.
	for i, e := range errs {
		if e != nil {
			results[i] = nil
		}
	}
	res.AddPreprocess(preprocessTotal)
	return results, requestAttribution{
		cachedTexts:   cached,
		attributed:    true,
		preprocess:    preprocessTotal,
		dispatchWait:  dispatchTotal,
		admissionWait: admissionTotal,
		run:           runTotal,
	}, errs
}

// handleIMGMULTI implements EMB.IMGMULTI [BLOB|VALUES] [OUTPUTS <name>[,...]]
// <model> <bytes> ... with alternating model/image pairs and MGET-style
// per-pair nulls.
func (s *Server) handleIMGMULTI(conn redcon.Conn, cmd redcon.Command) {
	kw, err := parseImageKeywords(cmd.Args, 1)
	if err != nil {
		conn.WriteError(err.Error())
		return
	}
	pairs := cmd.Args[1+kw.consumed:]
	if len(pairs) < 2 || len(pairs)%2 != 0 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.IMGMULTI' command")
		return
	}

	for i := 1; i < len(pairs); i += 2 {
		if isURLArg(pairs[i]) {
			conn.WriteError("ERR image argument is a URL; emb does not fetch images — fetch the image client-side and send its raw bytes")
			return
		}
	}

	// A map under VALUES is the command's refusal, not one slot's: it is decided
	// before any pair is inferred, so a client learns the reply form to use.
	if err := s.mapUnderValuesPairs(pairs, kw); err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}

	total := len(pairs) / 2
	n := total
	if limit := s.maxImages.Load(); limit > 0 && int64(n) > limit {
		s.truncatedImages.Add(int64(n) - limit)
		n = int(limit)
		pairs = pairs[:n*2]
	}
	results := make([]map[string][]byte, n)
	pairOutputs := make([][]registry.ImageOutput, n)
	names := kw.names

	fanOut := s.multiPairFanOut(n)
	// One deadline shared by every pair, as EMB.MULTI does: a pair that cannot
	// be admitted in time fails its slot instead of waiting without limit.
	ctx, cancel := s.admissionContext()
	defer cancel()
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < fanOut; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				s.processIMGMultiPair(ctx, pairs, names, results, pairOutputs, idx)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	writeIMGMULTIResult(conn, kw.format, pairs, pairOutputs, results, n, total)
}

// mapUnderValuesPairs applies mapUnderValues to every pair's projection: each
// pair may target a different model, so the refusal depends on that model's
// configured outputs. A pair that would fail on its own path — an unknown model,
// no image block, an unknown output name — is left to fail there.
func (s *Server) mapUnderValuesPairs(pairs [][]byte, kw imageKeywords) error {
	if kw.format != formatVALUES {
		return nil
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		entry, err := s.reg.Resolve(string(pairs[i]))
		if err != nil {
			continue
		}
		res, err := entry.ImageResources()
		if err != nil || res == nil {
			continue
		}
		outputs, err := selectImageOutputs(res.Outputs, kw.names)
		if err != nil {
			continue
		}
		if err := mapUnderValues(kw.format, outputs); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) processIMGMultiPair(ctx context.Context, pairs [][]byte, names []string, results []map[string][]byte, pairOutputs [][]registry.ImageOutput, idx int) {
	model := string(pairs[idx*2])
	data := pairs[idx*2+1]

	started := time.Now()
	s.imageRequests.Add(1)
	failed := false
	// See handleIMG: attribution starts once embedImages measures the phases.
	var attribution requestAttribution
	defer func() {
		s.recordRequest(MonitorEvent{
			AtUs:      started.UnixMicro(),
			Model:     model,
			Texts:     1,
			LatencyUs: time.Since(started).Microseconds(),
			Err:       failed,
		}.attributed(attribution))
	}()

	entry, err := s.reg.Resolve(model)
	if err != nil {
		failed = true
		return
	}
	res, err := entry.ImageResources()
	if err != nil || res == nil {
		failed = true
		return
	}
	outputs, err := selectImageOutputs(res.Outputs, names)
	if err != nil {
		// A name this model does not configure fails just its pair: different
		// pairs may target models with different products.
		failed = true
		return
	}
	embeddings, attribution, errs := s.embedImages(ctx, model, res, outputs, [][]byte{data})
	if len(errs) == 1 && errs[0] != nil {
		failed = true
		return
	}
	if len(embeddings) == 1 {
		results[idx] = embeddings[0]
		pairOutputs[idx] = outputs
	}
}

// writeIMGMULTIResult mirrors writeMultiResult for image pairs: one keyed map per
// pair in argument order, null for a failed pair. Under VALUES each pair's map
// carries its model beside the outputs.
func writeIMGMULTIResult(conn redcon.Conn, format replyFormat, pairs [][]byte, pairOutputs [][]registry.ImageOutput, results []map[string][]byte, n, total int) {
	conn.WriteArray(total)
	for i, r := range results {
		if r == nil {
			conn.WriteNull()
			continue
		}
		outputs := pairOutputs[i]
		if format == formatBLOB {
			writeImageMap(conn, format, outputs, r)
			continue
		}
		writePairs(conn, len(outputs)+1)
		conn.WriteBulkString("model")
		conn.WriteBulkString(string(pairs[i*2]))
		for _, o := range outputs {
			conn.WriteBulkString(o.Name)
			writeImageOutputValue(conn, format, o, r[o.Name])
		}
	}
	for i := n; i < total; i++ {
		conn.WriteNull()
	}
}
