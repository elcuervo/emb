package embverify

import (
	"bytes"
	"errors"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/resp"
)

func TestToFloat32NarrowsJSONNumbers(t *testing.T) {
	got := ToFloat32([]float64{1.5, -2.25})
	if len(got) != 2 || got[0] != 1.5 || got[1] != -2.25 {
		t.Fatalf("ToFloat32 = %v, want [1.5 -2.25]", got)
	}
}

func TestDCGTruncatesToK(t *testing.T) {
	gains := map[int]float64{0: 1, 1: 1, 2: 1}
	want := 1/math.Log2(2) + 1/math.Log2(3)
	if got := DCG([]int{0, 1, 2}, gains, 2); math.Abs(got-want) > 1e-12 {
		t.Fatalf("DCG(k=2) = %v, want %v", got, want)
	}
	if got := DCG([]int{0, 1, 2}, gains, 0); got != 0 {
		t.Fatalf("DCG(k=0) = %v, want 0", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

func TestPrintfWritesOneLineAndIgnoresWriteFailures(t *testing.T) {
	var buf bytes.Buffer
	Printf(&buf, "%s %d", "x", 3)
	if got := buf.String(); got != "x 3" {
		t.Fatalf("Printf wrote %q, want %q", got, "x 3")
	}
	Printf(failingWriter{}, "ignored") // must not panic or change a verdict
}

func TestRawVectorFromReplyRejectsANilArray(t *testing.T) {
	if _, err := RawVectorFromReply(resp.Reply{Type: '*', Nil: true}); err == nil {
		t.Fatal("a nil array did not error")
	}
}

func TestEmbedAllReturnsEveryVector(t *testing.T) {
	addr := startFake(t, func([]string, int) []byte { return encodeBulkFloats(1, 2) })
	e, _ := connectedEmbedder(t, addr)
	out, err := e.EmbedAll("minilm", []string{"a", "b"})
	if err != nil {
		t.Fatalf("EmbedAll: %v", err)
	}
	if len(out) != 2 || len(out[0]) != 2 || out[1][0] != 1 {
		t.Fatalf("EmbedAll = %v, want two vectors", out)
	}
}

func TestEmbedderSurfacesDeadlineFailures(t *testing.T) {
	addr := startFake(t, func([]string, int) []byte { return encodeBulkFloats(1) })
	e, c := connectedEmbedder(t, addr)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RawEmbed("m", "x"); err == nil {
		t.Fatal("RawEmbed on a closed client did not fail")
	}
	if _, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: "x"}}); err == nil {
		t.Fatal("RawMultiEmbed on a closed client did not fail")
	}
}

// silentServer accepts a connection and never reads it, so a write larger than
// the socket buffer blocks until its deadline.
func silentServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	release := make(chan struct{})
	t.Cleanup(func() {
		_ = ln.Close()
		close(release)
	})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		<-release
		_ = conn.Close()
	}()
	return ln.Addr().String()
}

// resettingServer accepts one connection and, once allow is closed, closes it
// with a RST; closed signals that the reset was sent. The allow gate keeps the
// reset from racing the client's dial.
func resettingServer(t *testing.T, allow <-chan struct{}, closed chan<- struct{}) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		<-allow
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		_ = conn.Close()
		close(closed)
	}()
	return ln.Addr().String()
}

func TestEmbedderSurfacesWriteFailures(t *testing.T) {
	// An already-expired deadline fails the bulk write inside WriteArgv on
	// every platform, rather than depending on the socket buffer being too
	// small to swallow it (that size differs by OS, and Linux buffered the
	// whole payload, leaving only Flush to fail).
	bulk := strings.Repeat("x", 4<<20)
	e, c := connectedEmbedder(t, silentServer(t))
	c.SetTimeout(time.Nanosecond)
	if _, err := e.RawEmbed("m", bulk); err == nil {
		t.Fatal("a bulk write past its deadline did not fail")
	}

	e, c = connectedEmbedder(t, silentServer(t))
	c.SetTimeout(time.Nanosecond)
	if _, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: bulk}}); err == nil {
		t.Fatal("a blocked multi write past its deadline did not fail")
	}
}

func TestEmbedderSurfacesFlushFailures(t *testing.T) {
	flushAfterReset := func(run func(*Embedder) error) error {
		allow := make(chan struct{})
		closed := make(chan struct{})
		e, _ := connectedEmbedder(t, resettingServer(t, allow, closed))
		close(allow)
		<-closed
		// Readiness wait: the peer's reset must reach this socket before the
		// buffered command is flushed, or the write would still succeed.
		time.Sleep(20 * time.Millisecond)
		return run(e)
	}
	loopUntilWriteError := func(run func(*Embedder) error) error {
		for range 10 {
			err := flushAfterReset(run)
			if err != nil && strings.Contains(err.Error(), "write:") {
				return err
			}
		}
		return nil
	}

	if loopUntilWriteError(func(e *Embedder) error {
		_, err := e.RawEmbed("m", "x")
		return err
	}) == nil {
		t.Fatal("no reset peer ever failed a flush")
	}
	if loopUntilWriteError(func(e *Embedder) error {
		_, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: "x"}})
		return err
	}) == nil {
		t.Fatal("no reset peer ever failed a multi flush")
	}
}

func TestRawMultiEmbedReadFailure(t *testing.T) {
	addr := startFake(t, func([]string, int) []byte { return nil })
	e, c := connectedEmbedder(t, addr)
	c.SetTimeout(50 * time.Millisecond)
	if _, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: "x"}}); err == nil {
		t.Fatal("a stalled multi reply did not fail")
	}
}

func TestRawMultiEmbedRejectsANonArrayReply(t *testing.T) {
	addr := startFake(t, func([]string, int) []byte { return []byte("$3\r\nabc\r\n") })
	e, _ := connectedEmbedder(t, addr)
	_, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: "x"}})
	if err == nil || !strings.Contains(err.Error(), "want an array") {
		t.Fatalf("err = %v, want an array-shape error", err)
	}
}

func TestRawMultiEmbedNullsOnlyTheBadSlot(t *testing.T) {
	addr := startFake(t, func([]string, int) []byte {
		reply := append([]byte("*2\r\n"), encodeBulkFloats(1, 2)...)
		return append(reply, []byte(":1\r\n")...)
	})
	e, _ := connectedEmbedder(t, addr)
	out, err := e.RawMultiEmbed([]Pair{{Model: "m", Text: "a"}, {Model: "m", Text: "b"}})
	if err != nil {
		t.Fatalf("RawMultiEmbed: %v", err)
	}
	if out[0] == nil || out[1] != nil {
		t.Fatalf("out = %v, want the good vector then a nil slot", out)
	}
}
