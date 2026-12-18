// Command repl is the sandbox bridge: the only public surface in front of an
// emb server that listens on loopback. It accepts a fixed, read-only command
// surface over one HTTP endpoint, forwards it to emb on a single negotiated
// connection, and returns structured replies that preserve every RESP kind.
package main

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcuervo/emb/internal/resp"
)

// terminalFS holds the one client module, the standalone terminal page, and
// the live dashboard page. The module is served to both terminal surfaces, so
// a reply cannot be rendered two ways.
//
//go:embed terminal.js index.html stats.html
var terminalFS embed.FS

// imagePresetName is the sandbox's image preset, and binaryPresetNames is the
// set of preloaded presets admitted to carry binary arguments. Only the image
// preset is left: the audio encoder that took a browser-computed mel went with
// the audio models when the machine halved. Binary is still refused for every
// other command, so a text preset can never carry bytes.
const imagePresetName = "zeroshot"

var binaryPresetNames = map[string]bool{
	imagePresetName: true,
}

// execRequest is the one command path: the argv a client would send to emb,
// and the protocol version to carry it on. There is no per-visitor state, so
// nothing is lost between requests.
//
// `bin` names indices in `args` that are base64-encoded bytes rather than text.
// A fused vision model takes an image as raw bytes, and JSON cannot carry them,
// so the browser base64s the image and the bridge decodes it back to bytes
// before the command reaches emb. See decodeBinary for the bounds.
type execRequest struct {
	Args  []string `json:"args"`
	Proto int      `json:"proto"`
	Bin   []int    `json:"bin,omitempty"`
}

// upstream is the wire client the bridge drives. It is resp.Client in
// production and a scripted fake in tests, so every connection failure can be
// exercised deterministically.
type upstream interface {
	EnsureConn() (bool, error)
	SetTimeout(time.Duration)
	SetDeadline(time.Time) error
	Hello(int) error
	WriteArgv(...string) error
	Flush() error
	ReadReply() (resp.Reply, error)
	Close() error
}

// newUpstream builds the production wire client; tests substitute a fake.
var newUpstream = func(addr string) upstream { return resp.NewClient(addr, "", false) }

// roundTripFor is the command seam execute drives; tests substitute a failure
// that is not a bridgeError.
var roundTripFor = (*Bridge).roundTrip

// Bridge is the one public surface. It holds the single upstream connection
// (RESP is not multiplexed, so one connection carries one in-flight command),
// the allowlist's preset manifest, and the spend bounds.
type Bridge struct {
	upstream string
	presets  presets
	limits   Limits
	origins  map[string]bool
	client   upstream
	lim      *limiter
	mu       sync.Mutex // serializes the upstream connection

	// trustProxy reads X-Forwarded-For for the per-client rate-limit key.
	// Fly-Client-IP is always trusted (the Fly proxy sets it and is the only
	// path to the app); this gates the header any other client can forge.
	trustProxy bool

	now    func() time.Time
	ready  atomic.Bool
	everOK atomic.Bool

	// sidekick is the monitor origin served under /sidekick/, or nil when the
	// feature is off.
	sidekick *url.URL

	stats *statsService
}

// bridgeError is a legible failure the bridge itself produces, carrying the
// code that distinguishes it from a command's own error reply.
type bridgeError struct {
	code      string
	text      string
	retryable bool
}

func (e *bridgeError) Error() string { return e.text }

// NewBridge wires a bridge to one upstream emb address. presets is the digest
// manifest the server preloaded; origins is the CORS allowlist (the site and
// its preview aliases); trustProxy makes X-Forwarded-For the client key.
func NewBridge(upstream string, p presets, limits Limits, origins []string, trustProxy bool) *Bridge {
	allowed := make(map[string]bool, len(origins))
	for _, o := range origins {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = true
		}
	}
	return &Bridge{
		upstream:   upstream,
		presets:    p,
		limits:     limits,
		origins:    allowed,
		client:     newUpstream(upstream),
		lim:        newLimiter(limits),
		now:        time.Now,
		stats:      newStatsService(),
		trustProxy: trustProxy,
	}
}

