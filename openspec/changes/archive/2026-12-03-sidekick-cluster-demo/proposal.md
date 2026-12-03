# Proposal

## Why

The sidekick only reveals its fleet (cluster) view when more than one node is configured, and the public sandbox runs one node. The demos page therefore shows a two-local-node capture and tells the reader the sandbox is a single node, so a visitor cannot see what the monitor looks like for a site carrying substantial traffic. A synthetic fleet, generated in the browser and labelled as a demo, closes that gap without fabricating a benchmark or asking anyone to run twelve nodes.

## What Changes

- Add a self-contained demo page to `emb-sidekick`, served at `/demo.html`, that renders the existing fleet overview and node drill-down from synthetic, in-browser measurements: twelve nodes, roughly 65k requests/s and 194k tokens/s, two models, five minutes of history, the 1m/5m window toggle, and a clickable membership ledger.
- Reuse the shipping UI: the demo page loads the same `app.css` and `app.js`; a small demo data source is injected instead of `api/snapshot`/`api/stream`. The live `/` page never reads it.
- Make the demo unmistakable: persistent demo band, demo page title, demo connection status, demo footer, `noindex`, and no network or EMB requests while it runs. The generator is deterministic so captures are reproducible.
- Link the demo from `website/demos/sidekick.html` and show one capture of the simulated fleet, captioned as simulated, with the numbers attributed to the generator rather than to a measured run.
- Draw the fleet's nodes as a radial graph in the fleet overview: one mark per node, spoke width and mark size by request share, colour by health, the busiest node highlighted, and the membership table retained for detail. Inline SVG, no rendering library.
- No change to polling, snapshots, HTTP data endpoints, recommendations, or the real dashboard's data path. No EMB command is issued by the demo.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `emb-web-monitor`: adds a clearly labelled synthetic demo surface beside the live monitor, with a requirement that it never mix with live measurements and never issue upstream requests.
- `product-site`: adds the rule that a simulated UI sample may appear on the site only when every presentation of it is labelled simulated and its figures are not treated as measurements or benchmarks.

## Impact

- `cmd/emb-sidekick/assets/demo.html`: new page, same shell plus the demo band and demo assets.
- `cmd/emb-sidekick/assets/demo.js`: new deterministic snapshot generator and demo entry point.
- `cmd/emb-sidekick/assets/app.js`: a demo data-source branch and demo connection text; the live branch is unchanged.
- `cmd/emb-sidekick/assets/app.css`: demo band/badge rules.
- `cmd/emb-sidekick/main.go`: serve `/demo.html`; the page and its script remain under the existing CSP.
- `cmd/emb-sidekick/http_test.go`: route and isolation checks.
- `website/demos/sidekick.html`: simulated sample, caption and link.
- `website/assets/img/`: one capture; `website/tools/published-tree.py` served-set entry.
- Operations docs: one sentence naming the demo URL and that it is synthetic.
- `cli.emb.is/sidekick/demo.html` exists only after `just sandbox-deploy`; the site links it and falls back to the capture if it is absent.
