package server

import (
	"context"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/registry"
	"github.com/elcuervo/emb/internal/tokenizer"
)

func scriptReg() *registry.Registry {
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	return reg
}

func evalScript(t *testing.T, s *Server, model, src string, texts, args []string) error {
	t.Helper()
	_, _, err := s.evalScripted(context.Background(), model, src, scriptSHA(src), nil, "", texts, args)
	return err
}

func TestScriptDispatchAndArity(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()

	cases := []struct {
		name string
		cmd  []string
		want string
	}{
		{"no subcommand", []string{"EMB.SCRIPT"}, "wrong number"},
		{"unknown subcommand", []string{"EMB.SCRIPT", "BOGUS"}, "unknown EMB.SCRIPT subcommand"},
		{"load arity", []string{"EMB.SCRIPT", "LOAD", "test"}, "wrong number"},
		{"exists arity", []string{"EMB.SCRIPT", "EXISTS", "test"}, "wrong number"},
		{"exists unknown model", []string{"EMB.SCRIPT", "EXISTS", "ghost", "abc"}, "not found"},
		{"flush arity", []string{"EMB.SCRIPT", "FLUSH", "a", "b"}, "wrong number"},
		{"evsha arity", []string{"EMB.EVSHA", "test"}, "wrong number"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &recConn{}
			cmd := rawCmd(tc.cmd...)
			switch strings.ToUpper(tc.cmd[0]) {
			case "EMB.SCRIPT":
				s.handleSCRIPT(conn, cmd)
			case "EMB.EVSHA":
				s.handleEVSHA(conn, cmd)
			}
			if len(conn.errs) != 1 || !strings.Contains(conn.errs[0], tc.want) {
				t.Fatalf("reply = %q, want %q", conn.errs, tc.want)
			}
		})
	}
}

func TestEVSHABadNumTextsAfterLoad(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, err := s.PreloadScript("test", "return 1")
	if err != nil {
		t.Fatal(err)
	}
	conn := &recConn{}
	s.handleEVSHA(conn, rawCmd("EMB.EVSHA", "test", sha, "not-a-number", "x"))
	if len(conn.errs) != 1 || !strings.Contains(conn.errs[0], "numtexts") {
		t.Fatalf("EVSHA reply = %q", conn.errs)
	}
}

func TestEvalScriptedEnforcesMaxTexts(t *testing.T) {
	reg := scriptReg()
	s := New("", reg, "", "", nil, WithMaxTexts(1))
	defer s.Close()
	err := evalScript(t, s, "test", "return 1", []string{"a", "b"}, nil)
	if err == nil || !strings.Contains(err.Error(), "too many texts") {
		t.Fatalf("max texts = %v", err)
	}
}

func TestEvalScriptedRejectsUnencodableReply(t *testing.T) {
	reg := scriptReg()
	s := New("", reg, "", "", nil)
	defer s.Close()
	err := evalScript(t, s, "test", "local t = {} t.self = t return t", []string{"a"}, nil)
	if err == nil || !strings.Contains(err.Error(), "nesting") {
		t.Fatalf("cyclic reply = %v", err)
	}
}

// brokenScriptHosts is a model that resolves but cannot open script resources,
// so every host call surfaces its resolve error.
func brokenScriptHosts(t *testing.T) (*Server, string) {
	t.Helper()
	reg := registry.New()
	reg.Add("nobreak", &registry.ModelEntry{Name: "nobreak"})
	s := New("", reg, "", "", nil)
	t.Cleanup(func() { _ = s.Close() })
	return s, "nobreak"
}

