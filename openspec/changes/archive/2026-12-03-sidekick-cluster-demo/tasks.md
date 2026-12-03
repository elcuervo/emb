# Tasks

## 1. Demo surface

- [x] 1.1 Add `cmd/emb-sidekick/assets/demo.html`: the shipping shell plus a persistent demo band, a demo document title, a generator footer, and `noindex, nofollow`; add the two or three demo rules to `app.css`. Verify by loading the page without scripts (band and footer visible, no broken panel) and with scripts once 1.2 lands.
- [x] 1.2 Implement `cmd/emb-sidekick/assets/demo.js` as a fixed-seed generator that emits the `snapshot.go` shape for twelve nodes: node and model points/histories, five minutes of one-second samples, newest 128 events, event/model diagnostics, fleet history, headroom, saturation, skew, bindings, first node and advice. Verify its load-time self-check passes and that fleet `req_rate` equals the sum of node rates and displayed shares sum to the fleet rate.
- [x] 1.3 Add the one-second ticker and `start(receive)` to `demo.js`, appending one point per node and recomputing the fleet from members. Verify the demo advances once per second, the 1m/5m toggle changes the window, and reloading twice at the same elapsed second shows identical nodes, rates and histories.
- [x] 1.4 Make the demo's node drill-down and back-navigation exercise the existing node view with synthetic models, events and diagnostics. Verify every panel renders with values or an explicit `Unavailable`, and no panel is empty or throws.

## 2. Monitor wiring and isolation

- [x] 2.1 Serve `/demo.html` from `cmd/emb-sidekick/main.go` beside the existing root route. Verify GET returns the page, POST returns 405, and the route is absent from the live page's markup.
- [x] 2.2 Add the `window.sidekickDemo` seam to `app.js`: prefer `demo.start(receive)` over `fetch`/`EventSource` when present, and switch the connection status and chart-summary nouns to demo wording. Verify the demo shows `Demo · simulated measurements` and `simulated samples`, and that the live path still uses `api/snapshot`/`api/stream` when no demo source exists.
- [x] 2.3 Add Go coverage for the demo route and labelling: the page carries the demo band, footer and `noindex`, the root page does not load `demo.js`, and neither route gains a write path. Verify with `go test ./cmd/emb-sidekick/ -count=1` and `golangci-lint run ./cmd/emb-sidekick/`.

## 3. Site integration

- [x] 3.1 Capture the demo's fleet overview at the site's desktop width from a local monitor run, add it under `website/assets/img/`, and add the file to the served set in `website/tools/published-tree.py`. Verify the capture shows the persistent demo band and legible numbers.
- [x] 3.2 Add the simulated sample to `website/demos/sidekick.html`: the capture, a caption naming it simulated and generator-sourced, and a link to `https://cli.emb.is/sidekick/demo.html`. Verify with `just website-ink http://localhost:8080 demos/sidekick.html` and by checking the caption states the figures are not measurements.
- [x] 3.3 Update the gallery row and `docs/operations.md` to name the demo path and say it is simulated. Verify the documented URL matches the route and the docs do not present demo figures as measurements.
- [x] 3.4 Run `python3 website/tools/published-tree.py` and confirm the capture and page are served, the sitemap is unchanged (no new page), and no authoring file is published.

## 4. Integration verification

- [x] 4.1 Build and run the monitor locally, open `/demo.html` at desktop and 390px widths, and verify the fleet view, node drill-down, window toggle, keyboard focus, and no horizontal clipping.
- [x] 4.2 Confirm in the browser's network log that the demo issues no `/api/snapshot`, `/api/stream`, or EMB request, and that no simulated figure is presented with live or measured wording; confirm no console errors.
- [x] 4.3 Run `just test` and `just lint`, then `openspec validate "sidekick-cluster-demo"`; record the results with the change.

## Workflow follow-up

- Run `just sandbox-deploy` so `cli.emb.is/sidekick/demo.html` exists before the site links it.
- Deploy the site and verify the live demo link and the capture on the published page.
- Archive the change after review.

## 5. Node graph

