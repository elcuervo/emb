# Proposal

## Why

The new plain-data budget is charged in exactly three replaced functions (`string.rep`, `table.insert`, `table.concat`), so the spec's claim that an evaluation "SHALL be bounded in the memory its plain Lua data can consume, independently of the wall-clock deadline" is false: `..`, raw table assignment, `string.format` and `string.gsub` all allocate uncharged, and `("%1000000000s"):format("")` is a single-instruction process kill. Two of the replacements also change results: `table.concat` ignores its `i`/`j` arguments and stringifies non-scalars (returning `table: 0x…` heap addresses into cacheable replies), and `string.rep` rejects a negative count that Lua returns as `""`.

## What Changes

- Pre-charge `string.format` (a single call can request an arbitrary width), alongside the existing `string.rep`, `table.insert`, `table.concat` charges.
- `table.concat` honours its `i`/`j` arguments and rejects non-convertible elements with the upstream error, instead of joining everything and stringifying tables.
- `string.rep` matches Lua for a non-positive count and rejects a total that would overflow before `strings.Builder.Grow` sees a negative size; `charge` rejects a negative amount instead of treating it as free.
- The plain-data requirement states exactly what is bounded (library calls whose output size is known before allocating) and records that language-level growth (`..`, raw table writes, `gsub`) remains bounded only by the evaluation deadline.
- `docs/scripting.md` describes that same contract instead of "a small script cannot request a process-killing string or table".

## Capabilities

### Modified Capabilities

- `script-eval`: the plain-data budget's enforced surface is stated; the replaced `table.concat` and `string.rep` match upstream semantics.

## Impact

`internal/script/memory.go`, `internal/script/engine.go`, `internal/script/memory_test.go`, `internal/server/script_memory_test.go`, `docs/scripting.md`.
