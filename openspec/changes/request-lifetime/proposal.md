# Proposal

## Why

Two inference paths ignore the admission deadline that `EMB` honors:

- A script's `emb.embed` calls `embedTexts(context.Background())`. `script_timeout` cannot interrupt a wait at the CPU gate and `admission_timeout` is skipped entirely, so a script can hold a request slot behind the gate far past both documented bounds. The scripted `emb.image.embed` path has the same gap.
- `EMB.IMG` / `EMB.IMGMULTI` thread no context at all (`embedImages` takes none), so an image command can wait at the gate without the admission deadline.

Separately, the comment on `admissionContext` claims it "lets work whose caller has gone away stop". It cannot: the context derives from `context.Background()`, and redcon exposes no per-connection request context. The docs already state the real contract — a deadline bounds the wait, not an admitted run — so the comment is the only thing that is wrong there.

## What Changes

- Scripted inference (text and image) runs under the command's admission context, so `admission_timeout` bounds its gate wait; the Lua wall-clock deadline still bounds VM execution.
- `embedImages` and its pair path accept and propagate the command context, so `EMB.IMG`/`EMB.IMGMULTI` honor `admission_timeout` like `EMB`.
- Correct the false comment. Do **not** add per-connection cancellation: the documented and Redis-faithful behavior is that an admitted run completes and only the waiter stops.
- Tests assert the gate wait ends with the admission deadline for both paths, and that a script cannot exceed it.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `script-eval`: scripted host inference is bounded by the command's admission deadline.
- `image-embeddings`: image inference honors the admission deadline.

## Impact

`internal/server/script.go`, `internal/server/image.go`, `internal/server/server.go` (comment only); tests in `internal/server`.
