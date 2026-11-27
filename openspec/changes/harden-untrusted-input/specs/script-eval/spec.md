# Spec Delta

## ADDED Requirements

### Requirement: Reply conversion depth is bounded

Lua value conversion SHALL be depth-bounded: a value nested deeper than 200 tables or arrays — including a table that contains itself — SHALL be rejected with an error instead of being recursed into, so no script reply or `json.encode` call can exhaust the Go stack. Values within the bound SHALL convert exactly as before.

#### Scenario: Cyclic table is rejected

- **WHEN** a script returns a table that contains itself (`local t={} t[1]=t return t`)
- **THEN** the request replies with an error and the process keeps serving

#### Scenario: Deep but bounded nesting converts

- **WHEN** a script returns a table nested within the bound
- **THEN** the reply converts exactly as before
