# gokit

Small, tested Go libraries shared by my projects. Each package stands on its own, as if it were its own
open-source library: no app code, no app-specific assumptions.

```
go get github.com/zeyrie/gokit@latest
```

| Package | What it does |
|---|---|
| [`clientip`](clientip) | Finds the real client IP of an HTTP request behind trusted proxies |
| [`clock`](clock) | The current time behind an interface, for deterministic tests |
| [`humamcp`](humamcp) | Serves a Huma API as an MCP server: every operation becomes a tool, run through the API's own handler |
| [`ids`](ids) | ID generation behind an interface, for deterministic tests |
| [`mail`](mail) | Transactional email through drivers: OpenShip, SMTP, or the log (development) |
| [`mdblock`](mdblock) | Splits Markdown into blocks (nested list items, table rows) and joins them back byte for byte; matches edited blocks to old ones |
| [`objectstore`](objectstore) | Files under string keys in S3 or any S3-compatible service, or in a local directory for development and tests; ranged reads, stat and upload checksums |
| [`order`](order) | Keys for an order that people choose: moving one item writes one key, and keys stay short as lists grow |
| [`page`](page) | Keyset pagination with opaque, sealed cursors |
| [`pgtest`](pgtest) | A fresh, fully migrated PostgreSQL database for every test |
| [`ratelimit`](ratelimit) | Limits per key with bounded memory and an injectable clock |
| [`secret`](secret) | Random secrets (tokens, emailed links, cookies) and the hashes to store |

## Versioning

Semver tags (`v0.x.y` until the APIs settle). Breaking changes bump the minor version while on `v0`, and are
listed in the tag message.

## Development

```
golangci-lint run ./...
PGTEST_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/postgres?sslmode=disable go test -race ./...
```

`pgtest` tests skip when `PGTEST_DATABASE_URL` isn't set. `objectstore` S3 tests skip without an S3 endpoint
(`OBJECTSTORE_TEST_ENDPOINT`, `OBJECTSTORE_TEST_BUCKET`, `OBJECTSTORE_TEST_ACCESS_KEY_ID`,
`OBJECTSTORE_TEST_SECRET_ACCESS_KEY`); its local driver runs the same conformance tests without one. Set
`OBJECTSTORE_TEST_VERIFIES_SHA256=false` for a service that accepts a signed SHA-256 without checking the content
against it, so the conformance tests skip the SHA-256 mismatch cases.

History: these packages started in Crowzex's `pkg/` and were moved here with their history.
