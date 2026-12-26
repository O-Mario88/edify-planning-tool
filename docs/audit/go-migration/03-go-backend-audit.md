# 3. Go backend audit

## What exists

| | |
|---|--:|
| Internal packages | 250 |
| Lines of Go, tests apart | about 455,800 |
| Test functions | about 2,190 |
| Files of tests against a real database | 258 |
| gRPC services and calls | 33 and 209 |
| Scheduled jobs | 41 |
| Database permission files | 56 |

One gateway serves both apps. A scheduler runs the timed jobs, and one copy of it holds a lease so no job runs twice. A front door and a country host run separate copies for separate countries ([06](06-country-sharding.md)).

## What was checked

- **Pages and saves.** Every old address ([02](02-feature-migration-matrix.md)). With the gateway's old-backend address empty, all of them are answered by Go.
- **Saves.** The database session starts read-only and opens for writing only inside a named transaction. A guard test lists every statement that may write, so a new one cannot slip in.
- **Permissions in the database.** The gateway signs in as a role that owns nothing and may read or change named columns only.
- **Records of who did what.** Each save writes its audit line in the same transaction. After the server was killed mid-save, no kept save lacked one.
- **Pressing twice.** Each money action was pressed many times at once and happened once.
- **Imports and exports.** Six kinds of import, each with its refusals. Every export opens and carries "About this file". Lists of schools carry the School ID.

## Checks run

`gofmt`, `go vet`, `golangci-lint`, unit tests, database tests, the race detector, `govulncheck` and the protocol compatibility check run on every push. The results of the last push are on pull request 339.

## Left as it is

- `internal/fieldops` and its database file are not used by any page. They were kept: removing them changes no behaviour and can wait until after launch.
- The table `analytics_report_delivery` has no reader or writer in Go.
- Changing a performance target after approval does not adjust its Core and Client parts. The old app does the same.
