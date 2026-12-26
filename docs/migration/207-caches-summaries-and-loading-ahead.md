# Caches, ready-made summaries and loading ahead

The speed plan of 26 December 2026, as it was built. Nothing here is in
production. The measurements at the end are of made-up data on one small
machine; the plan's own targets remain targets until they are measured on
servers like production's.

## The five layers

| Layer | What it is | Where |
|---|---|---|
| 1 | The web keeps an opened page for 30 seconds and loads the likely next ones ahead. The phone keeps the last answer of each page, for the person and country it was given to, for up to 3 days | `platform/web/src/lib/loadAhead.ts`, `platform/mobile/src/offline/keptAnswers.ts` |
| 2 | The gateway's memory, 128 MB at most | `internal/readcache/memory.go` |
| 3 | Redis, shared by the country's gateways | `internal/readcache/shared.go` |
| 4 | Ready-made summaries in the country's own database | `internal/readcache/summaries.go`, `platform/deploy/db/summary_roles.sql` |
| 5 | The country's PostgreSQL | |

Each country has its own database, application and Redis (doc 203). A key
begins with the country, then the financial year and the person; the rest is a
hash of everything the sign-in read about the person on this very request
(roles, appointment, standing, country), the page, its filters, the release
and the day. A right that changes is another key.

## When a copy stops being used

A copy is not trusted for its age. The gateway notes which tables each page
was read from, and every save raises a count for the tables it changed. A copy
is used while none of its tables has changed since.

- A save through the app raises the count before it answers.
- A write made around the app is announced by the database
  (`change_feed_roles.sql`). This is the change data capture of the plan; it
  uses PostgreSQL's own notices and needs no replication slot.
- The person who saved never sees the page as it was before. Others may see a
  page of figures as it was at most 10 to 30 seconds ago, by the page, while it
  is made anew.
- If Redis cannot be reached, no copy is used. The database's own summaries
  still are, because the database itself says whether each one stands.

**Never kept:** money, approvals, checking queues, leave, loans, EdTech,
accounts and settings, and everything a save decides from. They read the
database each time (`policy.go`, `TestMoneyApprovalsAndRightsAreNeverKept`).

## Ready-made summaries

The plan names sixteen summary tables. This is one table,
`gateway_summaries.summary`, whose `name` column carries the plan's names. It
is filled by the pages' own questions, not by a second set of rules that would
have to be kept in step with the first.

- Every save writes the names of the tables it changed into
  `gateway_changes.log`, in its own transaction. A summary remembers the
  database snapshot it was worked out in, and stands while no save outside it
  has touched its tables. A save under way while the figures were counted
  makes it fall.
- After a change, the summaries in use are worked out again behind the
  readers, for at most a twentieth of the time.
- Filled: dashboard, planning, execution, staff planning, team performance,
  school, cluster, district, training coverage, priorities, SSA, core schools
  and partners.
- **Left live on purpose:** loans, EdTech (it holds loans and pledges) and
  budget. The plan also says that money is always read as it stands.
- Emptying both tables is always safe. After restoring part of a backup into
  the same database, empty `gateway_summaries.summary`.

## Loading ahead

After the home page, the gateway prepares the pages the person usually opens
next, only while fewer than half its connections are in use. The web loads a
page when a link is pointed at or touched, and not on a slow or data-saving
connection. The phone loads its bottom-bar pages ahead on Wi-Fi alone.

## Settings

| Setting | What it does |
|---|---|
| `EDIFY_PAGE_CACHE` | `off` switches it all off. `memory` is for a single process without Redis. Unset: on when Redis is set and the older application is not |
| `EDIFY_PREPARE_PAGES_AT` | The local time at which pages are made ready before the working day |
| `EDIFY_METRICS_TOKEN` | Lets Prometheus read `/metrics` |

## Awaiting the owner's approval for production

`change_feed_roles.sql` and `summary_roles.sql` are new. Each adds one trigger
to each table and changes no existing row.

## Measured, 2026-12-26

Made-up data, 42,700 schools, one 4-core machine holding the app, the
database, Redis and the load itself. Each run is 60 seconds with an average
pause of 8 seconds between pages. Times are for every page together.

| People at once | Copies off: median / p95, failed | Copies on: median / p95, failed |
|---|---|---|
| 50 | 83 / 563 ms, 0 of 377 | 7 / 185 ms, 0 of 372 |
| 100 | 84 / 640 ms, 0 of 736 | 4 / 135 ms, 0 of 729 |
| 250 | 1,811 / 10,911 ms, 4 of 1,396 | 3 / 97 ms, 0 of 1,855 |
| 500 | 6,850 / 29,699 ms, 91 of 1,886 | 3 / 101 ms, 0 of 3,762 |
| 1,000 | 23,065 / 30,001 ms, 878 of 2,572 | 2 / 100 ms, 0 of 7,549 |

**Read these with care.** The test data has 41 accounts, so 1,000 people are
41 accounts working many times over and share each other's copies. A thousand
different people would open more pages for the first time.

| Proposed target | Result |
|---|---|
| Redis median 1 ms, p95 3 ms | 0.12 and 0.45 ms at 1,000 people. Met |
| Dashboard hit rate 90%, reference 95% | 94.6% of all pages. Not split by kind |
| Warm answer p95 20 ms | Not shown: the p95 above includes first openings |
| Warm dashboard p95 300 ms | Met by four of the five dashboards measured. A Program Lead's is 4 ms at the median and 2.2 s at p95 |
| Database question p95 50 ms, page change p95 100 ms, no freezes | Not measured |

- **Slowest pages, nothing kept:** 1.4 to 2.1 s. After a restart, 0.4 to 1.1 s
  from the ready-made summaries. After a save elsewhere, 11 to 23 ms.
- **Cost to a save:** 0.13 to 0.23 ms for writing the change log.
- **Redis stopped and started again, emptied four times, and full,** each with
  250 people working for 40 seconds: no request failed in about 4,700. Pages
  were slower while Redis was away (p95 3.7 s, and up to 17 s for a Program
  Lead's dashboard).
- **Signing in at the same moment,** each from an own address: 50 people in 3
  seconds, 200 in 8, none refused. Nearly all of it is the password check.
  The existing limit of 10 sign-ins a minute from one address stands, so an
  office behind one address is held to it.

**A fault this found.** In the first run with copies on, 135 of 142 My Plan
requests failed. A kept answer took its column names after the last row, when
the connection could already be answering somebody else. Go's race detector
points at that line in the old code and at nothing in the new. The failure
itself was not seen again in four more runs of the old code, so the link
between the two is likely, not proven.

## Not done, or different from the plan

- One summary table instead of sixteen. Loans, EdTech and budget stay live.
- Changes are followed by triggers in each save's own transaction, not by a
  replication slot.
- Two of the five set-ups were compared (off and on), up to 1,000 people and
  42,700 schools. The tiers from 50,000 schools up need larger machines.
- Not tested: a country database failing over, several bulk uploads at once,
  delayed changes, slow mobile networks and the change of financial year.
- The web keeps no pages on the device, and the phone cannot search the whole
  school directory without a connection.
