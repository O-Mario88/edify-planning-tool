# 14. The old backend

## Needed for daily work: no

The server test suite, the 25 journeys, both sweeps and the load tests ran with the old backend absent: its address is empty and the server says so when it starts. The suite also ran with Python absent.

## What still belongs to the old app

| | Why |
|---|---|
| Django's `/admin/*` screens | A tool for developers. No role uses it |
| Two help-article actions and the notification test button | Left on purpose (`docs/migration/190-save-ledger.md`) |
| `manage.py` commands for set-up, such as grouping sub-regions | Run once by hand at launch |
| Sealing the last audit lines | Run once before the old app stops |

## Retired or replaced

64 old addresses are answered by another page ([02](02-feature-migration-matrix.md)). Links to them inside the app were changed, and old bookmarks are led to the new page.

## Not removed, and why

- **The old app itself, its templates and its migrations.** It serves Uganda today and is the way back. It goes only after the switch has been approved, made and lived with.
- **`internal/fieldops`, the table `analytics_report_delivery` and five unused Python functions.** Harmless. Listed so they are not forgotten.

## Tests of the old app

12 of its tests fail on this branch. The same 12 fail on the branch this work started from. They check the old pages' design rules, not data.

## Weaknesses in libraries

GitHub reports 98 for the repository's main branch, most in the old app's packages. The Go server and the web app have none known on the checks that run on every push. The phone app has seven rated moderate; their fix needs newer major versions of its building tools, so they were left for a planned upgrade.
