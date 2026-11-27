# Spec Delta

## ADDED Requirements

### Requirement: Image preprocessing concurrency is memory-bounded

The server SHALL bound decoded-pixel memory in flight for one image command. Concurrency SHALL be sized from the declared dimensions of the images in the command, read from their headers before any pixel decode, and SHALL never exceed `min(GOMAXPROCS, images)`. An image whose declared footprint alone exceeds the budget SHALL run at concurrency one. The bound SHALL apply whether or not `max_image_pixels` is set.

#### Scenario: Normal-size images keep full concurrency

- **WHEN** ten CPUs are available and a chunk holds 2 MP images
- **THEN** the chunk runs at ten-way concurrency, exactly as before

#### Scenario: A cap-sized image is throttled

- **WHEN** ten CPUs are available and a chunk holds 33.5 MP images
- **THEN** concurrency is reduced to the largest count the budget allows (three with a 960 MiB budget) instead of ten

#### Scenario: An image larger than the budget runs alone

- **WHEN** one image's declared footprint exceeds the whole budget
- **THEN** it is preprocessed at concurrency one and still succeeds

#### Scenario: Sizing reads headers only

- **WHEN** a chunk is scheduled for concurrency sizing
- **THEN** the server reads image headers only and does not decode pixels before scheduling

### Requirement: The image memory budget scales with the process

The budget SHALL be 96 MiB per effective CPU, capped at a quarter of the process memory limit, using the same effective-CPU and memory-limit probes as worker autotuning.

#### Scenario: Budget follows the CPU allowance

- **WHEN** the process has an effective allowance of ten CPUs
- **THEN** the budget is 960 MiB, so a 2 MP image costs one tenth of it

#### Scenario: Container limit caps the budget

- **WHEN** the process memory limit is 2 GiB, giving a quarter of 512 MiB
- **THEN** that smaller figure is the budget
