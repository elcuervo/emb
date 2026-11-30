package script

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// DefaultMaxMemoryBytes bounds the plain Lua data one evaluation may allocate
// (strings and tables), independently of the tensor-element budget. 64 MiB is
// far above any legitimate preset and far below a process-killing allocation.
const DefaultMaxMemoryBytes = 64 << 20

// DefaultMaxOps bounds the allocation-heavy host operations (string.format and
// table.insert) one evaluation may perform, so a loop of small allocations
// cannot run without limit.
const DefaultMaxOps = 1_000_000

// ErrMemoryBudget is returned when an evaluation exceeds its plain-data budget.
var ErrMemoryBudget = errors.New("script memory budget exceeded")

type memoryBudget struct {
	remaining int64
	ops       int
}

func newMemoryBudget(maxBytes int64, maxOps int) *memoryBudget {
	return &memoryBudget{remaining: maxBytes, ops: maxOps}
}

func (b *memoryBudget) charge(n int64) error {
	if n < 0 {
		return ErrMemoryBudget
	}
	if n > b.remaining {
		return ErrMemoryBudget
	}
	b.remaining -= n
	return nil
}

func (b *memoryBudget) op() error {
	if b.ops <= 0 {
		return ErrMemoryBudget
	}
	b.ops--
	return nil
}

// boundedRep replaces string.rep: the result size is known before allocating,
// so a single call cannot jump from a small input to a process-killing string.
func boundedRep(ls *lua.LState, b *memoryBudget) int {
	s := ls.CheckString(1)
	n := ls.CheckInt(2)
	sep := ls.OptString(3, "")
	if n <= 0 {
		ls.Push(lua.LString(""))
		return 1
	}
	if len(s) > 0 && int64(n) > (1<<62)/int64(len(s)) {
		ls.RaiseError("%s", ErrMemoryBudget.Error())
		return 0
	}
	if len(sep) > 0 && int64(n-1) > (1<<62)/int64(len(sep)) {
		ls.RaiseError("%s", ErrMemoryBudget.Error())
		return 0
	}
	total := int64(len(s))*int64(n) + int64(len(sep))*int64(n-1)
	if err := b.charge(total); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	var sb strings.Builder
	sb.Grow(int(total))
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteString(sep)
		}
		sb.WriteString(s)
	}
	ls.Push(lua.LString(sb.String()))
	return 1
}

// boundedInsert replaces table.insert: each insertion is charged before the
// table grows, and the operation count bounds a loop that only adds entries.
func boundedInsert(ls *lua.LState, b *memoryBudget) int {
	tbl := ls.CheckTable(1)
	if err := b.op(); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	if err := b.charge(32); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	if ls.GetTop() >= 3 {
		pos := ls.CheckInt(2)
		if pos < 1 || pos > tbl.Len()+1 {
			ls.RaiseError("table.insert: position out of bounds")
			return 0
		}
		tbl.Insert(pos, ls.Get(3))
		return 0
	}
	tbl.Append(ls.CheckAny(2))
	return 0
}

// boundedConcat replaces table.concat: it honours the optional i/j range, keeps
// the stock rejection of non-convertible elements, and charges the joined
// length before building it.
func boundedConcat(ls *lua.LState, b *memoryBudget) int {
	tbl := ls.CheckTable(1)
	sep := ls.OptString(2, "")
	from := ls.OptInt(3, 1)
	to := ls.OptInt(4, tbl.Len())
	n := tbl.Len()
	if ls.GetTop() == 3 && (from > n || from < 1) {
		ls.Push(lua.LString(""))
		return 1
	}
	from = max(min(from, n), 1)
	to = min(min(to, n), n)
	if from > to {
		ls.Push(lua.LString(""))
		return 1
	}
	var total int64
	for i := from; i <= to; i++ {
		v := tbl.RawGetInt(i)
		if !lua.LVCanConvToString(v) {
			ls.RaiseError("invalid value (%s) at index %d in table for concat", v.Type().String(), i)
			return 0
		}
		total += int64(len(lua.LVAsString(v)))
		if i > from {
			total += int64(len(sep))
		}
	}
	if err := b.charge(total); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	var sb strings.Builder
	sb.Grow(int(total))
	for i := from; i <= to; i++ {
		if i > from {
			sb.WriteString(sep)
		}
		sb.WriteString(lua.LVAsString(tbl.RawGetInt(i)))
	}
	ls.Push(lua.LString(sb.String()))
	return 1
}

// boundedFormat replaces string.format. A width or precision directive fixes a
// minimum output size, so the call is charged before Sprintf allocates.
func boundedFormat(ls *lua.LState, b *memoryBudget) int {
	format := ls.CheckString(1)
	top := ls.GetTop()
	args := make([]any, top-1)
	for i := 2; i <= top; i++ {
		args[i-2] = ls.Get(i)
	}
	if npat := strings.Count(format, "%") - strings.Count(format, "%%"); npat < len(args) {
		args = args[:max(npat, 0)]
	}
	if err := b.op(); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	if err := b.charge(formatCost(format, args)); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	ls.Push(lua.LString(fmt.Sprintf(format, args...)))
	return 1
}

// formatCost returns a lower bound on the bytes Sprintf will produce, summing
// each directive's width, precision, and converted value.
func formatCost(format string, args []any) int64 {
	var total int64
	add := func(n int64) {
		if n <= 0 {
			return
		}
		if total > (1<<62)-n {
			total = 1 << 62
			return
		}
		total += n
	}
	argi := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			add(1)
			continue
		}
		i++
		if i < len(format) && format[i] == '%' {
			add(1)
			continue
		}
		for i < len(format) && strings.ContainsRune("-+ #0", rune(format[i])) {
			i++
		}
		width := int64(0)
		if i < len(format) && format[i] == '*' {
			width = argInt(args, argi)
			i++
			argi++
		} else {
			start := i
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
			width = parseDigits(format[start:i])
		}
		prec := int64(-1)
		if i < len(format) && format[i] == '.' {
			i++
			if i < len(format) && format[i] == '*' {
				prec = argInt(args, argi)
				argi++
				i++
			} else {
				start := i
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					i++
				}
				prec = parseDigits(format[start:i])
			}
		}
		for i < len(format) && strings.ContainsRune("hlL", rune(format[i])) {
			i++
		}
		verb := byte(0)
		if i < len(format) {
			verb = format[i]
		}
		cost := max(width, max(prec, 1))
		if argi < len(args) {
			if s, ok := args[argi].(fmt.Stringer); ok {
				cost = max(cost, int64(len(s.String())))
			}
		}
		argi++
		switch verb {
		case 'f', 'F', 'e', 'E', 'g', 'G':
			cost = max(cost, prec+320)
		case 'd', 'i', 'u', 'o', 'x', 'X', 'b', 'c':
			cost = max(cost, 24)
		}
		add(cost)
	}
	return total
}

// argInt reads a '*' width or precision argument; negative values left-justify,
// so the absolute value is the padding the call can produce.
func argInt(args []any, i int) int64 {
	if i >= len(args) {
		return 0
	}
	n, ok := args[i].(lua.LNumber)
	if !ok {
		return 0
	}
	v := int64(n)
	if v < 0 {
		return -v
	}
	return v
}

// parseDigits reads a width or precision; a value too large to parse is wider
// than any budget, so it is reported as such instead of wrapping.
func parseDigits(s string) int64 {
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 1 << 62
	}
	return n
}

