package server

import (
	"context"
	"crypto/sha1" //nolint:gosec // script cache identity by SHA1, Redis semantics (not a security primitive)
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/redcon"
	lua "github.com/yuin/gopher-lua"

	"github.com/elcuervo/emb/internal/bounded"
	"github.com/elcuervo/emb/internal/imageproc"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/registry"
	"github.com/elcuervo/emb/internal/script"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// scriptCache stores script source by model and SHA1. Scripts are cached per
// model (mirroring the registry): the same SHA against two models is two
// entries, because the graph contract differs. Each entry also carries the
// script's declared config and its digest, so a request can bind the right
// emb.script.config and fold the right identity into the reply-cache key.
//
// Ownership and bound: the cache owns the source strings and is bounded per
// model by max (default 1024) via bounded.Map, which evicts the
// lexicographically smallest key. EMB.SCRIPT FLUSH drops a model's entries (or
// all of them). The compiled-bytecode cache (script.Compiler) is bounded the
// same way and flushed alongside it.
type scriptCache struct {
	by *bounded.Map[scriptEntry] // model → sha → entry
}

type scriptEntry struct {
	src    string
	config map[string]any
	digest string
}

func newScriptCache(max int) *scriptCache {
	if max <= 0 {
		max = 1024
	}
	return &scriptCache{by: bounded.New[scriptEntry](max)}
}

func scriptSHA(src string) string {
	//nolint:gosec // cache identity only, per Redis EVALSHA semantics
	h := sha1.Sum([]byte(src))
	return hex.EncodeToString(h[:])
}

// Load caches src under its SHA1 for a model and returns that SHA. The bool
// reports whether the exact entry (same config digest) was already cached. A
// config-carrying load whose digest differs replaces the entry, so a config
// changed for an already-loaded SHA is honored rather than silently dropped. A
// config-less load (EMB.SCRIPT LOAD) never clobbers a declared config.
func (c *scriptCache) Load(model, src string, config map[string]any) (sha string, exists bool) {
	sha = scriptSHA(src)
	digest := script.ConfigDigest(config)
	entry, existed, _ := c.by.GetOrCreate(model, sha, func() (scriptEntry, error) {
		return scriptEntry{src: src, config: config, digest: digest}, nil
	})
	if existed && digest != "" && digest != entry.digest {
		c.by.Put(model, sha, scriptEntry{src: src, config: config, digest: digest})
		return sha, false
	}
	return sha, existed
}

func (c *scriptCache) Get(model, sha string) (scriptEntry, bool) { return c.by.Get(model, sha) }

func (c *scriptCache) Exists(model, sha string) bool {
	_, ok := c.by.Get(model, sha)
	return ok
}

func (c *scriptCache) Flush(model string) { c.by.Clear(model) }

// handleSCRIPT implements EMB.SCRIPT LOAD|EXISTS|FLUSH [<model>] [<script>|<sha...>].
func (s *Server) handleSCRIPT(conn redcon.Conn, cmd redcon.Command) {
	args := cmd.Args[1:]
	var argStr []string
	for _, a := range args {
		argStr = append(argStr, string(a))
	}
	if len(argStr) < 1 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.SCRIPT' command")
		return
	}
	sub := strings.ToLower(argStr[0])
	switch sub {
	case "load":
		s.handleScriptLoad(conn, argStr[1:])
	case "exists":
		s.handleScriptExists(conn, argStr[1:])
	case "flush":
		s.handleScriptFlush(conn, argStr[1:])
	default:
		conn.WriteError(fmt.Sprintf("ERR unknown EMB.SCRIPT subcommand '%s'", sub))
	}
}

func (s *Server) handleScriptLoad(conn redcon.Conn, args []string) {
	if len(args) != 2 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.SCRIPT LOAD'")
		return
	}
	sha, err := s.PreloadScript(args[0], args[1])
	if err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	conn.WriteBulkString(sha)
}

func (s *Server) handleScriptExists(conn redcon.Conn, args []string) {
	if len(args) < 2 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.SCRIPT EXISTS'")
		return
	}
	model := args[0]
	if _, err := s.reg.Resolve(model); err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	conn.WriteArray(len(args) - 1)
	for _, sha := range args[1:] {
		if s.scripts.Exists(model, sha) {
			conn.WriteInt(1)
		} else {
			conn.WriteInt(0)
		}
	}
}

