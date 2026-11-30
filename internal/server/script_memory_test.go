package server

import (
	"fmt"
	"strings"
	"testing"
)

// TestScriptMemoryBudgetRejectsOversizedEvaluation proves the plain-data budget
// is enforced at the served boundary and that a rejected evaluation does not
// take the connection or the next request with it.
func TestScriptMemoryBudgetRejectsOversizedEvaluation(t *testing.T) {
	addr, _ := serveScriptTest(t, "")
	c := dial(t, addr)
	defer c.Close()

	oversized := `return string.format("%999999999d", 1)`
	fmt.Fprintf(c, "*5\r\n$8\r\nEMB.EVAL\r\n$4\r\ntest\r\n$%d\r\n%s\r\n$1\r\n1\r\n$5\r\nhello\r\n",
		len(oversized), oversized)
	if resp := readRESP(t, c); !strings.Contains(resp, "memory budget") {
		t.Fatalf("oversized script reply = %q, want a memory-budget error", resp)
	}

	normal := `return "ok"`
	fmt.Fprintf(c, "*5\r\n$8\r\nEMB.EVAL\r\n$4\r\ntest\r\n$%d\r\n%s\r\n$1\r\n1\r\n$5\r\nhello\r\n",
		len(normal), normal)
	if resp := readRESP(t, c); !strings.Contains(resp, "ok") {
		t.Fatalf("normal script reply on the same connection = %q, want ok", resp)
	}
}
