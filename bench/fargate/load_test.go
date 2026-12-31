package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func recordingRESP(t *testing.T, clients int, serve func(int, net.Conn) error) (int, func()) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	deadline := time.Now().Add(8 * time.Second)
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, clients)
	go func() {
		for i := range clients {
			conn, err := listener.Accept()
			if err != nil {
				results <- err
				continue
			}
			go func() {
				defer conn.Close()
				if err := conn.SetDeadline(deadline); err != nil {
					results <- err
					return
				}
				results <- serve(i, conn)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, func() {
		t.Helper()
		for range clients {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
	}
}

func readRecordedCommand(reader *bufio.Reader) ([]string, error) {
	readSize := func(prefix byte) (int, error) {
		line, err := reader.ReadString('\n')
		if err != nil {
			return 0, err
		}
		if len(line) < 4 || line[0] != prefix || !strings.HasSuffix(line, "\r\n") {
			return 0, fmt.Errorf("invalid RESP request header %q", line)
		}
		n, err := strconv.Atoi(line[1 : len(line)-2])
		if err != nil || n < 0 || n > 4096 {
			return 0, fmt.Errorf("invalid RESP request length %q", line)
		}
		return n, nil
	}
	n, err := readSize('*')
	if err != nil {
		return nil, err
	}
	args := make([]string, n)
	for i := range args {
		size, err := readSize('$')
		if err != nil {
			return nil, err
		}
		body := make([]byte, size+2)
		if _, err := io.ReadFull(reader, body); err != nil {
			return nil, err
		}
		if string(body[size:]) != "\r\n" {
			return nil, fmt.Errorf("invalid bulk terminator %q", body[size:])
		}
		args[i] = string(body[:size])
	}
	return args, nil
}

func startRubyLoad(t *testing.T, texts []string, port, clients, pipeline int, twin bool) (string, []byte, error) {
	t.Helper()
	ruby, err := exec.LookPath("ruby")
	if err != nil {
		t.Skip("Ruby not in PATH; run from nix develop")
	}
	dir := t.TempDir()
	corpus, latencies := filepath.Join(dir, "texts"), filepath.Join(dir, "latencies")
	if err := os.WriteFile(corpus, []byte(strings.Join(texts, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"load.rb", "--model", "left", "--dim", "1", "--corpus", corpus, "--latencies", latencies,
		"--port", strconv.Itoa(port), "--clients", strconv.Itoa(clients), "--pipeline", strconv.Itoa(pipeline), "--count", strconv.Itoa(len(texts))}
	if twin {
		args = append(args, "--second-model", "right", "--second-dim", "2")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ruby, args...)
	out, err := cmd.CombinedOutput()
	return latencies, out, err
}

const fixtureBlob = "$4\r\na\x00bc\r\n"
const fixtureTwin = "*2\r\n" + fixtureBlob + "$8\r\n\x00b\r\ne123\r\n"

// Ruby hands connected sockets to workers through a queue. Only the first
// command identifies the partition; TCP accept order does not.
func recordPartitions(t *testing.T, count, clients, reps, pipeline int, reply string, command func(int) []string) (int, func()) {
	t.Helper()
	observed := make([]int, clients*reps)
	port, done := recordingRESP(t, len(observed), func(socket int, conn net.Conn) error {
		reader := bufio.NewReader(conn)
		args, err := readRecordedCommand(reader)
		if err != nil {
			return err
		}
		offset := socket / clients * count // repetitions run sequentially
		client := 0
		for client < clients && !slices.Equal(args, command(offset+client*count/clients)) {
			client++
		}
		if client == clients {
			return fmt.Errorf("unexpected partition start on socket %d: %q", socket, args)
		}
		observed[socket] = client
		first, last := offset+client*count/clients, offset+(client+1)*count/clients
		for start := first; start < last; start += pipeline {
			end := min(start+pipeline, last)
			// Withhold replies until the entire batch arrives. A serial driver
			// or a final batch that pads beyond its input range cannot pass.
			for i := start; i < end; i++ {
				if i == first {
					continue // already checked when identifying the partition
				}
				args, err := readRecordedCommand(reader)
				if err != nil {
					return fmt.Errorf("command %d: %w", i, err)
				}
				if want := command(i); !slices.Equal(args, want) {
					return fmt.Errorf("command %d = %q, want %q", i, args, want)
				}
			}
			if _, err := io.WriteString(conn, strings.Repeat(reply, end-start)); err != nil {
				return err
			}
		}
		if _, err := reader.ReadByte(); err != io.EOF {
			return fmt.Errorf("expected EOF after client %d's commands, got %v", client, err)
		}
		return nil
	})
	return port, func() {
		t.Helper()
		done()
		for rep := range reps {
			partitions := observed[rep*clients : (rep+1)*clients]
			slices.Sort(partitions)
			for i, id := range partitions {
				if id != i {
					t.Fatalf("repetition %d: expected each partition once, got %v", rep, partitions)
				}
			}
		}
	}
}

func TestRubyLoadReplaysTwinPipelines(t *testing.T) {
	const count = 29 // 3 balanced clients have batches of 8 and a partial tail.
	const clients, pipeline = 3, 8
	texts := make([]string, count)
	for i := range texts {
		texts[i] = fmt.Sprintf("text \x00%d", i)
	}
	port, done := recordPartitions(t, count, clients, 1, pipeline, fixtureTwin, func(i int) []string {
		return []string{"EMB.MULTI", "left", texts[i], "right", texts[i]}
	})
	latencies, out, err := startRubyLoad(t, texts, port, clients, pipeline, true)
	if err != nil {
		t.Fatalf("load.rb: %v\n%s", err, out)
	}
	done()
	var summary struct{ Count int }
	if err := json.Unmarshal(out, &summary); err != nil || summary.Count != count {
		t.Fatalf("load.rb summary %q: %v", out, err)
	}
	data, err := os.ReadFile(latencies)
	if err != nil {
		t.Fatal(err)
	}
	values := strings.Fields(string(data))
	if len(values) != count {
		t.Fatalf("got %d latencies, want %d", len(values), count)
	}
	for client := range clients {
		first, last := client*count/clients, (client+1)*count/clients
		for start := first; start < last; start += pipeline {
			prev := 0.0
			for i := start; i < min(last, start+pipeline); i++ {
				latency, err := strconv.ParseFloat(values[i], 64)
				if err != nil || latency < prev || latency <= 0 {
					t.Fatalf("latency[%d] = %q after %f in same pipeline", i, values[i], prev)
				}
				prev = latency
			}
		}
	}
}

func TestBenchModelInfoRecordsServedLayout(t *testing.T) {
	port, done := recordingRESP(t, 1, func(_ int, conn net.Conn) error {
		if _, err := readRecordedCommand(bufio.NewReader(conn)); err != nil {
			return err
		}
		_, err := io.WriteString(conn, "*14\r\n+dim\r\n:384\r\n+workers\r\n:3\r\n+cpu_budget\r\n:3\r\n"+
			"+intra_op_threads\r\n:1\r\n+calibration_source\r\n$10\r\nunresolved\r\n"+
			"+calibration_reason\r\n$17\r\ndeadline_measured\r\n+cache_hits\r\n:8\r\n")
		return err
	})
	layout := serverLayout{Tier: 4, Cache: true}
	dim, hits, err := benchModelInfo(port, "minilm", &layout)
	done()
	want := serverLayout{Tier: 4, Cache: true, Budget: 3, Workers: 3, Threads: 1, Source: "unresolved", Reason: "deadline_measured"}
	if err != nil || dim != 384 || hits != 8 || layout != want {
		t.Fatalf("dim=%d hits=%d layout=%+v err=%v, want served layout %+v", dim, hits, layout, err, want)
	}
}

func TestUniqueCellReplaysTheMatrix(t *testing.T) {
	const count, clients, reps = 17, 3, 3
	for _, pipeline := range []int{1, 8} {
		t.Run(fmt.Sprintf("pipeline=%d", pipeline), func(t *testing.T) {
			o := &options{model: "minilm", count: count, outDir: t.TempDir()}
			port, done := recordPartitions(t, count, clients, reps, pipeline, fixtureBlob, func(i int) []string {
				return []string{"EMB", o.model, fmt.Sprintf("benchmark text %016d", i)}
			})
			var res result
			if err := collectUniqueCell(o, &res, 1, port, 1, clients, pipeline); err != nil {
				t.Fatal(err)
			}
			done()
			if len(res.Cells) != 1 || res.Cells[0].Reqs <= 0 || res.Cells[0].P50 <= 0 {
				t.Fatalf("valid runs produced no measurement: %+v", res.Cells)
			}
		})
	}
}

func TestRubyLoadRejectsInvalidReplies(t *testing.T) {
	for _, tc := range []struct {
		name, reply, diagnostic string
	}{
		{"null", "*2\r\n" + fixtureBlob + "$-1\r\n", "got \"$-1"},
		{"length", "*2\r\n" + fixtureBlob + fixtureBlob, "got \"$4"},
		{"truncated", "*2\r\n" + fixtureBlob + "$8\r\nabc", "incomplete embedding"},
		{"terminator", "*2\r\n" + fixtureBlob + "$8\r\nabcdefgh\nx", "invalid bulk terminator"},
		{"slot error", "*2\r\n" + fixtureBlob + "-ERR unavailable\r\n", "ERR unavailable"},
		{"command error", "-ERR unknown model\r\n", "ERR unknown model"},
		{"arity", "*1\r\n" + fixtureBlob, "got \"*1"},
		{"out of order slots", "*2\r\n$8\r\nabcdefgh\r\n" + fixtureBlob, "got \"$8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port, done := recordingRESP(t, 1, func(_ int, conn net.Conn) error {
				if _, err := readRecordedCommand(bufio.NewReader(conn)); err != nil {
					return err
				}
				_, err := io.WriteString(conn, tc.reply)
				return err
			})
			latencies, out, err := startRubyLoad(t, []string{"text"}, port, 1, 1, true)
			if err == nil || !strings.Contains(string(out), tc.diagnostic) {
				t.Fatalf("load.rb with invalid reply: %v\n%s", err, out)
			}
			done()
			if _, err := os.Stat(latencies); !os.IsNotExist(err) {
				t.Fatalf("invalid run produced a latency file: %v", err)
			}
		})
	}
}
