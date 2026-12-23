# Spec Delta

## ADDED Requirements

### Requirement: Bound avoidable padding across text requests
For enabled CPU text batching with a positive real-token budget, the server SHALL dispatch the current nonempty window before adding a request that would incur substantial extra padded slots compared with running the two groups separately or cross an incompatible reduction boundary. It SHALL use post-truncation lengths and keep compatible requests together when no other bound requires dispatch.

#### Scenario: Large length mismatch in either order
- **GIVEN** room for both requests under the count and token limits and two ready single-row requests of lengths 16 and 128
- **WHEN** the requests are considered for the same window, shorter first or longer first
- **THEN** the server SHALL serve them in separate runs in ready order using 144 actual slots instead of 256
- **AND** both callers SHALL receive their own embeddings exactly once

#### Scenario: Efficient batches remain intact
- **GIVEN** ready requests and sufficient count, token and time allowance
- **WHEN** two requests of length 128 share a window
- **THEN** the server SHALL coalesce them into one run
- **WHEN** three ready single-row requests of lengths 1, 1 and 5 exactly fill a seven-token window
- **THEN** they SHALL still run together with seven real tokens and fifteen processed slots

#### Scenario: Compatible padding inside a command
- **GIVEN** one request containing rows of lengths 16 and 128 and another with one row of length 128
- **WHEN** all three rows fit in the current window under the existing count, token and time bounds
- **THEN** they SHALL be eligible to run together because combining the requests adds no padded slots
- **AND** the first request SHALL remain whole and return both embeddings in input order

#### Scenario: Shared multi-text windows with matching maxima
- **WHEN** a positive-budget window closes with two commands of lengths 12, 44, 128 and 128, 12, 44
- **THEN** the batcher SHALL group rows by width into three two-row runs using 368 instead of 768 slots
- **AND** return both commands' vectors in their respective input order without waiting for further requests

#### Scenario: Scalar tail inside a multi-text command
- **WHEN** one command contains rows of lengths 13, 45, 15 and 128
- **THEN** the batcher SHALL run the 13 and 15 rows together without padding them to 16 or beyond, and run the 45 and 128 rows separately
- **AND** return one reply in original order matching the corresponding solo results

#### Scenario: Failure after a successful group
- **WHEN** a later group fails or a command is abandoned between runs
- **THEN** the affected command SHALL receive no partial vector list and consume no subsequent admissions
- **AND** unaffected commands SHALL retain their own results, each charged only for the runs it shared

### Requirement: Limit CUDA launches inside a collection window
For models resolved to CUDA, padding SHALL NOT cause early dispatch or CPU reduction-boundary splits. In a positive-budget multi-text window, the batcher MAY split into two runs only if that saves at least 512 slots and at least a quarter of the unsplit slots. The existing count and real-token bounds SHALL still apply.

#### Scenario: Concurrent GPU single-text requests
- **WHEN** a CUDA window closes with single-row requests of lengths 13, 45 and 128
- **THEN** all three rows SHALL run together without CPU-specific width splits

#### Scenario: Large mixed multi-text CUDA window
- **WHEN** seven three-text commands with lengths 12, 44 and 128 share a CUDA window
- **THEN** they SHALL consume at most two physical launches
- **AND** each command SHALL receive its three embeddings in input order

### Requirement: Preserve batching limits and request lifetimes
Padding-aware dispatch SHALL NOT reorder ready requests, extend the waiting window, split a command across windows, override the existing hard bounds or change the semantics of disabled batching, zero token budgets or failed determinism probes. Both tokenization modes SHALL retain the same dispatch rules, error isolation, admission accounting and completion guarantees.

#### Scenario: Explicit count-only mode
- **WHEN** `max_batch_tokens` is zero and a count-based window can coalesce two ready rows of lengths 16 and 128
- **THEN** the difference in length SHALL NOT cause early dispatch

#### Scenario: Existing limits take precedence
- **WHEN** an incoming whole request would exceed the count or real-token limit of a nonempty window
- **THEN** the current batch SHALL dispatch before the next request even when their row lengths match
- **AND** a request that exceeds the token limit alone SHALL occupy one window without other requests

#### Scenario: Idle and disabled paths
- **WHEN** a lone request arrives after the batching window has been idle
- **THEN** it SHALL be served without waiting for another compatible request
- **WHEN** batching is disabled explicitly or by a failed determinism probe
- **THEN** padding-aware dispatch SHALL NOT enable it

#### Scenario: Cancellation while the preceding run executes
- **GIVEN** a request carried into the next window because of padding
- **WHEN** it expires before admission while the preceding run completes
- **THEN** it SHALL receive its normal cancellation outcome exactly once without contributing any executed rows, tokens or slots
- **AND** the next live request SHALL NOT inherit that request's shape or deadline

#### Scenario: Results and metrics after an early dispatch
- **WHEN** mixed-length requests cause multiple successful runs in serial or asynchronous tokenization mode
- **THEN** each run SHALL observe CPU admission and return results under the existing provider determinism contract
- **AND** reported efficiency SHALL equal total successful real tokens divided by total actual processed slots, with the configured token budget unchanged
