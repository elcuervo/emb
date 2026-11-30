package registry

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/config"
)

// TestStatusReportsFailureWithoutTheChain guards EMB.MODELS: a failed load is
// "failed", never the error text that names host paths.
func TestStatusReportsFailureWithoutTheChain(t *testing.T) {
	e := &ModelEntry{Name: "broken"}
	e.loadStarted.Store(true)
	e.loadDone.Store(true)
	e.loadErr = errors.New(`creating session for "/srv/models/broken" (external initializers folder "/srv/models")`)
	if got := e.Status(); got != "failed" {
		t.Fatalf("Status() = %q, want failed", got)
	}
	if strings.Contains(e.Status(), "/") {
		t.Fatalf("Status() leaks a host path: %q", e.Status())
	}
}

// TestDownloadModelSurfacesStatErrors guards that a weight path we cannot read
// is not treated as missing: the download fails instead of replacing the file.
func TestDownloadModelSurfacesStatErrors(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks do not apply to root")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	cfg := config.ModelConfig{ONNX: filepath.Join(locked, "model.onnx"), Quantize: "off"}
	err := downloadModel(&cfg, "locked")
	if err == nil {
		t.Fatal("downloadModel treated an unreadable weight path as missing")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("downloadModel error = %v, want a permission error", err)
	}
}