- [x] 5.1 Add the fleet graph renderer to `app.js` and its rules to `app.css`: one mark per node on a ring around the fleet total, spoke width and mark size by request share, colour by health, busiest node highlighted, no peer edges, and a text summary. Verify one mark per membership row, shares matching the rows, and no horizontal overflow at 1440 and 390.
- [x] 5.2 Capture the node graph as `website/assets/img/sidekick-cluster-graph.png`, add it to `website/demos/sidekick.html` with a simulated caption and to the served set, and verify the caption still says simulated and the page still passes the ink probe and published-tree check.
- [x] 5.3 Verify the graph in a browser with reduced motion, no animation dependency, readable labels, and no console errors; run `node --check` and `go test ./cmd/emb-sidekick/ -count=1`.
- [x] 5.4 Capture the node composition as `website/assets/img/sidekick-node-time.png`, add it to `website/demos/sidekick.html` with a simulated caption and to the served set, and verify the image dimensions, ink probe and published-tree check.
- [x] 5.5 Capture the legend and load distribution as `website/assets/img/sidekick-load-distribution.png`, add it to the demos page with a simulated caption and to the served set, and verify dimensions, ink and published-tree.
- [x] 5.6 Capture the action panel as `website/assets/img/sidekick-action-panel.png`, add it to the demos page with a simulated caption and to the served set, and verify dimensions, ink and published-tree.
- [x] 5.7 Capture the simulated membership table as `website/assets/img/sidekick-membership-table.png` with the inspect-first row marker, add it to the demos page and served set, and verify dimensions, ink and published-tree.
- [x] 5.8 Capture the full simulated node view as `website/assets/img/sidekick-node-full.png`, add it to the demos page and served set, and verify dimensions, ink and published-tree.
- [x] 5.9 Capture the completed-requests table as `website/assets/img/sidekick-completed-requests.png`, add it to the demos page and served set, and verify dimensions, ink and published-tree.
- [x] 5.10 Capture the node action panel as `website/assets/img/sidekick-node-action.png`, add it to the demos page and served set, and verify dimensions, ink and published-tree.
- [x] 5.11 Capture the quiet node action as `website/assets/img/sidekick-node-action-quiet.png`, add it to the demos page and served set, and verify dimensions, ink and published-tree.

## 6. Motion and the node composition

- [x] 6.1 Cache the fleet graph across renders and animate one pulse per spoke from node to hub, with the busiest node's halo pulsing; stop when detached, hidden, or reduced motion. Verify the motion survives the one-second rebuild, stops on the node view and under reduced motion, and never blocks the static graph.
- [x] 6.2 Add the node view's time-composition bar and legend from model diagnostics, with the cached share beside it and an unavailable note when attribution is missing. Verify the controls of the hot, normal and unattributed cases.
- [x] 6.3 Verify in Chromium: motion on the fleet view, static graph under reduced motion, composition on a node, keyboard focus and no console errors; run `node --check`, `go test ./cmd/emb-sidekick/ -count=1`, and `openspec validate --strict`.

## 7. Graph drill-down

- [x] 7.1 Make each graph node a button that opens its node view from a pointer, Enter or Space, with a visible focus mark and an accessible name carrying state, rate and share. Verify pointer and keyboard activation reach the same node view as the membership row.
- [x] 7.2 Update the graph note, aria label and documentation to say the graph is interactive; verify no duplicate focus trap, focus returns usable after back, and the detector stays clean.

## 9. Operator action and colour semantics

- [x] 9.1 Replace the fleet advice line with a leading action block (resource tag, advice sentence, inspect-first button, quiet state) and give node/model advice the labelled treatment. Verify the binding, quiet and node-advice cases and keyboard activation of the button.
- [x] 9.2 Move the graph highlight to the first node, add the shared health legend and the load distribution bar, and align the membership health badges with the legend. Verify the first node stays paper-filled with an orange ring, lost nodes are grey/dashed, and the bar has one segment per measured node.
- [x] 9.3 Refresh the site captures and captions for the action block, first-node ring and load bar; document the mapping; verify impeccable detector, ink, published-tree, tests and `openspec validate --strict`.

## 10. Node action, traffic preview and models

- [x] 10.1 Add the node view's own action block before the pressure sections, reusing the fleet action component, and remove the duplicate advice from the compute block. Verify a node with advice and a quiet node, plus keyboard focus.
- [x] 10.2 Add the graph traffic preview on pointer-enter and keyboard focus: five-minute request-rate sparkline with rate, share, p95 and health, cleared on leave and refreshed across the one-second rebuild. Verify hover, focus, leave, a tick during hover, and 390px.
- [x] 10.3 Capture the loaded models section, refresh the graph and full-node captures for the preview and node action, update the site dimensions/captions, and verify detector, ink, published-tree, tests and `openspec validate --strict`.

## Verification

