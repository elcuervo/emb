package embtop

import (
	"errors"
	"strings"
	"testing"

	"github.com/elcuervo/emb/internal/resp"
)

// TestWritePollFailsAtEachAppend drives every append in the pipeline: a write
// failure at any command must be returned, not swallowed.
func TestWritePollFailsAtEachAppend(t *testing.T) {
	real := respWriteArgv
	t.Cleanup(func() { respWriteArgv = real })

	for failAt := 1; failAt <= 5; failAt++ {
		calls := 0
		respWriteArgv = func(*resp.Client, ...string) error {
			calls++
			if calls == failAt {
				return errors.New("append failed")
			}
			return nil
		}
		c := NewClient("127.0.0.1:1", "", false)
		err := c.writePoll([]string{"m"}, 7)
		if err == nil || calls != failAt {
			t.Fatalf("failure at append %d: err=%v calls=%d", failAt, err, calls)
		}
	}
}

func TestPollReportsAFlushFailure(t *testing.T) {
	real := respFlush
	respFlush = func(*resp.Client) error { return errors.New("flush failed") }
	t.Cleanup(func() { respFlush = real })

	_, addr := startScripted(t, func([]string, int) []byte { return encodeArray() })
	c := NewClient(addr, "", false)
	if err := c.Dial(); err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if _, err := c.Poll(nil, 0); err == nil || !strings.Contains(err.Error(), "flush failed") {
		t.Fatalf("Poll = %v, want the flush failure", err)
	}
}

// TestPollReadAndReplyErrors covers a failure at every read in the pipelined
// round trip, plus a per-model error reply that must read as absent.
func TestPollReadAndReplyErrors(t *testing.T) {
	cases := []struct {
		name    string
		known   []string
		replies map[int][]byte
		wantErr bool
	}{
		{"model info read failure", []string{"a"}, map[int][]byte{1: []byte("?bad\r\n")}, true},
		{"model info error reply", []string{"a"}, map[int][]byte{1: encodeError("ERR gone")}, false},
		{"stats read failure", nil, map[int][]byte{1: []byte("?bad\r\n")}, true},
		{"stats error reply", nil, map[int][]byte{1: encodeError("ERR stats")}, true},
		{"cpu read failure", nil, map[int][]byte{2: []byte("?bad\r\n")}, true},
		{"monitor read failure", nil, map[int][]byte{3: []byte("?bad\r\n")}, true},
		{"monitor error reply", nil, map[int][]byte{3: encodeError("ERR monitor")}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, addr := startScripted(t, func(_ []string, n int) []byte {
				if b, ok := tc.replies[n]; ok {
					return b
				}
				return encodeArray()
			})
			c := NewClient(addr, "", false)
			if err := c.Dial(); err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer c.Close()
			res, err := c.Poll(tc.known, 0)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Poll = %+v, want an error", res)
				}
				return
			}
			if err != nil {
				t.Fatalf("Poll: %v", err)
			}
			if len(res.PerModel) != 0 {
				t.Fatalf("a model error reply produced stats: %+v", res.PerModel)
			}
		})
	}
}

func TestPollReportsAWriteFailure(t *testing.T) {
	c := NewClient("127.0.0.1:1", "", false) // never connected
	if _, err := c.Poll(nil, 0); err == nil {
		t.Fatal("Poll without a connection returned nil")
	}
}

func TestModelsBranches(t *testing.T) {
	t.Run("not connected", func(t *testing.T) {
		c := NewClient("127.0.0.1:1", "", false)
		if _, err := c.Models(); err == nil {
			t.Fatal("Models without a connection returned nil")
		}
		if err := c.Embed("m", "t"); err == nil {
			t.Fatal("Embed without a connection returned nil")
		}
	})

	t.Run("success", func(t *testing.T) {
		_, addr := startScripted(t, func(cmd []string, _ int) []byte {
			if strings.EqualFold(cmd[0], "EMB.MODELS") {
				return modelsReply([]string{"m", "384"})
			}
			return encodeOK()
		})
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		models, err := c.Models()
		if err != nil || len(models) != 1 || models[0].Name != "m" || models[0].Dim != 384 {
			t.Fatalf("Models = %+v, %v", models, err)
		}
		if err := c.Embed("m", "t"); err != nil {
			t.Fatalf("Embed: %v", err)
		}
	})

	t.Run("error reply", func(t *testing.T) {
		_, addr := startScripted(t, func([]string, int) []byte { return encodeError("ERR nope") })
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if _, err := c.Models(); err == nil || !strings.Contains(err.Error(), "EMB.MODELS") {
			t.Fatalf("Models error reply = %v", err)
		}
	})

	t.Run("embed error reply", func(t *testing.T) {
		_, addr := startScripted(t, func([]string, int) []byte { return encodeError("ERR nope") })
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if err := c.Embed("m", "t"); err == nil || !strings.Contains(err.Error(), "EMB m") {
			t.Fatalf("Embed error reply = %v", err)
		}
	})

	t.Run("read failure", func(t *testing.T) {
		_, addr := startScripted(t, func([]string, int) []byte { return []byte("?bad\r\n") })
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if _, err := c.Models(); err == nil {
			t.Fatal("Models accepted a malformed reply")
		}
	})

	t.Run("embed read failure", func(t *testing.T) {
		_, addr := startScripted(t, func([]string, int) []byte { return []byte("?bad\r\n") })
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if err := c.Embed("m", "t"); err == nil {
			t.Fatal("Embed accepted a malformed reply")
		}
	})

	t.Run("flush failure", func(t *testing.T) {
		real := respFlush
		respFlush = func(*resp.Client) error { return errors.New("flush failed") }
		t.Cleanup(func() { respFlush = real })

		_, addr := startScripted(t, func([]string, int) []byte { return encodeOK() })
		c := NewClient(addr, "", false)
		if err := c.Dial(); err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if _, err := c.Models(); err == nil {
			t.Fatal("Models ignored the flush failure")
		}
		if err := c.Embed("m", "t"); err == nil {
			t.Fatal("Embed ignored the flush failure")
		}
	})
}

