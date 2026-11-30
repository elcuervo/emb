# Spec Delta

## ADDED Requirements

### Requirement: Every release tag produces an image tag

A release build SHALL push at least one image tag for every release tag, including a tag whose version carries a prerelease suffix. The version tag SHALL be the tag name with any leading `v` removed, and the `latest` tag SHALL be pushed only for a stable tag.

#### Scenario: Prerelease tag pushes its version only

- **WHEN** the release tag is `v0.5.0.pre1`
- **THEN** the pushed image SHALL include the tag `0.5.0.pre1`
- **AND** it SHALL NOT include `latest`

#### Scenario: Stable tag pushes version and latest

- **WHEN** the release tag is `v0.5.0`
- **THEN** the pushed image SHALL include the tags `0.5.0` and `latest`

#### Scenario: Empty tag set fails before the push

- **WHEN** tag derivation produces no tag for the release tag
- **THEN** the workflow SHALL fail before pushing, naming the tag it could not derive
