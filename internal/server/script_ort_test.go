package server

import (
	"fmt"
	"os"
	"testing"

	"github.com/elcuervo/emb/internal/onnx"
)

// ortOK reports whether the ONNX Runtime shared library was initialized for
// this test process. Scripted-model tests exercise real ORT sessions (via the
// minilm/gliner fixtures); they skip when the library is unavailable rather
// than failing in environments without the nix dev shell.
var ortOK bool

func TestMain(m *testing.M) {
	lib := os.Getenv("EMB_TEST_ORT_LIB")
	err := onnx.InitEnvironment(lib)
	if err != nil && lib != "" {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ortOK = err == nil
	code := m.Run()
	if ortOK {
		_ = onnx.DestroyEnvironment()
	}
	os.Exit(code)
}
