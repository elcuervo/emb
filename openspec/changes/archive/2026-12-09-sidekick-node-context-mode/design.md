# Design

## Context

See `proposal.md` for motivation and `specs/emb-web-monitor/spec.md` for the new requirements. The monitor is a single-page, dependency-free browser app (`cmd/emb-sidekick/assets/app.js` + `app.css`) rebuilt from one snapshot on every update. `render()` chooses `view = 'fleet' | 'node'`; `fleetView()` and `nodeView()` reuse the same hero, title band, metric line and action block, and the page has no view state outside its JavaScript variables. Snapshot data is fixed: node history carries rates, errors, CPU, memory, cache, connections and in-flight counts, but not percentiles or health; fleet history carries aggregates, headroom, waiters, sessions and skew; percentiles and signals exist only on the latest node snapshot.

Constraints: no new runtime dependency, no external assets, no backend change, and the existing colour grammar (paper healthy, amber degraded, orange critical or first, grey/dashed lost) must keep one meaning.

## Goals / Non-Goals

**Goals:**

- Make the node view unmistakably a node view in a multi-node fleet without changing health semantics.
- Turn the already-served snapshot into a cluster health story: composition, per-node summaries, p95 comparison, pressure series.
- Keep single-node configurations free of fleet chrome.
- Preserve keyboard, screen-reader and reduced-motion behaviour.

**Non-Goals:**

- No mini-map, no health-over-time matrix, no per-node p95 history.
- No Go or snapshot-shape changes, no new browser requests or assets.
- No charting library, canvas renderer or client-side routing.
- No changes to advice, sampling, retention or the demo's synthetic data.

## Decisions

### View state on the document element, applied by CSS

`render()` sets `document.body.dataset.view = view` and `document.body.dataset.cluster = nodes.length > 1`. CSS scopes the cluster node treatment to the sticky panel under `[data-view="node"][data-cluster="true"]`; `main` keeps the fleet surface and full width.

Alternatives: a hash route (adds history behaviour and state restoration the monitor does not need); duplicating the shell (the whole page is rebuilt per snapshot, so the shell would be recreated anyway); setting inline styles (loses the single stylesheet).

The mode treatment applies only to the panel. The demo band, masthead, toolbar and footer keep their contrast, and the page is not inset or tinted.

### Node cockpit is content, not a separate shell

- `renderNavigation()` renders a breadcrumb when in a cluster: a `← Fleet overview` back control, a separator, and the current `NODE n OF m`. It stays in the existing toolbar so it is reachable before scrolling; `aria-current="page"` marks the node.
- `nodeView()` begins with a sticky node panel: an orange `NODE VIEW` header band carrying `NODE n OF m`, followed by the name, health, request share, p95, freshness, the node's full signal list, and a second `← Fleet overview` control. The panel is shown in every node view; the orange header, breadcrumb and fleet return are cluster-only.
- The document title names the node in a cluster, and the existing title band follows the panel; the H1 remains the node name so the page title and in-page identity agree.

Rationale: the context must re-render with the snapshot like everything else. A sticky separate shell would need update plumbing outside `render()` and would duplicate the identity that already lives in the snapshot.

### Health encoding reuses the existing helpers

New visuals use `severity()`, `pressureTone()`, `badge()`, `meterRow()` and `chart()` rather than new scales. Marks use `data-health` / `data-tone`. The node-mode header deliberately uses the signal orange, but only as a `NODE VIEW` band carrying `NODE n OF m`; it is mode chrome, not a health mark, and the label carries the meaning. The health legend remains health-only, and no status relies on colour alone: counts, labels and accessible names state it.

Alternatives: a new node-mode accent (adds a palette colour the design system does not have); leaving mode to surface and rail alone (too subtle, the reported problem); per-node traffic-light gradients (would imply thresholds the data does not define).

### Visual inventory and data sources

| Visual | Source |
|---|---|
| Health composition ribbon | `nodes[].health`, `state` |
| Per-node health summaries (sparkline, p95, CPU, cache, errors, age) | `nodes[]`, `node.history`, `node.point`, `last_ok` |
| p95 by node against fleet p95 | `node.p95_us`, `fleet.p95_us` |
| Error rate, in-flight, admission waiters, sessions busy/total series | `fleet.history` |
| Share history (busiest nodes + remainder) | `node.history[].req_rate`, `fleet.req_rate` |
| Node signal list | `node.signals`, `node.reason` |
| Latency band and executed counterparts | `node.p50/p95/p99`, `diagnostics.uncached_*` |
| Node-versus-fleet bars | node values + `snapshot.nodes` |
| CPU-budget, admission queue, cache-occupancy meters | `node.diagnostics` |

Values the snapshot does not carry are labelled unavailable; no series is derived from a different field.

### Bounded rendering for the supported fleet size

The monitor supports up to 64 nodes and 300 retained samples. Sparklines in health summaries are decimated to roughly 60 points; the share history draws the eight busiest nodes plus an explicit remainder; no per-datapoint event listeners or per-tile animation are added. Fleet tiles are CSS grid cells that wrap, avoiding a wide fixed table at narrow widths. Existing fleet charts already render 300 points, so the added cost is bounded by the number of tiles, not by points times interactions.

Alternative: canvas (faster at scale, but duplicates the SVG helpers and breaks text alternatives); virtualization (unneeded at 64 nodes).

### Verification surface

The 12-node demo (`/demo.html`) is the primary visual check because it exercises the cluster path deterministically; a two-node live run confirms the same code against real snapshots, and a single-node run confirms no fleet chrome. The stale node screenshot in `docs/operations.md` is regenerated after the layout settles.

## Risks / Trade-offs

- **Full-DOM rebuild at 1 Hz gets heavier** → cap summary sparklines and share history; add no per-point interactivity; keep tiles simple SVG paths.
- **The orange mode header adds a second use of the signal colour** → keep it a labelled `NODE VIEW` band with the member position, never colour-only; leave the health legend health-only; a review checks that no health mark borrows the header style.
- **The sticky panel could crowd short screens** → the panel wraps like the existing title band and becomes static under 640 px; the member table remains the text fallback.
- **Node history lacks percentiles, so latency trends cannot be drawn** → only the current percentile band is drawn; the design explicitly defers per-node p95 history to a future backend field.
- **Demo and live pages can drift** → both load the same `app.js`; the demo's only difference is its data source and band, both already handled by `demoMode`.
- **No JavaScript test harness** → verification is browser-based on both pages plus the existing Go asset-serving tests; no new test runner is introduced.

## Migration Plan

Rebuild and redeploy the sidekick binary (assets are embedded). No data or configuration migration. Rollback is reverting the two asset files; snapshots and endpoints are unchanged.

## Open Questions

None. The mini-map, health-over-time matrix and per-node percentile history are explicitly deferred.
