package hfhub

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type errorTransport struct{ err error }

func (e errorTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, e.err }

func brokenClient() *Client {
	return &Client{
		HTTPClient: &http.Client{Transport: errorTransport{err: errors.New("network down")}},
		BaseURL:    "http://hub.invalid",
	}
}

func TestListFilesTransportAndDecodeErrors(t *testing.T) {
	if _, err := brokenClient().ListFiles("r"); err == nil ||
		!strings.Contains(err.Error(), "fetching model info") {
		t.Fatalf("transport error = %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	c := &Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
	if _, err := c.ListFiles("r"); err == nil || !strings.Contains(err.Error(), "decoding model info") {
		t.Fatalf("decode error = %v", err)
	}
}

func TestDownloadExternalDataHasNothingForInlineOrSidecarGraphs(t *testing.T) {
	c := New()
	if got, err := c.DownloadExternalData("r", "", nil, "", t.TempDir()); got || err != nil {
		t.Fatalf("empty graph path = (%v, %v), want (false, nil)", got, err)
	}
	if got, err := c.DownloadExternalData("r", "", nil, "model_data", t.TempDir()); got || err != nil {
		t.Fatalf("sidecar path = (%v, %v), want (false, nil)", got, err)
	}
}

func TestDownloadReportsDirectoryAndTransportFailures(t *testing.T) {
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if _, err := brokenClient().Download("r", "model.onnx", filepath.Join(ro, "sub")); err == nil ||
		!strings.Contains(err.Error(), "creating directory") {
		t.Fatalf("mkdir in a read-only directory = %v", err)
	}

	if _, err := brokenClient().Download("r", "model.onnx", t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "downloading model.onnx") {
		t.Fatalf("transport error = %v", err)
	}
}

func TestDownloadReportsTempCreationFailure(t *testing.T) {
	original := createDownloadTemp
	t.Cleanup(func() { createDownloadTemp = original })
	createDownloadTemp = func(string, string) (downloadTempFile, error) {
		return nil, errors.New("no temp space")
	}
	c := newTestClient(t, nil, map[string]string{"model.onnx": "weights"})
	if _, err := c.Download("test/model", "model.onnx", t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "creating temporary download") {
		t.Fatalf("temp creation error = %v", err)
	}
}

func TestDownloadModelReportsDirectoryAndWeightFailures(t *testing.T) {
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	c := newTestClient(t, []string{"model.onnx"}, map[string]string{"model.onnx": "w"})
	if err := c.DownloadModel("test/model", "", filepath.Join(ro, "sub"), false); err == nil ||
		!strings.Contains(err.Error(), "creating directory") {
		t.Fatalf("mkdir in a read-only directory = %v", err)
	}

	missing := newTestClient(t, []string{"model.onnx"}, nil) // weights answer 404
	if err := missing.DownloadModel("test/model", "", t.TempDir(), false); err == nil ||
		!strings.Contains(err.Error(), "downloading ONNX model") {
		t.Fatalf("weight 404 = %v", err)
	}

	if err := brokenClient().DownloadModel("test/model", "", t.TempDir(), false); err == nil ||
		!strings.Contains(err.Error(), "fetching model info") {
		t.Fatalf("listing failure = %v", err)
	}
}
