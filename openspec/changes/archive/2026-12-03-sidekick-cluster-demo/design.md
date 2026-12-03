# Design

## Context

The monitor serves one page at `/`, static assets under `/assets/`, snapshot/stream endpoints, and rejects query strings. `app.js` reads `api/snapshot` once and then `api/stream`, and chooses the fleet view from `nodes.length > 1`. The sandbox bridge proxies the whole monitor under `/sidekick/`, so a page inside the monitor is reachable at `cli.emb.is/sidekick/...` with no bridge change. The monitor's CSP allows only same-origin scripts and styles, and sends `X-Frame-Options: DENY`.

The site cannot host the monitor's UI without forking it, and cannot iframe it. See proposal.md and the two delta specs for required behavior.

## Goals / Non-Goals

**Goals:**

- One implementation of the UI: the demo renders through the shipping `app.js`/`app.css`.
- The demo is one extra page and one data source, removable without touching the live path.
- Deterministic synthetic data that is internally consistent with `snapshot.go`'s contract.
- A persistent, unmissable demo label in the page, the status line, chart summaries and footer.
- A reproducible capture for `website/demos/sidekick.html`.

**Non-Goals:**

- No demo mode on `/` or behind a query flag; the live page cannot render synthetic data.
- No synthetic data generator in Go, no new endpoint, no new dependency.
- No WebGL, three.js, or 3D scene in the monitor: the graph is flat share and health.
- No fabricated customer, region, uptime or benchmark claim.
- No `emb.is`-hosted reimplementation of the dashboard.
- No change to polling, snapshots, recommendations or any data endpoint.

## Decisions

### Demo lives in the monitor, at its own path

Add `assets/demo.html` and a `/demo.html` route beside the existing root route. The sandbox then serves `cli.emb.is/sidekick/demo.html` through the existing proxy.

Alternatives rejected: a query flag on `/` (the handler rejects queries, and it would let the live page carry fake data); an `emb.is` page (needs a fork of the UI, a copied asset set, or an iframe, and `X-Frame-Options: DENY` refuses framing).

### Data seam: an injected demo source, not a patched `fetch`

`demo.js` sets `window.sidekickDemo` before `app.js` runs. `app.js` reads it once:

- when present, it calls `demo.start(receive)` instead of `fetch('api/snapshot')` and `new EventSource('api/stream')`;
- the connection line and chart summary nouns switch to demo wording;
- the fleet description switches to demo wording.

Alternatives rejected: monkey-patching `window.fetch`/`EventSource` (zero production edits, but fragile and opaque); a copied `app.js` for the demo (drift on the first UI change).

The demo source builds the same JSON shape `snapshot.go` serves: `at`, `fleet`, `nodes[].point/history/models/events/diagnostics`, plus fleet history, headroom, saturation, skew, bindings and first node. A missing or renamed field degrades to the UI's existing "Unavailable" path rather than throwing.

### Dataset: twelve nodes, deterministic, internally consistent

Twelve `10.0.20.x:6379` nodes, two models (`minilm`, `bge`), about 65k requests/s and 194k tokens/s at ~3 tokens/request, p95 26 ms, three errors/s, 78% cache hit, 18% fleet headroom with one hot node at 6%, 1.22x request-share skew. The hot node drives the existing capacity advice and first-node pick.

A fixed-seed PRNG builds each node's 300 one-second points and its models' histories at load; each tick appends one point and drops the oldest. Fleet points are recomputed from the node points, so totals always equal the sum of members and shares sum to the fleet rate. No sine of wall-clock time enters the data, so two loads at the same tick agree.

The demo page runs a self-check at load: fleet rate equals the sum of node rates, shares sum to the fleet rate, and history lengths respect the five-minute bound. A failed check renders a visible error band instead of a plausible-looking dashboard.

### Labels are structural, not decoration

`demo.html` carries a band above the shell, a `demo` document title, and a footer stating that the figures are generated in the browser. In demo mode `app.js` prints `Demo · simulated measurements` in the connection slot with its own indicator state, and chart summaries say `simulated samples`. The page is `noindex, nofollow`. The word "measured" is not used for demo data anywhere the demo controls.

### Node graph: inline SVG, not three.js

The fleet overview draws a radial hub-and-spoke graph: the fleet total at the centre, one mark per node on the ring, spoke width and mark size by request share, colour by health, and the busiest node highlighted.

three.js was evaluated and rejected. Its vendored module is 676 KiB for twelve marks; it violates `emb-web-monitor`'s rule that the build introduce no new third-party dependency; a WebGL canvas needs a parallel DOM and text alternative; and a scene lifecycle fights the monitor's per-snapshot full rebuild. The data has no depth, camera, or mesh to show, so 3D adds cost without meaning. Canvas 2D was also rejected for the same text/accessibility cost. Inline SVG is self-contained, inherits the existing CSP, keeps every label as text, and is one renderer beside the existing charts.

The graph has no peer-to-peer edges: node relationships are not measured, so only hub-to-node spokes are drawn. Each node group is a button (pointer or Enter/Space) that opens that node's view, with the membership row as the equivalent control; focus is drawn on the node mark, and the graph's label names the node count, busiest node, and what size and colour encode.

### Motion: traffic flow into the fleet total

The focal moment is the graph itself: a short pulse travels along each spoke from the node toward the hub, and the busiest node's lane is brightest and carries the halo. Width still encodes share, so motion adds direction and liveness without inventing a second value. There is no entrance choreography, no looping glow on healthy nodes, and no motion in the membership table.