// Handler returns the HTTP surface: the health and readiness probes, the one
// command path, the standalone terminal, and the client module both surfaces
// load.
func (b *Bridge) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", b.handleHealth)
	mux.HandleFunc("/api/ready", b.handleReady)
	mux.HandleFunc("/api/presets", b.handlePresets)
	mux.HandleFunc("/api/status", b.handleStatus)
	mux.HandleFunc("/api/exec", b.handleExec)
	mux.HandleFunc("/api/stats", b.handleStatsStream)
	mux.HandleFunc("/stats", b.handleStats)
	mux.HandleFunc("/terminal.js", b.handleTerminalJS)
	if b.sidekick != nil {
		// The prefix is stripped so the monitor keeps serving at its own root:
		// its page uses relative asset and API URLs, which work under either
		// mount point. FlushInterval -1 keeps the SSE stream unbuffered.
		proxy := httputil.NewSingleHostReverseProxy(b.sidekick)
		proxy.FlushInterval = -1
		mux.Handle("/sidekick/", http.StripPrefix("/sidekick", proxy))
		mux.HandleFunc("/sidekick", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/sidekick/", http.StatusMovedPermanently)
		})
	}
	mux.HandleFunc("/", b.handleTerminal)
	return mux
}

func (b *Bridge) handleTerminalJS(w http.ResponseWriter, r *http.Request) {
	b.serveAsset(w, "terminal.js", "text/javascript; charset=utf-8", "public, max-age=300")
}

func (b *Bridge) handleTerminal(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	// The page is never cached: it names the module, and a heuristically
	// cached page is how a stale console keeps running after a deploy.
	b.serveAsset(w, "index.html", "text/html; charset=utf-8", "no-cache")
}

// serveAsset writes one embedded file.
func (b *Bridge) serveAsset(w http.ResponseWriter, name, contentType, cacheControl string) {
	data, err := terminalFS.ReadFile(name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (b *Bridge) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !b.allowCORS(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReady reports whether the bridge can reach its server, and it is the
// endpoint the platform's health check reads. Anything but ready answers 503:
// the platform sees a machine that is loading, or whose server is gone, as
// unhealthy instead of as a machine that answers 200 while it OOM-restarts, and
// the body still names which of the two states it is for the clients that read
// it.
func (b *Bridge) handleReady(w http.ResponseWriter, r *http.Request) {
	if !b.allowCORS(w, r) {
		return
	}
	ok := b.probe()
	state, status := "starting", http.StatusServiceUnavailable
	switch {
	case ok:
		state, status = "ready", http.StatusOK
	case b.everOK.Load():
		state = "offline"
	}
	writeJSON(w, status, map[string]any{"ready": ok, "state": state, "upstream": b.upstream})
}

// handlePresets publishes the digests the sandbox will accept EMB.EVSHA for, so
// a client can call a preset without sending Lua. It is derived from the same
// config the server preloaded, never transcribed.
func (b *Bridge) handlePresets(w http.ResponseWriter, r *http.Request) {
	if !b.allowCORS(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": b.presetList()})
}

// handleStatus is the read-only deployment probe: the version the upstream
// reports and the preset digests the bridge is actually serving.
func (b *Bridge) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !b.allowCORS(w, r) {
		return
	}
	// The probe pays the same per-client and global bounds as an admitted
	// command, so polling it is not a free side channel into the sandbox.
	if err := b.lim.rate(b.clientKey(r), b.now()); err != nil {
		writeJSON(w, statusFor(codeCapacity), capacityEnvelope(err))
		return
	}
	if err := b.lim.charge(1, b.now()); err != nil {
		writeJSON(w, statusFor(codeCapacity), capacityEnvelope(err))
		return
	}
	payload := map[string]any{"presets": b.presetList()}
	if version, err := b.statusVersion(); err != nil {
		payload["version_error"] = err.Error()
	} else {
		payload["version"] = version
	}
	writeJSON(w, http.StatusOK, payload)
}

func (b *Bridge) presetList() []presetInfo {
	list := make([]presetInfo, 0)
	for model, digests := range b.presets {
		for sha, name := range digests {
			list = append(list, presetInfo{Model: model, Name: name, SHA: sha})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Model != list[j].Model {
			return list[i].Model < list[j].Model
		}
		return list[i].Name < list[j].Name
	})
	return list
}

// statusProbeTimeout bounds the deployment probe: it answers (busy or a
// version) without waiting out an admitted command's own deadline.
const statusProbeTimeout = 2 * time.Second

// statusVersion reads the deployed server's emb_version from its INFO reply
// without queueing behind a running command: when the serialized connection is
// in use the probe answers busy instead of holding for the command's deadline.
func (b *Bridge) statusVersion() (string, error) {
	if !b.mu.TryLock() {
		return "", fmt.Errorf("busy: another command holds the upstream connection")
	}
	defer b.mu.Unlock()
	rep, _, err := b.send([]string{"INFO"}, 2, statusProbeTimeout)
	if err != nil {
		return "", err
	}
	if rep.Type != '$' || rep.Nil {
		return "", fmt.Errorf("INFO reply had type %q", rep.Type)
	}
	for _, line := range strings.Split(rep.Str, "\r\n") {
		if version, ok := strings.CutPrefix(line, "emb_version:"); ok {
			return version, nil
		}
	}
	return "", fmt.Errorf("INFO did not report emb_version")
}

type presetInfo struct {
	Model string `json:"model"`
	Name  string `json:"name"`
	SHA   string `json:"sha"`
}

// handleExec is the one command path: validate the whole argv, apply the spend
// bounds, run the command on the negotiated connection, and return one
// discriminated envelope.
func (b *Bridge) handleExec(w http.ResponseWriter, r *http.Request) {
	if !b.allowCORS(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, errorEnvelope(codeRefused, "commands are sent with POST"))
		return
	}
	client := b.clientKey(r)
	if err := b.lim.rate(client, b.now()); err != nil {
		writeJSON(w, statusFor(codeCapacity), capacityEnvelope(err))
		return
	}
	var req execRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorEnvelope(codeRefused, "malformed request: "+err.Error()))
		return
	}
	args, bin, err := b.decodeBinary(req)
	if err != nil {
		writeJSON(w, http.StatusOK, errorEnvelope(codeRefused, err.Error()))
		return
	}
	env, status := b.executeCharged(args, req.Proto, client, bin, true)
	writeJSON(w, status, env)
}

