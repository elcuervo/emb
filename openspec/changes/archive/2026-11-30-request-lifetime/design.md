# Design

## Context

See `proposal.md` — Why. Constraints:

- Host bindings are built before `runProto` creates the Lua state, so they cannot read `ls.Context()` at binding time.
- `script.Hosts.Run`/`Embed` are plain closures with ~25 test call sites; changing their signatures is churn for no behavior.
- `onnx.RunContext` falls back to blocking `Run`; only the CPU-gate wait observes a deadline. This matches the documented contract ("a deadline does not interrupt a run that has already been admitted").
- redcon runs the handler inline and exposes no per-connection request context.

## Goals / Non-Goals

**Goals:** both missing command paths get the same admission deadline `EMB` has, with no new API surface.

**Non-Goals:** cancelling an admitted run, per-connection cancellation, and changing the Lua deadline.

## Decisions

**Capture the command's admission context in the server's host bindings.** `handleEVAL`/`handleEVALSHA` create the context with the existing `admissionContext()` and pass it into the function that builds `script.Hosts`; the `Embed`/`Run`/image closures use it. Alternative rejected: adding `ctx` to `Hosts.Run`/`Embed` — same result, ~25 call sites, and the binding captures one context per command anyway. Alternative rejected: use `ls.Context()` — that carries `script_timeout` (30 s default), so the gate wait would be bounded by the wrong knob.

**Thread the command context through the image path.** `embedImages` and `processIMGMultiPair` take a `context.Context`; handlers use `admissionContext()`. Alternative rejected: a server-wide inference timeout — it would cut runs that are legitimately slow after admission.

**Thread the context into the named-session path.** The scripted host API binds `ScriptResources.RunNamed`/`ImageResources.Embed`, and both end at `budgetedNamedSession.RunNamedAdmitted`, which waits at the gate with `context.Background()`. Those internal signatures gain a leading `context.Context` (`ScriptResources.RunNamed`, `ImageResources.RunNamed`/`runTimed`/`Embed`, `runNamedAdmitted`, `budgetedNamedSession.RunNamedAdmitted`); `onnx.NamedSession` is unchanged and `RunNamed` stays as the background wrapper that satisfies it. Alternative rejected: parallel `*Context` methods — two APIs for one behavior.

**Document the disconnect behavior; do not implement it.** The comment claims abandoned clients stop their work; the documented contract says an admitted run completes, and redcon provides no per-connection signal without new plumbing. Correcting the comment is the smallest truthful change. If cancellation is ever wanted, it belongs in a separate change with a connection-scoped context.

## Risks / Trade-offs

- [Each command now allocates a timeout context] → measured 172 ns and 4 allocations per `WithTimeout`, against ≥10 ms of image preprocessing or millisecond-scale inference (≤0.002%).
- [A scripted run may still occupy a slot for the full `script_timeout` after admission] → unchanged and documented; the deadline now bounds the *wait*, which is what `admission_timeout` promises.
- [Binding closures now carry a context] → one capture per command, same lifetime as the evaluation; no retention risk.

## Migration Plan

Behavior change only under saturation: scripted and image requests can now reply `ERR busy: admission timed out` where they previously waited. Documented in `docs/configuration.md`'s admission paragraph.
