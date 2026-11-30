# Spec Delta

## MODIFIED Requirements

### Requirement: Deployments are verified against the live service

A deployment SHALL be verifiable by probing the surfaces it publishes — the sandbox bridge's reported version and preset digests, and the DNS service's version — and the verification SHALL fail when they differ from the repository. The expected digest set SHALL come from the sandbox configuration the bridge loads, so a preset the sandbox deliberately does not preload is not reported missing. A response that is not the expected document SHALL be reported as malformed, not as stale.

#### Scenario: Stale deployment is detected

- **WHEN** the live service reports a version or preset digest different from the repository
- **THEN** the verification SHALL fail and name the stale surface

#### Scenario: Current deployment passes

- **WHEN** the live service matches the repository
- **THEN** the verification SHALL pass and report the surfaces it probed

#### Scenario: Malformed response is not a stale deployment

- **WHEN** a probed endpoint answers with a document that is not its status JSON or version
- **THEN** the verification SHALL report it as malformed and exit with the unreachable code

#### Scenario: A preset outside the sandbox config is not missing

- **WHEN** the repository contains a preset the sandbox configuration does not preload
- **THEN** the verification SHALL NOT report it as missing
