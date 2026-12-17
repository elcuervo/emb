# Spec Delta

## ADDED Requirements

### Requirement: GPU provider session sizing and layout reporting

When a model resolves to the CUDA execution provider, the server SHALL default the model's embedding, image, and scripted session counts to one unless the operator explicitly configures `workers` or `script_workers`. CPU-derived automatic worker tuning, calibration trials, and CPU concurrency/spinning policy SHALL NOT choose or multiply GPU session counts. The boot log and `EMB.INFO` SHALL report that the model's layout is GPU provider sizing and name the resolved provider.

#### Scenario: GPU defaults do not multiply sessions

- **WHEN** a model with `execution_provider: cuda` resolves successfully and omits worker counts
- **THEN** embedding, image, and scripted session pools each contain one session
- **AND** no CPU calibration candidate measurement is performed for that model's layout

#### Scenario: Explicit worker override is preserved

- **WHEN** a model with `execution_provider: cuda` declares `workers: 3`
- **THEN** the embedding pool contains three sessions
- **AND** the layout report names the resolved provider and explicit worker count

#### Scenario: CPU layout behavior remains unchanged

- **WHEN** a model resolves to CPU with automatic workers
- **THEN** existing calibration, CPU budget admission, and thread/worker reporting behavior applies unchanged