func (s *Server) handleScriptFlush(conn redcon.Conn, args []string) {
	if len(args) > 1 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.SCRIPT FLUSH'")
		return
	}
	model := ""
	if len(args) == 1 {
		model = args[0]
	}
	s.scripts.Flush(model)
	s.compiler.Flush(model)
	conn.WriteString("OK")
}

// handleEVAL implements EMB.EVAL <model> <script> <numtexts> <text...> <arg...>.
func (s *Server) handleEVAL(conn redcon.Conn, cmd redcon.Command) {
	args := cmdArgs(cmd)
	rest, err := splitEvalArgs(args)
	if err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	// One deadline for the whole evaluation: it bounds the script's waits for
	// CPU admission; the Lua deadline bounds the VM separately.
	ctx, cancel := s.admissionContext()
	defer cancel()
	s.runScripted(ctx, conn, rest.model, rest.script, rest.sha, nil, "", rest.texts, rest.args)
}

// handleEVSHA implements EMB.EVSHA <model> <sha> <numtexts> <text...> <arg...>.
func (s *Server) handleEVSHA(conn redcon.Conn, cmd redcon.Command) {
	args := cmdArgs(cmd)
	if len(args) < 3 {
		conn.WriteError("ERR wrong number of arguments for 'EMB.EVSHA' command")
		return
	}
	model, sha := args[0], args[1]
	cached, ok := s.scripts.Get(model, sha)
	if !ok {
		conn.WriteError("ERR no such script")
		return
	}
	parseArgs := append([]string{model, cached.src}, args[2:]...)
	rest, err := splitEvalArgs(parseArgs)
	if err != nil {
		conn.WriteError(fmt.Sprintf("ERR %v", err))
		return
	}
	rest.sha = sha
	ctx, cancel := s.admissionContext()
	defer cancel()
	s.runScripted(ctx, conn, rest.model, cached.src, rest.sha, cached.config, cached.digest, rest.texts, rest.args)
}

func cmdArgs(cmd redcon.Command) []string {
	out := make([]string, len(cmd.Args)-1)
	for i, a := range cmd.Args[1:] {
		out[i] = string(a)
	}
	return out
}

type evalSplit struct {
	model  string
	script string
	sha    string
	texts  []string
	args   []string
}

// errTokenizerUnavailable is returned by the lazily-bound tokenizer hosts when
// the model's tokenizer does not provide the requested capability. It mirrors
// the message the eager binding used to produce via a nil host.
var errTokenizerUnavailable = errors.New("unavailable for this model")

// splitEvalArgs parses `<model> <script> <numtexts> <text...> <arg...>`.
func splitEvalArgs(args []string) (*evalSplit, error) {
	if len(args) < 3 {
		return nil, fmt.Errorf("wrong number of arguments for script evaluation")
	}
	model, scriptSource := args[0], args[1]
	numTexts, err := strconv.Atoi(args[2])
	if err != nil || numTexts < 1 || numTexts > 1<<30 {
		return nil, fmt.Errorf("numtexts must be a positive integer")
	}
	if len(args) < 3+numTexts {
		return nil, fmt.Errorf("not enough text arguments")
	}
	texts := make([]string, numTexts)
	for i := 0; i < numTexts; i++ {
		texts[i] = args[3+i]
	}
	rest := args[3+numTexts:]
	return &evalSplit{
		model:  model,
		script: scriptSource,
		sha:    scriptSHA(scriptSource),
		texts:  texts,
		args:   rest,
	}, nil
}

