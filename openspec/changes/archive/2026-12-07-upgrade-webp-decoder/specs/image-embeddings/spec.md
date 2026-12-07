# Spec Delta

## ADDED Requirements

### Requirement: Image decoding bounds allocation independently of declared dimensions

The server SHALL decode untrusted image bytes with decoders whose allocation is bounded by the payload actually decoded, not by counts a crafted header declares. A lossless WebP whose entropy-group table declares far more groups than its pixels reference SHALL be refused with a decode error before those groups are allocated, rather than exhausting process memory. The byte cap, pixel cap, and in-flight decode budget SHALL continue to apply to accepted images.

#### Scenario: Crafted lossless WebP is refused

- **WHEN** a client sends a lossless WebP whose entropy-group count is far larger than the number of tiles it uses
- **THEN** that image slot is rejected with a decode error, no allocation proportional to the declared group count is made, and the server remains available for subsequent requests

#### Scenario: Valid images decode unchanged

- **WHEN** a valid WebP, JPEG, or PNG within the byte and pixel caps is decoded
- **THEN** it is accepted and preprocessed exactly as before, with no change to the resulting tensor
