# Design

## Context

See proposal.md — Why. `internal/script/memory.go` holds a `memoryBudget` charged by four wrapped library functions; `engine.go` opens the curated libraries and installs the wrappers. `gopher-lua v1.1.2` has no allocator hook (`state.go` options carry no budget), and the VM checks the evaluation context once per instruction (`vm.go`), so a single `CONCAT` instruction is never interrupted.

## Goals / Non-Goals

**Goals:**
- Close every bypass whose output size is computable before the allocation.
- Make the replaced builtins behave like the stock ones for accepted inputs.
- State the enforced contract exactly, in spec and in the operator docs.

**Non-Goals:**
- A Lua VM fork with an allocation counter. The archived `script-memory-bound` design already rejected "a general-purpose Lua allocator rewrite"; the public sandbox refuses raw `EMB.EVAL`, so the residue is an opted-in operator running arbitrary Lua.
- Bounding `..`, raw table writes, or `gsub`, whose size is only known after allocation.

## Decisions

- **Charge `string.format` by parsing the format string.** Each verb's width/precision is a lower bound on its own output, so the wrapper sums `max(width, precision)` per verb plus the literal bytes and charges that before calling `fmt.Sprintf`. A `*` width/precision is charged from its integer argument — with gopher-lua's argument truncation preserved, one argument is consumed as the width itself, so `%*d` alone would otherwise pad to an arbitrary width. Alternative: patching gopher-lua's `strFormat` — not reachable without a fork.
- **Fix `table.concat` to the stock implementation's contract.** Compute the clamped `[i, j]` range exactly as `tablelib.go` does, reject elements where `!lua.LVCanConvToString`, and charge the joined length before building it. The current `.String()` call on a table yields `table: %p`, i.e. a heap address in a client-visible, cacheable reply.
- **Reject overflow before allocating.** The `len(s)*n` guard must also cover the separator term; a negative total (wrapped) must return the budget error, and `charge(n < 0)` returns an error rather than clamping to zero.
- **Keep the wrappers, not a fork.** They carry the budget and the error text, are unit-tested, and need no dependency change.
- **Say what is bounded.** The requirement names the charged calls and the deadline-bounded residue; `docs/scripting.md` repeats it in operator language.

## Risks / Trade-offs

- Conservative format pre-charge may reject a format whose actual output would have fit → the charge is a true lower bound per verb, so only `%%`/literal-heavy formats are over-charged, and the default budget is 64 MiB.
- The residue stays reachable when raw eval is enabled → documented; operators who enable `EMB.EVAL` accept arbitrary Lua, and the deadline still terminates it.
- `MaxOps` still counts only `table.insert` → renamed in the doc comment to what it enforces, not a new knob.

## Migration Plan

No configuration change. Scripts within the budget behave identically; `table.concat(t, sep, i, j)` and `string.rep(s, -1)` now return stock Lua results instead of errors or extra elements.
