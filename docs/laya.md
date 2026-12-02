# Laya decision models

[Laya](https://github.com/NandhaKishorM/laya) is a multilingual, non-autoregressive
System 1 decision engine: typed decisions (`choice` / `score` / `noul`) over any
state in one forward pass, with calibrated probabilities. `emb` serves it as a
scripted model — `scripts/laya.lua` builds the sequence, the server runs one
inference, and the script assembles the answers.

There is no Laya-specific command. The model is mounted like any other, the
preset is preloaded, and `EMB.EVAL` / `EMB.EVSHA` carry the call.

## Checkpoints

The reference implementations serve three ONNX exports of
`convaiinnovations/laya*` in [`codenamev/laya-onnx`](https://huggingface.co/codenamev/laya-onnx):

| Export | Backbone | Context | `head_max_len` | Job |
|---|---|---:|---:|---|
| `english` | ModernBERT-large, ~400M | 512 | 192 | English triage |
| `multilingual` | mmBERT-base, ~300M | 1024 | read the export | 100+ languages |
| `typed-decisions` | ModernBERT-large, ~400M | 1024 | 256 | fine-tuned invoice / security / support workflows |

The envelope is part of the checkpoint: `max_len`, `head_max_len`, `min_seq`,
`min_markers`, `temperature`, and `temperature_by_options` come from the
export's own `rl_agent_config.json` / `onnx_config.json`. Read the one you
mounted rather than copying a pair from another checkpoint.

## Mount an export bundle

The exports publish each checkpoint under its own folder, so a model entry names
it with `model_subfolder`:

```yaml
# config.yaml
models:
  laya:
    model_repo: codenamev/laya-onnx
    model_subfolder: english
    script_preload: true
    scripts:
      - path: ./scripts/laya.lua
        config:                 # the checkpoint's envelope, read as emb.script.config
          max_len: 512
          head_max_len: 192
          temperature: [1.6369, 1.2514, 1.9834]
          temperature_by_options: { "choice:2": 1.9 }
```

The downloader resolves `<subfolder>/model.onnx` and the supporting files under
that folder and writes them into the configured model directory by base name, so
the tokenizer lands at `./models/laya-english/tokenizer.json` (not under a
`tokenizer/` subdirectory). When a graph keeps its weights outside the file
(`onnx/model.onnx` plus `model.onnx_data`), the downloader fetches the `_data`
member too and writes it beside the graph, where ONNX Runtime reads it.

`quantize: auto` resolves a pre-quantized sibling beside the configured `onnx`.
That is how the third-party int8 export of `typed-decisions` is mounted as one
entry: `just download-laya-int8` fetches
`yehor-oleksiuk/laya-typed-decisions-onnx` (506 MB, against the fp16 reference
graph at 846 MB) into `./models/laya-int8/`, and `just verify-laya-int8` answers
the site's decision payloads with both graphs and checks the decisions survive
quantization — same choice for every choice question, probabilities within 0.05,
`score`/`noul` within the same tolerance, `input_tokens` exact.

## Call it

```bash
EMBSHA=$(redis-cli -p 6379 EMB.SCRIPT LOAD laya "$(cat scripts/laya.lua)")
redis-cli -p 6379 EMB.EVSHA laya "$EMBSHA" 1 \
  '"we were charged twice for the invoice please refund"' \
  '{"department": {"type": "choice", "instructions": "which team", "criteria": {"billing": "invoices, refunds", "technical": "bugs, outages", "other": null}}}'
# → {"answers":{"department":{"action":{"act_probability":0.3582},"choice":"technical","confidence":0,
#     "probabilities":{"billing":0.3333,"other":0.33,"technical":0.3367},"type":"choice"}},
#     "usage":{"input_tokens":32,"output_tokens":0,"inference_ms":12}}
```

The reply is a JSON bulk with one answer per question id, the payload shapes the
reference client expects, and `usage.input_tokens` / `usage.inference_ms`
accounting. The numbers above are the vendored miniature's; a production
checkpoint answers from its own weights.

Every question in a request is answered in one forward pass. The input is a
decision tree drawn as rows (breadth, not depth): each question becomes its own
sequence (`[CLS] <question> [SEP]`, every option a `[MASK]` marker, the state at
the tail), all rows are batched, and one pass scores every marker at its own
position. No question waits on another's answer.

The preset reads two of the export's outputs, `logits` and `act_logits`; a
reduced export that omits `last_hidden_state` mounts the same way, which is what
the third-party int8 exports publish.

## Routing by ticket

Which checkpoint reads a ticket is a routing decision made before the call: the
ruby-laya client's router detects script and language (Devanagari, Han, Spanish…)
and sends non-English tickets to `multilingual`. The same state, questions, and
config envelope work against any of the three model entries, so a deployment
just picks the entry by the ticket's language.

## Wire contract

Parity basis: [ruby-laya](https://github.com/codenamev/ruby-laya) 0.3.7.

- `KEYS[1]` is the state, serialized Python-style: a plain string passes
  through; a JSON object or array must use spaces after every comma and colon
  (`{"from": "a@b", "body": "x"}`, not `{"from":"a@b","body":"x"}`) because the
  checkpoints were trained on exactly those strings.
- `ARGV[1]` is the questions JSON; criteria label order is significant (marker
  order maps to label order), so criteria objects are sent as JSON objects, not
  pre-sorted.
- `ARGV[2]` (optional) overrides the checkpoint's config envelope for one call.
  The envelope is declared once on the model entry's `scripts` config and read
  by the preset as `emb.script.config`: `max_len`, `head_max_len`, `min_seq`,
  `min_markers`, `temperature` (choice/score/noul), and
  `temperature_by_options` (bucket → value; buckets `2`, `3-5`, `6-10`, `11+`).
  A client sends only the state and the questions. Temperatures outside
  [0.5, 5.0] clamp, and non-numeric values answer with 1.0.

`scripts/laya.lua` ports the reference's `build_sequence`, marker accounting,
temperature calibration, softmax/confidence, and answer assembly. The vendored
corpus (`testdata/laya/expected.json`) pins it over the wire:
`TestLayaParityCorpus` decodes both replies and compares floats with a `1.5e-4`
tolerance (the corpus rounds to four places), with token counts exact.

## Decision loops as scripts

The decision loop can live inside the script. `scripts/snake.lua` owns the
board, a Hamiltonian safety planner, and three typed questions; one
`EMB.EVSHA laya <snake-sha> 1 '{"ticks": 96, "board": null}'` returns up to 96
frames (it stops early on a win or a loss), each with the move probabilities, the
shielded result, and the board to resume from. `scripts/pacman.lua` is the second:
its own maze, pellets, and four ghosts under the same one-call episode contract.
The host learns nothing about either game; a task keeps its own rules the same
way. Every decision carries the model call's own `inference_ms`; Pac-Man's
planner prefers the shortest path to the nearest pellet and refuses an immediate
reversal.

The website sandbox mounts the vendored 32-hidden miniature for mechanism, and
the published int8 `typed-decisions` export for the typed-question examples. The
miniature's numbers are not judgments; the plate says so.