func TestParseEventsShapes(t *testing.T) {
	r := Reply{Type: '*', Elems: []Reply{
		{Type: ':', Int: 1},                  // not an array
		{Type: '*', Elems: make([]Reply, 5)}, // too few fields
		{Type: '*', Elems: []Reply{ // six fields, model not a string
			{Type: ':', Int: 2}, {Type: ':', Int: 3}, {Type: ':', Int: 4},
			{Type: ':', Int: 1}, {Type: ':', Int: 400}, {Type: ':', Int: 0},
		}},
		{Type: '*', Elems: []Reply{ // eleven fields: attribution, no preprocess
			{Type: ':', Int: 7}, {Type: ':', Int: 10}, {Type: '$', Str: "m"},
			{Type: ':', Int: 2}, {Type: ':', Int: 500}, {Type: ':', Int: 1},
			{Type: ':', Int: 1}, {Type: ':', Int: 1}, {Type: ':', Int: 11},
			{Type: ':', Int: 12}, {Type: ':', Int: 13},
		}},
		{Type: '*', Elems: []Reply{ // twelve fields: preprocess is read
			{Type: ':', Int: 8}, {Type: ':', Int: 11}, {Type: '+', Str: "m"},
			{Type: ':', Int: 1}, {Type: ':', Int: 600}, {Type: ':', Int: 0},
			{Type: ':', Int: 0}, {Type: ':', Int: 0}, {Type: ':', Int: 0},
			{Type: ':', Int: 0}, {Type: ':', Int: 0}, {Type: ':', Int: 99},
		}},
	}}
	evs := parseEvents(r)
	if len(evs) != 3 {
		t.Fatalf("parseEvents kept %d rows, want 3: %+v", len(evs), evs)
	}
	if evs[0].Model != "" {
		t.Fatalf("a non-string model was read as %q", evs[0].Model)
	}
	if !evs[1].Attributed || evs[1].CachedTexts != 1 || evs[1].RunUs != 13 || evs[1].PreprocessUs != 0 {
		t.Fatalf("attributed row = %+v", evs[1])
	}
	if evs[2].PreprocessUs != 99 || evs[2].Model != "m" {
		t.Fatalf("twelve-field row = %+v", evs[2])
	}

	if evs := parseEvents(Reply{Type: '$', Str: "no"}); evs != nil {
		t.Fatalf("a non-array reply yielded %+v, want nil", evs)
	}
}

func TestParseModelListSkipsMalformedRows(t *testing.T) {
	r := Reply{Type: '*', Elems: []Reply{
		{Type: ':', Int: 1}, // not an array
		{Type: '*', Elems: []Reply{{Type: '$', Str: "m"}, {Type: ':', Int: 384}}}, // too few
		{Type: '*', Elems: []Reply{
			{Type: '$', Str: "m"}, {Type: '$', Str: "dim"}, {Type: '$', Str: "ready"},
		}},
	}}
	models := parseModelList(r)
	if len(models) != 1 || models[0].Name != "m" || models[0].Dim != 0 {
		t.Fatalf("parseModelList = %+v, want one row with an unknown dim", models)
	}
}

func TestParseInfoCPURejectsNonBulkReplies(t *testing.T) {
	if got := parseInfoCPU(Reply{Type: '*', Elems: []Reply{{Type: '$', Str: "gomaxprocs:4"}}}); got != 0 {
		t.Fatalf("parseInfoCPU(non-bulk) = %d, want 0", got)
	}
	if got := parseInfoCPU(Reply{Type: '+', Str: "nothing here\r\n"}); got != 0 {
		t.Fatalf("parseInfoCPU(no field) = %d, want 0", got)
	}
}

func TestParseStatsAllowance(t *testing.T) {
	r := Reply{Type: '*', Elems: []Reply{
		{Type: '$', Str: "cpu_budget_enabled"}, {Type: ':', Int: 1},
		{Type: '$', Str: "cpu_allowance"}, {Type: '$', Str: "not-a-number"},
	}}
	res := parseStats(r)
	if !res.CPUPlanKnown {
		t.Fatal("a present cpu_budget_enabled did not mark the plan known")
	}
	if res.CPUAllowanceKnown {
		t.Fatalf("an unparseable allowance was accepted: %v", res.CPUAllowance)
	}
}
