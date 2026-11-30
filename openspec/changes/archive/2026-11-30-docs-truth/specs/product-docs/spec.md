# Spec Delta

## ADDED Requirements

### Requirement: Documentation matches the implemented surface

The reference documentation SHALL describe only hardware and configuration the binary implements, and SHALL list every configuration key the parser accepts.

#### Scenario: Undocumented key

- **WHEN** the configuration parser accepts a model key
- **THEN** the reference table and full example SHALL document it
- **AND** a docs check SHALL fail when a key is missing

#### Scenario: Unimplemented capability claim

- **WHEN** the documentation claims a hardware or execution mode
- **THEN** a check SHALL confirm the binary implements it
- **AND** an unsupported claim SHALL be treated as a documentation defect
