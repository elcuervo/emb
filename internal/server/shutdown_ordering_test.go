package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/onnx"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

// gatedWarmServer returns a server whose model "gated" embeds through a session
// that blocks until release, so a warm payload can be held inside inference.
func gatedWarmServer(t *testing.T) (srv *Server, release func(), entered <-chan struct{}, sha string) {
	t.Helper()
	gate := make(chan struct{})
	enteredCh := make(chan struct{}, 1)
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }

	pool, err := pipeline.NewPool(
		func() (onnx.Session, error) { return &blockingSession{gate: gate, entered: enteredCh}, nil },
		mockTokenizer{}, 1, 4, 128, true, "mean", 0, 32, 0, 0,
	)
	if err != nil {
		t.Fatal(err)
	}

	entry, err := registry.LoadModelDeferred(config.ModelConfig{
		ONNX:         "../../models/minilm/model.onnx",
		Tokenizer:    "../../models/minilm/tokenizer.json",
		OutputTensor: "last_hidden_state",
		Dim:          4,
		MaxLength:    128,
		Pooling:      "mean",
		Quantize:     "off",
	}, "gated")
	if err != nil {
		t.Skipf("script test model not present: %v (run: just download-model)", err)
	}
	entry.Pool = pool

	reg := registry.New()
	reg.Add("gated", entry)

	srv = New("", reg, "", "", nil, WithShutdownDrainTimeout(time.Second))
	sha, err = srv.PreloadScript("gated", `return emb.embed(KEYS[1], {bytes = true})`)
	if err != nil {
		t.Fatal(err)
	}
	return srv, release, enteredCh, sha
}

// TestShutdownDrainsWarmPayloadInFlight verifies the boot warm is part of the
// drain: Shutdown does not return while a warm payload is inside inference, and
// finishes once that payload completes.
func TestShutdownDrainsWarmPayloadInFlight(t *testing.T) {
	srv, release, entered, sha := gatedWarmServer(t)
	defer release()

	done := srv.warmScriptsAsync([]ScriptWarmup{{
		Model:    "gated",
		SHA:      sha,
		Payloads: []WarmPayload{{Text: "held", Args: []string{"a"}}},
	}}, func(string) int64 { return 0 })

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("warm payload never reached inference")
	}

	shutdown := make(chan error, 1)
	go func() { shutdown <- srv.Shutdown(context.Background(), config.ShutdownFlags{Now: true}) }()
	select {
	case <-shutdown:
		t.Fatal("Shutdown returned while a warm payload was still running")
	case <-time.After(50 * time.Millisecond):
	}

	release()
	select {
	case err := <-shutdown:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not return after the warm payload finished")
	}
	<-done
}

// TestShutdownBetweenWarmPayloadsSkipsTheRest verifies a warm loop parked
// between payloads stops there instead of starting the next payload once
// shutdown has begun.
func TestShutdownBetweenWarmPayloadsSkipsTheRest(t *testing.T) {
	srv, release, entered, sha := gatedWarmServer(t)
	defer release()

	parked := make(chan struct{})
	serveGate := make(chan struct{})
	var calls atomic.Int64
	served := func(string) int64 {
		if calls.Add(1) == 2 { // the traffic check before the first payload
			close(parked)
			<-serveGate
		}
		return 0
	}
	done := srv.warmScriptsAsync([]ScriptWarmup{{
		Model:    "gated",
		SHA:      sha,
		Payloads: []WarmPayload{{Text: "one", Args: []string{"a"}}, {Text: "two", Args: []string{"a"}}},
	}}, served)
	<-parked

	shutdown := make(chan error, 1)
	go func() { shutdown <- srv.Shutdown(context.Background(), config.ShutdownFlags{Now: true}) }()
	select {
	case <-shutdown:
		t.Fatal("Shutdown returned while the warm was still registered as active")
	case <-time.After(50 * time.Millisecond):
	}

	close(serveGate)
	select {
	case err := <-shutdown:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not return after the warm loop stopped")
	}
	<-done

	select {
	case <-entered:
		t.Fatal("a warm payload ran after shutdown began, want the rest skipped")
	default:
	}
}
