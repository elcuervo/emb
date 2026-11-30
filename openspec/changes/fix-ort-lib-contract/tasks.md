# Tasks

## 1. Accept the documented flag shape

- [x] 1.1 Expand a directory `-ort-lib` to the platform's candidate names through the injected stat seam; verify a unit test with a fake stat resolves the first candidate and that a file path is used unchanged.
- [x] 1.2 Make the failure for a directory with no candidate name the directory and the names tried; verify the test asserts the message.

## 2. Deterministic search order

- [x] 2.1 Emit executable-directory candidates before the bare sonames in `libraryCandidates`; verify the table tests for linux and darwin pin the new order and that the "linux adds the executable directory" case still matches the implementation.
- [x] 2.2 Update the probe-order sentence in `docs/operations.md` and the `AGENTS.md` note; verify both describe co-located-first and `-ort-lib` as the override.

## 3. Release check

- [x] 3.1 Confirm the release verification already requires the bundled runtime (it moves `libonnxruntime.so*` away and expects startup to fail); verify the step still passes with the reordered probe by running it against the local tarball build.
