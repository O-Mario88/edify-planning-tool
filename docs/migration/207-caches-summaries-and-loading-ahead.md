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
