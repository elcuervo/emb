package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/resp"
)

// fakeUpstream is a scripted wire client: every operation can be made to fail
// so the bridge's connection-failure branches run without a real socket.
type fakeUpstream struct {
	ensureErr   error
	ensureErrs  []error
	ensureCalls int
	helloErr    error
	writeErr    error
	flushErr    error
	readErr     error
	reply       resp.Reply
	writes      int
	reads       int
	closed      bool
}

func (f *fakeUpstream) EnsureConn() (bool, error) {
	f.ensureCalls++
	if f.ensureCalls <= len(f.ensureErrs) {
		err := f.ensureErrs[f.ensureCalls-1]
		return err == nil, err
	}
	return f.ensureErr == nil, f.ensureErr
}
func (f *fakeUpstream) SetTimeout(time.Duration)    {}
func (f *fakeUpstream) SetDeadline(time.Time) error { return nil }
func (f *fakeUpstream) Hello(int) error             { return f.helloErr }
func (f *fakeUpstream) WriteArgv(...string) error {
	f.writes++
	return f.writeErr
}
func (f *fakeUpstream) Flush() error { return f.flushErr }
func (f *fakeUpstream) ReadReply() (resp.Reply, error) {
	f.reads++
	return f.reply, f.readErr
}
func (f *fakeUpstream) Close() error { f.closed = true; return nil }

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func bridgeWithFake(t *testing.T, f *fakeUpstream) *Bridge {
	t.Helper()
	b := NewBridge("ignored", presets{}, testLimits(), nil, false)
	b.client = f
	return b
}

func TestBridgeErrorError(t *testing.T) {
	if got := (&bridgeError{code: "x", text: "boom"}).Error(); got != "boom" {
		t.Fatalf("Error() = %q, want boom", got)
	}
}

func TestSidekickRootRedirectsToItsPrefix(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
	b.sidekick = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
	rec := httptest.NewRecorder()
	b.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sidekick", nil))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/sidekick/" {
		t.Fatalf("/sidekick = %d %q, want a 301 to /sidekick/", rec.Code, rec.Header().Get("Location"))
	}
}

func TestServeAssetMissingFile(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestBridge(t, "127.0.0.1:1", presets{}, testLimits()).serveAsset(rec, "no-such-asset.js", "text/plain", "no-cache")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not found") {
		t.Fatalf("missing asset = %d %q, want 404 not found", rec.Code, rec.Body.String())
	}
}

func TestCORSTurnsAwayRefusedOrigin(t *testing.T) {
	f := startFakeEmb(t)
	b := newTestBridge(t, f.addr(), presets{}, testLimits(), "https://emb.is")
	handlers := map[string]http.HandlerFunc{
		"/api/health":  b.handleHealth,
		"/api/ready":   b.handleReady,
		"/api/presets": b.handlePresets,
	}
	for name, h := range handlers {
		req := httptest.NewRequest(http.MethodGet, name, nil)
		req.Header.Set("Origin", "https://evil.example")
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s from a refused origin = %d, want 403", name, rec.Code)
		}
	}
}

func TestPresetsSortByNameWithinAModel(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{
		"m": {"sha-b": "b", "sha-a": "a"},
	}, testLimits())
	req := httptest.NewRequest(http.MethodGet, "/api/presets", nil)
	rec := httptest.NewRecorder()
	b.handlePresets(rec, req)

	var body struct {
		Presets []presetInfo `json:"presets"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Presets) != 2 || body.Presets[0].Name != "a" || body.Presets[1].Name != "b" {
		t.Fatalf("presets = %+v, want name order a, b", body.Presets)
	}
}

func TestHandleExecRejectsBadRequests(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())

	t.Run("not POST", func(t *testing.T) {
		rec := httptest.NewRecorder()
		b.handleExec(rec, httptest.NewRequest(http.MethodGet, "/api/exec", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET /api/exec = %d, want 405", rec.Code)
		}
	})

	t.Run("malformed body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		b.handleExec(rec, httptest.NewRequest(http.MethodPost, "/api/exec", strings.NewReader("{")))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "malformed request") {
			t.Fatalf("malformed body = %d %q, want 400", rec.Code, rec.Body.String())
		}
	})

	t.Run("bad binary argument", func(t *testing.T) {
		// A PING carries no binary argument, so decodeBinary refuses it before
		// anything reaches a server.
		body := `{"args":["PING"],"proto":2,"bin":[0]}`
		rec := httptest.NewRecorder()
		b.handleExec(rec, httptest.NewRequest(http.MethodPost, "/api/exec", strings.NewReader(body)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code":"refused"`) {
			t.Fatalf("binary on PING = %d %q, want a refused envelope", rec.Code, rec.Body.String())
		}
	})
}

func TestExecChargesRateBeforeDecodeExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"malformed JSON", "{", http.StatusBadRequest},
		{"invalid binary shape", `{"args":["PING"],"proto":2,"bin":[0]}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := testLimits()
			limits.PerClientRate, limits.PerClientBurst = 0, 1
			b := newTestBridge(t, "127.0.0.1:1", presets{}, limits)
			req := httptest.NewRequest(http.MethodPost, "/api/exec", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			b.handleExec(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("response = %d %q, want %d", rec.Code, rec.Body.String(), tc.want)
			}
			client := b.clientKey(req)
			if got := b.lim.clients[client].tokens; got != 0 {
				t.Fatalf("malformed request left %v client tokens, want 0", got)
			}
			if tc.name == "invalid binary shape" && !strings.Contains(rec.Body.String(), `"code":"refused"`) {
				t.Fatalf("binary refusal envelope = %q", rec.Body.String())
			}
		})
	}

	t.Run("valid command charges once", func(t *testing.T) {
		f := startFakeEmb(t)
		limits := testLimits()
		limits.PerClientRate, limits.PerClientBurst = 0, 1
		b := newTestBridge(t, f.addr(), presets{}, limits)
		req := httptest.NewRequest(http.MethodPost, "/api/exec", strings.NewReader(`{"args":["PING"],"proto":2}`))
		rec := httptest.NewRecorder()
		b.handleExec(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid command = %d %q", rec.Code, rec.Body.String())
		}
		client := b.clientKey(req)
		if got := b.lim.clients[client].tokens; got != 0 {
			t.Fatalf("valid command left %v client tokens, want exactly one charge", got)
		}
	})

	t.Run("global refusal preserves CORS envelope without allocating key", func(t *testing.T) {
		limits := testLimits()
		limits.GlobalRate, limits.GlobalBurst = 0, 0
		b := newTestBridge(t, "127.0.0.1:1", presets{}, limits, "https://emb.is")
		req := httptest.NewRequest(http.MethodPost, "/api/exec", strings.NewReader("{"))
		req.Header.Set("Origin", "https://emb.is")
		rec := httptest.NewRecorder()
		b.handleExec(rec, req)
		if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"code":"capacity"`) {
			t.Fatalf("global refusal = %d %q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "https://emb.is" || len(b.lim.clients) != 0 {
			t.Fatalf("global refusal headers/map = %q/%d", rec.Header().Get("Access-Control-Allow-Origin"), len(b.lim.clients))
		}
	})
}

func TestIsBinaryCallShortArgv(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
	for _, args := range [][]string{{"PING"}, {"EMB.EVSHA", "m", "sha"}} {
		if b.isBinaryCall(args) {
			t.Fatalf("isBinaryCall(%v) = true, want false", args)
		}
	}
}

func TestExecuteRefusesAtRateAndWorkBounds(t *testing.T) {
	t.Run("rate", func(t *testing.T) {
		l := testLimits()
		l.PerClientRate = 0
		l.PerClientBurst = 0
		b := newTestBridge(t, "127.0.0.1:1", presets{}, l)
		env, status := b.Execute([]string{"PING"}, 2, "c")
		if env.Code != codeCapacity || status != http.StatusTooManyRequests || !strings.Contains(env.Text, "rate limit") {
			t.Fatalf("rate refusal = %+v (status %d)", env, status)
		}
	})
	t.Run("work", func(t *testing.T) {
		l := testLimits()
		l.WorkCeiling = 1
		b := newTestBridge(t, "127.0.0.1:1", presets{}, l)
		env, status := b.Execute([]string{"EMB", "m", "a", "b"}, 2, "c")
		if env.Code != codeCapacity || status != http.StatusTooManyRequests || !strings.Contains(env.Text, "capacity") {
			t.Fatalf("work refusal = %+v (status %d)", env, status)
		}
	})
}