// decodeBinary turns the request's base64 binary arguments into the raw bytes
// emb expects. Binary is not a second command surface: it is admitted only for
// a preloaded preset named on the allowlist, called by digest, and for the one
// EMB.IMG shape that names the sandbox's own image model, and it is bounded by
// the image caps. Everything else is refused before a byte reaches the server,
// and the decoded indices are returned so the text-byte cap can skip them.
func (b *Bridge) decodeBinary(req execRequest) ([]string, map[int]bool, error) {
	if len(req.Bin) == 0 {
		return req.Args, nil, nil
	}
	if !b.isBinaryCall(req.Args) {
		// The image family has its own sentence: a visitor who sent VALUES or
		// another model needs to read the shape that works, not the preset rule.
		if len(req.Args) > 0 && strings.EqualFold(req.Args[0], "emb.img") {
			return nil, nil, fmt.Errorf("EMB.IMG accepts only <model> BLOB [OUTPUTS <name>[,<name>...]] with one image, for the sandbox's %s models", imageModelNames())
		}
		return nil, nil, fmt.Errorf("binary arguments are accepted only by the sandbox's image preset")
	}
	if b.limits.MaxImages > 0 && len(req.Bin) > b.limits.MaxImages {
		return nil, nil, fmt.Errorf("request carries %d images, above the sandbox cap of %d", len(req.Bin), b.limits.MaxImages)
	}
	args := append([]string(nil), req.Args...)
	bin := make(map[int]bool, len(req.Bin))
	for _, i := range req.Bin {
		if i < 0 || i >= len(args) {
			return nil, nil, fmt.Errorf("binary argument index %d is out of range", i)
		}
		raw, err := base64.StdEncoding.DecodeString(args[i])
		if err != nil {
			return nil, nil, fmt.Errorf("binary argument %d is not valid base64", i)
		}
		if b.limits.MaxImageBytes > 0 && len(raw) > b.limits.MaxImageBytes {
			return nil, nil, fmt.Errorf("binary argument is %d bytes, above the sandbox binary cap of %d", len(raw), b.limits.MaxImageBytes)
		}
		args[i] = string(raw)
		bin[i] = true
	}
	return args, bin, nil
}

// isBinaryCall reports whether argv is one of the two calls that may carry
// image bytes: the sandbox's image preset, called by a digest the server
// preloaded, or the framed image command naming the sandbox's own image model.
// Both are on the allowlist, so the binary transport cannot be pointed at a text
// command.
func (b *Bridge) isBinaryCall(args []string) bool {
	if len(args) >= 3 && strings.EqualFold(args[0], "emb.img") {
		_, served := imageModels[strings.ToLower(args[1])]
		return served && strings.EqualFold(args[2], "blob")
	}
	if len(args) < 4 || !strings.EqualFold(args[0], "emb.evsha") {
		return false
	}
	return binaryPresetNames[b.presets[args[1]][args[2]]]
}

// Execute runs one command through the whole contract and returns the reply
// envelope plus the HTTP status that matches it. It is the seam the HTTP
// handler and the tests share.
func (b *Bridge) Execute(args []string, proto int, client string) (Envelope, int) {
	return b.execute(args, proto, client, nil)
}

