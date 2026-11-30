# Tasks

## 1. Make the version bump complete

- [x] 1.1 Add a root `CHANGELOG.md` with the current release entry, and verify it links from the README.
- [x] 1.2 Make `just version` update the gem changelog's top entry alongside `VERSION`, and verify a dry run changes both.
- [x] 1.3 Bring `gems/emb/CHANGELOG.md` to `0.5.0.pre1`, and verify it matches `VERSION`.

## 2. Fix publication semantics

- [x] 2.1 Enable generated release notes on every asset upload, and verify a `workflow_dispatch` run produces notes.
- [x] 2.2 Detect pre-release tags and skip the Docker `latest` tag for them, and verify a pre-release tag leaves `latest` unchanged.
- [x] 2.3 Make `gem push` skip an already-published version and add a release `concurrency:` group; verify a re-run of the workflow succeeds.

## 3. Harden the gem payload

- [x] 3.1 Ship `LICENSE` in `gems/emb-server`, and verify `gem contents` lists it.
- [x] 3.2 Add `aarch64-linux` to both lockfiles, and verify `bundle install` resolves.
- [x] 3.3 Install the built `emb-server` gem and run its launcher against the minilm fixture before `gem push`; verify the launcher starts.
- [x] 3.4 Run `bundle exec rubocop` in CI for both gems, and verify a style violation fails the job.

## Workflow follow-up

- Archive the change after the next release is published and its notes and gems are verified.