func TestExecuteMapsAnUnknownRoundTripErrorToUnavailable(t *testing.T) {
	b := newTestBridge(t, "127.0.0.1:1", presets{}, testLimits())
	real := roundTripFor
	roundTripFor = func(*Bridge, []string, int) (resp.Reply, time.Duration, error) {
		return resp.Reply{}, 0, errors.New("boom")
	}
	t.Cleanup(func() { roundTripFor = real })

	env, status := b.Execute([]string{"PING"}, 2, "c")
	if env.Code != codeUnavailable || status != http.StatusBadGateway || env.Text != "boom" {
		t.Fatalf("unknown round-trip error = %+v (status %d)", env, status)
	}
}

func TestSendFailureBranches(t *testing.T) {
	cases := []struct {
		name string
		fake *fakeUpstream
		code string
	}{
		{"hello", &fakeUpstream{helloErr: errors.New("bad hello")}, codeUnavailable},
		{"write", &fakeUpstream{writeErr: errors.New("write")}, codeUnavailable},
		{"flush", &fakeUpstream{flushErr: errors.New("flush")}, codeUnavailable},
		{"read timeout", &fakeUpstream{readErr: timeoutErr{}}, codeTimeout},
		{"read lost", &fakeUpstream{readErr: errors.New("eof")}, codeUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := bridgeWithFake(t, tc.fake)
			_, _, err := b.send([]string{"PING"}, 2, time.Second)
			var be *bridgeError
			if !errors.As(err, &be) || be.code != tc.code {
				t.Fatalf("send error = %v, want code %q", err, tc.code)
			}
			if !tc.fake.closed {
				t.Fatalf("%s failure did not close the connection", tc.name)
			}
		})
	}

	t.Run("starting then unavailable", func(t *testing.T) {
		f := &fakeUpstream{ensureErr: errors.New("down")}
		b := bridgeWithFake(t, f)
		_, _, err := b.send([]string{"PING"}, 2, time.Second)
		var be *bridgeError
		if !errors.As(err, &be) || be.code != codeStarting {
			t.Fatalf("first dial failure = %v, want starting", err)
		}
		b.everOK.Store(true)
		_, _, err = b.send([]string{"PING"}, 2, time.Second)
		if !errors.As(err, &be) || be.code != codeUnavailable {
			t.Fatalf("after a prior success = %v, want unavailable", err)
		}
	})

	t.Run("success measures the server time", func(t *testing.T) {
		f := &fakeUpstream{reply: resp.Reply{Type: '+', Str: "PONG"}}
		b := bridgeWithFake(t, f)
		base := time.Unix(100, 0)
		calls := 0
		b.now = func() time.Time {
			calls++
			if calls >= 4 {
				return base.Add(7 * time.Millisecond)
			}
			return base
		}
		rep, elapsed, err := b.send([]string{"PING"}, 2, time.Second)
		if err != nil || rep.Str != "PONG" {
			t.Fatalf("send = %+v, %v", rep, err)
		}
		if elapsed != 7*time.Millisecond {
			t.Fatalf("elapsed = %v, want the bracketed command time", elapsed)
		}
		if !b.ready.Load() || !b.everOK.Load() {
			t.Fatal("a successful send did not mark the upstream ready")
		}
	})
}

func TestRoundTripRetriesOnlyBeforeCommandSend(t *testing.T) {
	t.Run("idle connection failure retries", func(t *testing.T) {
		f := &fakeUpstream{
			ensureErrs: []error{errors.New("stale idle connection"), nil},
			reply:      resp.Reply{Type: '+', Str: "PONG"},
		}
		b := bridgeWithFake(t, f)
		b.everOK.Store(true)
		if _, _, err := b.roundTrip([]string{"PING"}, 2); err != nil {
			t.Fatalf("roundTrip = %v", err)
		}
		if f.ensureCalls != 2 || f.writes != 1 {
			t.Fatalf("pre-send retry calls: ensure=%d writes=%d, want 2/1", f.ensureCalls, f.writes)
		}
	})

	t.Run("executed command with lost reply is not replayed", func(t *testing.T) {
		f := &fakeUpstream{readErr: errors.New("reply lost")}
		b := bridgeWithFake(t, f)
		b.everOK.Store(true)
		if _, _, err := b.roundTrip([]string{"PING"}, 2); err == nil {
			t.Fatal("lost reply returned success")
		}
		if f.writes != 1 || f.reads != 1 || !f.closed {
			t.Fatalf("ambiguous command calls: writes=%d reads=%d closed=%v, want 1/1/true", f.writes, f.reads, f.closed)
		}
	})
}

