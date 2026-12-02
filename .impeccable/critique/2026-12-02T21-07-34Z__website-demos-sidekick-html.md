---
target: the sidekick demo
total_score: 20
max_score: 40
na_heuristics: 
p0_count: 1
p1_count: 3
target_identity: "file:/Users/elcuervo/code/elcuervo/github/emb/website/demos/sidekick.html"
target_fingerprint: "sha256:319cdae75134415193048d4876f38aef4aee53fcab0727e259ae9aa282ca125d"
target_path: /Users/elcuervo/code/elcuervo/github/emb/website/demos/sidekick.html
timestamp: 2026-12-02T21-07-34Z
slug: website-demos-sidekick-html
---
# Critique — website/demos/sidekick.html

Method: dual-agent (A: CritiqueA · B: CritiqueB)

## Design Health Score

| # | Heuristic | Score | Key Issue |
|---|---|---:|---|
| 1 | Visibility of system status | 3/4 | No map or active-section marker on a 6,238px page |
| 2 | Match system / real world | 2/4 | Operator jargon and "browser commands" unexplained |
| 3 | User control and freedom | 2/4 | No TOC, anchors, image zoom, or copy control |
| 4 | Consistency and standards | 3/4 | Figure titles looked like links; mixed ledger casing |
| 5 | Error prevention | 2/4 | The security boundary was typographically silent |
| 6 | Recognition rather than recall | 2/4 | Five unannotated screenshots; repeated explanations |
| 7 | Flexibility and efficiency | 2/4 | TL;DR only; no section shortcuts |
| 8 | Aesthetic and minimalist design | 2/4 | Strong identity; five screenshots and repeated prose |
| 9 | Error recovery | 1/4 | No capture date; stale figures vs the live build |
| 10 | Help and documentation | 3/4 | Flags and links present; prerequisites and copy affordance absent |

Total: 20/40.

## Design specificity

Content is unmistakably emb: one-second pipeline, five-minute in-memory ring, 128-event snapshot, 4096 cap, 64 targets, `X-Frame-Options: DENY`, loopback warning. The form was the house demo template; the read-path claim was asserted in prose rather than drawn.

## Deterministic evidence

- CLI: 8 warnings after the hierarchy fix: 5 `cramped-padding` on `.block` sections, 2 `clipped-overflow-container` on html/body, 1 `wide-tracking` on the masthead tagline. All classified as false positives/acceptable exceptions: padding lives on `.block__body`; clipping is x-axis only; the tagline is a short uppercase wordmark.
- Browser overlay: `line-length` estimates were false positives (captions measured 58–64 characters); `cream-palette` is the documented paper token; `text-occlusion` at 390 came from a closed `<details>` menu.

## Priority issues

- P0 stale, illegible evidence: old build, 823px captures upscaled to 940, 1440px captures shrunk to 65%, mobile labels 2–5px.
- P1 body type collapsed: 13.6px mono at 1086, no step between label, caption and prose.
- P1 no map; 6,238px page, five figures in one stack, percentile caveat repeated three times.
- P1 security warning buried in the fourth paragraph of the last section.
- P2 fleet figures showed a state the live CTA could not produce.

## Copy review

Tells found: repeated "read-only" (4), retention (3), "never zero" (3), defensive negations, em-dash asides, an essayistic percentile opener, a forced prose list, and "browser commands"/"bands" jargon. Rewritten to state facts once, remove the dashes and closers, and turn the metric paragraph into a ledger.

## Implemented

- Fresh 2026-12-02 node and fleet captures, with capture stamps and full-size links.
- Authored read-path plate and latency-window plate.
- Membership data view rebuilt as an HTML table.
- Page map, 15–16px body copy, 18–22px section heads, 14px figure titles, security warning band, closing CTA.
- Removed the stale 2,000px still, three unused crops, and the duplicated WHY section. Page: 1,071 → 789 words, 6,238 → 5,516px at 1086.

Questions skipped: the requested improvements were implemented and verified.
