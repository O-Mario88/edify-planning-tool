# Edify Global | Country sharding and Uganda continuity plan

**Decision proposed for feature/edify-go-rn-migration**  
Reviewed at 100cd3fff47109420cb1e88c3bbaa93424015ec9. This document authorizes no deployment, production connection, backfill, publication, replication slot, migration or traffic change. Deployment topology and live performance remain unverified.

## 1. Decision and first rollout

Give every country an immutable registry ID, a country-specific operational database and an explicit mapping to a PostgreSQL cluster. Keep one Go application and shared mobile and web clients. Use UG as the initial program for verified legacy Uganda accounts. A country staff member has one active country, selected automatically by the server. Missing ownership never implies Uganda.

**Keep Uganda in place.** Leave the existing Uganda application serving its existing database through the entire new-country pilot. Do not point a new gateway or worker to that database. Reserve UG in the routing directory as legacy-managed, with no runnable destination in new environments. If an eventual review finds the existing Uganda database is country-exclusive and compatible, retain it as the Uganda data store behind the authorized Uganda service. Changing applications and physically moving Uganda are separate decisions. Neither is a prerequisite to pilot Rwanda.

| Code | Program | Proposed operational destination | Activation |
|---|---|---|---|
| UG | Uganda | Existing system, isolated restored copy for development | Preserve existing access |
| RW | Rwanda | edify_rw | Proposed first pilot after validation |
| KE | Kenya | edify_ke | Separate readiness review |
| ET | Ethiopia | edify_et | Separate readiness review |
| TZ | Tanzania | edify_tz | Create registry entry in draft |
| MW | Malawi | edify_mw | Create registry entry in draft |

Pilot selection is a recommendation. None of these names asserts a live database exists. Register future countries through configuration. Set each country's organizational region explicitly. Country staff in Malawi must never gain other program access because of region grouping.

## 2. What the migration branch already provides

| Evidence in this branch | Consequence |
|---|---|
| [Multi-country decisions](80-multi-country-phase-0.md), especially sections 4, 8, 15 and 23 | The original shared database design anticipates per-country databases. Preserve existing permission checks and country lifecycle. |
| [Legacy seed](../../platform/backend/internal/country/seed.go) | UG is active, KE/RW/ET start draft. The initial seed maps unmapped schools, partners and users to Uganda. Restrict it to an identified historical snapshot. Never rerun broad UG assignments after onboarding starts. |
| [Country resolver](../../platform/backend/internal/country/country.go) | Readable and ReaderCountryIDs can use a profile for accounts without membership. School ownership can be inferred from geography or holder. Allow these as reconciliation clues only in strict mode. |
| [Roles](../../platform/backend/internal/country/roles.go) and [database session](../../platform/backend/internal/countryctx/countryctx.go) | Regional roles and Admin currently request every country. Missing principal also requests every country. This is a database scope, not evidence of a live leak. Replace implicit breadth with explicit service or user grants. |
| [Gateway](../../platform/backend/cmd/gateway/main.go) and [configuration](../../platform/backend/internal/config/config.go) | Single database URL and configured pgx pool with read-only default. Preserve environment protections and read-only defaults. Inventory every writer before adding bounded country write paths. |
| [Disbursements](../../platform/backend/internal/disbursements/command.go) | Operational queries depend on registry predicates. Moving the registry to another server breaks local joins unless equivalent country-local reference data is available. |
| [Mobile entry](../../platform/mobile/App.tsx), [offline context](../../platform/mobile/src/offline/OfflineContext.tsx) and [store](../../platform/mobile/src/offline/store.ts) | Offline owner, school packs, forms and sync queues use account identity. Extend to country and membership context before sharing a client across programs. |

## 3. Country access contract