// runScripted executes a script over one or more texts and writes the reply:
// a single converted value for one text, an array of converted values for
// several. The script runs ONCE with all request texts as KEYS, so the script
// can batch its inference (emb.run_batch); for multi-text calls the script
// must return an array whose elements correspond 1:1 to the texts. When the
// server cache is enabled, a request whose texts are ALL cache hits replies
// without re-running the script; any miss triggers one evaluation over the
// full KEYS list, and each text's converted element is cached under its
// content-addressed key.
func (s *Server) runScripted(ctx context.Context, conn redcon.Conn, model, src, sha string, config map[string]any, digest string, texts, args []string) {
	// Record the evaluation for EMB.STATS and MONITOR (bounded ring, no text
	// payloads). The clock starts before any work so the recorded latency
	// covers parsing through reply writing, mirroring EMB.
	started := time.Now()
	failed := false
	// The scripted path reports its dispatch and run through the model's
	// cumulative counters, which are the model's and not this request's. A delta
	// is therefore this request's time only when exactly one run happened while
	// it was in flight; under any concurrency the delta is somebody else's work
	// too, and the event says so by staying unattributed. That path takes no
	// process CPU gate, so its admission wait is zero.
	beforeWait, beforeRun, beforeRuns, _ := s.scriptDispatchCounters(model)
	var attribution requestAttribution
	defer func() {
		latency := time.Since(started)
		s.scriptRequests.Add(1)
		s.scriptLatencyUs.Add(latency.Microseconds())
		if failed {
			s.scriptErrors.Add(1)
		}
		if entry, err := s.reg.Resolve(model); err == nil {
			entry.RecordScriptedEvaluation(failed)
		}
		if waitUs, runUs, runs, _ := s.scriptDispatchCounters(model); runs-beforeRuns == 1 {
			attribution.dispatchWait = time.Duration(waitUs-beforeWait) * time.Microsecond
			attribution.run = time.Duration(runUs-beforeRun) * time.Microsecond
			attribution.attributed = true
		}
		s.recordRequest(MonitorEvent{
			AtUs:      started.UnixMicro(),
			Model:     model,
			Texts:     len(texts),
			LatencyUs: latency.Microseconds(),
			Err:       failed,
		}.attributed(attribution))
	}()

	replies, hits, err := s.evalScripted(ctx, model, src, sha, config, digest, texts, args)
	attribution.cachedTexts = hits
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
	s.writeScriptReply(conn, replies)
}

// scriptDispatchCounters reads the scripted path's cumulative dispatch and run
// counters for one model, all zero when its script resources are not open.
func (s *Server) scriptDispatchCounters(model string) (waitUs, runUs, runs, busy int64) {
	entry, err := s.reg.Resolve(model)
	if err != nil {
		return 0, 0, 0, 0
	}
	return entry.ScriptDispatch()
}

