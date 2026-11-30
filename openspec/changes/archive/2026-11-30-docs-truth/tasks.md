# Tasks

## 1. Fix the hardware claim

- [x] 1.1 Remove the GPU claim from `README.md` (or implement provider selection if the scope changes), and verify no documentation claims an unimplemented execution mode.

## 2. Document the full config surface

- [x] 2.1 Document `onnx_file`, `tokenizer_repo`, `execution_mode`, and `script_preload` in the reference table and the full example, and verify a config using each key boots.
- [x] 2.2 Add a docs check that compares accepted YAML keys with the reference table, and verify it fails on a synthetic omission.

## 3. Fix the peripheral docs

- [x] 3.1 Regenerate the gem README's command list from `commands.json`, and verify `just commands-check` passes.
- [x] 3.2 Correct the `AGENTS.md` release wording, and verify it matches what `just release` does.

## Workflow follow-up

- Archive the change after the docs check runs in CI.
