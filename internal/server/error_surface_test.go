package server

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/redcon"

	"github.com/elcuervo/emb/internal/config"
	"github.com/elcuervo/emb/internal/registry"
)

// TestWriteModelErrorIsOpaque guards the client-visible contract: a load failure
// is one stable message, while the not-ready sentinel keeps naming the model so
// the caller knows it may retry.
func TestWriteModelErrorIsOpaque(t *testing.T) {
	detail := fmt.Errorf(`creating session for %q (external initializers folder %q)`, "/srv/models/x", "/srv/models")

	t.Run("load failure", func(t *testing.T) {
		conn := &recordConn{}
		writeModelError(conn, detail)
		if len(conn.errs) != 1 || conn.errs[0] != "ERR model unavailable" {
			t.Fatalf("reply = %q, want ERR model unavailable", conn.errs)
		}
		if strings.Contains(conn.errs[0], "/") {
			t.Fatalf("reply leaks a host path: %q", conn.errs[0])
		}
	})

	t.Run("not ready unchanged", func(t *testing.T) {
		conn := &recordConn{}
		err := fmt.Errorf("%w: model %q is initializing", registry.ErrNotReady, "x")
		writeModelError(conn, err)
		if len(conn.errs) != 1 || conn.errs[0] != "ERR "+err.Error() {
			t.Fatalf("reply = %q, want the not-ready text", conn.errs)
		}
	})
}

// TestFailedModelStaysOpaqueOverTheWire drives a model whose load fails for real
// and checks both client surfaces: the request reply and EMB.MODELS.
func TestFailedModelStaysOpaqueOverTheWire(t *testing.T) {
	dir := t.TempDir()
	graph := filepath.Join(dir, "model.onnx")
	tokFile := filepath.Join(dir, "tokenizer.json")
	for _, path := range []string{graph, tokFile} {
		if err := os.WriteFile(path, []byte("not a real export"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := registry.LoadModelDeferred(config.ModelConfig{
		ONNX: graph, Tokenizer: tokFile, Dim: 4, MaxLength: 16,
		OutputTensor: "last_hidden_state", Pooling: "mean", Preload: true,
	}, "broken")
	if err != nil {
		t.Fatalf("building the failing entry: %v", err)
	}
	if err := entry.Preload(); err == nil {
		t.Fatal("expected the model load to fail")
	}
	reg := registry.New()
	reg.Add("broken", entry)

	addr := "127.0.0.1:0"
	srv := New(addr, reg, "", "", nil)
	addr = startTestServer(t, srv)
	t.Cleanup(func() { srv.Close() })
	time.Sleep(50 * time.Millisecond)

	reply := errorOf(t, redisCmd(t, addr, "EMB", "broken", "hello"))
	if reply != "ERR model unavailable" || strings.Contains(reply, "/") {
		t.Fatalf("EMB reply = %q, want the opaque model error", reply)
	}

	models := arrayOf(t, redisCmd(t, addr, "EMB.MODELS"))
	if len(models) != 1 {
		t.Fatalf("EMB.MODELS = %+v, want one model", models)
	}
	fields := arrayOf(t, models[0])
	status := bulkOf(t, fields[len(fields)-1])
	if status != "failed" || strings.Contains(status, "/") {
		t.Fatalf("EMB.MODELS status = %q, want failed with no chain", status)
	}
}

// infoCaptureConn records the INFO body a handler writes.
type infoCaptureConn struct {
	redcon.Conn
	state *connState
	body  string
}

func (c *infoCaptureConn) Context() interface{}     { return c.state }
func (c *infoCaptureConn) WriteBulkString(s string) { c.body = s }

// TestINFOHidesPathsBeforeAuth guards the auth-exempt probe: the filesystem
// fields appear only on an authenticated connection.
func TestINFOHidesPathsBeforeAuth(t *testing.T) {
	reg := registry.New()
	reg.Add("test", &registry.ModelEntry{Name: "test", Dim: 4})
	path := filepath.Join(t.TempDir(), "cache.embcache")
	s := New("", reg, "secret", "1MB", nil, WithPersistence(PersistenceConfig{File: path}))
	defer s.Close()

	cmd := redcon.Command{Args: [][]byte{[]byte("INFO")}}
	pre := &infoCaptureConn{state: &connState{}}
	s.handleInfo(pre, cmd)
	for _, field := range []string{"cache_snapshot_file", "cache_restore_error"} {
		if strings.Contains(pre.body, field) {
			t.Errorf("pre-auth INFO discloses %q:\n%s", field, pre.body)
		}
	}

	post := &infoCaptureConn{state: &connState{authenticated: true}}
	s.handleInfo(post, cmd)
	for _, field := range []string{"cache_snapshot_file:", "cache_restore_error:"} {
		if !strings.Contains(post.body, field) {
			t.Errorf("authenticated INFO is missing %q:\n%s", field, post.body)
		}
	}
	if !strings.Contains(post.body, "cache_snapshot_file:"+path) {
		t.Errorf("authenticated INFO is missing the configured path:\n%s", post.body)
	}

	// A passwordless listener never authenticates, so its probe stays path-free
	// too: every connection there is unauthenticated.
	open := New("", reg, "", "1MB", nil, WithPersistence(PersistenceConfig{File: path}))
	defer open.Close()
	noauth := &infoCaptureConn{state: &connState{}}
	open.handleInfo(noauth, cmd)
	for _, field := range []string{"cache_snapshot_file", "cache_restore_error", path} {
		if strings.Contains(noauth.body, field) {
			t.Errorf("passwordless INFO discloses %q:\n%s", field, noauth.body)
		}
	}
}

// TestReadSnapshotKeepsReadError guards that a truncated header reports the read
// failure instead of an unrelated "invalid count".
func TestReadSnapshotKeepsReadError(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(snapshotMagic[:])
	_ = binary.Write(&buf, binary.LittleEndian, snapshotVersion)
	_ = binary.Write(&buf, binary.LittleEndian, uint64(5)) // payload length
	buf.Write([]byte{snapshotFloatFP32, snapshotLittleEndian})
	buf.Write([]byte{0, 0, 0}) // three of the four model-count bytes
	buf.Write(make([]byte, snapshotChecksumSize))

	path := filepath.Join(t.TempDir(), "short.embcache")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readSnapshot(path, 1<<20, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("readSnapshot error = %v, want io.ErrUnexpectedEOF", err)
	}
}
