# Proposal

## Why

Release-facing documentation contradicts the source. `README.md:34` claims "CPU or GPU" but no execution-provider selection exists. `docs/configuration.md:130-153` and its full example omit live keys `onnx_file`, `tokenizer_repo`, `execution_mode` (`internal/config/config.go:345,349,374`) and `script_preload`; strict YAML decoding means an operator cannot discover them from the docs. `gems/emb/README.md:830-833` claims tests cover only six commands, and `AGENTS.md:79` says `just release` releases artifacts when it only tags and pushes.

## What Changes

- Remove the GPU claim or implement execution-provider selection; do not leave a capability the binary does not have.
- Document every accepted model-config key, including `onnx_file`, `tokenizer_repo`, `execution_mode`, and `script_preload`, in the reference table and the full example.
- Refresh the gem README's tested-command list from `commands.json`.
- Correct the `AGENTS.md` release wording.
- Add a docs check that every key in the config structs appears in the reference table, so the drift cannot recur silently.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `product-docs`: the hosted and repository documentation SHALL describe only behaviour the binary implements, and SHALL list every accepted configuration key.

## Impact

- `README.md`, `docs/configuration.md`, `docs/operations.md`
- `website/docs/*` (generated/hosted copies)
- `gems/emb/README.md`
- `AGENTS.md`
- No code or wire-format change unless the GPU claim is implemented instead of removed.
