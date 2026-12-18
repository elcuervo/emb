# Spec Delta

## ADDED Requirements

### Requirement: Malformed command requests spend rate capacity
A permitted-origin `/api/exec` POST SHALL be subject to the same per-client and global request-rate bounds whether its JSON and command shape are valid or not. Each admitted request SHALL spend exactly one rate token at each applicable bound before body decoding; failures to decode SHALL NOT consume inference-work capacity or reach `emb`.

#### Scenario: Malformed JSON is rate limited
- **WHEN** one caller repeatedly submits malformed or oversized command JSON
- **THEN** requests beyond that caller's rate allowance SHALL receive a capacity response before their bodies are decoded

#### Scenario: Valid request is charged once
- **WHEN** a valid command is admitted and forwarded
- **THEN** it SHALL spend exactly one request-rate token and its normal work charge

#### Scenario: Global bound applies to invalid traffic
- **WHEN** many clients send invalid `/api/exec` requests after the global allowance is exhausted
- **THEN** those requests SHALL be refused before body decoding and SHALL NOT reach `emb`

### Requirement: Serialized upstream commands have bounded admission
When the bridge uses one serialized upstream connection, its default in-flight command allowance SHALL be one. A second concurrent `/api/exec` command SHALL receive a prompt capacity response instead of occupying a slot while waiting outside the upstream deadline. A command already admitted SHALL keep its existing per-command deadline and response contract.

#### Scenario: One command occupies the upstream connection
- **WHEN** one slow command is in flight and another caller submits a command
- **THEN** the second command SHALL be refused promptly with a capacity response instead of waiting for the first command's timeout

#### Scenario: Free connection accepts work
- **WHEN** no command owns the upstream connection
- **THEN** one rate- and shape-admitted command SHALL be forwarded as before

### Requirement: Ambiguously sent commands are never replayed automatically
The bridge SHALL retry a command after a connection failure only if it can establish that the command was not sent to `emb`. After a write, flush, or non-timeout reply-read transport failure for which execution is uncertain, the bridge SHALL return an unavailable response without repeating that command. A reply deadline SHALL remain a timeout response. A later visitor request MAY reconnect normally.

#### Scenario: Idle connection dies before command send
- **WHEN** the bridge detects an idle connection failure before writing the command
- **THEN** it MAY reconnect and run the command once without asking the visitor to retry

#### Scenario: Server executes but reply is lost
- **WHEN** the server receives and executes an inference command but its reply is lost
- **THEN** the bridge SHALL report unavailable and SHALL NOT send that command a second time

#### Scenario: Retry does not bypass work ceiling
- **WHEN** a permitted pre-send reconnect is needed
- **THEN** the command SHALL remain subject to its original rate and work charges

### Requirement: Many-client rate refusals stay bounded
The bridge SHALL retain per-client and global rate behavior while preventing refused requests from accumulating unnecessary per-client state or causing a full idle-client sweep on every request. A global-rate refusal SHALL NOT create a new per-client bucket.

#### Scenario: Distinct new clients arrive after global limit
- **WHEN** many previously unseen client addresses request commands while the global rate bucket is exhausted
- **THEN** those requests SHALL be refused without adding buckets for those addresses

#### Scenario: Idle buckets expire without per-request scan
- **WHEN** the number of tracked clients exceeds the normal sweep threshold and requests continue arriving
- **THEN** idle buckets SHALL be removed over time without scanning all tracked clients on every request
- **AND** an active client's rate limit SHALL remain enforced
