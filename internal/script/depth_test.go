package script

import (
	"strings"
	"testing"
)

// A cyclic table returned from a script used to recurse until the Go stack
// overflowed (fatal, no recover). The depth bound turns it into a normal error.
func TestEncodeReplyCyclicTableIsRejected(t *testing.T) {
	v, err := Eval(`local t = {} t[1] = t return t`, nil, nil, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeReply(v); err == nil || !strings.Contains(err.Error(), "200 levels") {
		t.Fatalf("EncodeReply(cyclic table) error = %v, want a 200-level nesting error", err)
	}
}

// Exactly maxReplyDepth nested tables still convert; one more is rejected.
func TestEncodeReplyDepthBound(t *testing.T) {
	okSrc := `local t = {} for i = 1, 199 do t = {t} end return t`
	v, err := Eval(okSrc, nil, nil, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeReply(v); err != nil {
		t.Fatalf("EncodeReply(200 levels) = %v, want success", err)
	}

	deepSrc := `local t = {} for i = 1, 200 do t = {t} end return t`
	v, err = Eval(deepSrc, nil, nil, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeReply(v); err == nil || !strings.Contains(err.Error(), "200 levels") {
		t.Fatalf("EncodeReply(201 levels) error = %v, want a 200-level nesting error", err)
	}
}

func TestJSONEncodeRejectsCyclicTable(t *testing.T) {
	_, err := Eval(`local t = {} t[1] = t return json.encode(t)`, nil, nil, EvalOptions{})
	if err == nil || !strings.Contains(err.Error(), "200 levels") {
		t.Fatalf("json.encode(cyclic table) error = %v, want a 200-level nesting error", err)
	}
}

func TestJSONEncodeDepthBound(t *testing.T) {
	if _, err := Eval(`local t = {} for i = 1, 199 do t = {t} end return json.encode(t)`, nil, nil, EvalOptions{}); err != nil {
		t.Fatalf("json.encode(200 levels) = %v, want success", err)
	}
	_, err := Eval(`local t = {} for i = 1, 200 do t = {t} end return json.encode(t)`, nil, nil, EvalOptions{})
	if err == nil || !strings.Contains(err.Error(), "200 levels") {
		t.Fatalf("json.encode(201 levels) error = %v, want a 200-level nesting error", err)
	}
}
