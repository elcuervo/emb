package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRunErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"flag parse", []string{"-no-such-flag"}, "flag provided but not defined"},
		{"preset config", []string{"-config", filepath.Join(t.TempDir(), "missing.yaml")}, "repl: presets"},
		{"sidekick URL", []string{"-sidekick", "://bad"}, "repl: sidekick"},
		{"listen address", []string{"-listen", "not-an-address"}, "missing port"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run(%v) = %v, want an error containing %q", tc.args, err, tc.want)
			}
		})
	}
}

// signalListener closes accepted on the first Accept so a test can cancel the
// server without polling a port.
type signalListener struct {
	net.Listener
	once     sync.Once
	accepted chan struct{}
}

func (l *signalListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.accepted) })
	return l.Listener.Accept()
}

type errorListener struct{ err error }

func (l errorListener) Accept() (net.Conn, error) { return nil, l.err }
func (l errorListener) Close() error              { return nil }
func (l errorListener) Addr() net.Addr            { return &net.TCPAddr{} }

func useListener(t *testing.T, ln net.Listener, err error) {
	t.Helper()
	real := listenFor
	listenFor = func(string, string) (net.Listener, error) { return ln, err }
	t.Cleanup(func() { listenFor = real })
}

func TestServeGracefulClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	signal := &signalListener{Listener: ln, accepted: make(chan struct{})}
	useListener(t, signal, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, &http.Server{Addr: "test", Handler: http.NotFoundHandler()}) }()

	<-signal.accepted
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve after shutdown = %v, want nil", err)
	}
}

func TestServeListenAndServeErrors(t *testing.T) {
	boom := errors.New("boom")
	t.Run("listen", func(t *testing.T) {
		useListener(t, nil, boom)
		if err := serve(context.Background(), &http.Server{Addr: "test"}); !errors.Is(err, boom) {
			t.Fatalf("serve with a listen failure = %v, want the injected error", err)
		}
	})
	t.Run("accept", func(t *testing.T) {
		useListener(t, errorListener{err: boom}, nil)
		if err := serve(context.Background(), &http.Server{Addr: "test"}); !errors.Is(err, boom) {
			t.Fatalf("serve with an accept failure = %v, want the injected error", err)
		}
	})
}
