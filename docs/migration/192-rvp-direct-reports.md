# 192. The RVP's direct reports and regional oversight

Requested by the owner on 25 December 2026. Built on `feature/edify-go-rn-migration`. Not in production.

## What it is

A region is a set of countries with one Regional Vice President (RVP) and up to seven kinds of direct report. Each person is **appointed** to a position by an administrator, over the whole region or over named countries. An appointment never changes an account's roles, and an account role alone gives nobody a region: existing HR and Business Transformation users keep exactly the access they had.

Four things are kept apart:

| Kind | Where it is kept | What it gives |
|---|---|---|
| Direct reporting | the appointment, and the existing `staff_supervisor_assignment` | the RVP's review of that person's performance |
| Functional oversight | the position's `Oversees` | sight of others' work (the Regional Program Lead and country Program Leads), no line management |
| Lent authority | `org_structure.delegation` | named permissions between two dates, never sensitive HR records |
| Access | the position's permissions over its own countries | which pages open, for which countries |

`internal/orgstructure` resolves all of it. Every page, form, task and file asks it on each request, so the answer never depends on what a browser hides.

## Roles

| Position | Account role | State before | Scope |
|---|---|---|---|
| Regional Vice President | RegionalVicePresident | existed, extended | region |
| HR Director | HumanResources | role existed, regional position added | region |
| Associate Country Director | AssociateCountryDirector | **added** | assigned countries |
| Regional Program Lead | RegionalProgramLead | existed, kept apart from the country's Program Lead, extended | region |
| Business Transformation Officer | BusinessTransformationOfficer | role existed, regional position added | region |
| Country Director | CountryDirector | existed, preserved | one country |
| Regional Education Technology Lead | RegionalEducationTechnologyLead | **added** | region |
| Online Training Coordinator | OnlineTrainingCoordinator | **added** | region |

## Authorization matrix (defaults)

An administrator can give or take each permission from a position or from one holder.

| Permission | RVP | HRD | ACD | RPL | BTO | CD | RETL | OTC |
|---|---|---|---|---|---|---|---|---|
| Regional dashboard, direct reports, performance | ✓ | | | | | | | |
| Set priorities, assign tasks | ✓ | | | | | | | |
| Country overview | ✓ | | ✓ | | | ✓ | | |
| Regional priorities (read) | ✓ | | ✓ | ✓ | | | | |
| Regional work plan | ✓ | | ✓ | | | | | |
| Program oversight | ✓ | | | ✓ | | | | |
| HR indicators, without named records | ✓ | ✓ | | | | | | |
| Sensitive HR records | | | | | | | | |
| Business Transformation (reads, never approves a payment) | ✓ | | | | ✓ | | | |
| Education technology | ✓ | | | | | | ✓ | |
| Online training | ✓ | | | | | | | ✓ |
| Run online training | | | | | | | | ✓ |
| Budget oversight (read only) | ✓ | | ✓ | | | | | |
| Reports | ✓ | ✓ | ✓ | ✓ | ✓ | | ✓ | ✓ |
| Organization structure (read) | ✓ | ✓ | | | | | | |
| Recommendations to the RVP | | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |

A position over a whole region reads its own field in **every** country, other regions' included. The Country Director and the Associate Country Director read their assigned countries only. Setting priorities, tasks, sessions and recommendations, people's own results and named HR records stay in the region a person is appointed to. Country staff such as Program Leads and CCEOs are not affected.

Managing the structure belongs to the administrator. Sensitive HR records are given to nobody by default: they need an explicit permission. Everyone also has their own workspace, targets and tasks, and what each role could already do is unchanged.

## Pages

`/dashboard` for an appointed RVP, and under `/regional/`: direct-reports, countries, priorities, work-plan, performance, programs, hr, business-transformation, edtech, online-training, budget, reports, structure, tasks, workspace. The gateway describes them; the web and phone apps draw them with the components they already had. The menu gains a Region section for appointed people only.

## Rules worth knowing

