# Tasks

## 1. Charge the computable allocators

- [x] 1.1 Wrap `string.format` with a pre-charge that sums each verb's width/precision and the literal bytes; verify a test rejects `("%2000000000s"):format("x")` with a memory-budget error and that `("%.2f"):format(1)` still returns `1.00`.
- [x] 1.2 Make `charge` reject a negative amount and cover the separator term in the `string.rep` overflow guard; verify `string.rep("", 5e18, "xx")` returns the budget error, not a `strings.Builder` panic.

## 2. Restore upstream semantics in the replaced builtins

- [x] 2.1 Rewrite `boundedConcat` to clamp `[i, j]` like `tablelib.go`, raise on `!lua.LVCanConvToString`, and charge the joined length; verify `table.concat({"a","b","c"}, "-", 2, 3) == "b-c"` and `table.concat({{}})` raises an error whose text names `table`.
- [x] 2.2 Return `""` from `boundedRep` for `n <= 0` and update `TestMemoryBudgetWrapperBranches`; verify `string.rep("x", -1) == ""` and the existing positive-count tests still pass.
- [x] 2.3 Keep `MaxOps` behaviour but correct its doc comment to "table.insert operations"; verify the struct comment and `docs/scripting.md` describe the same fields.

## 3. State the contract

- [x] 3.1 Rewrite the limits bullet in `docs/scripting.md` to name the charged calls and the deadline-bounded residue; verify it no longer claims a small script cannot request a process-killing string.
- [x] 3.2 Add a served-boundary test that a rejected `string.format` evaluation leaves the connection and the next request usable; verify it asserts a normal `EMB.EVAL` succeeds afterwards on the same connection.
