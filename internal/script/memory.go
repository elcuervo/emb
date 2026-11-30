package script

import (
	"errors"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// DefaultMaxMemoryBytes bounds the plain Lua data one evaluation may allocate
// (strings and tables), independently of the tensor-element budget. 64 MiB is
// far above any legitimate preset and far below a process-killing allocation.
const DefaultMaxMemoryBytes = 64 << 20

// DefaultMaxOps bounds the allocation-heavy host operations one evaluation may
// perform. Concatenation and table growth are linear in operations, so a cap
// on them bounds the total allocation even when each step is small.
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
		n = 0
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
	if n < 0 {
		ls.ArgError(2, "invalid count")
		return 0
	}
	if n == 0 {
		ls.Push(lua.LString(""))
		return 1
	}
	if len(s) > 0 && int64(n) > (1<<62)/int64(len(s)) {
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

// boundedConcat replaces table.concat: the total output size is charged before
// the join allocates it.
func boundedConcat(ls *lua.LState, b *memoryBudget) int {
	tbl := ls.CheckTable(1)
	sep := ls.OptString(2, "")
	n := tbl.Len()
	total := int64(len(sep)) * int64(max(0, n-1))
	for i := 1; i <= n; i++ {
		total += int64(len(tbl.RawGetInt(i).String()))
	}
	if err := b.charge(total); err != nil {
		ls.RaiseError("%s", err.Error())
		return 0
	}
	var sb strings.Builder
	sb.Grow(int(total))
	for i := 1; i <= n; i++ {
		if i > 1 {
			sb.WriteString(sep)
		}
		sb.WriteString(tbl.RawGetInt(i).String())
	}
	ls.Push(lua.LString(sb.String()))
	return 1
}
