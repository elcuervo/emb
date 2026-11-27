package hfhub

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sidecarServer serves the model listing plus the ONNX graph, answering
// tokenizer.json with tokenizerStatus and everything else with 404.
func sidecarServer(t *testing.T, tokenizerStatus int) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/test/model":
			_ = json.NewEncoder(w).Encode(modelAPIResponse{Siblings: []FileInfo{{Path: "model.onnx"}}})
		case strings.HasSuffix(r.URL.Path, "/model.onnx"):
			_, _ = w.Write([]byte("weights"))
		case strings.HasSuffix(r.URL.Path, "/tokenizer.json") && tokenizerStatus != http.StatusNotFound:
			w.WriteHeader(tokenizerStatus)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
}

// TestDownloadModelSkipsOnly404Sidecars guards that absence and failure stay
// distinguishable: an unpublished sidecar is skipped, a 5xx fails the download.
func TestDownloadModelSkipsOnly404Sidecars(t *testing.T) {
	t.Run("404 skips", func(t *testing.T) {
		dir := t.TempDir()
		if err := sidecarServer(t, http.StatusNotFound).DownloadModel("test/model", "", dir, false); err != nil {
			t.Fatalf("a missing optional sidecar failed the download: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "model.onnx")); err != nil {
			t.Fatalf("weights were not downloaded: %v", err)
		}
	})

	t.Run("503 fails", func(t *testing.T) {
		err := sidecarServer(t, http.StatusServiceUnavailable).DownloadModel("test/model", "", t.TempDir(), false)
		if err == nil {
			t.Fatal("a 503 on tokenizer.json booted without a tokenizer")
		}
		if errors.Is(err, ErrNotFound) {
			t.Fatalf("a 503 was reported as not found: %v", err)
		}
		if !strings.Contains(err.Error(), "503") {
			t.Fatalf("error does not carry the HTTP failure: %v", err)
		}
	})
}

// TestDownloadReports404AsNotFound guards the sentinel the sidecar loop keys on.
func TestDownloadReports404AsNotFound(t *testing.T) {
	c := newTestClient(t, nil, nil)
	if _, err := c.Download("test/model", "missing.json", t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Download error = %v, want ErrNotFound", err)
	}
}

// TestDownloadSurfacesUnreadableDestination guards that an existing path we
// cannot stat fails instead of being overwritten by a fresh download.
func TestDownloadSurfacesUnreadableDestination(t *testing.T) {
	c := newTestClient(t, nil, map[string]string{"weights.bin": "fresh bytes"})
	dir := t.TempDir()
	dest := filepath.Join(dir, "weights.bin")
	if err := os.Symlink(dest, dest); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := c.Download("test/model", "weights.bin", dir)
	if err == nil {
		t.Fatal("Download replaced a path it could not stat")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the stat failure was reported as absence: %v", err)
	}
}
