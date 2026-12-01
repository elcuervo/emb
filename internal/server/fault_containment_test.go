package server

import (
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tidwall/redcon"
)

// TestPanicInHandlerIsContained proves a handler panic fails one request, is
// recorded, and leaves the server serving.
func TestPanicInHandlerIsContained(t *testing.T) {
	var fired atomic.Bool
	testHookBeforeHandler = func(redcon.Conn, redcon.Command) {
		if fired.CompareAndSwap(false, true) {
			panic("boom")
		}
	}
	t.Cleanup(func() { testHookBeforeHandler = nil })

	addr, srv := serveTestWithOptions(t)
	c := dial(t, addr)
	defer c.Close()
	if _, err := c.Write([]byte("*1\r\n$4\r\nPING\r\n")); err != nil {
		t.Fatal(err)
	}
	if resp := readRESP(t, c); !strings.HasPrefix(resp, "-ERR internal error") {
		t.Fatalf("panic reply = %q, want an internal error", resp)
	}
	if got := srv.panics.Load(); got != 1 {
		t.Fatalf("panics = %d, want 1", got)
	}
	if body := bulkOf(t, redisCmd(t, addr, "INFO", "server")); !strings.Contains(body, "panics:1") {
		t.Fatalf("INFO server missing panics:1 in:\n%s", body)
	}

	c2 := dial(t, addr)
	defer c2.Close()
	if _, err := c2.Write([]byte("*1\r\n$4\r\nPING\r\n")); err != nil {
		t.Fatal(err)
	}
	if resp := readRESP(t, c2); resp != "+PONG\r\n" {
		t.Fatalf("server stopped serving after a panic: %q", resp)
	}
}

// TestAddrDuringGoroutineStart covers the documented `go srv.Start()` pattern:
// the address is readable while the listener is being bound, reports the
// kernel-assigned port, and raises no race (run under -race).
func TestAddrDuringGoroutineStart(t *testing.T) {
	srv := New("127.0.0.1:0", nil, "", "", nil)
	done := make(chan error, 1)
	t.Cleanup(func() {
		srv.Close()
		<-done
	})
	go func() {
		_, err := srv.Start()
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for srv.Addr() == "127.0.0.1:0" {
		if time.Now().After(deadline) {
			t.Fatal("Addr never reported the assigned port")
		}
		runtime.Gosched()
	}
}

// TestPanicAfterAdmissionReleasesAccounting proves the dispatch defer releases
// admission and in-flight accounting when an admitted request panics.
func TestPanicAfterAdmissionReleasesAccounting(t *testing.T) {
	var fired atomic.Bool
	testHookBeforeHandler = func(_ redcon.Conn, cmd redcon.Command) {
		if len(cmd.Args) > 0 && strings.EqualFold(string(cmd.Args[0]), "EMB") && fired.CompareAndSwap(false, true) {
			panic("boom")
		}
	}
	t.Cleanup(func() { testHookBeforeHandler = nil })

	addr, srv := serveTestWithOptions(t, WithMaxConcurrentRequests(1))
	c := dial(t, addr)
	if _, err := c.Write(respCommand("EMB", "test", "hello")); err != nil {
		t.Fatal(err)
	}
	if resp := readRESP(t, c); !strings.HasPrefix(resp, "-ERR internal error") {
		t.Fatalf("panic reply = %q, want an internal error", resp)
	}
	if got := srv.panics.Load(); got != 1 {
		t.Fatalf("panics = %d, want 1", got)
	}
	if got := srv.activeReqs.Load(); got != 0 {
		t.Fatalf("active requests = %d after a panicking admitted request, want 0", got)
	}

	// The cap is one, so a leaked admission would now refuse this as busy.
	c2 := dial(t, addr)
	if _, err := c2.Write(respCommand("EMB", "test", "hello")); err != nil {
		t.Fatal(err)
	}
	if resp := readRESP(t, c2); strings.HasPrefix(resp, "-") {
		t.Fatalf("next admitted request = %q, want a successful reply", resp)
	}
}

// TestCloseWaitsForActiveWork proves Close does not release resources while a
// request is in flight.
func TestCloseWaitsForActiveWork(t *testing.T) {
	_, srv := serveTestWithOptions(t, WithShutdownDrainTimeout(2*time.Second))
	srv.active.Add(1)

	done := make(chan error, 1)
	go func() { done <- srv.Close() }()
	select {
	case err := <-done:
		t.Fatalf("Close returned while work was active: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	srv.active.Done()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return after the work finished")
	}
}

func TestCloseRepeated(t *testing.T) {
	_, srv := serveTestWithOptions(t)
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestAddrBeforeStart(t *testing.T) {
	srv := New("127.0.0.1:0", nil, "", "", nil)
	if got := srv.Addr(); got != "127.0.0.1:0" {
		t.Fatalf("Addr before Start = %q", got)
	}
}

func TestCloseTimesOutWithActiveWork(t *testing.T) {
	_, srv := serveTestWithOptions(t, WithShutdownDrainTimeout(time.Millisecond))
	srv.active.Add(1)
	defer srv.active.Done()
	if err := srv.Close(); !errors.Is(err, ErrShutdownTimeout) {
		t.Fatalf("Close = %v, want ErrShutdownTimeout", err)
	}
}

func TestCloseUsesDefaultDrainTimeout(t *testing.T) {
	_, srv := serveTestWithOptions(t)
	srv.drainTimeout = 0
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
