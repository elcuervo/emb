# Tasks

## 1. Contain request panics

- [x] 1.1 Recover panics at the dispatch boundary, reply with an error, and record the panic with command and model context; verify a panicking handler test keeps the server serving a later request.
- [x] 1.2 Add the telemetry event and verify the panic test asserts it was recorded.

## 2. Stop compiling under the map lock

- [x] 2.1 Compile Lua outside the cache lock with per-key single-flight, and verify a concurrent-compile test where many unique scripts all compile and a repeated SHA is served from cache.
- [x] 2.2 Bound the in-flight compile map and clean it up, and verify no entry remains after the test.

## 3. Make every close path wait

- [x] 3.1 Make `Server.Close` wait for active work with the shutdown timeout, and verify a close-during-request test returns a normal reply or a shutdown error.
- [x] 3.2 Verify repeated `Close` does not double-release resources.
- [x] 3.3 Document the `Close` contract in godoc, and verify the doc matches the test.

## Workflow follow-up

- Archive the change after the fault-containment tests run under `-race`.