// evalScripted computes one reply per text — from cache when every text hits,
// otherwise by evaluating the script once and storing each reply — without
// writing to a connection, so boot-time warm payloads fill exactly the entries
// a client call reads. The returned count is how many texts the reply cache
// answered. Errors are returned for the caller to render.
func (s *Server) evalScripted(ctx context.Context, model, src, sha string, config map[string]any, digest string, texts, args []string) ([][]byte, int, error) {
	if limit := s.maxTexts.Load(); limit > 0 && int64(len(texts)) > limit {
		return nil, 0, fmt.Errorf("too many texts: %d (max %d)", len(texts), limit)
	}

	entry, err := s.reg.Resolve(model)
	if err != nil {
		return nil, 0, err
	}

	// Publish any restored snapshot entries now that the model is resolved and
	// its fingerprint can be verified, before the cache lookup below, so a
	// restored reply is served instead of recomputed. This is also the only
	// admission point for a script-only model, whose embedding pool never loads.
	s.admitQuarantine(model, entry)

	// Script resources (named-tensor sessions + the model tokenizer) are loaded
	// lazily: only the host functions that actually need them trigger the load.
	// A script that uses emb.embed alone, or that returns a constant, therefore
	// never opens a second session pool.
	var resOnce sync.Once
	var res *registry.ScriptResources
	var resErr error
	resolve := func() (*registry.ScriptResources, error) {
		resOnce.Do(func() { res, resErr = entry.ScriptResources() })
		return res, resErr
	}

	// Lua turns a host error into a string, so the admission cause is kept
	// aside here and reported as the busy reply instead of a script failure.
	var admissionErr error
	noteAdmission := func(err error) {
		if _, busy := admissionBusyMessage(err); busy {
			admissionErr = err
		}
	}

	hosts := script.Hosts{
		Config: config,
		Run: func(inputs []onnx.NamedTensor) (map[string]onnx.NamedTensor, error) {
			r, err := resolve()
			if err != nil {
				return nil, err
			}
			out, err := r.RunNamed(ctx, inputs)
			noteAdmission(err)
			return out, err
		},
		SplitBatch: func() bool {
			r, err := resolve()
			return err == nil && r.SplitBatch
		},
		EncodePretokenized: func(words []string, maxLen int) ([]int64, []int64, error) {
			r, err := resolve()
			if err != nil {
				return nil, nil, err
			}
			return scriptEncodePretokenized(r.Tokenizer, words, maxLen)
		},
		EncodePlain: func(text string, maxLen int) ([]int64, []int64, [][2]int, error) {
			r, err := resolve()
			if err != nil {
				return nil, nil, nil, err
			}
			return scriptEncodeOffsets(r.Tokenizer, text, maxLen)
		},
		EncodePair: func(first, second string, maxLen int) ([]int64, []int64, [][2]int, int, error) {
			r, err := resolve()
			if err != nil {
				return nil, nil, nil, 0, err
			}
			return scriptEncodePairOffsets(r.Tokenizer, first, second, maxLen)
		},
		EncodePlainIDs: func(text string, maxLen int) ([]int64, error) {
			r, err := resolve()
			if err != nil {
				return nil, err
			}
			return scriptEncodePlainIDs(r.Tokenizer, text, maxLen)
		},
		SpecialTokenIDs: func() (tokenizer.SpecialTokenIDs, error) {
			r, err := resolve()
			if err != nil {
				return tokenizer.SpecialTokenIDs{}, err
			}
			return scriptSpecialTokenIDs(r.Tokenizer)
		},
	}
	// emb.embed is bound only for models that can produce embeddings, so a
	// script targeting a non-embeddable graph leaves the function absent (the
	// same gating style as emb.image). The pool is decided off the script's
	// path: a call that meets an undecided layout reports it rather than
	// running calibration inside the evaluation.
	if entry.Embeddable() {
		hosts.Embed = func(texts []string) ([][]byte, error) {
			e, err := s.reg.ResolveReady(model)
			if err != nil {
				return nil, err
			}
			if limit := s.maxTexts.Load(); limit > 0 && int64(len(texts)) > limit {
				return nil, fmt.Errorf("too many texts: %d (max %d)", len(texts), limit)
			}
			results, _, err := s.embedTexts(ctx, e, model, texts)
			noteAdmission(err)
			return results, err
		}
	}
	// A model with an image surface also gets emb.image.preprocess / info /
	// embed. The plan resolves lazily without opening sessions (so info and
	// preprocess allocate nothing image-related), and the image session pool is
	// opened only on the first emb.image.embed, which shares the EMB.IMG cache
	// through embedImages.
	if entry.HasImageSurface() {
		var imgOnce sync.Once
		var imgRes *registry.ImageResources
		var imgErr error
		resolveImage := func() (*registry.ImageResources, error) {
			imgOnce.Do(func() { imgRes, imgErr = entry.ImageResources() })
			return imgRes, imgErr
		}
		hosts.Image = &script.ImageHost{
			Plan: entry.ImagePlan,
			Preprocess: func(ctx context.Context, data []byte) ([]float32, error) {
				// Image declarations are validated at load, so ImagePlan cannot
				// fail for a registered entry.
				plan, _ := entry.ImagePlan()
				// The per-request plan copy carries the server's live byte/pixel
				// caps so scripts cannot bypass them, exactly like EMB.IMG.
				plan.MaxBytes = s.maxImageBytes.Load()
				plan.MaxPixels = s.maxImagePixels.Load()
				cfg, _, err := imageproc.DecodeConfig(data, plan.MaxPixels)
				var pixels int64
				if err == nil {
					pixels = int64(cfg.Width) * int64(cfg.Height)
				}
				tensor, err := s.preprocessImage(ctx, plan, data, pixels)
				noteAdmission(err)
				return tensor, err
			},
			Outputs: func() ([]script.ImageOutputInfo, error) {
				outs, _ := entry.ImageOutputs()
				infos := make([]script.ImageOutputInfo, len(outs))
				for i, o := range outs {
					infos[i] = script.ImageOutputInfo{
						Name: o.Name, Tensor: o.Tensor, Select: o.Select, Rows: o.Rows, Grid: o.Grid, Dim: o.Dim,
					}
				}
				return infos, nil
			},
			Embed: func(images [][]byte, names []string) ([]map[string][]byte, error) {
				r, err := resolveImage()
				if err != nil {
					return nil, err
				}
				if limit := s.maxImages.Load(); limit > 0 && int64(len(images)) > limit {
					return nil, fmt.Errorf("too many images: %d (max %d)", len(images), limit)
				}
				outputs, err := selectImageOutputs(r.Outputs, names)
				if err != nil {
					return nil, err
				}
				results, _, errs := s.embedImages(ctx, model, r, outputs, images)
				for i, e := range errs {
					if e != nil {
						// The server's deadline, not this image, is the cause.
						noteAdmission(e)
						return nil, fmt.Errorf("image %d: %w", i, e)
					}
				}
				return results, nil
			},
		}
	}

	// Serve entirely from cache when every text hits; a miss re-evaluates once
	// with ALL the texts as KEYS, so the script always sees the true request
	// context. A repeated text makes the per-text cache ambiguous, so it is
	// skipped (see hasDuplicateTexts).
	cacheable := s.cache != nil && !hasDuplicateTexts(texts)
	replies := make([][]byte, len(texts))
	hits := 0
	if cacheable {
		allHit := true
		for i, text := range texts {
			if hit, ok := s.cache.Get(script.CacheKeyConfig(model, sha, args, len(texts), text, digest)); ok {
				replies[i] = hit
				hits++
			} else {
				allHit = false
			}
		}
		if allHit {
			return replies, hits, nil
		}
	}

	// Evaluate the script once with all texts as KEYS. For a multi-text
	// request the script must return one value per text (in order); a single
	// text returns the value itself.
	v, err := s.compiler.Eval(model, src, texts, args, hosts, script.EvalOptions{Deadline: s.scriptDeadline})
	if err != nil {
		// A host call that ran out of admission time aborted the VM; report its
		// cause rather than the Lua text the error became.
		if admissionErr != nil {
			return nil, 0, admissionErr
		}
		return nil, 0, err
	}

	var values []lua.LValue
	if len(texts) == 1 {
		values = []lua.LValue{v}
	} else {
		tbl, ok := v.(*lua.LTable)
		if !ok || tbl.Len() != len(texts) {
			return nil, 0, fmt.Errorf("script must return one value per text (%d texts)", len(texts))
		}
		values = make([]lua.LValue, len(texts))
		for j := 0; j < len(texts); j++ {
			values[j] = tbl.RawGetInt(j + 1)
		}
	}

	for i := range values {
		encoded, err := script.EncodeReply(values[i])
		if err != nil {
			return nil, 0, err
		}
		replies[i] = encoded
		if cacheable {
			s.cache.Set(script.CacheKeyConfig(model, sha, args, len(texts), texts[i], digest), encoded)
		}
	}
	return replies, hits, nil
}

