package registry

import (
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/tokenizer"
)

// TestResolveReadyLoadNeverOpensSessionsAfterClose blocks the lazy load inside
// its session factory, closes the registry, and proves Close waits for the load
// so nothing opens after it. A nonexistent ONNX path fails ensurePool right
// after the tokenizer is created, so the test needs no ONNX environment.
func TestResolveReadyLoadNeverOpensSessionsAfterClose(t *testing.T) {
	orig := newTokenizer
	t.Cleanup(func() { newTokenizer = orig })

	var opened atomic.Int64
	entered := make(chan struct{})
	gate := make(chan struct{})
	newTokenizer = func(string, bool) (tokenizer.Tokenizer, error) {
		opened.Add(1)
		close(entered)
		<-gate
		return &countingTokenizer{closes: new(atomic.Int64)}, nil
	}

	reg := New()
	reg.Add("test", &ModelEntry{Name: "test", cfg: config.ModelConfig{
		Tokenizer: "ignored",
		ONNX:      filepath.Join(t.TempDir(), "missing.onnx"),
	}})

	if _, err := reg.ResolveReady("test"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("ResolveReady = %v, want ErrNotReady", err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("lazy load never opened a session")
	}

	closed := make(chan error, 1)
	go func() { closed <- reg.Close() }()
	select {
	case <-closed:
		t.Fatal("Close returned while the lazy load was still opening a session")
	case <-time.After(20 * time.Millisecond):
	}

	close(gate)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if got := opened.Load(); got != 1 {
		t.Fatalf("sessions opened = %d, want exactly 1", got)
	}

	// The closed registry must start no further load: the entry is gone, so a
	// retry is not-found and no session opens.
	if _, err := reg.ResolveReady("test"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("ResolveReady after Close = %v, want not found", err)
	}
	if got := opened.Load(); got != 1 {
		t.Fatalf("sessions opened after Close = %d, want still 1", got)
	}
}
