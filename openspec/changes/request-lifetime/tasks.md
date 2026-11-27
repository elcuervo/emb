# Tasks

## 1. Scripted inference uses the command context

- [x] 1.1 Build `admissionContext()` in the `EMB.EVAL`/`EMB.EVSHA` handlers and pass it into the host-binding builder so `emb.embed`, `emb.run`, and the scripted image embed use it; verify with a gate-saturation test that the wait ends at `admission_timeout` (`go test ./internal/server/ -run 'Script.*Admission'`)
- [x] 1.2 Verify an admitted scripted run still completes after the deadline and that `script_timeout` still aborts a VM loop (`go test ./internal/server/ -run 'Script'`)

## 2. Image commands use the command context

- [x] 2.1 Thread `context.Context` through `embedImages`/`processIMGMultiPair` and pass `admissionContext()` from the `EMB.IMG`/`EMB.IMGMULTI` handlers (and the scripted image path); verify `EMB.IMG` replies `ERR busy: admission timed out` under saturation (`go test ./internal/server/ -run 'IMG.*Admission'`)
- [x] 2.2 Verify existing image tests still pass with `go test ./internal/server/ -run 'IMG|Image'`

## 3. Truthful documentation

- [x] 3.1 Replace the false "caller has gone away" comment on `admissionContext` with the documented contract (bounds the wait; admitted runs complete) and verify no comment or doc still claims disconnect cancellation (`grep -rn 'gone away' internal docs`)

## 4. Integration

- [x] 4.1 Run `go test ./internal/server/ -count=1` inside `nix develop` and verify the admission, script, and image suites pass together
