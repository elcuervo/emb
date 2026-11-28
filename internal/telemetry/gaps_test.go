package telemetry

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- configuration branches ----

func TestConfigWithEveryOverlayField(t *testing.T) {
	name, version, host := "svc", "1.2.3", "h1"
	cfg := Config{}.With(Overlay{
		ServiceName:    &name,
		ServiceVersion: &version,
		Host:           &host,
		Extra:          map[string]string{"team": "core"},
	})
	if cfg.ServiceName != name || cfg.ServiceVersion != version || cfg.Host != host {
		t.Fatalf("overlay fields not applied: %+v", cfg)
	}
	if cfg.Extra["team"] != "core" {
		t.Fatalf("Extra = %v, want the overlay map", cfg.Extra)
	}
}

func TestFromEnvPrefersTheMetricsEndpoint(t *testing.T) {
	cfg := FromEnv(envFrom(map[string]string{
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "http://metrics:4318",
		"OTEL_EXPORTER_OTLP_ENDPOINT":         "http://generic:4318",
	}))
	if cfg.Endpoint != "http://metrics:4318" {
		t.Fatalf("Endpoint = %q, want the metrics-specific variable", cfg.Endpoint)
	}
}

func TestFromEnvFallsBackToGenericHeaders(t *testing.T) {
	cfg := FromEnv(envFrom(map[string]string{
		"OTEL_EXPORTER_OTLP_HEADERS": "x-api-key=generic",
	}))
	if cfg.Headers["x-api-key"] != "generic" {
		t.Fatalf("Headers = %v, want the generic header fallback", cfg.Headers)
	}
}

func TestParseHeadersDropsUnusableEntries(t *testing.T) {
	if got := ParseHeaders(nil); got != nil {
		t.Fatalf("ParseHeaders(nil) = %v, want nil", got)
	}
	got := ParseHeaders([]string{"no-equals", "=no-key", "a=1"})
	if len(got) != 1 || got["a"] != "1" {
		t.Fatalf("ParseHeaders = %v, want only a=1", got)
	}
	if got := ParseHeaders([]string{"bad", "=x"}); got != nil {
		t.Fatalf("ParseHeaders with no usable entry = %v, want nil", got)
	}
}

func TestParseListDropsUnusableEntries(t *testing.T) {
	got := parseList("bad, =x, k=v", ",")
	if len(got) != 1 || got["k"] != "v" {
		t.Fatalf("parseList = %v, want only k=v", got)
	}
	if got := parseList("bad,=x", ","); got != nil {
		t.Fatalf("parseList with no usable entry = %v, want nil", got)
	}
}

// ---- exporter lifecycle and transport ----

func TestNewWithoutSenderBuildsTheHTTPSender(t *testing.T) {
	e := New(Config{}, nil)
	err := e.sender.Send(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no endpoint configured") {
		t.Fatalf("default sender with no endpoint = %v, want the configuration error", err)
	}
}

func TestStartIsIdempotent(t *testing.T) {
	sender := &fakeSender{}
	e := New(testConfig("http://x"), fixedSnapshotFunc, WithSender(sender))
	e.Start(context.Background())
	e.Start(context.Background()) // second call must not start another loop
	e.Close()
	if sender.count() != 0 {
		t.Fatalf("a one-hour interval sent %d payloads", sender.count())
	}
}

func TestLoopExportsOnItsTicker(t *testing.T) {
	sender := &fakeSender{}
	e := New(Config{Endpoint: "http://x", Interval: time.Millisecond}, fixedSnapshotFunc, WithSender(sender))
	e.Start(context.Background())
	defer e.Close()

	deadline := time.Now().Add(2 * time.Second)
	for sender.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if sender.count() == 0 {
		t.Fatal("the export loop never sent a payload")
	}
}

func TestShutdownFlushesEvenWhenItsDeadlineExpired(t *testing.T) {
	gate := make(chan struct{})
	sender := &fakeSender{block: gate}
	var mu sync.Mutex
	logs := 0
	e := New(testConfig("http://x"), fixedSnapshotFunc,
		WithSender(sender), WithLogger(func(string, ...any) {
			mu.Lock()
			logs++
			mu.Unlock()
		}))
	e.Start(context.Background())

	// Hold the loop inside one export so e.done cannot close; the shutdown
	// select then has only the expired context to take.
	deadline := time.Now().Add(2 * time.Second)
	for sender.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.Shutdown(ctx)
	close(gate)
	e.Close()

	mu.Lock()
	defer mu.Unlock()
	if logs == 0 {
		t.Fatal("the failed final flush was not logged")
	}
}

