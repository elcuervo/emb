# Spec Delta

## ADDED Requirements

### Requirement: Intermediate image resize is bounded
Image preprocessing SHALL bound the allocation for every intermediate resized image before allocating it. An image that fits the encoded-byte and decoded-pixel caps but would exceed the configured pixel cap after resizing SHALL fail only its own slot with an image-size error; the server SHALL remain available.

#### Scenario: Extreme aspect ratio crosses resize cap
- **GIVEN** a center-crop plan with size 224 and a finite pixel cap
- **WHEN** a valid 1-by-100000-pixel image is submitted and its shortest edge would resize to 224 pixels
- **THEN** that image SHALL be rejected before a 224-by-22400000-pixel intermediate is allocated
- **AND** other valid images in the request SHALL still be served

#### Scenario: Accepted resize retains identical output
- **WHEN** an image's decoded and intermediate resized dimensions both fit their configured caps
- **THEN** its preprocessing tensor SHALL be unchanged from the existing resize and crop behavior

## MODIFIED Requirements

### Requirement: Image preprocessing concurrency is memory-bounded
The server SHALL bound decoded-pixel memory in flight across all concurrent image commands on one server, not only within one command. Concurrency SHALL be sized from image dimensions read from headers before any pixel decode and SHALL never exceed `min(GOMAXPROCS, images)` for one command. An image whose footprint alone exceeds the shared budget SHALL run at concurrency one when the image is otherwise allowed. The bound SHALL apply whether or not `max_image_pixels` is set.

#### Scenario: Normal-size images keep full concurrency
- **WHEN** ten CPUs are available, a chunk holds 2 MP images, and no other command is decoding
- **THEN** the chunk runs at ten-way concurrency, exactly as before

#### Scenario: A cap-sized image is throttled
- **WHEN** ten CPUs are available, a chunk holds 33.5 MP images, and no other command is decoding
- **THEN** concurrency is reduced to the largest count the budget allows (three with a 960 MiB budget) instead of ten

#### Scenario: An image larger than the budget runs alone
- **WHEN** one image's declared footprint exceeds the whole shared budget and no other decode is active
- **THEN** it is preprocessed at concurrency one and still succeeds

#### Scenario: Sizing reads headers only
- **WHEN** a chunk is scheduled for concurrency sizing
- **THEN** the server reads image headers only and does not decode pixels before scheduling

#### Scenario: Concurrent commands share one budget
- **GIVEN** two commands each request a chunk of large valid images
- **WHEN** both preprocess at the same time
- **THEN** the sum of their admitted decode footprints SHALL stay within the process-wide budget, except for the documented one-image oversize exception
- **AND** both commands SHALL eventually be served when capacity becomes available

#### Scenario: Scripted image preprocessing shares capacity
- **WHEN** scripted image preprocessing runs alongside a native image command
- **THEN** both SHALL draw from the same server-wide decode budget

### Requirement: Image inference honors the admission deadline
`EMB.IMG` and `EMB.IMGMULTI` SHALL acquire a free image session and CPU admission under the command's admission context. A request that has not started its ONNX run SHALL NOT wait beyond `admission_timeout` for either resource. An already-admitted run SHALL still complete.

#### Scenario: Image command cannot wait past admission_timeout
- **WHEN** `admission_timeout` is set and the CPU gate is saturated
- **THEN** an `EMB.IMG` request replies with the busy admission error at the deadline instead of waiting indefinitely

#### Scenario: All image sessions are busy
- **WHEN** all image sessions are leased until after a waiting command's admission deadline
- **THEN** the waiting command SHALL return an admission error by its deadline without starting inference

#### Scenario: Admitted image run completes
- **WHEN** the gate admits the image run before the deadline
- **THEN** the decode and inference complete even if they outlive `admission_timeout`