The graph DOM is cached across the fleet view's per-second rebuild and re-appended, with pulse phase computed from `performance.now()` rather than CSS animation start time. That keeps the motion continuous while the rest of the view redraws. The loop stops when the graph is detached (node view), when the document is hidden, and when `prefers-reduced-motion` is set; reduced motion keeps the static dashes and the halo's state colour.

### The node view's time composition

The single-node view gains one visualization, not a dashboard of them: a stacked bar of mean dispatch wait, admission wait and inference run per executed request, with the cache-served share stated beside it. It is built from the model diagnostics the page already receives, and it answers the question the dashboard's own copy poses — whether the tail is the model or a queue.

Alternatives considered and rejected for now: a latency histogram (the percentile grid and event list already carry the distribution), a per-model share donut (the model table already carries rates), and session/capacity gauges (the existing meters cover them). A 3D or WebGL version of either was rejected for the same dependency and accessibility reasons as the graph.

### Operator action leads, and colour has one meaning

The fleet advice becomes a leading action block: the binding resource as an orange tag, the backend's sentence at display size, a button that opens the first node, and the phase/share behind that choice. A fleet with no supported action states that explicitly instead of hiding the block. Node and model advice reuse the labelled treatment.

Colour is a single mapping across the graph, load bar, badges and action: paper healthy, amber degraded, orange critical, grey/dashed lost, and an orange ring (not fill) for the first node to inspect. The graph's highlight moved from busiest to first node so the page points at the action, not just at the busiest member; the skew panel still names the busiest. A legend under the graph states the mapping, and labels/aria names carry the same information so nothing is colour-only.

A load distribution bar adds the precise share view the graph only approximates: one segment per measured node, width by share, fill by health, an orange stripe on the first node and a foot naming it. The old first-node button in the capacity block was removed to avoid two competing calls to action.

Alternatives rejected: a toast or a sticky banner (transient or obstructive for an operator surface), a coloured left border callout (the craft floor bans it), and a second "action" card grid (one action block is enough).

### The node leads with its action, and the graph previews traffic

Each node view renders its own action block before the pressure sections, using the same component as the fleet. A node with no advice states that no action is supported rather than leaving the advice buried in the compute block; the compute block no longer repeats it.

The graph's cached data also feeds a preview panel: pointer-enter or keyboard focus on a node populates a five-minute request-rate sparkline with current rate, share, p95 and health. The panel is cached with the graph, updated from the last snapshot, and cleared on leave after a short delay so reparenting during the per-second rebuild does not flicker it. No endpoint or new dependency is added; the history is already in each node's snapshot.

### Capture and site integration

`website/demos/sidekick.html` gains one simulated fleet capture, a caption that names it simulated and generator-sourced, and a link to the demo. The capture is made from the local demo page with the browser tooling, is deterministic, and joins the served set in `published-tree.py`. Link the live demo only after `just sandbox-deploy`; the capture and caption do not depend on it.

### Verification

- Go: the demo route returns the page only for GET `/demo.html`, the page carries the demo label and `noindex`, and `/` still serves the live page without the demo script.
- Browser: load the demo locally, confirm the fleet and node views, the 1m/5m toggle, no requests to `/api/*` or an EMB port, no console errors, and a readable narrow viewport.
- Site: `just website-ink http://localhost:8080 demos/sidekick.html` and `python3 website/tools/published-tree.py`; visually check the capture and caption.

## Risks / Trade-offs

- **A fake dashboard ships in an operational binary** → it lives at its own URL, labels every surface, and the live route never loads it. Removal is one route and two assets.
- **A screenshot of simulated numbers travels without its context** → the band is in the page and the caption is beside the capture; no simulated figure enters docs or benchmark material.
- **The generator drifts from `snapshot.go`** → the UI's missing-field path keeps it legible; the browser check exercises every panel; the generator is one file with the contract named in its header.
- **Rebuilding 12 nodes x 300 points per second is heavy on a phone** → histories are precomputed, the tick appends one point, and the narrow-viewport check is part of verification; reduce node count if it measured badly.
- **Capture ages as the UI changes** → same risk as the existing node/fleet captures; the caption states it is a demo and the live link is the primary artifact.
- **Twelve labels collide on a narrow ring** → fixed ring geometry, IP-only labels, a text summary, and the membership table; the 390px check is part of verification.
- **The graph reads as measured topology** → only hub-to-node spokes are drawn, the label states what size and colour encode, and the demo band still marks synthetic data.
- **Motion competes with reading or burns frames offscreen** → one pulse per spoke, phase from `performance.now()`, the loop stops when detached or hidden, and reduced motion keeps the graph static.
- **The phase bar overclaims attribution** → it appears only when model diagnostics carry per-run means, states the cached share, and reads unavailable otherwise.
- **Orange serves both critical health and the first node** → critical is a filled orange mark; the first node is an orange ring with a lane, and the legend, label and aria name distinguish them.
- **The action sentence drifts from the underlying evidence** → it is the backend's `advice` string verbatim; the tag and button come from the same `bindings`/`first_node` fields, and no client-side recommendation is added.
- **The traffic preview flickers as the graph is reparented each second** → hover state is held on the cached graph and cleared after a 400ms grace period; the capture and browser check exercise it across a tick.
- **A quiet node action block adds noise to every healthy node** → it is one short line with a neutral rule and no tag or button; the node's health remains in the title band.

## Migration Plan

1. Build and verify the demo locally.
2. Deploy the sandbox (`just sandbox-deploy`) so `/sidekick/demo.html` exists.
3. Capture and update the demos page, then deploy the site.
4. Rollback: remove the route and demo assets; the site capture remains valid as a labelled sample, and the link is removed with it.

## Open Questions

None.
