# Spec Delta

## ADDED Requirements

### Requirement: Version bumps update the changelog

A version bump SHALL update every user-visible version surface, including the client gem changelog, so the shipped documentation names the version being released.

#### Scenario: Bump updates the gem changelog

- **WHEN** the version is bumped from one release to the next
- **THEN** the gem changelog SHALL contain an entry for the new version
- **AND** the top entry SHALL NOT name an older version as unreleased