- **Priorities.** A priority has a yearly target shared between holders, with quarterly and monthly shares and milestones. Only progress the RVP accepts counts. One record cannot count for two holders of the same priority.
- **Performance.** A person's result is their weighted priorities and their approved performance contract, each capped at 100. The region's result is the weighted mean of the direct reports who have one. A vacant post or a person with no result is left out, never counted as zero. The review itself is the existing quarterly performance conversation, still opened and closed by HR.
- **Work plan.** Associate and Country Directors are measured on their countries' activities; regional officers on their own activities, regional tasks and milestones.
- **Tasks.** Assigned, accepted, in progress, submitted with evidence, then accepted or returned. Reminders and requests for progress use the existing notifications.
- **Year.** 1 October to 30 September.

## Database

A new schema, `org_structure`, in four migrations (`internal/orgstructure/schema/migrations`): regions, appointments, permissions, weights and delegations; tasks and recommendations; online sessions; priorities. Rows are ended, not deleted, so reporting history stays. No existing table changes, apart from the index below. The Django migrations (`accounts 0041`, `acting 0003`, `audit 0010`, `help_center 0012`) only add the three role names to lists of choices.

`deploy/db/org_roles.sql` is new. The owner approved it on 25 December 2026.

One index is added to the existing `activity` table (`activities 0070`), built without locking it.

## Tested

Against a local copy of the schema with synthetic data, never production.

| Suite | Result |
|---|---|
| Regional workflows and refusals (`internal/integration/regional_test.go`) | 9 of 9 pass. Every regional page and form opens for the people it is for and is refused to everyone else, including when the address is typed |
| Go unit tests and `go vet` | pass |
| Go integration tests | none fail. 94 of 354 skip here because they compare with a running Django application |
| Web | type check and lint clean, 519 of 519 pass |
| Django, 3,127 tests | 5 fail, and the same 5 fail on the base branch without this change |
| Opening every page at desktop and phone width as the RVP and the officers | no findings |

The five Django failures that were there before: `test_planning_and_projects_reads_carry_the_confirmed_filter`, `test_approved_leave_rephases_future_months_automatically`, `test_primary_drawer_action_keeps_legible_ink`, `test_render_blocking_css_does_not_grow`, `test_registered_payload_groups_are_audited_before_rendering`. The full run came before the last inventory rebuild and dashboard fix; the tests that failed in it were run again after.

## Load

50,000 schools, 150,260 activities, 41,006 SSA records. PostgreSQL, the gateway and the load program shared one 4-core machine. 1,000 people signed in as the eight roles (125 each, so far more Country Directors than there will be), each opening a page every 4 to 12 seconds for 40 seconds.

| | Requests a second | Median | 95th percentile | Failed |
|---|---|---|---|---|
| The index, query compiling (JIT) on | 90 | 2,666 ms | 9,912 ms | 77 of 3,581 |
| JIT off, no index | 78 | 4,438 ms | 17,239 ms | 79 of 3,140 |
| JIT off and the index | 117 | 480 ms | 2,382 ms | 0 of 4,669 |

The regional pages alone were at a median of 0.2 to 0.6 seconds in the last run. The slowest page is the existing To-Do (median 1.3 s, 95th percentile 6.2 s), because a Country Director's To-Do reads the whole country.

The gateway now sets `jit=off` for its own sessions. The index is Django migration `activities 0070`, which the owner approved.

## Limits

**Fully working:** everything above unless listed here.

**Partly:**
- Online attendance is kept with the online session and shown on the regional pages and on the school's Activities tab. It is not added to the existing activity records, so existing reports of trainings held do not include it.
- The three new roles have no dashboard in the existing Django application. There they land on My Performance; their workspace is on the new platform.
- No phone app code changed: the app draws the new pages with the components it has. It was checked at phone width in the browser, not on a device.

**Waiting for configuration:**
- Regions, countries and appointments must be entered by an administrator. None is seeded.
- Email and push delivery depend on the configured providers. Nothing is reported as delivered without the provider's confirmation.
- Production: the approved role file, migrations and index are not applied yet. That happens at a release the owner asks for.

**Decided by the owner on 25 December 2026:** the schema, `org_roles.sql` and the index are approved. Every position except the Country Director and the Associate Country Director reaches every country.