// WarmPayload is one text to evaluate once at boot under an argument set.
type WarmPayload struct {
	Text string
	Args []string
}

// ScriptWarmup names a preloaded script and the payloads to warm under it.
type ScriptWarmup struct {
	Model    string
	SHA      string
	Payloads []WarmPayload
}

// WarmScripts evaluates the declared payloads once, in order, so their replies
// are already in the cache when the first visitor asks for them. It schedules
// the work in the background and returns a channel closed when it finishes, so
// the boot path starts it without gating readiness. It stops as soon as the
// model has served a scripted request since the previous payload, because a
// warm payload occupies the same single session a visitor's call needs and a
// visitor should not queue behind the whole declared set.
func (s *Server) WarmScripts(warmups []ScriptWarmup) <-chan struct{} {
	return s.warmScriptsAsync(warmups, func(model string) int64 {
		entry, err := s.reg.Resolve(model)
		if err != nil {
			return 0
		}
		requests, _ := entry.ScriptStats()
		return requests
	})
}

// warmScriptsAsync is WarmScripts with the client-traffic signal injected, so
// both the schedule (it returns before the warm completes) and the yield rule
// are testable without racing a real client. The warm joins s.active, so
// Shutdown's drain waits for an in-flight payload before resources close.
func (s *Server) warmScriptsAsync(warmups []ScriptWarmup, served func(model string) int64) <-chan struct{} {
	done := make(chan struct{})
	s.admissionMu.Lock()
	if s.shuttingDown.Load() {
		s.admissionMu.Unlock()
		close(done)
		return done
	}
	s.active.Add(1)
	s.admissionMu.Unlock()
	go func() {
		defer close(done)
		defer s.active.Done()
		s.warmScripts(warmups, served)
	}()
	return done
}