func TestHTTPSenderPostsWithHeaders(t *testing.T) {
	var gotBody, gotCT, gotUA, gotCustom string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		gotCT = r.Header.Get("Content-Type")
		gotUA = r.Header.Get("User-Agent")
		gotCustom = r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	h := &httpSender{client: srv.Client(), endpoint: srv.URL}
	if err := h.Send(context.Background(), []byte(`{"a":1}`), map[string]string{"X-Api-Key": "k"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotBody != `{"a":1}` || gotCT != "application/json" || gotUA != "emb-telemetry" || gotCustom != "k" {
		t.Fatalf("posted body=%q content-type=%q ua=%q custom=%q", gotBody, gotCT, gotUA, gotCustom)
	}
}

func TestHTTPSenderSurfacesFailures(t *testing.T) {
	if err := (&httpSender{}).Send(context.Background(), nil, nil); err == nil ||
		!strings.Contains(err.Error(), "no endpoint configured") {
		t.Fatalf("empty endpoint = %v", err)
	}
	if err := (&httpSender{client: http.DefaultClient, endpoint: "://bad"}).Send(context.Background(), nil, nil); err == nil {
		t.Fatal("a malformed endpoint did not fail the request")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	h := &httpSender{client: srv.Client(), endpoint: srv.URL}
	err := h.Send(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("non-2xx = %v, want the status", err)
	}
	srv.Close()
	if err := h.Send(context.Background(), nil, nil); err == nil {
		t.Fatal("a closed server did not fail the request")
	}
}

func TestMetricsURL(t *testing.T) {
	cases := map[string]string{
		"":                       "",
		"http://collector:4318":  "http://collector:4318/v1/metrics",
		"http://collector:4318/": "http://collector:4318/v1/metrics",
		"http://dd/custom/path":  "http://dd/custom/path",
		"://bad":                 "://bad",
	}
	for in, want := range cases {
		if got := metricsURL(in); got != want {
			t.Errorf("metricsURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExportReportsAnEncodingFailure(t *testing.T) {
	sender := &fakeSender{}
	var logs int
	snap := fixedSnapshot()
	snap.Models[0].HasPool = true
	snap.Models[0].PaddingEfficiency = math.NaN()
	e := New(testConfig("http://x"), func() Snapshot { return snap },
		WithSender(sender), WithLogger(func(string, ...any) { logs++ }))

	e.export(context.Background())
	if logs != 1 {
		t.Fatalf("encoding failure logged %d times, want 1", logs)
	}
	if sender.count() != 0 {
		t.Fatalf("an unencodable snapshot was sent %d times", sender.count())
	}
}

// ---- otlp helpers ----

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "emb"); got != "emb" {
		t.Fatalf("firstNonEmpty(\"\", \"emb\") = %q", got)
	}
	if got := firstNonEmpty("x", "emb"); got != "x" {
		t.Fatalf("firstNonEmpty(\"x\", \"emb\") = %q", got)
	}
}

func TestSortedKeysSortsSmallMaps(t *testing.T) {
	m := map[string]string{}
	for _, k := range []string{"j", "i", "h", "g", "f", "e", "d", "c", "b", "a"} {
		m[k] = k
	}
	got := sortedKeys(m)
	if strings.Join(got, "") != "abcdefghij" {
		t.Fatalf("sortedKeys = %v, want a..j", got)
	}
	if got := sortedKeys(nil); len(got) != 0 {
		t.Fatalf("sortedKeys(nil) = %v, want empty", got)
	}
}

func TestHistogramDeltaClampsCounterResets(t *testing.T) {
	prev := withLatency(fixedSnapshot(), "minilm",
		latencySeries(map[int]int64{1: 5}), 1000)
	cur := withLatency(fixedSnapshot(), "minilm",
		latencySeries(map[int]int64{1: 4, 2: 1}), 500)

	req := decode(t, mustEncode(t, cur, &prev))
	dp := findMetric(t, req, "emb.request.duration").Histogram.DataPoints[0]
	if dp.BucketCounts[1] != "0" {
		t.Errorf("reset bucket = %s, want 0", dp.BucketCounts[1])
	}
	if dp.BucketCounts[2] != "1" || dp.Count != "1" {
		t.Errorf("bucket 2 = %s, count = %s; want 1/1", dp.BucketCounts[2], dp.Count)
	}
	if dp.Sum == nil || *dp.Sum != 0 {
		t.Errorf("reset sum = %v, want 0", dp.Sum)
	}
}

func TestNilHistogramReadReportsNoSeries(t *testing.T) {
	var h *LatencyHistogram
	if _, ok := h.Read("m"); ok {
		t.Fatal("a nil histogram reported a series")
	}
}
