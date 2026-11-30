package server

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/registry"
)

func TestParseImageKeywordsEmptyList(t *testing.T) {
	args := [][]byte{[]byte("model"), []byte("OUTPUTS"), {}, []byte("png")}
	if _, err := parseImageKeywords(args, 1); err == nil || !strings.Contains(err.Error(), "OUTPUTS requires") {
		t.Fatalf("empty OUTPUTS error = %v", err)
	}
}

func TestImageWorkersEmptyChunk(t *testing.T) {
	if got := imageWorkers(0, 0, 0); got != 1 {
		t.Fatalf("imageWorkers for an empty chunk = %d, want 1", got)
	}
}

func TestImageChunkSize(t *testing.T) {
	cases := []struct {
		name              string
		misses, cap, elem int
		want              int
	}{
		{"count cap", 3, 0, 100, 3},
		{"graph batch cap", 10, 2, 100, 2},
		{"element budget", 10, 0, maxImageBatchElements / 8, 8},
		{"single oversized image", 10, 0, maxImageBatchElements * 2, 1},
		{"image count cap", 200, 0, 100, maxImageBatchImages},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageChunkSize(tc.misses, tc.cap, tc.elem); got != tc.want {
				t.Fatalf("imageChunkSize(%d, %d, %d) = %d, want %d", tc.misses, tc.cap, tc.elem, got, tc.want)
			}
		})
	}
}

func TestEMBIMGEmptyOutputsAndBatch(t *testing.T) {
	addr, _, _ := serveImage(t, "")
	png := solidImagePNG(t, color.NRGBA{R: 1, A: 255})

	if got := errorOf(t, redisCmd(t, addr, "EMB.IMG", "imgA", "OUTPUTS", "", png)); !strings.Contains(got, "OUTPUTS requires") {
		t.Fatalf("empty OUTPUTS error = %q", got)
	}
	// An empty batch is answered without opening a run or an attribution phase.
	srv := &Server{}
	results, attribution, errs := srv.embedImages(t.Context(), "imgA", &registry.ImageResources{Plan: testImagePlan(4)}, nil, nil)
	if len(results) != 0 || len(errs) != 0 || !attribution.attributed {
		t.Fatalf("empty batch = (%d results, %d errors, attributed=%v), want an attributed empty answer", len(results), len(errs), attribution.attributed)
	}
}

// brokenImageServer serves one entry whose image graph disappears after load,
// so ImageResources fails at request time.
func brokenImageServer(t *testing.T) (string, string) {
	t.Helper()
	if !ortOK {
		t.Skip("onnx runtime unavailable (run inside nix develop)")
	}
	const fixture = "../../models/minilm/model.onnx"
	if _, err := os.Stat(fixture); err != nil {
		t.Skipf("test model not present: %v (run: just download-model)", err)
	}
	abs, err := filepath.Abs(fixture)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	graph := filepath.Join(dir, "model.onnx")
	if err := os.Symlink(abs, graph); err != nil {
		t.Fatal(err)
	}
	entry, err := registry.LoadModel(config.ModelConfig{
		ONNX:    graph,
		Workers: 1,
		Image: &config.ImageConfig{
			Input:   "pixel_values",
			Size:    4,
			Outputs: []config.ImageOutputConfig{{Name: "embedding", Tensor: "last_hidden_state"}},
		},
	}, "broken")
	if err != nil {
		t.Fatalf("loading the broken entry: %v", err)
	}
	if err := os.Remove(graph); err != nil {
		t.Fatal(err)
	}

	reg := registry.New()
	reg.Add("broken", entry)
	addr := "127.0.0.1:0"
	srv := New(addr, reg, "", "", nil)
	addr = startTestServer(t, srv)
	t.Cleanup(func() { srv.Close() })
	time.Sleep(50 * time.Millisecond)

	png := solidImagePNG(t, color.NRGBA{G: 1, A: 255})
	return addr, png
}

func TestEMBIMGImageResourcesError(t *testing.T) {
	addr, png := brokenImageServer(t)
	if got := errorOf(t, redisCmd(t, addr, "EMB.IMG", "broken", png)); !strings.Contains(got, "reading input info") {
		t.Fatalf("image-resources error = %q, want the graph-read failure", got)
	}
}

func TestEMBIMGMULTIErrorBranches(t *testing.T) {
	addr, png := brokenImageServer(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"outputs", []string{"EMB.IMGMULTI", "OUTPUTS", "", "imgA", png}, "OUTPUTS requires"},
		{"arity", []string{"EMB.IMGMULTI", "VALUES"}, "wrong number"},
		{"odd pairs", []string{"EMB.IMGMULTI", "imgA"}, "wrong number"},
		{"url", []string{"EMB.IMGMULTI", "imgA", "https://example.com/cat.jpg"}, "fetch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := errorOf(t, redisCmd(t, addr, tc.args...)); !strings.Contains(got, tc.want) {
				t.Fatalf("error = %q, want %q", got, tc.want)
			}
		})
	}

	// Every non-map pair is skipped by the VALUES pre-check, then the unknown
	// and graph-broken pairs fail per-slot: four nulls, no command error.
	elems := arrayOf(t, redisCmd(t, addr, "EMB.IMGMULTI", "VALUES", "OUTPUTS", "bogus", "nope", png, "textonly", png, "broken", png, "imgA", png))
	if len(elems) != 4 {
		t.Fatalf("reply = %#v, want four slots", elems)
	}
	for i, slot := range elems {
		if slot.kind != "bulk" || slot.val != nil {
			t.Fatalf("slot %d = %#v, want null", i, slot)
		}
	}
}

// TestMapUnderValuesPairsSelectError covers the pre-check's skip of a pair whose
// requested output names the model does not configure.
func TestMapUnderValuesPairsSelectError(t *testing.T) {
	_, srv, _ := serveImage(t, "")
	png := solidImagePNG(t, color.NRGBA{R: 1, A: 255})
	pairs := [][]byte{[]byte("imgA"), []byte(png)}
	kw := imageKeywords{format: formatVALUES, names: []string{"bogus"}}
	if err := srv.mapUnderValuesPairs(pairs, kw); err != nil {
		t.Fatalf("mapUnderValuesPairs = %v, want the unknown-output pair skipped", err)
	}
}