1. Authenticate centrally. Resolve an active account, effective membership, program state, country role, team or portfolio, partner assignment and any valid time-limited delegation. A profile name, device locale, GPS, email domain, link or request header grants nothing.
2. For country staff require exactly one current home membership. Conflicts go to administrator review. A missing, revoked, expired or suspended membership gives no operational access. Enforce non-overlapping assignment periods and retain historical memberships. Replace legacy profile-derived UG roles with validated equivalent grants before enforcing registry-only roles.
3. Bind the session to actor, country, role and authorization revision. Revalidate grants on protected requests and before committing sensitive work. On transfer, revoke old sessions, device subscriptions and queued work permissions. Recheck open streams and background deliveries. Never move historical activities when a staff member transfers.
4. Validate requested object ownership and action rights in the selected program. Rwanda CD sees Rwanda only. Rwanda PL sees their own portfolio and supervised teams through the appropriate pages. Rwanda CCEO sees their portfolio. Acting PL/CD inherits approved in-country access only until expiry. No country selector for local users.
5. Preserve approved cross-country oversight for RVP, regional HR, Regional Program Lead, BTO, Regional EdTech Lead and Online Training Coordinator through explicit audited grants. Separate regional totals, country drill-down and write permissions. Preserve previously approved all-country mandates by mapping them explicitly. Review inclusion of new countries at activation. Technical administration alone should not expose payroll, evidence or borrower records.
6. Multi-country providers need separate country assignments and an explicit working context. Bind public loan links, invitation links, lender and school tokens to a verified target country. Require service identities scoped to one country and purpose for jobs. No anonymous or worker wildcard.
7. On missing routing or unavailable authorization, stop the affected operation. Never try another country. Reject foreign identifiers without revealing details. Record denials without storing sensitive payloads.

## 4. Data and transaction boundaries

| Store | Owns |
|---|---|
| Highly available control database | Global identity, MFA, memberships, role grants, region definitions, shard directory, shared versioned catalogues, framework definitions and routing revisions |
| Country operational database | Schools, geography, clusters, staff portfolios, local HR, partners, projects, plans, schedules, calendars, attendance, SSA, targets, budgets, actual and approved cost versions, approvals, payments, loans, evidence references, messages, history and outbox |
| Regional reporting database | Authorized reporting projections and freshness per country. Exclude raw HR notes, evidence, private messages and sensitive borrower fields by default. |
| File storage | Country-isolated evidence, uploads, exports and reports with scoped credentials and short-lived authorized links |

Keep one authoritative writer per record. Preserve every existing Uganda identifier. Qualify regional references by country, entity type and source ID. Add stable global IDs for new entities where needed. Avoid merging records across countries by name or local school ID.

Inventory joins, foreign keys, database functions, views, sequences, triggers and worker jobs before extraction. Keep local read-only projections of necessary identity and catalogue references, version them, and reconcile their freshness. Authorize through the current grant source. Retain local country constraints and same-country foreign keys, including school lists inside group activities. Validate legacy attendance arrays and bulk files in full.

Keep one school visit, related attendance, completion, local target updates, audit and outbox in one country transaction where atomicity is required. Keep approval, balance and ledger checks on the primary. A regional approver opening a Kenyan exhibition sends a command to Kenya. Both decisions stay with that exhibition. A revoked role cannot approve using an old notification.

For staff active across countries, use a global reservation or explicit country quota only where a business invariant truly spans shards. For example, reserve country funding envelopes centrally before permitting country spending. Do not enforce a regional hard ceiling from delayed totals.

## 5. Go and mobile implementation plan

- Introduce a typed authorized country scope and a shard resolver in the Go backend. Only middleware or an authorized service operation may construct the scope. Select a destination from a versioned registry mapping, never a caller-supplied database name. Explicitly pass the selected transaction or querier to repositories. Remove implicit default pool use on country paths.
- Each pool uses credentials limited to a single database and workload. Check a database-local immutable country marker and schema version before serving. Prevent wrong-database routing even if two endpoints are swapped. Use separate control, reporting and worker identities. Validate expected country on local writes. Enforce row-level policies on shared records and exposed local tables with non-owner runtime roles. Test actual grants, including owner and bypass behavior.
- Preserve pgx checkout validation. Keep transaction-local write scope. Reject absent scope by default. Test changing contexts on a single reused connection after cancellation and failed transactions. Do not introduce transaction pooling until session state behavior is verified.
- Partition cache, object storage, signed downloads, search, autocomplete, pagination tokens, realtime subscriptions, exports, push registrations, notification deep links and job keys by country and applicable role or portfolio. Recheck access when opening completed exports and sending queued notifications. Keep shared web caches free of personal responses.
- Extend the source session protobuf and regenerate clients. Include country ID and grant revision in the signed-in mobile and web state. Key encrypted device data by environment, user, country and authorization context. Stop old sync before changing account. Never show a previous country's downloaded pack, map, school, attachment or unread count.
- Preserve unsent work on upgrades. Quarantine legacy offline drafts until the originating user, country and activity are verified. Never silently upload them to a new country or purge them on transfer. Store original country, activity ID and idempotency key. Provide audited recovery by the original program. Require short offline authorization expiry and device reauthentication. Instant revocation on a fully disconnected phone cannot be guaranteed. Require online checks for sensitive approvals and payments.