// warmScripts is the warm loop: payloads in declared order, stopping when the
// client-traffic signal moves or shutdown begins. A payload already inside
// inference is allowed to finish (the drain waits for it); the next one never
// starts, so Close cannot run under a warm payload.
func (s *Server) warmScripts(warmups []ScriptWarmup, served func(model string) int64) {
	for _, w := range warmups {
		if s.shuttingDown.Load() {
			log.Printf("warm: shutdown requested; skipping %q", w.Model)
			return
		}
		entry, ok := s.scripts.Get(w.Model, w.SHA)
		if !ok {
			log.Printf("warm: model %q has no script %s", w.Model, w.SHA)
			continue
		}
		baseline := served(w.Model)
		for i, p := range w.Payloads {
			if served(w.Model) != baseline {
				log.Printf("warm: %q stopped after %d payload(s): a client request was served", w.Model, i)
				break
			}
			if s.shuttingDown.Load() {
				log.Printf("warm: %q stopped after %d payload(s): shutdown requested", w.Model, i)
				return
			}
			ctx, cancel := s.admissionContext()
			_, _, err := s.evalScripted(ctx, w.Model, entry.src, w.SHA, entry.config, entry.digest, []string{p.Text}, p.Args)
			cancel()
			if err != nil {
				log.Printf("warm: %q payload %d failed: %v", w.Model, i, err)
			}
		}
	}
}

// The script tokenizer hosts type-assert the optional capabilities; these
// helpers keep the unavailable branch out of the resolve closures so it is
// directly testable with a tokenizer that lacks a capability.
func scriptEncodePretokenized(tok tokenizer.Tokenizer, words []string, maxLen int) ([]int64, []int64, error) {
	pT, ok := tok.(tokenizer.PretokenizedTokenizer)
	if !ok {
		return nil, nil, errTokenizerUnavailable
	}
	return pT.EncodePretokenized(words, maxLen)
}

func scriptEncodeOffsets(tok tokenizer.Tokenizer, text string, maxLen int) ([]int64, []int64, [][2]int, error) {
	oT, ok := tok.(tokenizer.OffsetTokenizer)
	if !ok {
		return nil, nil, nil, errTokenizerUnavailable
	}
	return oT.EncodeOffsets(text, maxLen)
}

func scriptEncodePairOffsets(tok tokenizer.Tokenizer, first, second string, maxLen int) ([]int64, []int64, [][2]int, int, error) {
	oT, ok := tok.(tokenizer.OffsetTokenizer)
	if !ok {
		return nil, nil, nil, 0, errTokenizerUnavailable
	}
	return oT.EncodePairOffsets(first, second, maxLen)
}

func scriptEncodePlainIDs(tok tokenizer.Tokenizer, text string, maxLen int) ([]int64, error) {
	pT, ok := tok.(tokenizer.PlainTokenizer)
	if !ok {
		return nil, errTokenizerUnavailable
	}
	return pT.EncodePlain(text, maxLen)
}

func scriptSpecialTokenIDs(tok tokenizer.Tokenizer) (tokenizer.SpecialTokenIDs, error) {
	sT, ok := tok.(tokenizer.SpecialTokenIDsProvider)
	if !ok {
		return tokenizer.SpecialTokenIDs{}, errTokenizerUnavailable
	}
	return sT.SpecialTokenIDs()
}

// hasDuplicateTexts reports whether a multi-text evaluation repeats a text,
// which makes the per-text reply cache ambiguous (one key, two replies).
func hasDuplicateTexts(texts []string) bool {
	if len(texts) < 2 {
		return false
	}
	seen := make(map[string]struct{}, len(texts))
	for _, text := range texts {
		if _, ok := seen[text]; ok {
			return true
		}
		seen[text] = struct{}{}
	}
	return false
}

// writeScriptReply emits a single converted reply for a one-text request or an
// array of per-text replies for a multi-text request.
func (s *Server) writeScriptReply(conn redcon.Conn, replies [][]byte) {
	if len(replies) == 1 {
		conn.WriteRaw(replies[0])
		return
	}
	conn.WriteArray(len(replies))
	for _, r := range replies {
		conn.WriteRaw(r)
	}
}
