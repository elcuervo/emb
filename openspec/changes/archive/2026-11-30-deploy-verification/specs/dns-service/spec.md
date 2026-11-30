# Spec Delta

## ADDED Requirements

### Requirement: A DNS redeploy is verifiable

The DNS service SHALL expose the version it is running, and a redeploy SHALL be verified against that value.

#### Scenario: Redeploy verification

- **WHEN** the DNS service is redeployed
- **THEN** a probe SHALL report the new version
- **AND** the redeploy SHALL be considered incomplete while the old version answers
