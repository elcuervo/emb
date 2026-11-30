# Design

## Context

See `proposal.md` — Why. `README.md` claims CPU or GPU; the config parser accepts keys the reference table omits; the gem README lists an old command set; `AGENTS.md` misstates `just release`.

## Goals / Non-Goals

**Goals:**
- Every documented capability exists in the binary.
- Every accepted configuration key is documented.
- Drift is caught by a check, not by a reader.

**Non-Goals:**
- Implementing GPU execution providers.
- Rewriting the documentation site's structure.

## Decisions

- **Remove the GPU claim** rather than implement provider selection. There is no provider code, and the deployment target is CPU; an unimplemented claim is the defect. Alternative: implement providers — rejected as out of scope and untestable here.
- **Document the missing keys** (`onnx_file`, `tokenizer_repo`, `execution_mode`, `script_preload`) in the reference table and the full example.
- **Add a docs check** that extracts the accepted YAML keys from the config structs and compares them with the reference table; a missing key fails the check. Alternative: review only — rejected, this is the drift that happened.
- **Refresh the gem README's command list from `commands.json`**, which is already the contract source.
- **Correct `AGENTS.md`** to say `just release` tags and pushes.

## Risks / Trade-offs

- A struct-tag scan can miss dynamically accepted keys → keep the check keyed on the same structs the parser uses, and test it with a synthetic missing key.
- Generated website docs can drift from the repository → make the check run on both, or generate the website copy from the repository source.

## Migration Plan

Documentation only; no runtime change. The docs check lands with the corrected text so it is green from the first run.
