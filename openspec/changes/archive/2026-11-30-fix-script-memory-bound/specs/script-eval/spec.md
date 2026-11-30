# Spec Delta

## MODIFIED Requirements

### Requirement: Plain-data memory is bounded

Each script evaluation SHALL be charged, before it allocates, for every curated library call whose output size is computable from its arguments, against a plain-data budget independent of the tensor-element budget and of the wall-clock deadline. Exceeding it SHALL fail only that evaluation with a memory-budget execution error. Language-level growth and calls whose size is known only after allocating remain bounded by the deadline, and the published limits SHALL say so.

#### Scenario: Large string allocation is rejected

- **WHEN** a script builds a string far larger than the per-evaluation memory budget with `string.rep` or `string.format`
- **THEN** that request SHALL reply with an execution error
- **AND** the server SHALL continue serving other requests

#### Scenario: Growing table is rejected

- **WHEN** a script grows a table beyond the per-evaluation memory budget through `table.insert`
- **THEN** that request SHALL reply with an execution error
- **AND** the process SHALL remain within its memory bound

#### Scenario: An overflowing request is rejected, not panicked

- **WHEN** a script requests a size whose total overflows the integer arithmetic of the charge
- **THEN** that request SHALL reply with the memory-budget execution error
- **AND** no allocation SHALL be attempted

#### Scenario: Normal scripts are unaffected

- **WHEN** a script's plain data stays within the budget
- **THEN** the evaluation SHALL complete with its normal reply

#### Scenario: The charged surface is enumerated

- **WHEN** the published limits describe the plain-data budget
- **THEN** they SHALL name `string.rep`, `string.format`, `table.insert`, and `table.concat`
- **AND** they SHALL state that `..`, raw table writes, and `gsub` are bounded by the deadline

## ADDED Requirements

### Requirement: Replaced library functions keep upstream semantics

A function the sandbox replaces to charge memory SHALL produce the same result as the stock Lua function for the arguments it accepts, and SHALL reject the same inputs it rejects.

#### Scenario: table.concat honours its range

- **WHEN** a script calls `table.concat(t, sep, i, j)`
- **THEN** the result SHALL contain elements `i` through `j` only
- **AND** the charge SHALL cover that range's output

#### Scenario: table.concat rejects a non-convertible element

- **WHEN** an element in the joined range is not a string or number
- **THEN** the call SHALL raise the stock error naming the element's type and index
- **AND** no reply SHALL contain a pointer or address

#### Scenario: string.rep matches Lua for a non-positive count

- **WHEN** `string.rep(s, n)` is called with `n <= 0`
- **THEN** it SHALL return the empty string, as stock Lua does
