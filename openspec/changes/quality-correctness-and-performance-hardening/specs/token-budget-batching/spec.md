# Spec Delta

## MODIFIED Requirements

### Requirement: Token-budget flush bound
The batcher SHALL flush a pending batch before adding a queued request whose real tokens would make that multi-request batch exceed `max_batch_tokens`. It SHALL flush immediately when the batch reaches the budget. A single within-`max_texts` command that exceeds the token budget SHALL remain indivisible and SHALL run alone, preserving the existing oversized-command behavior. When the budget is zero, batching SHALL remain count-based.

#### Scenario: Mixed-length budget flush
- **WHEN** queued requests in the window accumulate to 16384 real tokens (one long + many short texts)
- **THEN** the batcher SHALL start the ONNX run immediately, without waiting for the timeout or max batch count
- **THEN** padding waste SHALL be bounded to the last partially-filled run

#### Scenario: Budget overrides count
- **WHEN** a queued request would make a multi-request batch exceed `max_batch_tokens` before reaching `max_batch`
- **THEN** the pending batch SHALL flush before that request is added
- **AND** the queued request SHALL retain its position as the first request in the next batch

#### Scenario: Count remains a secondary bound
- **WHEN** accumulated requests reach `max_batch` before the token budget
- **THEN** the batcher SHALL flush on request count as before

#### Scenario: Zero budget disables accounting
- **WHEN** a model config sets `max_batch_tokens: 0` (or omits it and the default is considered off)
- **THEN** the batcher SHALL behave exactly as the pre-change count-based window

#### Scenario: Indivisible oversized command
- **WHEN** one within-`max_texts` command alone exceeds `max_batch_tokens` and is followed by another command
- **THEN** it SHALL run alone with all its rows and the follower SHALL run separately

#### Scenario: Async handoff preserves completion
- **WHEN** separately tokenized queued requests straddle the token-budget boundary
- **THEN** each request SHALL receive exactly its own reply without loss or duplicate inference; independent requests MAY finish in tokenization-completion order