func (b *Bridge) execute(args []string, proto int, client string, bin map[int]bool) (Envelope, int) {
	return b.executeCharged(args, proto, client, bin, false)
}

func (b *Bridge) executeCharged(args []string, proto int, client string, bin map[int]bool, rateCharged bool) (Envelope, int) {
	work, err := b.lim.chargeShape(args, bin)
	if err != nil {
		return capacityEnvelope(err), statusFor(codeCapacity)
	}
	if err := validateArgv(args, b.presets, bin); err != nil {
		return errorEnvelope(codeRefused, err.Error()), http.StatusOK
	}
	if proto != 3 {
		proto = 2
	}
	// Charging work before execution bounds total CPU rather than reporting it afterwards.
	if !rateCharged {
		if err := b.lim.rate(client, b.now()); err != nil {
			return capacityEnvelope(err), statusFor(codeCapacity)
		}
	}
	if err := b.lim.charge(work, b.now()); err != nil {
		return capacityEnvelope(err), statusFor(codeCapacity)
	}
	release, err := b.lim.acquireSlot()
	if err != nil {
		return capacityEnvelope(err), statusFor(codeCapacity)
	}
	defer release()

	rep, elapsed, err := roundTripFor(b, args, proto)
	if err != nil {
		var be *bridgeError
		if errors.As(err, &be) {
			return errorEnvelope(be.code, be.text), statusFor(be.code)
		}
		return errorEnvelope(codeUnavailable, err.Error()), statusFor(codeUnavailable)
	}
	env := toEnvelope(rep, wantsBlob(args), isPairReply(args))
	env.ElapsedUs = elapsed.Microseconds()
	return env, http.StatusOK
}

// roundTrip runs one command on the serialized connection, negotiating the
// requested version on that same connection so the reply really is the
// server's encoding. It also returns the server's answer time, measured here
// rather than by the client, so a distant reader sees what the server cost and
// not what the network did. A connection lost while idle is retried once:
// every command on this surface is read-only, so a retry cannot run anything
// twice that matters.
func (b *Bridge) roundTrip(args []string, proto int) (resp.Reply, time.Duration, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	rep, elapsed, err := b.send(args, proto, b.limits.Timeout)
	if err == nil {
		return rep, elapsed, nil
	}
	var be *bridgeError
	if errors.As(err, &be) && be.retryable {
		if rep, elapsed, retryErr := b.send(args, proto, b.limits.Timeout); retryErr == nil {
			return rep, elapsed, nil
		}
	}
	return rep, elapsed, err
}

// send performs one connection + negotiation + command round trip. The elapsed
// time it returns brackets the command itself — the write through the reply
// read, after negotiation — so the value is the server's answer time, not the
// connection's setup or the client's round trip.
func (b *Bridge) send(args []string, proto int, timeout time.Duration) (resp.Reply, time.Duration, error) {
	if _, err := b.client.EnsureConn(); err != nil {
		if b.everOK.Load() {
			return resp.Reply{}, 0, &bridgeError{code: codeUnavailable, text: "the sandbox server is unavailable; the machine is being replaced", retryable: true}
		}
		return resp.Reply{}, 0, &bridgeError{code: codeStarting, text: "the sandbox is starting; retry in a moment"}
	}
	b.client.SetTimeout(timeout)
	_ = b.client.SetDeadline(b.now().Add(timeout))
	if err := b.client.Hello(proto); err != nil {
		_ = b.client.Close()
		return resp.Reply{}, 0, &bridgeError{code: codeUnavailable, text: "could not negotiate the protocol version: " + err.Error(), retryable: true}
	}
	_ = b.client.SetDeadline(b.now().Add(timeout))
	started := b.now()
	if err := b.client.WriteArgv(args...); err != nil {
		_ = b.client.Close()
		return resp.Reply{}, 0, &bridgeError{code: codeUnavailable, text: "lost the connection to the sandbox server"}
	}
	if err := b.client.Flush(); err != nil {
		_ = b.client.Close()
		return resp.Reply{}, 0, &bridgeError{code: codeUnavailable, text: "lost the connection to the sandbox server"}
	}
	rep, err := b.client.ReadReply()
	if err != nil {
		_ = b.client.Close()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return resp.Reply{}, 0, &bridgeError{code: codeTimeout, text: "the sandbox server did not answer before the deadline"}
		}
		return resp.Reply{}, 0, &bridgeError{code: codeUnavailable, text: "lost the connection to the sandbox server"}
	}
	b.ready.Store(true)
	b.everOK.Store(true)
	return rep, b.now().Sub(started), nil
}

