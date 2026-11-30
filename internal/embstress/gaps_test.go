package embstress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elcuervo/emb/internal/embtop"
)

type stubbornEndpoint struct {
	label   string
	models  []embtop.ModelListEntry
	connErr error
}

func (e *stubbornEndpoint) Label() string                            { return e.label }
func (e *stubbornEndpoint) Models() ([]embtop.ModelListEntry, error) { return e.models, nil }
func (e *stubbornEndpoint) Conn() (Conn, error)                      { return nil, e.connErr }
func (e *stubbornEndpoint) Close() error                             { return nil }

func readyModel() []embtop.ModelListEntry {
	return []embtop.ModelListEntry{{Name: "m", Dim: 8, Status: "ready"}}
}

func TestClientTLSServerNameIsRecordedAndApplied(t *testing.T) {
	c := NewClient("127.0.0.1:1", "l", "", true)
	c.SetTLSServerName("embed.internal")
	if c.tlsName != "embed.internal" {
		t.Fatalf("tlsName = %q, want embed.internal", c.tlsName)
	}
	// The worker dials through the same name; a closed port surfaces that failure.
	if _, err := c.Conn(); err == nil {
		t.Fatal("Conn to a closed port succeeded")
	}
}

func TestClientConnEmbedReportsAnUnreachableSocket(t *testing.T) {
	w := &clientConn{c: embtop.NewClient("127.0.0.1:1", "", false)}
	if err := w.Embed("m", "x"); err == nil {
		t.Fatal("Embed on an unreachable socket succeeded")
	}
}

func TestSummarizeRejectsANonPositiveWindow(t *testing.T) {
	now := time.Now()
	res := summarize(nil, 3, now, now)
	if res.WindowSec != 0 || res.Workers != 3 {
		t.Fatalf("summarize = %+v, want a zero window with the worker count", res)
	}
}

func TestRankClampsOutOfRangeFractions(t *testing.T) {
	if got := rank(1, 0); got != 0 {
		t.Fatalf("rank(1, 0) = %d, want 0", got)
	}
	if got := rank(1, 2); got != 0 {
		t.Fatalf("rank(1, 2) = %d, want 0", got)
	}
}

func TestLevelResultDescribe(t *testing.T) {
	line := LevelResult{Workers: 2, Offered: 10, Completed: 9, P50Us: 1000, Errors: 1}.Describe()
	if !strings.Contains(line, "workers 2") || !strings.Contains(line, "1 errors") {
		t.Fatalf("Describe = %q", line)
	}
}

func TestLengthClassesClampToTheWordCeiling(t *testing.T) {
	classes := lengthClasses(maxWords * 2)
	if got := classes[len(classes)-1]; got != maxWords {
		t.Fatalf("longest class = %d, want the %d-word ceiling", got, maxWords)
	}
}

func TestLoadCorpusReportsAScannerFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "huge.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 2<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCorpus(path); err == nil || !strings.Contains(err.Error(), "corpus") {
		t.Fatalf("LoadCorpus(oversized line) = %v, want a corpus error", err)
	}
}

func TestDriftStringNamesAllThreeParts(t *testing.T) {
	got := Drift{Endpoint: "n1", Model: "m", Detail: "missing"}.String()
	if got != "n1: m: missing" {
		t.Fatalf("Drift.String = %q", got)
	}
}

func TestRunWithoutAReconciledPairReturnsDriftOnly(t *testing.T) {
	ep := &stubbornEndpoint{label: "n1"} // reports no models
	res, err := Run(context.Background(), []Endpoint{ep}, runOptions())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Endpoints) != 0 || len(res.Fleet) != 0 {
		t.Fatalf("result = %+v, want no load measured", res)
	}
	if len(res.Drift) != 1 || res.Drift[0].Model != "m" {
		t.Fatalf("drift = %+v, want the missing model named", res.Drift)
	}
}

func TestRunSurfacesAWorkerConnectionFailure(t *testing.T) {
	ep := &stubbornEndpoint{label: "n1", models: readyModel(), connErr: errors.New("no sockets")}
	res, err := Run(context.Background(), []Endpoint{ep}, runOptions())
	if err == nil || !strings.Contains(err.Error(), "open a worker connection") {
		t.Fatalf("Run = %v, want the worker connection failure", err)
	}
	if res == nil {
		t.Fatal("a failed level must still return the partial result")
	}
}

func TestEndpointAddrNamesOnlyRealClients(t *testing.T) {
	if got := endpointAddr(&fakeEndpoint{label: "f"}); got != "" {
		t.Fatalf("fake endpoint addr = %q, want empty", got)
	}
	c := NewClient("127.0.0.1:6399", "n1", "", false)
	if got := endpointAddr(c); got != "127.0.0.1:6399" {
		t.Fatalf("client addr = %q, want its dial address", got)
	}
}

func TestDriveLevelFloorsWorkersAtOne(t *testing.T) {
	ep := &fakeEndpoint{label: "f", models: readyModel()}
	recs, err := driveLevel(context.Background(), ep, []string{"m"}, 0, time.Now().Add(-time.Second), 1, 8, nil)
	if err != nil {
		t.Fatalf("driveLevel: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("records = %v, want none past the end", recs)
	}
	if got := ep.connCount(); got != 1 {
		t.Fatalf("connections = %d, want one worker's", got)
	}
}

func TestDriveLevelReportsAConnectionFailure(t *testing.T) {
	ep := &stubbornEndpoint{label: "n1", models: readyModel(), connErr: errors.New("no sockets")}
	_, err := driveLevel(context.Background(), ep, []string{"m"}, 1, time.Now().Add(time.Second), 1, 8, nil)
	if err == nil || !strings.Contains(err.Error(), "n1: open a worker connection") {
		t.Fatalf("driveLevel = %v, want the named connection failure", err)
	}
}