func TestScriptHostResolveErrors(t *testing.T) {
	s, model := brokenScriptHosts(t)
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"run", `return emb.run({input_ids = {shape = {1, 1}, data = {1}}})`, "emb.run"},
		{"run_batch", `return emb.run_batch({{input_ids = {shape = {1, 1}, data = {1}}}})`, "emb.run_batch"},
		{"encode", `return emb.tokenize.encode("x", 8)`, "emb.tokenize.encode"},
		{"encode_pair", `return emb.tokenize.encode_pair("a", "b", 8)`, "emb.tokenize.encode_pair"},
		{"encode_plain", `return emb.tokenize.encode_plain("x", 8)`, "emb.tokenize.encode_plain"},
		{"special_ids", `return emb.tokenize.special_ids()`, "emb.tokenize.special_ids"},
		{"pretokenized", `return emb.tokenize.pretokenized({"a"}, 8)`, "emb.tokenize.pretokenized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := evalScript(t, s, model, tc.src, []string{"x"}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// capabilityTokenizer implements every optional tokenizer capability.
type capabilityTokenizer struct{}

func (capabilityTokenizer) Encode(string, int) ([]int64, []int64, error) {
	return []int64{1}, []int64{1}, nil
}
func (capabilityTokenizer) Close() error { return nil }
func (capabilityTokenizer) EncodeOffsets(string, int) ([]int64, []int64, [][2]int, error) {
	return []int64{1}, []int64{1}, [][2]int{{0, 1}}, nil
}
func (capabilityTokenizer) EncodePairOffsets(string, string, int) ([]int64, []int64, [][2]int, int, error) {
	return []int64{1}, []int64{1}, [][2]int{{0, 1}}, 1, nil
}
func (capabilityTokenizer) EncodePlain(string, int) ([]int64, error) { return []int64{1}, nil }
func (capabilityTokenizer) EncodePretokenized([]string, int) ([]int64, []int64, error) {
	return []int64{1}, []int64{1}, nil
}
func (capabilityTokenizer) SpecialTokenIDs() (tokenizer.SpecialTokenIDs, error) {
	return tokenizer.SpecialTokenIDs{Mask: 3}, nil
}

func TestScriptTokenizerHelpers(t *testing.T) {
	limited := mockTokenizer{}
	if _, _, err := scriptEncodePretokenized(limited, []string{"a"}, 8); err != errTokenizerUnavailable {
		t.Fatalf("pretokenized unavailable = %v", err)
	}
	if _, _, _, err := scriptEncodeOffsets(limited, "a", 8); err != errTokenizerUnavailable {
		t.Fatalf("encode unavailable = %v", err)
	}
	if _, _, _, _, err := scriptEncodePairOffsets(limited, "a", "b", 8); err != errTokenizerUnavailable {
		t.Fatalf("encode_pair unavailable = %v", err)
	}
	if _, err := scriptEncodePlainIDs(limited, "a", 8); err != errTokenizerUnavailable {
		t.Fatalf("encode_plain unavailable = %v", err)
	}
	if _, err := scriptSpecialTokenIDs(limited); err != errTokenizerUnavailable {
		t.Fatalf("special_ids unavailable = %v", err)
	}

	full := capabilityTokenizer{}
	if ids, _, err := scriptEncodePretokenized(full, []string{"a"}, 8); err != nil || ids[0] != 1 {
		t.Fatalf("pretokenized = %v,%v", ids, err)
	}
	if ids, _, offs, err := scriptEncodeOffsets(full, "a", 8); err != nil || ids[0] != 1 || offs[0] != [2]int{0, 1} {
		t.Fatalf("encode = %v,%v,%v", ids, offs, err)
	}
	if ids, _, _, sep, err := scriptEncodePairOffsets(full, "a", "b", 8); err != nil || ids[0] != 1 || sep != 1 {
		t.Fatalf("encode_pair = %v,%d,%v", ids, sep, err)
	}
	if ids, err := scriptEncodePlainIDs(full, "a", 8); err != nil || ids[0] != 1 {
		t.Fatalf("encode_plain = %v,%v", ids, err)
	}
	if ids, err := scriptSpecialTokenIDs(full); err != nil || ids.Mask != 3 {
		t.Fatalf("special_ids = %#v,%v", ids, err)
	}
}

func TestScriptImagePreprocessAndInfo(t *testing.T) {
	addr, srv := serveScriptTest(t, "")
	injectImageBranch(t, srv, "test", 384)
	png := solidImagePNG(t, color.NRGBA{G: 255, A: 255})

	if err := evalScript(t, srv, "test", `return type(emb.image.preprocess(KEYS[1]))`, []string{png}, nil); err != nil {
		t.Fatalf("preprocess = %v", err)
	}
	if err := evalScript(t, srv, "test", `return #emb.image.info().outputs`, []string{"x"}, nil); err != nil {
		t.Fatalf("info = %v", err)
	}
	// The binary command surface agrees the script sees the plan.
	if got := redisCmd(t, addr, "EMB.EVAL", "test", `return type(emb.image.preprocess(KEYS[1]))`, "1", png); got.kind != "bulk" || got.val.(string) != "table" {
		t.Fatalf("preprocess reply = %#v", got)
	}
}

func TestScriptImageEmbedErrors(t *testing.T) {
	_, srv := serveScriptTest(t, "")
	injectImageBranch(t, srv, "test", 384)
	png := solidImagePNG(t, color.NRGBA{G: 255, A: 255})

	if err := evalScript(t, srv, "test", `return emb.image.embed(KEYS[1], {output = "nope"})`, []string{png}, nil); err == nil || !strings.Contains(err.Error(), "unknown image output") {
		t.Fatalf("unknown output = %v", err)
	}
	if err := evalScript(t, srv, "test", `return emb.image.embed(KEYS[1], {output = "embedding"})`, []string{"not an image"}, nil); err == nil {
		t.Fatal("invalid image bytes accepted")
	}
}

func TestScriptImageEmbedRespectsMaxImages(t *testing.T) {
	_, srv := serveScriptTest(t, "", WithMaxImages(1))
	injectImageBranch(t, srv, "test", 384)
	png := solidImagePNG(t, color.NRGBA{G: 255, A: 255})
	err := evalScript(t, srv, "test", `return emb.image.embed({KEYS[1], KEYS[2]}, {output = "embedding"})`, []string{png, png}, nil)
	if err == nil || !strings.Contains(err.Error(), "too many images") {
		t.Fatalf("max images = %v", err)
	}
}

func TestScriptImageEmbedSurfacesResourcesError(t *testing.T) {
	addr, png := brokenImageServer(t)
	got := errorOf(t, redisCmd(t, addr, "EMB.EVAL", "broken",
		`return emb.image.embed(KEYS[1], {output = "embedding"})`, "1", png))
	if !strings.Contains(got, "reading input info") {
		t.Fatalf("image resources error = %q", got)
	}
}

func TestWarmScriptsStopsWhenShuttingDown(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	s.beginDraining()
	select {
	case <-s.WarmScripts([]ScriptWarmup{{Model: "test"}}):
	default:
		t.Fatal("warm did not return immediately while shutting down")
	}
}

func TestWarmScriptsSkipsUnknownScript(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	select {
	case <-s.WarmScripts([]ScriptWarmup{{Model: "test", SHA: "missing"}}):
	case <-time.After(2 * time.Second):
		t.Fatal("warm did not finish")
	}
}

func TestWarmScriptsRunsPayloads(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, err := s.PreloadScript("test", "return 42")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.WarmScripts([]ScriptWarmup{{Model: "test", SHA: sha, Payloads: []WarmPayload{{Text: "x"}}}}):
	case <-time.After(2 * time.Second):
		t.Fatal("warm did not finish")
	}
}