// probe answers whether the upstream server is answering, without consuming a
// spend bound (it is the readiness check, not a command).
func (b *Bridge) probe() bool {
	if !b.mu.TryLock() {
		// A command is in flight, so the connection is demonstrably alive.
		return b.everOK.Load()
	}
	defer b.mu.Unlock()
	if _, err := b.client.EnsureConn(); err != nil {
		b.ready.Store(false)
		return false
	}
	b.client.SetTimeout(2 * time.Second)
	_ = b.client.SetDeadline(time.Now().Add(2 * time.Second))
	if err := b.client.WriteArgv("PING"); err != nil {
		_ = b.client.Close()
		b.ready.Store(false)
		return false
	}
	if err := b.client.Flush(); err != nil {
		b.ready.Store(false)
		return false
	}
	if _, err := b.client.ReadReply(); err != nil {
		b.ready.Store(false)
		return false
	}
	b.ready.Store(true)
	b.everOK.Store(true)
	return true
}

// allowCORS applies the fixed origin allowlist. CORS is not a security
// boundary — the whole surface is public — it only keeps a stray page from
// driving the sandbox. The sandbox's own origin is always allowed, because the
// standalone terminal is served from here and the browser sends Origin even on
// that same-origin POST. It returns false when it has already answered the
// request (a refused origin, or a completed preflight).
func (b *Bridge) allowCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin != "" && !b.origins[origin] && !sameHostOrigin(origin, r) {
		writeJSON(w, http.StatusForbidden, errorEnvelope(codeRefused, "origin not allowed"))
		return false
	}
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

// sameHostOrigin reports whether origin names the same host as the request,
// ignoring the port. The local dev loop (`just website-dev`) serves the page and
// the bridge from one machine on two ports, so the page's Origin can never equal
// the bridge's own origin; this keeps that loop working at whichever address the
// browser used — `localhost`, `127.0.0.1`, or a LAN IP. A different host is still
// refused.
func sameHostOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		host = h
	}
	return strings.EqualFold(u.Hostname(), host)
}

// capacityEnvelope turns a spend-bound refusal into the "capacity" reply kind,
// which the client distinguishes from a command's own error.
func capacityEnvelope(err error) Envelope {
	var be *boundError
	if errors.As(err, &be) {
		return errorEnvelope(be.Code(), be.text)
	}
	return errorEnvelope(codeCapacity, err.Error())
}

// statusFor maps a reply to the HTTP status that carries it: a command result
// (including a refusal by the allowlist) is 200 with the envelope; the
// unavailable conditions get their own statuses.
func statusFor(code string) int {
	switch code {
	case codeStarting:
		return http.StatusServiceUnavailable
	case codeCapacity:
		return http.StatusTooManyRequests
	case codeTimeout:
		return http.StatusGatewayTimeout
	case codeUnavailable:
		return http.StatusBadGateway
	default:
		return http.StatusOK
	}
}

// clientKey identifies the caller for the per-client bucket. The Fly proxy
// sets Fly-Client-IP and is the only path to the deployed app, so it is always
// trusted. X-Forwarded-For is client-supplied, so it is read only when the
// operator declares a proxy trusted; otherwise the peer address — which a
// client cannot choose — is the key.
func (b *Bridge) clientKey(r *http.Request) string {
	if fwd := r.Header.Get("Fly-Client-IP"); fwd != "" {
		return fwd
	}
	if b.trustProxy {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			if i := strings.IndexByte(fwd, ','); i >= 0 {
				return strings.TrimSpace(fwd[:i])
			}
			return strings.TrimSpace(fwd)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isPairReply reports whether a command's reply is a name/value pair list. The
// image command is the only one: its reply is a map under RESP3 and the same
// pairs flat under RESP2, and either way the names are text.
func isPairReply(args []string) bool {
	return len(args) > 0 && strings.EqualFold(args[0], "emb.img")
}

// wantsBlob reports whether a command asked for bytes rather than text: EMB and
// EMB.MULTI without VALUES, and the image command, whose only admitted format is
// BLOB. The answer follows from the representation the command asked for, never
// from the bytes it returned — a float32 grid can be valid UTF-8 by accident, and
// a text round trip would then corrupt it.
func wantsBlob(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch strings.ToLower(args[0]) {
	case "emb":
		return len(args) < 3 || !isFormat(args[2])
	case "emb.multi":
		return len(args) < 2 || !isFormat(args[1])
	case "emb.img":
		return true // validated above; BLOB is the only admitted format
	default:
		return false
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("repl: writing reply: %v", err)
	}
}
