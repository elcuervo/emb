# Spec Delta

## MODIFIED Requirements

### Requirement: Documentation matches the implemented surface

The reference documentation SHALL list every configuration key the parser accepts in its reference table, and SHALL NOT document a key the parser rejects. A docs check SHALL verify both directions by reading the reference table.

#### Scenario: Undocumented key

- **WHEN** the configuration parser accepts a key
- **THEN** the reference table SHALL document it
- **AND** the docs check SHALL fail when the key is missing from the table

#### Scenario: Key documented only in prose

- **WHEN** a key appears in the reference documentation outside the reference table
- **THEN** the docs check SHALL still report it as undocumented

#### Scenario: Documented key the parser rejects

- **WHEN** the reference table documents a key the parser does not accept
- **THEN** the docs check SHALL fail naming the key

#### Scenario: Unimplemented capability claim

- **WHEN** the documentation claims a hardware or execution mode
- **THEN** the claim SHALL be supported by a configuration key the parser accepts or by a recorded measurement
- **AND** an unsupported claim SHALL be treated as a documentation defect
