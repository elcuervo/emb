# Spec Delta

## ADDED Requirements

### Requirement: Only a missing optional file is skipped

An optional sidecar (`tokenizer.json`, `config.json`, `tokenizer_config.json`, preprocessor config) SHALL be skipped when the Hub answers 404 (not published). Any other transfer failure — 5xx, timeout, truncated body — SHALL fail the model download rather than proceed without the file. Local existence checks SHALL treat only `fs.ErrNotExist` as absent; other stat errors SHALL surface instead of triggering a re-download.

#### Scenario: 404 on an optional sidecar

- **WHEN** `tokenizer_config.json` is not published in the repository
- **THEN** the download succeeds and boot proceeds without that file

#### Scenario: 5xx on an optional sidecar

- **WHEN** the Hub answers 503 for `tokenizer.json`
- **THEN** the model download fails with that HTTP error instead of booting without a tokenizer

#### Scenario: Unreadable existing weight file

- **WHEN** the configured ONNX path exists but `stat` fails with a permission error
- **THEN** the error surfaces and no download replaces the file
