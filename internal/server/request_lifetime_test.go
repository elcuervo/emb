package server

import (
	"context"
	"image/color"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

const scriptedEmbedScript = `return emb.embed(KEYS[1], {bytes = true})`

// gateNamedSession stands in for the CPU gate: RunNamedAdmitted waits for
// admission until ctx ends, then runs once released. An admitted run is not
// interrupted by ctx, matching the documented contract.
type gateNamedSession struct {
	entered chan struct{}
	release chan struct{}
	// running and finish split admission from the run: once admitted, a run
	// ignores the context and completes when finish closes.
	running    chan struct{}
	finish     chan struct{}
	finishOnce sync.Once
	once       sync.Once
	outputs    map[string]onnx.NamedTensor
}

func (g *gateNamedSession) RunNamed(inputs []onnx.NamedTensor) (map[string]onnx.NamedTensor, error) {
	out, _, err := g.RunNamedAdmitted(context.Background(), inputs)
	return out, err
}

func (g *gateNamedSession) RunNamedAdmitted(ctx context.Context, inputs []onnx.NamedTensor) (map[string]onnx.NamedTensor, time.Duration, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	if g.running != nil {
		select {
		case g.running <- struct{}{}:
		default:
		}
	}
	if g.finish != nil {
		<-g.finish
	}
	return g.outputs, 0, nil
}

func (g *gateNamedSession) Close() error { return nil }

func (g *gateNamedSession) admit() { g.once.Do(func() { close(g.release) }) }

func (g *gateNamedSession) complete() { g.finishOnce.Do(func() { close(g.finish) }) }

// serveScriptedGate starts a server whose scripted model's embedding pool has a
// single blocking session, so admission_timeout (not the CPU) bounds the wait.
// entered fires when the run reaches the session, i.e. once it was admitted.
func serveScriptedGate(t *testing.T, admission time.Duration) (addr string, entered, release chan struct{}) {
	t.Helper()
	if !ortOK {
		t.Skip("onnx runtime unavailable (run inside nix develop)")
	}
	entry, err := registry.LoadModel(config.ModelConfig{
		ONNX:      "../../models/minilm/model.onnx",
		Tokenizer: "../../models/minilm/tokenizer.json",
		Dim:       384,
		MaxLength: 128,
		Pooling:   "mean",
		Normalize: false,
	}, "test")
	if err != nil {
		t.Skipf("script test model not present: %v (run: just download-model)", err)
	}

	release = make(chan struct{})
	entered = make(chan struct{}, 1)
	pool, err := pipeline.NewPool(
		func() (onnx.Session, error) { return &blockingSession{gate: release, entered: entered}, nil },
		mockTokenizer{}, 1, 4, 128, true, "mean", 0, 32, 0, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	// The scripted embed path resolves the entry's pool, so replace the
	// preloaded one with the single blocking session.
	orig := entry.Pool
	entry.Pool = pool
	if orig != nil {
		t.Cleanup(func() { _ = orig.Close() })
	}

	reg := registry.New()
	reg.Add("test", entry)
	// Add publishes the injected pool, so initialization decides readiness
	// without building a second one.
	if err := reg.Initialize("test"); err != nil {
		t.Fatal(err)
	}
	addr = "127.0.0.1:0"
	srv := New(addr, reg, "", "", nil, WithAdmissionTimeout(admission))
	addr = startTestServer(t, srv)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Close()
	})
	time.Sleep(50 * time.Millisecond)
	return addr, entered, release
}

// TestScriptEmbedAdmissionTimesOut proves a script's emb.embed cannot hold a
// request past admission_timeout: the gate wait ends at the deadline and the
// reply is the busy admission error.
func TestScriptEmbedAdmissionTimesOut(t *testing.T) {
	addr, entered, release := serveScriptedGate(t, 100*time.Millisecond)
	c1 := dial(t, addr)

	c1.Write([]byte("*3\r\n$3\r\nEMB\r\n$4\r\ntest\r\n$5\r\nhello\r\n"))
	<-entered

	start := time.Now()
	resp := doCmd(t, dial(t, addr), "EMB.EVAL", "test", scriptedEmbedScript, "1", "world")
	if waited := time.Since(start); waited > 3*time.Second {
		t.Fatalf("scripted emb.embed waited %s for admission; want it bounded", waited)
	}
	if !strings.HasPrefix(resp, "-ERR busy: admission timed out") {
		t.Fatalf("expected the busy admission error, got %q", resp)
	}

	// The in-flight EMB still completes once the session frees.
	close(release)
	if done := readRESP(t, c1); len(done) < 3 || done[0] != '$' {
		t.Fatalf("the in-flight request did not complete: %q", done)
	}
}