## 6. Speed and failure containment

Use one operational database per country. Place a country on an independent HA cluster when independent outage protection is required. Databases on a shared cluster still compete for CPU, I/O and failover capacity. Separate heavy country jobs and reporting from interactive work. Budget connections across all API and worker instances per physical cluster. Bound pool waits, propagate cancellation, cap exports and imports, and use per-country queues so one country's backlog cannot exhaust another's workers.

Measure p50, p95 and p99 by country and endpoint. Capture browser timing, query counts, pg_stat_statements, pool waits, lock time, I/O, serialization and payload size. Compare the same data, infrastructure budget and client journeys before and after splitting. Inspect representative plans on isolated copies. Evaluate indexes for staff plus scheduled date and status, partner plus assignment state, school plus SSA period and approver plus pending state. Avoid country-only indexes on an exclusive shard. Test partitioning only for measured high-volume histories.

Use a country transaction outbox first. Go workers deliver committed events with event ID, country, entity version and operation. Deduplicate, detect version gaps and reconcile periodically against country totals. CDC can replace polling when justified. Monitor lag, replay and retained WAL. Do not enable production CDC without separate approval. Keep Python analytics on authorized reporting copies.

Regional pages read reporting projections with per-country timestamps. Mark stale or missing countries, show the denominator of reporting countries and block final financial reports if incomplete. Never convert outages to zero achievements. Drill-down reauthorizes and opens the owning shard. Keep original currencies, approved conversion references and fiscal periods. Use October 1 through September 30 without resetting ongoing activities.

Use independent HA and restore tests for the control database too. Cache versioned routes with bounded validity. A country outage must not reroute data. On control-plane loss, allow only explicitly approved unexpired operations whose authorization can still be established. Otherwise fail closed. Regional reporting outages must not block country transactions.

## 7. Uganda protection and future cutover gates

**During development use only an authorized isolated restored copy or synthetic data.** Deny production credentials and network routes to development, CI and rehearsal workers. Disable real email, phone push, lending integrations, Salesforce actions and partner payments in copies. Do not run seed, migrations, scans, replication setup or infrastructure experiments on production. The existing application continues normally.

### Rehearsal evidence required before any Uganda switch

1. Inventory each table, file store, scheduled job, offline queue and dependency. Identify the current live writer and deployed schema through the authorized release process. Preserve stable IDs, business references, timestamps, statuses, soft deletes, audit history and timezone semantics. Archive approved mapping exceptions. A mixed-country source requires explicit reconciliation before any automated assignment.
2. Demonstrate a full isolated restore using an approved backup and recovery logs. Validate file storage versions, encryption key availability, database sequences, roles, schema and the ability to log in and open actual restored schedules. A successful backup job alone is insufficient.
3. Produce a consistent source manifest at a recorded snapshot watermark. Compare every row by original ID and canonical field values or reproducible digest. Report missing, extra, mismatched, duplicated and orphaned records separately. Compare future, current, overdue, rescheduled, cancelled, completed, recurring, unscheduled and draft items across all years. Include all archived records.
4. For each planned activity compare school and participant links, staff, partner, cluster, purpose, delivery mode, training, project, milestone, dates and times, status, recurring exceptions, cost lines, request IDs, approvals, evidence and Salesforce references. Verify both original and staff-visible cost versions. Check attachment existence and file digests separately. Include activities with no school and cluster meetings with no training.
5. Reconcile My Plan, Calendar, country planning and execution oversight, work plans, assignments, partner evidence and payment queues, priority and financial ledgers, loan balances, notifications and exports. Compare exact financial totals by currency and smallest unit. Preserve the distinction between partner assignment and scheduling. Verify both planned and completed SSA-linked activities.
6. Simulate live edits during rehearsal, including simultaneous rescheduling, partner returns, a late offline completion and approval retries. Demonstrate exact replay, idempotency and no duplicate payments or notifications. Rehearse September 30 to October 1 rollover.
7. Require zero unexplained discrepancies, zero lost scheduled activities, zero unverified country assignments and signed technical, Uganda CD, IA and Finance acceptance. Any mismatch blocks release.