- `go test ./cmd/emb-sidekick/ -count=1` — ok, including the demo route/label/isolation test.
- `just lint` (`golangci-lint run ./...` then `go vet ./...`) — 0 issues.
- `just test` — all packages except `internal/registry`, which fails on the absent `models/minilm/model.onnx` in this worktree; unrelated to this change.
- `python3 website/tools/published-tree.py` — 76 served paths, sitemap unchanged, ok.
- `just website-ink http://localhost:18081 demos/sidekick.html` — PASS at 24 widths.
- `openspec validate "sidekick-cluster-demo" --strict` — valid.
- Browser (Chromium): `/demo.html` at 1440, 1086 and 390 widths shows the fleet and node views with no console errors, no `/api/*` or EMB requests, no horizontal overflow, and no "measured" wording; two generator loads produce identical values.
- Node graph: 12 marks for 12 rows, shares read from the same snapshot, busiest highlighted, no peer edges, compact labels and 380-unit viewBox below 640px; verified in Chromium at 1440 and 390 with no horizontal overflow or console errors.
- three.js rejected: the vendored module is 676 KiB and `emb-web-monitor` forbids a new dependency; the graph is inline SVG with text labels.
- Motion: the graph SVG is cached across the one-second rebuild; a packet travels node→hub on each lane, the hot lane's halo pulses, the loop stops offscreen (IntersectionObserver) and under reduced motion, and it resumes on return. Verified in Chromium: packet positions changed while visible, stayed fixed offscreen, remained static with `prefers-reduced-motion: reduce`, and no console errors.
- Node composition: dispatch/admit/run means weighted by model runs, cache-served share beside it; hot node shows 6% / 15% / 79%, a normal node 7% / 3% / 90%, and the no-attribution path renders the unavailable note. Mobile legend stacks to one column.
- Impeccable detector: 1280x800 and 390x844 both clean; `line-length` and `tiny-text` findings fixed (demo band constrained to 72ch at 12.3px, mobile product label at 11.25px).
- Composition capture: `sidekick-node-time.png` (1052x183) on the demos page, captioned simulated; published-tree 78 served, ink PASS. The orange node/lane is labelled busiest, and node fill is health, so it cannot read as selection.
- Graph drill-down: each node group is a `role="button"` with Enter/Space and pointer activation; mark, label, lane and a 48px touch circle all open the same node view; focus draws a 3px signal ring. Verified mark/label/lane taps and keyboard Enter in Chromium at 1440 and 390, with no console errors.
- Operator action: the fleet leads with a What to do block (resource tag, verbatim advice, Inspect first button, phase/share), the quiet state is implemented, and node/model advice uses the orange Suggested action chip. Button is 44px, opens the named node, and works from keyboard; verified in Chromium.
- Colour semantics: health badges are paper/amber/orange/dashed, the graph's first node is a paper fill with an orange ring and lane, and the legend states Healthy / Degraded / Critical / Lost / Inspect first. The load bar draws one segment per measured node, fill by health, orange stripe and foot naming the first node.
- Site: cluster capture refreshed with the action panel (1086x1050), graph capture refreshed for inspect-first (1052x710), captions/alt updated; published-tree 78 served, ink PASS.
- Load distribution capture: `sidekick-load-distribution.png` (1052x175) includes the colour legend, 12 segments and the orange inspect-first stripe/foot; site page caption updated, published-tree 79 served, ink PASS.
- Action capture: `sidekick-action-panel.png` (1315x253 at the browser's device scale) shows the resource tag, verbatim advice, inspect button and phase/tail share; site figure 940x182, published-tree 80 served, ink PASS.
- Membership capture: `sidekick-membership-table.png` (1052x1055) with 12 rows and the orange Inspect first marker on 10.0.20.19; site figure 940x942, published-tree 81 served, ink PASS.
- Full node capture: `sidekick-node-full.png` (1086x4137, 388 KB) shows the complete node view for 10.0.20.19; site figure 940x3574, published-tree 82 served, ink PASS.
- Completed requests capture: `sidekick-completed-requests.png` (1052x485) shows newest 8 of 128 with no payloads; site figure 940x434, published-tree 83 served, ink PASS.
- Node action: each node view now leads with What to do (resource tag, advice, headroom/timeouts/p95 facts) or the quiet No action block; the duplicate advice under Compute budget was removed. Verified hot and quiet nodes.
- Traffic preview: hovering or focusing a graph node shows a five-minute request-rate sparkline with rate, share, p95 and health; it survives the one-second rebuild, clears on leave, works at 390px, and no console errors.
- Loaded models capture: `sidekick-loaded-models.png` (1052x270) on the demos page; graph capture refreshed with the live preview (1052x834) and full node capture refreshed with its action block (1086x4299); dimensions and captions updated in the page.
- Hover stability: the traffic preview always renders the same head/spark/facts rows, with a 42px head reserve; measured at 1440 and 390, the peek stays 135px and the legend, load bar and document height keep their absolute positions between idle and hover. Graph capture refreshed to 1052x857.
- Node action capture: `sidekick-node-action.png` (1052x174) shows the node's CPU BUDGET tag, advice and headroom/timeouts/p95 facts; site figure 940x157, published-tree 85 served, ink PASS.
- Quiet node action capture: `sidekick-node-action-quiet.png` (1052x111) states no action from current evidence; site figure 940x99, published-tree 86 served, ink PASS.
