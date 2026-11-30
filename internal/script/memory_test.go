package script

import (
	"errors"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func TestMemoryBudgetRejectsLargeString(t *testing.T) {
	for _, src := range []string{
		`return string.rep("x", 1e8)`,
		`return string.format("%999999999s", "x")`,
	} {
		if _, err := Eval(src, nil, nil, EvalOptions{MaxMemoryBytes: 1 << 20}); !errors.Is(err, ErrMemoryBudget) {
			t.Fatalf("%s: err = %v, want ErrMemoryBudget", src, err)
		}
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
	if err := b.charge(-5); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("negative charge = %v, want ErrMemoryBudget", err)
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
	if v, err := Eval(`return string.rep("x", -1)`, nil, nil, EvalOptions{}); err != nil || v.String() != "" {
		t.Fatalf("rep negative = %v, %v, want empty string", v, err)
	}
	if _, err := Eval(`return string.rep("xxxx", 5e18)`, nil, nil, EvalOptions{}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("overflowing rep = %v, want ErrMemoryBudget", err)
	}
	if _, err := Eval(`return string.rep("", 5e18, "xx")`, nil, nil, EvalOptions{}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("overflowing rep separators = %v, want ErrMemoryBudget", err)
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

func TestBoundedFormatMatchesStockResults(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`return string.format("%.2f", 1)`, "1.00"},
		{`return string.format("%5.2f", 1)`, " 1.00"},
		{`return string.format("%s-%d", "a", 2)`, "a-2"},
		{`return string.format("%%")`, "%"},
		{`return string.format("%q", "a\nb")`, `"a\nb"`},
		// gopher-lua truncates arguments to the verb count, so a two-argument
		// star width keeps the stock error text; the wrapper must not change it.
		{`return string.format("%*d", 4, 7)`, "%!(BADWIDTH)%!d(MISSING)"},
	} {
		v, err := Eval(tc.src, nil, nil, EvalOptions{})
		if err != nil || v.String() != tc.want {
			t.Fatalf("%s = %q, %v, want %q", tc.src, v.String(), err, tc.want)
		}
	}
	if _, err := Eval(`return string.format("%2000000000s", "x")`, nil, nil, EvalOptions{}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("wide format = %v, want ErrMemoryBudget", err)
	}
	// One argument is consumed by '*' as the width itself, so stock gopher-lua
	// would pad to that width: the charge must reject it before Sprintf.
	if _, err := Eval(`return string.format("%*d", 2e9)`, nil, nil, EvalOptions{}); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("star width format = %v, want ErrMemoryBudget", err)
	}
}

func TestTableConcatMatchesStockSemantics(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`return table.concat({"a","b","c"}, "-", 2, 3)`, "b-c"},
		{`return table.concat({"a","b","c"}, "-", 2)`, "b-c"},
		{`return table.concat({"a","b"}, "-", 2, 1)`, ""},
		{`return table.concat({"a","b"}, "-", 5)`, ""},
		{`return table.concat({"a","b"})`, "ab"},
	} {
		v, err := Eval(tc.src, nil, nil, EvalOptions{})
		if err != nil || v.String() != tc.want {
			t.Fatalf("%s = %q, %v, want %q", tc.src, v.String(), err, tc.want)
		}
	}
	if _, err := Eval(`return table.concat({{}})`, nil, nil, EvalOptions{}); err == nil || !strings.Contains(err.Error(), "invalid value (table)") {
		t.Fatalf("table element = %v, want the stock invalid-value error", err)
	}
}

// TestFormatOpBudget pins the op bound: when the budget is already spent, the
// call is refused before Sprintf runs.
func TestFormatOpBudget(t *testing.T) {
	_, err := Eval(`return string.format("%s", string.format("%s", "x"))`, nil, nil, EvalOptions{MaxOps: 1})
	if !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("format past the op budget = %v, want ErrMemoryBudget", err)
	}
}

// TestFormatCostCoversDirectives pins the cost of the directives Sprintf can be
// asked for, including the star width/precision arguments and a width too large
// to parse, which pins the total at the ceiling instead of wrapping.
func TestFormatCostCoversDirectives(t *testing.T) {
	cases := []struct {
		name   string
		format string
		args   []any
		want   int64
	}{
		{"verb", "%d", nil, 24},
		{"flags", "%+05d", []any{lua.LNumber(1)}, 24},
		{"precision", "%.3f", []any{lua.LNumber(1)}, 323},
		{"star precision", "%.*f", []any{lua.LNumber(3), lua.LNumber(1)}, 323},
		{"length modifier", "%ld", []any{lua.LNumber(1)}, 24},
		{"star width past the arguments", "%*d", nil, 24},
		{"star width not a number", "%*d", []any{"x"}, 24},
		{"star width negative", "%*d", []any{lua.LNumber(-4)}, 24},
		{"overflowing width pins the ceiling", "%99999999999999999999d%d", nil, 1 << 62},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatCost(tc.format, tc.args); got != tc.want {
				t.Fatalf("formatCost(%q) = %d, want %d", tc.format, got, tc.want)
			}
		})
	}
	for _, s := range []string{"x", "-1", "99999999999999999999"} {
		if got := parseDigits(s); got != 1<<62 {
			t.Fatalf("parseDigits(%q) = %d, want the oversize sentinel", s, got)
		}
	}
}
