# 1. Executive audit

Audit of the Go, web and phone app on `feature/edify-go-rn-migration`, done on 2026-12-26. Everything ran on local test databases with made-up data. Production was never connected to, read or changed.

## Verdict: AMBER

The app works end to end without the old backend, and no serious defect found is still open. It is not ready to replace the live app, because some of the proof this brief asks for cannot be made here: a run on an approved copy of Uganda's real data, real phones, and the real server size. Without the kept copies of doc 207, speed also falls short with 250 or more people working at the same moment on the test machine; with them no request failed at 1,000, on 41 test accounts.

| What was asked | What was found |
|---|---|
| Does every feature work in Go? | 983 old addresses checked: 919 proven, 64 replaced on purpose by another page, none missing ([02](02-feature-migration-matrix.md)) |
| Does it need the old backend? | No. The whole server test suite, the browser sweep and the journeys run with it switched off ([14](14-legacy-retirement.md)) |
| Can one country see another's data? | No case found in 30 country pairs ([06](06-country-sharding.md)) |
| Is the money right? | No difference and no double payment found in the test records ([09](09-financial-reconciliation.md)) |
| Do the 25 journeys pass? | Each has a passing server test; most were not walked by hand on both apps ([16](16-end-to-end-results.md)) |
| Is it fast? | For one person every page opens in 0.2 to 0.6 seconds. At 250 people on one small machine, 1% of requests fail and p95 is 15.6 seconds ([11](11-performance-benchmarks.md)) |
| Does it recover? | 7 of 7 failure rehearsals passed, on one machine ([12](12-reliability-recovery.md)) |
| Is production untouched? | Yes ([15](15-uganda-data-protection.md)) |

## Defects

137 were recorded: 129 fixed and checked again, 8 open. No P0 or P1 is open. The full list is in [13](13-defect-register.md).

The owner settled the two open money rules on 2026-12-26, and both are built and tested:

1. Under-spending that is explained with no money returned is cleared by the accountant, once the lead has agreed.
2. An invoice whose work was cancelled is voided by the accountant, with a reason the partner sees.

## What stands between here and GREEN

1. A rehearsal on an approved, isolated copy of Uganda's database, with counts and money compared before and after. The owner asked for it on 2026-12-26. It is ready (`platform/tools/audit/rehearse_copy.sh`) and was practised on made-up data; it waits for the copy.
2. The phone app on a real Android phone and a real iPhone. It has been tried on simulators of both ([10](10-web-mobile-audit.md)).
3. A load test on the intended servers. The caching work that follows this audit aims at the shortfall.
4. The owner's approval of the addition to `money_desk_roles.sql` made for the two money rules. The owner approved the other files named in [17](17-production-readiness.md) on 2026-12-26.
