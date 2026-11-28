package resp

import (
	"bufio"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeConn is a net.Conn whose reads come from a string and whose writes,
// deadlines and writes can be made to fail.
type fakeConn struct {
	rd          io.Reader
	writeErr    error
	deadlineErr error
	closed      bool
}

func (f *fakeConn) Read(p []byte) (int, error) {
	if f.rd == nil {
		return 0, io.EOF
	}
	return f.rd.Read(p)
}

func (f *fakeConn) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(p), nil
}

func (f *fakeConn) Close() error                     { f.closed = true; return nil }
func (f *fakeConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (f *fakeConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (f *fakeConn) SetDeadline(time.Time) error      { return f.deadlineErr }
func (f *fakeConn) SetReadDeadline(time.Time) error  { return f.deadlineErr }
func (f *fakeConn) SetWriteDeadline(time.Time) error { return f.deadlineErr }

// withConn returns a client backed by fc, reading the given payload.
func withConn(payload string) (*Client, *fakeConn) {
	fc := &fakeConn{rd: strings.NewReader(payload)}
	return &Client{
		conn: fc,
		r:    bufio.NewReader(fc),
		w:    bufio.NewWriter(io.Discard),
	}, fc
}

func TestReplyStringAddrSetAddr(t *testing.T) {
	if got := (Reply{Str: "payload"}).String(); got != "payload" {
		t.Fatalf("String() = %q", got)
	}
	c := NewClient("a:1", "", false)
	if c.Addr() != "a:1" {
		t.Fatalf("Addr() = %q", c.Addr())
	}
	c.SetAddr("b:2")
	if c.Addr() != "b:2" {
		t.Fatalf("Addr() after SetAddr = %q", c.Addr())
	}
}

func TestHelloErrorPaths(t *testing.T) {
	boom := errors.New("boom")

	// SetDeadline failure.
	c := &Client{conn: &fakeConn{deadlineErr: boom}, r: bufio.NewReader(strings.NewReader(""))}
	if err := c.Hello(3); !errors.Is(err, boom) {
		t.Fatalf("deadline err = %v, want boom", err)
	}

	// WriteArgv failure: a one-byte buffer forces the write through.
	fc := &fakeConn{writeErr: boom}
	c = &Client{conn: fc, w: bufio.NewWriterSize(fc, 1), r: bufio.NewReader(strings.NewReader(""))}
	if err := c.Hello(3); !errors.Is(err, boom) {
		t.Fatalf("write err = %v, want boom", err)
	}

	// Flush failure: the command fits the buffer, the flush fails.
	fc = &fakeConn{writeErr: boom}
	c = &Client{conn: fc, w: bufio.NewWriter(fc), r: bufio.NewReader(strings.NewReader(""))}
	if err := c.Hello(3); !errors.Is(err, boom) {
		t.Fatalf("flush err = %v, want boom", err)
	}

	// ReadReply failure.
	c = &Client{conn: &fakeConn{}, w: bufio.NewWriter(io.Discard), r: bufio.NewReader(strings.NewReader(""))}
	if err := c.Hello(3); err == nil {
		t.Fatal("expected read error")
	}

	// Server-side HELLO error.
	c, _ = withConn("-ERR nope\r\n")
	if err := c.Hello(3); err == nil || !strings.Contains(err.Error(), "hello 3") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("hello err = %v, want wrapped server error", err)
	}
}

func TestDialErrors(t *testing.T) {
	boom := errors.New("boom")
	old := dialTimeout
	defer func() { dialTimeout = old }()

	install := func(fc *fakeConn) {
		dialTimeout = func(string, string, time.Duration) (net.Conn, error) { return fc, nil }
	}

	t.Run("closes previous connection", func(t *testing.T) {
		prev := &fakeConn{}
		install(&fakeConn{rd: strings.NewReader("")})
		c := &Client{conn: prev, addr: "x:1"}
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		if !prev.closed {
			t.Fatal("previous connection was not closed")
		}
	})

	t.Run("auth success", func(t *testing.T) {
		install(&fakeConn{rd: strings.NewReader("+OK\r\n")})
		c := NewClient("x:1", "pw", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
	})

	t.Run("auth write error", func(t *testing.T) {
		install(&fakeConn{writeErr: boom})
		c := NewClient("x:1", strings.Repeat("a", 8192), false)
		if err := c.Dial(); !errors.Is(err, boom) {
			t.Fatalf("write err = %v, want boom", err)
		}
		if c.conn != nil {
			t.Fatal("connection left installed after auth write error")
		}
	})

	t.Run("auth flush error", func(t *testing.T) {
		install(&fakeConn{writeErr: boom})
		c := NewClient("x:1", "pw", false)
		if err := c.Dial(); !errors.Is(err, boom) {
			t.Fatalf("flush err = %v, want boom", err)
		}
	})

	t.Run("auth read error", func(t *testing.T) {
		install(&fakeConn{rd: strings.NewReader("")})
		c := NewClient("x:1", "pw", false)
		if err := c.Dial(); err == nil {
			t.Fatal("expected read error")
		}
	})

	t.Run("auth rejected", func(t *testing.T) {
		install(&fakeConn{rd: strings.NewReader("-ERR bad pass\r\n")})
		c := NewClient("x:1", "pw", false)
		err := c.Dial()
		if err == nil || !strings.Contains(err.Error(), "auth:") || !strings.Contains(err.Error(), "bad pass") {
			t.Fatalf("auth err = %v, want wrapped server error", err)
		}
	})
}

func TestEnsureConn(t *testing.T) {
	old := dialTimeout
	defer func() { dialTimeout = old }()

	dialTimeout = func(string, string, time.Duration) (net.Conn, error) { return &fakeConn{}, nil }
	c := NewClient("x:1", "", false)
	if dialed, err := c.EnsureConn(); err != nil || !dialed {
		t.Fatalf("EnsureConn first = %v, %v; want true, nil", dialed, err)
	}
	if dialed, err := c.EnsureConn(); err != nil || dialed {
		t.Fatalf("EnsureConn second = %v, %v; want false, nil", dialed, err)
	}

	fail := errors.New("no route")
	dialTimeout = func(string, string, time.Duration) (net.Conn, error) { return nil, fail }
	bad := NewClient("x:1", "", false)
	if dialed, err := bad.EnsureConn(); err == nil || dialed {
		t.Fatalf("EnsureConn failure = %v, %v; want false, error", dialed, err)
	}
}

func TestSetDeadlineConnected(t *testing.T) {
	c := &Client{conn: &fakeConn{}}
	if err := c.SetDeadline(time.Now()); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
}

func TestWriteArgvAndFlushErrors(t *testing.T) {
	boom := errors.New("boom")
	fc := &fakeConn{writeErr: boom}
	// A one-byte buffer forces the header write through and fails.
	c := &Client{conn: fc, w: bufio.NewWriterSize(fc, 1)}
	if err := c.WriteArgv("PING"); !errors.Is(err, boom) {
		t.Fatalf("header write err = %v, want boom", err)
	}

	// Header fits, the first argument write fails.
	fc = &fakeConn{writeErr: boom}
	c = &Client{conn: fc, w: bufio.NewWriterSize(fc, 5)}
	if err := c.WriteArgv("PING"); !errors.Is(err, boom) {
		t.Fatalf("arg write err = %v, want boom", err)
	}

	// Writes buffer, the flush fails and closes the connection.
	fc = &fakeConn{writeErr: boom}
	c = &Client{conn: fc, w: bufio.NewWriter(fc)}
	if err := c.WriteArgv("PING"); err != nil {
		t.Fatalf("WriteArgv: %v", err)
	}
	if err := c.Flush(); !errors.Is(err, boom) {
		t.Fatalf("Flush err = %v, want boom", err)
	}
	if c.conn != nil {
		t.Fatal("Flush left the connection installed after a write error")
	}
}

func TestReadReplyErrorCases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		want    string
	}{
		{"status line EOF", "+", "EOF"},
		{"integer line EOF", ":", "EOF"},
		{"integer parse", ":x\r\n", "invalid syntax"},
		{"bulk line EOF", "$", "EOF"},
		{"bulk length parse", "$x\r\n", "invalid syntax"},
		{"bulk too large", "$16777217\r\n", "bulk length"},
		{"bulk short payload", "$5\r\nab", "EOF"},
		{"bulk missing CRLF", "$1\r\na", "EOF"},
		{"array line EOF", "*", "EOF"},
		{"array length parse", "*x\r\n", "invalid syntax"},
		{"array too large", "*1048577\r\n", "array length"},
		{"array element EOF", "*1\r\n", "EOF"},
		{"map line EOF", "%", "EOF"},
		{"map length parse", "%x\r\n", "invalid syntax"},
		{"map negative", "%-1\r\n", "negative map length"},
		{"map too large", "%524289\r\n", "map length"},
		{"map element EOF", "%1\r\n", "EOF"},
		{"double line EOF", ",", "EOF"},
		{"double parse", ",x\r\n", "invalid double"},
		{"null line EOF", "_", "EOF"},
		{"null non-empty", "_x\r\n", "null payload"},
		{"unknown prefix", "?", "unexpected prefix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := withConn(tc.payload)
			_, err := c.ReadReply()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestReadReplyDepthLimit(t *testing.T) {
	// MaxDepth+1 nested single-element arrays must be rejected, not recursed.
	payload := strings.Repeat("*1\r\n", MaxDepth+2) + "$1\r\nx\r\n"
	c, _ := withConn(payload)
	if _, err := c.ReadReply(); err == nil || !strings.Contains(err.Error(), "nested deeper") {
		t.Fatalf("err = %v, want a depth error", err)
	}
}
