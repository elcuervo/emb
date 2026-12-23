# Spec Delta

## MODIFIED Requirements

### Requirement: Oversized commands are truncated at admission

A single `EMB` command exceeding the configured `max_texts` cap SHALL be truncated to its first `max_texts` texts before any cache lookup or inference, with overflow reply slots as `null`; commands within the cap SHALL return one ordered reply. The token budget SHALL NOT split a command across collection windows.

#### Scenario: Within-cap oversized-token command runs as one inference

- **WHEN** a single `EMB` command has compatible widths and exceeds the real-token budget but stays within `max_texts`
- **THEN** it SHALL run alone as a single inference and return all its embeddings

#### Scenario: Within-cap oversized-token command occupies one window

- **WHEN** a single `EMB` command carries more real tokens than the positive window budget but has fewer texts than `max_texts`
- **THEN** the server SHALL dispatch it alone without waiting, using one inference for compatible rows and separate runs for incompatible reduction widths
- **AND** the server SHALL return all its embeddings in input order on success

#### Scenario: Over-cap command is truncated

- **WHEN** a single `EMB` command carries more texts than `max_texts`
- **THEN** the server SHALL infer only the first `max_texts` texts
- **AND** SHALL reply with one slot per requested text, overflow slots `null`
- **AND** SHALL NOT tokenize, cache-lookup, or infer the overflow texts
