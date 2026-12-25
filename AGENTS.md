# AGENTS.md — guidance for AI agents working on gokit

gokit is a set of standalone Go libraries used by several of the owner's projects (Crowzex, Quiver, …). A change
here can break every project that imports it, so it is held to library standards.

## Rules

- **Each package is a library on its own.** No imports of any app (`github.com/zeyrie/crowzex/...`,
  `github.com/zeyrie/quiver/...`), and no app-specific names, defaults or assumptions.
- **Public API changes are deliberate.** Prefer additive changes. A breaking change needs a reason in the PR,
  a minor version bump while on `v0`, and a note in the tag message. Update the README table when a package is
  added or its purpose changes.
- **Every exported identifier has a doc comment.** Each package has a package comment and at least one
  runnable `Example` where it helps.
- **Tests are required**, with the race detector. Database tests use `pgtest` and skip when
  `PGTEST_DATABASE_URL` is unset. No network calls to real services in tests.
- **No secrets** in code, tests or examples: use `example.com` addresses and generated fake keys.
- **Few dependencies.** A new dependency needs a reason in the PR.
- `golangci-lint run ./...` must be clean.

## Workflow

- Changes come as **pull requests**, reviewed by another agent before merging. Projects ask for what they need
  in a PR rather than copying code.
- After merging, tag a release (`vX.Y.Z`) and update the projects that need it with
  `go get github.com/zeyrie/gokit@vX.Y.Z`.