func TestProbeFailureBranches(t *testing.T) {
	t.Run("command in flight", func(t *testing.T) {
		b := bridgeWithFake(t, &fakeUpstream{})
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.probe() {
			t.Fatal("probe with a command in flight reported not-ready as ready")
		}
		b.everOK.Store(true)
		if !b.probe() {
			t.Fatal("probe with a command in flight ignored a prior success")
		}
	})

	cases := []struct {
		name string
		fake *fakeUpstream
	}{
		{"ensure", &fakeUpstream{ensureErr: errors.New("down")}},
		{"write", &fakeUpstream{writeErr: errors.New("write")}},
		{"flush", &fakeUpstream{flushErr: errors.New("flush")}},
		{"read", &fakeUpstream{readErr: errors.New("eof")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := bridgeWithFake(t, tc.fake)
			if b.probe() {
				t.Fatalf("probe returned true after a %s failure", tc.name)
			}
			if b.ready.Load() {
				t.Fatalf("a %s failure left the bridge ready", tc.name)
			}
		})
	}

	t.Run("success", func(t *testing.T) {
		b := bridgeWithFake(t, &fakeUpstream{reply: resp.Reply{Type: '+', Str: "PONG"}})
		if !b.probe() || !b.ready.Load() || !b.everOK.Load() {
			t.Fatal("a healthy probe did not mark the bridge ready")
		}
	})
}

func TestSameHostOriginRejectsUnparseableOrigins(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "emb.is"
	for _, origin := range []string{"http://%zz", "mailto:someone@emb.is"} {
		if sameHostOrigin(origin, req) {
			t.Fatalf("sameHostOrigin(%q) = true, want false", origin)
		}
	}
}

func TestCapacityEnvelopeAndStatusFallback(t *testing.T) {
	env := capacityEnvelope(errors.New("plain failure"))
	if env.Code != codeCapacity || env.Text != "plain failure" {
		t.Fatalf("capacityEnvelope = %+v", env)
	}
	if got := statusFor("something-else"); got != http.StatusOK {
		t.Fatalf("statusFor(unknown) = %d, want 200", got)
	}
}

func TestClientKeyForwardedChainAndPortlessPeer(t *testing.T) {
	b := &Bridge{trustProxy: true}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	req.Header.Set("X-Forwarded-For", " 10.1.1.1 , 10.2.2.2")
	if got := b.clientKey(req); got != "10.1.1.1" {
		t.Fatalf("chained XFF key = %q, want the first hop", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.7"
	if got := (&Bridge{}).clientKey(req); got != "203.0.113.7" {
		t.Fatalf("portless peer key = %q, want the address unchanged", got)
	}
}

func TestWantsBlobShapes(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"EMB", "m"}, true},
		{[]string{"EMB", "m", "a"}, true},
		{[]string{"EMB", "m", "VALUES", "a"}, false},
		{[]string{"EMB.MULTI"}, true},
		{[]string{"EMB.MULTI", "BLOB", "m", "a"}, false},
		{[]string{"EMB.MULTI", "VALUES", "m", "a"}, false},
		{[]string{"EMB.IMG", "depth", "BLOB", "x"}, true},
		{[]string{"PING"}, false},
	}
	for _, tc := range cases {
		if got := wantsBlob(tc.args); got != tc.want {
			t.Fatalf("wantsBlob(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestWriteJSONLogsAndKeepsTheStatusOnAnEncodeFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, make(chan int)) // channels cannot be encoded
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want the header sent before the encode", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body = %q, want nothing written", rec.Body.String())
	}
}

