# Spec Delta

## ADDED Requirements

### Requirement: Request-cap changes require authentication or a loopback listener

`CONFIG SET` for `max_command_bytes`, `max_image_pixels`, `max_images`, `max_texts`, and `max_pairs` SHALL be rejected when the listener is not loopback-only and no password is configured, matching the existing persistence-control gate. A rejected change SHALL leave the active value unchanged. Authenticated clients and loopback-only listeners SHALL retain the documented `0 = unlimited` behavior.

#### Scenario: Exposed unauthenticated cap change is refused

- **WHEN** a server listens on `:6379` with no password and a client sends `CONFIG SET max_image_pixels 0`
- **THEN** the server replies with an error and the cap is unchanged

#### Scenario: Loopback operator can still lift a cap

- **WHEN** the listener is loopback-only and `CONFIG SET max_texts 0` is issued
- **THEN** the cap becomes unlimited

#### Scenario: Authenticated client can still lift a cap

- **WHEN** a password is configured, the client has authenticated, and `CONFIG SET max_pairs 0` is issued
- **THEN** the cap becomes unlimited
