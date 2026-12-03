# Spec Delta

## ADDED Requirements

### Requirement: Simulated samples are labelled and never measurements
The site MAY present a simulated user-interface sample only when the sample's surface and every caption or summary carrying its figures identify it as simulated and generated for the demo. A simulated figure MUST NOT be presented as a benchmark, a measured run, current traffic, or capability evidence.

#### Scenario: The sample is labelled where it is shown
- **WHEN** the demos page displays a capture of the simulated fleet
- **THEN** the capture's own caption states that the fleet and its figures are simulated, and does not describe them as measured or captured from a run

#### Scenario: The destination repeats the label
- **WHEN** the reader follows the sample to the live demo
- **THEN** the demo page identifies itself as simulated in its title, visible band, status and footer, and makes no EMB or monitor-data request

#### Scenario: No benchmark borrows the figures
- **WHEN** the site's performance claims are reviewed
- **THEN** no figure from the simulated sample appears as a benchmark result, a provenance claim, or a capacity recommendation

#### Scenario: The capture stands on its own
- **WHEN** the demo URL is unreachable
- **THEN** the demos page still shows the labelled capture and explains that the interactive demo is unavailable, without substituting another sample
