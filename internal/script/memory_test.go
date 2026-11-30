package script

import (
	"errors"
	"testing"
)

func TestMemoryBudgetRejectsLargeString(t *testing.T) {
	_, err := Eval(`return string.rep("x", 1e8)`, nil, nil, EvalOptions{MaxMemoryBytes: 1 << 20})
	if !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("err = %v, want ErrMemoryBudget", err)
	}
}

func TestMemoryBudgetRejectsGrowingTable(t *testing.T) {
	_, err := Eval(
		`local t = {} for i = 1, 1e7 do table.insert(t, "xxxxxxxxxxxxxxxx") end return #t`,
		nil, nil, EvalOptions{MaxMemoryBytes: 1 << 20, MaxOps: 1000},
	)
	if !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("err = %v, want ErrMemoryBudget", err)
	}
}

func TestMemoryBudgetAllowsNormalScript(t *testing.T) {
	value, err := Eval(`return string.rep("ab", 3) .. "!" .. table.concat({"a", "b"}, "-")`, nil, nil, EvalOptions{})
	if err != nil {
		t.Fatalf("normal script failed: %v", err)
	}
	if got := value.String(); got != "ababab!a-b" {
		t.Fatalf("result = %q", got)
	}
}

func TestMemoryBudgetChargeAndOps(t *testing.T) {
	b := newMemoryBudget(10, 1)
	if err := b.charge(-5); err != nil {
		t.Fatalf("negative charge: %v", err)
	}
	if err := b.charge(20); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("over-budget charge = %v", err)
	}
	if err := b.op(); err != nil {
		t.Fatalf("first op: %v", err)
	}
	if err := b.op(); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("op past the budget = %v", err)
	}
}

func TestMemoryBudgetWrapperBranches(t *testing.T) {
	if v, err := Eval(`return string.rep("x", 0)`, nil, nil, EvalOptions{}); err != nil || v.String() != "" {
		t.Fatalf("rep zero = %v, %v", v, err)
	}
	if _, err := Eval(`return string.rep("x", -1)`, nil, nil, EvalOptions{}); err == nil {
		t.Fatal("negative rep count accepted")
	}
	if _, err := Eval(`return string.rep("xxxx", 5e18)`, nil, nil, EvalOptions{}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("overflowing rep = %v, want ErrMemoryBudget", err)
	}
	if v, err := Eval(`local t = {"a"} table.insert(t, 1, "b") return table.concat(t, "")`, nil, nil, EvalOptions{}); err != nil || v.String() != "ba" {
		t.Fatalf("positional insert = %v, %v", v, err)
	}
	if _, err := Eval(`local t = {} table.insert(t, 99, "x") return 1`, nil, nil, EvalOptions{}); err == nil {
		t.Fatal("out-of-bounds insert accepted")
	}
}

func TestMemoryBudgetChargesInsertAndConcat(t *testing.T) {
	if _, err := Eval(`local t = {} table.insert(t, "x") return #t`, nil, nil, EvalOptions{MaxMemoryBytes: 1}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("insert charge = %v, want ErrMemoryBudget", err)
	}
	if _, err := Eval(`return table.concat({"xx"})`, nil, nil, EvalOptions{MaxMemoryBytes: 1}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("concat charge = %v, want ErrMemoryBudget", err)
	}
}
