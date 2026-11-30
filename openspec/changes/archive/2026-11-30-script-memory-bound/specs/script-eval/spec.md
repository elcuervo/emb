# Spec Delta

## ADDED Requirements

### Requirement: Plain-data memory is bounded

Each script evaluation SHALL be bounded in the memory its plain Lua data can consume, independently of the tensor-element budget and the wall-clock deadline. Exceeding the bound SHALL fail only that evaluation.

#### Scenario: Large string allocation is rejected

- **WHEN** a script builds a string far larger than the per-evaluation memory budget
- **THEN** that request SHALL reply with an execution error
- **AND** the server SHALL continue serving other requests

#### Scenario: Growing table is rejected

- **WHEN** a script grows a table beyond the per-evaluation memory budget
- **THEN** that request SHALL reply with an execution error
- **AND** the process SHALL remain within its memory bound

#### Scenario: Normal scripts are unaffected

- **WHEN** a script's plain data stays within the budget
- **THEN** the evaluation SHALL complete with its normal reply
