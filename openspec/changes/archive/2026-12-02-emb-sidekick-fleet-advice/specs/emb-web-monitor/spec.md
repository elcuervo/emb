# Spec Delta

## ADDED Requirements

### Requirement: The fleet overview carries the sizing advice
The sidekick SHALL show, on the fleet overview, the fleet-level sizing advice derived from the monitored nodes' measured evidence — the same advisory sentence the `emb-top` fleet view states for the same nodes. It SHALL show no advice when that evidence supports none.

#### Scenario: A resource binds somewhere in the fleet
- **WHEN** one or more reachable nodes' measured evidence makes a resource or the node count the fleet's constraint
- **THEN** the fleet overview shows the advisory sentence naming what to change and, when one exists, the node to inspect first

#### Scenario: Quiet fleet
- **WHEN** no reachable node's measured evidence supports a sizing action and no node stands out from its peers
- **THEN** the fleet overview shows no advice block rather than an empty or placeholder note