// TestScriptEmbedAdmittedRunCompletesAfterDeadline proves the deadline bounds
// only the wait: a run admitted before it still finishes after it.
func TestScriptEmbedAdmittedRunCompletesAfterDeadline(t *testing.T) {
	addr, entered, release := serveScriptedGate(t, 50*time.Millisecond)

	c := dial(t, addr)
	c.Write(respCommand("EMB.EVAL", "test", scriptedEmbedScript, "1", "hello"))

	<-entered
	time.Sleep(150 * time.Millisecond) // past the deadline, run still admitted

	close(release)

	got := readRESP(t, c)
	if !strings.HasPrefix(got, "$16\r\n") {
		t.Fatalf("admitted scripted run did not complete: %q", got)
	}
}

// serveGatedImage starts a server whose image session is the gate stand-in.
func serveGatedImage(t *testing.T, admission time.Duration) (string, *gateNamedSession) {
	t.Helper()
	sess := &gateNamedSession{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		running: make(chan struct{}, 1),
		finish:  make(chan struct{}),
		outputs: map[string]onnx.NamedTensor{
			"image_embeds": {
				Name:  "image_embeds",
				Shape: []int64{1, testImageDim},
				DType: onnx.TensorFloat32,
				Float: make([]float32, testImageDim),
			},
		},
	}
	reg := registry.New()
	reg.Add("img", &registry.ModelEntry{
		Name: "img",
		Dim:  testImageDim,
		ImageRes: &registry.ImageResources{
			Sessions: []onnx.NamedSession{sess},
			Plan:     testImagePlan(4),
			Outputs:  []registry.ImageOutput{{Name: "embedding", Tensor: "image_embeds", Select: "none", Rows: 1, Dim: testImageDim}},
		},
	})
	addr := "127.0.0.1:0"
	srv := New(addr, reg, "", "", nil, WithAdmissionTimeout(admission))
	addr = startTestServer(t, srv)
	t.Cleanup(func() {
		sess.complete()
		sess.admit()
		srv.Close()
	})
	time.Sleep(50 * time.Millisecond)
	return addr, sess
}

// TestIMGAdmissionTimesOut proves EMB.IMG's gate wait ends at admission_timeout
// with the busy admission error instead of waiting without limit.
func TestIMGAdmissionTimesOut(t *testing.T) {
	addr, sess := serveGatedImage(t, 100*time.Millisecond)
	png := solidImagePNG(t, color.RGBA{R: 9, A: 255})

	start := time.Now()
	conn := doCmd(t, dial(t, addr), "EMB.IMG", "img", png)
	if waited := time.Since(start); waited > 3*time.Second {
		t.Fatalf("EMB.IMG waited %s for admission; want it bounded", waited)
	}
	if !strings.HasPrefix(conn, "-ERR busy: admission timed out") {
		t.Fatalf("expected the busy admission error, got %q", conn)
	}
	sess.admit()
}

// TestIMGAdmittedRunCompletesAfterDeadline proves an image run admitted before
// the deadline completes even when it outlives it.
func TestIMGAdmittedRunCompletesAfterDeadline(t *testing.T) {
	addr, sess := serveGatedImage(t, 50*time.Millisecond)
	png := solidImagePNG(t, color.RGBA{G: 9, A: 255})

	c := dial(t, addr)
	if _, err := c.Write(respCommand("EMB.IMG", "img", png)); err != nil {
		t.Fatal(err)
	}

	<-sess.entered
	sess.admit()   // admitted before the deadline
	<-sess.running // the run has started; the deadline may now pass
	time.Sleep(150 * time.Millisecond)
	sess.complete()

	got := readRESP(t, c)
	if !strings.HasPrefix(got, "*") {
		t.Fatalf("admitted image run did not complete: %q", got)
	}
}