func TestWarmScriptsStopsWhenClientTrafficAppears(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, _ := s.scripts.Load("test", "return 1", nil)
	var calls int
	done := s.warmScriptsAsync([]ScriptWarmup{{Model: "test", SHA: sha, Payloads: []WarmPayload{{Text: "x"}}}}, func(string) int64 {
		calls++
		return int64(calls - 1)
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("warm did not finish")
	}
}

func TestWarmScriptsStopsOnShutdownSignalInsideLoop(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, _ := s.scripts.Load("test", "return 1", nil)
	calls := 0
	s.warmScripts([]ScriptWarmup{{Model: "test", SHA: sha, Payloads: []WarmPayload{{Text: "a"}, {Text: "b"}}}}, func(string) int64 {
		calls++
		if calls == 1 {
			s.shuttingDown.Store(true)
		}
		return 0
	})
}

func TestWarmScriptsLogsPayloadFailures(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, _ := s.scripts.Load("ghost", `return emb.run({input_ids = {shape = {1, 1}, data = {1}}})`, nil)
	s.warmScripts([]ScriptWarmup{{Model: "ghost", SHA: sha, Payloads: []WarmPayload{{Text: "x"}}}}, func(string) int64 { return 0 })
}

func TestScriptTokenizerCapabilitiesThroughServer(t *testing.T) {
	_, srv := serveScriptTest(t, "")
	cases := []string{
		`return #emb.tokenize.pretokenized({"a"}, 8).ids`,
		`return #emb.tokenize.encode_pair("a", "b", 8).ids`,
	}
	for _, src := range cases {
		if err := evalScript(t, srv, "test", src, []string{"x"}, nil); err != nil {
			t.Fatalf("%s: %v", src, err)
		}
	}
}

func TestScriptEmbedNotReadyModel(t *testing.T) {
	if !ortOK {
		t.Skip("onnx runtime unavailable (run inside nix develop)")
	}
	entry, err := registry.LoadModelDeferred(config.ModelConfig{
		ONNX:      "../../models/minilm/model.onnx",
		Tokenizer: "../../models/minilm/tokenizer.json",
		Dim:       384,
		MaxLength: 128,
		Pooling:   "mean",
	}, "lazy")
	if err != nil {
		t.Skipf("script test model not present: %v (run: just download-model)", err)
	}
	reg := registry.New()
	reg.Add("lazy", entry)
	t.Cleanup(func() { _ = reg.Close() })
	s := New("", reg, "", "", nil)
	defer s.Close()
	err = evalScript(t, s, "lazy", `return emb.embed(KEYS[1], {bytes = true})`, []string{"x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "initializing") {
		t.Fatalf("emb.embed on a not-ready model = %v", err)
	}
}

func TestWarmScriptsServedResolveError(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	sha, _ := s.scripts.Load("ghost", "return 1", nil)
	select {
	case <-s.WarmScripts([]ScriptWarmup{{Model: "ghost", SHA: sha, Payloads: []WarmPayload{{Text: "x"}}}}):
	case <-time.After(2 * time.Second):
		t.Fatal("warm did not finish")
	}
}

func TestWarmScriptsShutdownAtLoopStart(t *testing.T) {
	s := New("", scriptReg(), "", "", nil)
	defer s.Close()
	s.shuttingDown.Store(true)
	s.warmScripts([]ScriptWarmup{{Model: "test", SHA: "x"}}, func(string) int64 { return 0 })
}
