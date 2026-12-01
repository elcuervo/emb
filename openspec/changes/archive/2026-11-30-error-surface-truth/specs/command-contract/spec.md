# Spec Delta

## ADDED Requirements

### Requirement: Client-visible errors do not disclose host state

Errors replied to a client and the `status` value reported by `EMB.MODELS` SHALL NOT contain absolute filesystem paths, model directory layout, or ORT library internals. A model-load failure SHALL reply with a stable message and SHALL log the detailed chain server-side. Existing sentinel-driven replies (`ErrNotReady`, `ERR busy: …`) SHALL keep their current text.

#### Scenario: Failed model load reply

- **WHEN** a model fails to load because an external-initializer sidecar is missing
- **THEN** the client receives `ERR model unavailable` (or an existing sentinel) and the absolute paths appear only in the server log

#### Scenario: EMB.MODELS status

- **WHEN** `EMB.MODELS` reports a model whose load failed
- **THEN** its status is `failed` without the underlying error text

#### Scenario: Known sentinels are unchanged

- **WHEN** a lazy model is asked before its layout is decided
- **THEN** the reply is the existing not-ready error naming the model