### Only if a separate production migration is later approved

Prefer preserving Uganda's existing store. If physical relocation is required, prepare a separate approved runbook with named operators, rollback authority and measured restoration time. Take a recoverable consistent snapshot and capture every subsequent committed change from the same boundary. Maintain one writer. Validate the copy with no external side effects. Fence all old writers, including scheduled jobs, imports and mobile sync. Drain in-flight transactions. Replay through the final watermark and validate balances, row manifests, files, schedules and outbox checkpoints. Switch only the UG routing version. Verify read-only journeys before reopening writes. Prevent stale clients writing to the old route.

Before the new system accepts writes, rollback can restore the old route after confirming its state. After new writes, fence the new system first and replay or reconcile its accepted changes into the compatible old store before routing back. If safe replay is unavailable, keep writes paused and recover forward. Never revert to a stale snapshot over newer work. Retain the protected source and audit evidence for the approved retention period. No automated source deletion.

## 8. Release tests and proposed targets

| Test | Pass condition |
|---|---|
| Six-country isolation matrix | Exercise all 30 unauthorized country pairs plus six valid cases for each relevant local role. No foreign read, mutation, count, filename, map, search result, notification, evidence or cached response. |
| Mixed roles and account transfers | Local and regional users, temporary appointments, expired delegation, suspended country, no membership, multiple conflicting memberships and same phone after transfer all obey current scope. |
| Navigation and imports | Foreign deep links, mixed-country imports, restored sessions and offline retries cannot change country. Errors create no partial cross-country writes. |
| Routing failure | Swapped endpoints, stale routing version, missing scope and unavailable country cause no fallback to Uganda. |
| End-to-end journeys | School → SSA → priority → planning → funding → execution → verification → performance → exports. Cover loans, EdTech, HR and both staff and partner handoffs. |
| Load and isolation | Baseline 50 concurrent users. Repeat at 250, 500 and 1,000 across six programs with 50,000 Uganda schools, multi-year data and a peak concentrated in one country. Run an import, report and outage in parallel. Target unaffected countries' p95 within 10% of baseline. |
| User speed | Proposed p95 common reads under 250 ms server-side, common writes under 500 ms excluding media, usable My Plan under 1.5 seconds and regional dashboard under 2 seconds on a declared device/network profile. Measure actual results before making speed claims. |
| Recovery | Independently fail a country primary, reporting database, worker, cache and control plane. Demonstrate restoration, no double posting and complete replay. Target zero loss of acknowledged commits for covered synchronous standby failures and no loss in a planned cutover. Record separate site disaster RPO and RTO from tested recovery design. |

## 9. Delivery order

1. Baseline performance and build read-only reconciliation tools on isolated data.
2. Introduce strict registry grants, scoped services, mobile isolation and seeded fixtures for all six countries.
3. Add the Go router, country-local references, schema checks, automated provisioning and per-country observability.
4. Pilot RW with synthetic data, then approved new-country data in a separate authorized release. Validate regional reporting, cost and support readiness.
5. Activate additional countries individually. Keep UG on its supported system until the independent Uganda gates above are passed and a separate decision authorizes any transition.

References for operators: [PostgreSQL row security](https://www.postgresql.org/docs/16/ddl-rowsecurity.html), [standby and replication](https://www.postgresql.org/docs/16/warm-standby.html), [query statistics](https://www.postgresql.org/docs/16/pgstatstatements.html). Verify deployed PostgreSQL versions before implementation.