// --- limits ---------------------------------------------------------------

func TestNewRollingFloorsTheSliceCount(t *testing.T) {
	r := newRolling(60*time.Second, 0)
	if len(r.buckets) != 1 || r.step != 60*time.Second {
		t.Fatalf("newRolling(60s, 0) = %+v, want one 60s slice", r)
	}
}

func TestRateSweepsIdleClientsAtBoundedCadence(t *testing.T) {
	l := newLimiter(testLimits())
	now := time.Unix(1000, 0)
	l.lastClientSweep = now
	l.clients["idle"] = &bucket{rate: 1, burst: 1, last: now.Add(-clientIdle - time.Second)}
	l.clients["busy"] = &bucket{rate: 1, burst: 1, last: now}

	if err := l.rate("fresh", now.Add(time.Second)); err != nil {
		t.Fatalf("rate before sweep: %v", err)
	}
	if _, ok := l.clients["idle"]; !ok {
		t.Fatal("idle entry was swept before the bounded cadence")
	}
	if err := l.rate("next", now.Add(clientSweepInterval)); err != nil {
		t.Fatalf("rate after sweep: %v", err)
	}
	if _, ok := l.clients["idle"]; ok {
		t.Fatal("idle entry survived a due sweep")
	}
	if _, ok := l.clients["busy"]; !ok {
		t.Fatal("the sweep dropped a recently active client")
	}
}

func TestAcquireSlotWithoutConcurrencyBound(t *testing.T) {
	l := newLimiter(Limits{MaxConcurrent: 0})
	release, err := l.acquireSlot()
	if err != nil {
		t.Fatalf("unbounded acquireSlot: %v", err)
	}
	release()
}

func TestTextsInCounts(t *testing.T) {
	cases := []struct {
		args []string
		want int
	}{
		{nil, 1},
		{[]string{"PING"}, 1},
		{[]string{"EMB", "m", "a", "b"}, 2},
		{[]string{"EMB", "m", "BLOB", "a", "b"}, 2},
		{[]string{"EMB.MULTI", "m", "a"}, 1},
		{[]string{"EMB.MULTI", "BLOB", "m", "a"}, 1},
		{[]string{"EMB.EVSHA", "m", "sha", "3", "a"}, 3},
		{[]string{"EMB.EVSHA", "m", "sha", "nope", "a"}, 1},
		{[]string{"EMB.EVSHA", "m", "sha"}, 1},
	}
	for _, tc := range cases {
		if got := textsIn(tc.args); got != tc.want {
			t.Fatalf("textsIn(%v) = %d, want %d", tc.args, got, tc.want)
		}
	}
}

// --- allowlist ------------------------------------------------------------

func TestValidateArgvRefusesRemainingShapes(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"empty", nil},
		{"hello extra", []string{"HELLO", "2", "x"}},
		{"help extra", []string{"EMB.HELP", "a", "b"}},
		{"evsha short", []string{"EMB.EVSHA", "m", "sha"}},
		{"img outputs short", []string{"EMB.IMG", "depth", "BLOB", "OUTPUTS", "depth"}},
	}
	for _, tc := range cases {
		if err := validateArgv(tc.args, presets{}, nil); err == nil {
			t.Fatalf("%s: validateArgv(%v) = nil, want a refusal", tc.name, tc.args)
		}
	}
}

// --- envelope -------------------------------------------------------------

func TestToEnvelopeNullsAndUnknownKind(t *testing.T) {
	cases := []struct {
		name string
		in   resp.Reply
		want string
	}{
		{"nil bulk", resp.Reply{Type: '$', Nil: true}, kindNil},
		{"null", resp.Reply{Type: '_'}, kindNil},
		{"nil array", resp.Reply{Type: '*', Nil: true}, kindNil},
		{"unknown", resp.Reply{Type: '!'}, kindError},
	}
	for _, tc := range cases {
		env := toEnvelope(tc.in, false, false)
		if env.Kind != tc.want {
			t.Fatalf("%s: kind = %q, want %q", tc.name, env.Kind, tc.want)
		}
	}
	if env := toEnvelope(resp.Reply{Type: '!'}, false, false); env.Code != codeUnavailable {
		t.Fatalf("unknown reply code = %q, want %q", env.Code, codeUnavailable)
	}
}

