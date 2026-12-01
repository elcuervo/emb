# smart-batching Specification

## Purpose
Specifies the optional smart-batching window that coalesces concurrent EMB requests for the same model into shared ONNX runs for higher throughput.

## Requirements

### Requirement: Batch concurrent requests

The server SHALL batch concurrent embedding requests for a model into multi-row inference runs within a configurable timeout window, and batching SHALL be enabled by default so every model gets the performance path without configuration.

#### Scenario: Configurable batching timeout

- **WHEN** a model config has `timeout: 5`
- **THEN** the server SHALL wait at most 5ms before executing the batched inference
- **THEN** batching SHALL be enabled by default with a 1ms window when `timeout` is unset

#### Scenario: Batching disabled

- **WHEN** a model config sets `timeout: 0`
- **THEN** the server SHALL NOT batch and SHALL use the worker pool instead

#### Scenario: Defaults engage automatically

- **WHEN** batching is enabled (default or explicit) and `max_batch_tokens` / `tokenize_workers` are unset
- **THEN** the token budget SHALL default to 16384 and tokenizer workers SHALL default to `min(4, cores)`

#### Scenario: Determinism-gated batching

- **WHEN** a model loads with batching enabled and its batch-determinism probe fails
- **THEN** the model SHALL NOT batch; requests SHALL run single-row on the worker pool
- **THEN** the effective batching timeout SHALL be `0` for that model

#### Scenario: Deterministic models batch as before

- **WHEN** a model's batch-determinism probe passes
- **THEN** concurrent requests SHALL batch within the configured timeout window, as specified by the `batch-determinism` capability

#### Scenario: The window is a real timer

- **WHEN** a request arrives while another batch is executing
- **THEN** the server SHALL hold it until the configured window elapses or a batch bound is reached
- **AND** it SHALL NOT dispatch it as a single-request batch merely because it was the first to arrive

#### Scenario: Idle lone request is not delayed

- **WHEN** the run loop is idle and a single request arrives
- **THEN** the request SHALL be served without waiting out the window

### Requirement: Throughput improvement

The smart batcher SHALL improve throughput under concurrent load without degrading single-request latency by more than the configured timeout.

#### Scenario: Concurrent throughput

- **WHEN** 8 concurrent clients send requests
- **THEN** throughput SHALL exceed the current baseline (509 req/s) by at least 50%

#### Scenario: Single-request latency

- **WHEN** a single client sends requests
- **THEN** p50 latency SHALL NOT exceed the baseline (3ms) + timeout

### Requirement: Idle-flush for single-request latency

When the batching run loop is idle (no batch currently in flight), a newly arrived request SHALL be executed immediately rather than waiting out the batching window, so a lone request does not incur an artificial delay beyond configuration when the server is idle; under concurrent load the window SHALL still coalesce requests as configured.

#### Scenario: Lone request not delayed when run loop idle

- **WHEN** the server is idle and a single embedding request arrives for a batched model
- **THEN** the request SHALL be served without waiting the configured `timeout`
- **AND** the returned embedding SHALL be correct and byte-identical to the same text via a non-batched path

#### Scenario: Bursts still batch under load

- **WHEN** many concurrent requests arrive for the same batched model
- **THEN** consecutive requests SHALL still be coalesced into shared ONNX runs within the configured window and token budget

### Requirement: Strict batch request count
Every batch dispatch SHALL contain at most the configured positive max_batch request count, including idle draining with serial or asynchronous tokenization. A multi-text request SHALL count as one request. Existing indivisible-request token-budget behavior SHALL be preserved.

#### Scenario: Single-request batch with queued follower
- **WHEN** max_batch is one and a second request queues while the first is tokenized
- **THEN** the two requests SHALL execute in separate inference runs

#### Scenario: Serial and asynchronous bursts
- **WHEN** more requests than max_batch are ready in either tokenization mode
- **THEN** each dispatched batch SHALL contain no more than max_batch requests
- **AND** every request SHALL receive its corresponding result exactly once