// --- ansi -----------------------------------------------------------------

func TestAnsiHTMLEdgeSequences(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"non-CSI escape drops only the ESC", "\x1b!x", "!x"},
		{"unterminated CSI keeps its tail", "\x1b[123", "[123"},
		{"underline", "\x1b[4mu\x1b[24m", `<span style="text-decoration:underline">u</span>`},
		{"bold and dim off", "\x1b[1;2;22mx", "x"},
		{"italic off", "\x1b[3;23mx", "x"},
		{"background default", "\x1b[41;49mx", "x"},
		{"bright foreground", "\x1b[91mx\x1b[0m", `<span style="color:#ff0000">x</span>`},
		{"basic background", "\x1b[42mx\x1b[0m", `<span style="background-color:#00cd00">x</span>`},
		{"bright background", "\x1b[101mx\x1b[0m", `<span style="background-color:#ff0000">x</span>`},
		{"bad parameter is skipped", "\x1b[1;?mX\x1b[0m", `<span style="font-weight:700">X</span>`},
		{"extended colour with no payload", "\x1b[38mX\x1b[0m", "X"},
		{"indexed colour short", "\x1b[38;5mX\x1b[0m", "X"},
		{"indexed colour out of range", "\x1b[38;5;300mX\x1b[0m", "X"},
		{"indexed colour in range", "\x1b[38;5;1mX\x1b[0m", `<span style="color:#cd0000">X</span>`},
		{"grey ramp", "\x1b[38;5;232mX\x1b[0m", `<span style="color:#080808">X</span>`},
		{"unknown extended colour mode", "\x1b[38;9mX\x1b[0m", "X"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ansiHTML(tc.in); got != tc.want {
				t.Fatalf("ansiHTML(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestExtendedColorAndRGBBounds(t *testing.T) {
	if c, used := extendedColor(nil); c != "" || used != 0 {
		t.Fatalf("extendedColor(nil) = %q,%d", c, used)
	}
	if c, used := extendedColor([]string{"5"}); c != "" || used != 0 {
		t.Fatalf("extendedColor(5) = %q,%d", c, used)
	}
	if c, used := extendedColor([]string{"5", "300"}); c != "" || used != 0 {
		t.Fatalf("extendedColor(5;300) = %q,%d", c, used)
	}
	if c, used := extendedColor([]string{"2", "1", "2"}); c != "" || used != 0 {
		t.Fatalf("extendedColor(2;1;2) = %q,%d", c, used)
	}
	if c, used := extendedColor([]string{"2", "1", "?", "3"}); c != "" || used != 0 {
		t.Fatalf("extendedColor with an unparseable component = %q,%d", c, used)
	}
	if c, used := extendedColor([]string{"9"}); c != "" || used != 0 {
		t.Fatalf("extendedColor(9) = %q,%d", c, used)
	}
	if got := rgb(-1, 0, 0); got != "#000000" {
		t.Fatalf("rgb clamped low = %q", got)
	}
	if got := rgb(300, 0, 0); got != "#ff0000" {
		t.Fatalf("rgb clamped high = %q", got)
	}
}

// --- main.go --------------------------------------------------------------

func TestRunBuildsAConfiguredBridge(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"timeout flag reachable", []string{"-timeout", "1s", "-listen", "not-an-address"}, "missing port"},
		{"sidekick reachable", []string{"-sidekick", "http://127.0.0.1:1", "-listen", "not-an-address"}, "missing port"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run(%v) = %v, want an error containing %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestLoadPresetsMissingScript(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := "models:\n  sst2:\n    onnx: /dev/null\n    tokenizer: /dev/null\n    scripts:\n      - missing.lua\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := loadPresets(cfgPath); err == nil || !strings.Contains(err.Error(), `model "sst2"`) {
		t.Fatalf("loadPresets = %v, want a model-named read error", err)
	}
}

func TestCountPresets(t *testing.T) {
	p := presets{"a": {"x": "1", "y": "2"}, "b": {"z": "3"}}
	if got := countPresets(p); got != 3 {
		t.Fatalf("countPresets = %d, want 3", got)
	}
}
