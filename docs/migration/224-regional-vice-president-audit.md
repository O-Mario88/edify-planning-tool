# Regional Vice President: the product audit, built

What was built after the owner chose "Build the whole audit" and "Own region,
exceptions by grant" on 30 December 2026. Nothing here is in production, and
everything was tried on made-up data.

## Who reads which region

The Regional Vice President, HR Director, Regional Program Lead, Business
Transformation Officer, Regional EdTech Lead and Teacher Online Learning
Manager read only the region they are appointed to. This replaces the rule of
25 December 2026, under which every regional role read every country.

- An administrator grants another region under "Other regions they may read" on
  the person's permissions form. It is reading only, it is audited, and taking
  it back works at once.
- Each country has its own copy of the application. A copy whose country is in
  a region the person does not reach answers no page and no form
  (`orgstructure.Reach`, asked in `auth`), and its totals leave the person's
  country list (`doorlink`).
- `org_structure` migration 0008 adds the table `other_region`.

## Repairs

| Fault | Now | Where |
|---|---|---|
| The Dashboard and the country page counted schools without an assessment differently | Both count confirmed assessments of the year | `internal/rolehome/vicepresident_read.go` |
| Direct Reports and Tasks counted different tasks | Both count the year's tasks, without the Regional Program Lead's own follow-ups | `internal/regional/tasks.go` |
| Attendance at online sessions was not in the training totals | It is, by channel, and a session a staff plan records too counts once | `internal/regional/facts.go` |
| Escalations, leave and the online learning report did not reach To-Do | They do, and leave it once answered | `internal/todos/rvp.go`, `region.go` |
| To-Do opened the wrong Dashboard view for a budget | It opens the view with the budgets | `internal/todos/rvp.go` |
| A budget or Work Plan of nothing could be sent | It is refused | `internal/moneydesk` |

## The Vice President's pages

- **Menu.** Eight entries instead of about sixty: Home, Countries, My Team,
  Strategy and Planning, Program Oversight, Finance and Approvals, Impact and
  Reports, Follow-ups. Every page it had is a tab, a link at the end of its
  entry's first page, or in the account menu (`internal/regional/menu.go`).
- **Home.** At most five figures, each with its page; the countries beside
  each other; and "Requires my attention", where each problem says its cause,
  whose it is and by when, with the follow-up on the same line
  (`internal/regional/home.go`, `warnings.go`).
- **Country profile.** One page for each country: a judgment, then tabs for
  people, plan, schools, programs, money and follow-ups (`profile.go`). A
  country kept in its own copy is said to be so, never drawn as nothing.
- **Achievement.** Each priority is read whole, also above 100%, beside what
  is due by today. The region sets its own bands and the most that one
  priority may count towards a total (`ratings.go`, `goals.go`).
- **Finance, impact, scorecards.** Money by country from budget to accounted;
  results of schools with and without support, said to be a comparison and
  not a cause; pages for each regional program (`finance.go`, `impact.go`,
  `oversight.go`, `scorecards.go`).

## Follow-ups that end when the figure does

A follow-up starts from a problem that a figure shows ("explain", "correct" or
"follow"). When the answer is accepted, the problem is watched, not solved.
The daily job reads the figure again: once it is right, the follow-up is
solved and the Vice President is told once. One closed by decision needs a
reason and stays on record as not solved (`regional/gaps.go`,
`regionaldesk/gaps.go`).

## Reports the platform writes

The daily job writes a report for each day, week, month, quarter, half-year
and year that ended, once (`regional/briefings.go`,
`regionaldesk/briefings.go`). Only the Vice President reads it until they
approve it, and then only the people they ticked do. Until then they may
comment and have the figures read again. An approved report does not change.

## Early warnings

Rules, not a trained model: each compares a figure with its target or with its
own past, and says which. They can be shown to work here; whether they are
right needs a season of real data.

Long oversight pages are divided into tabs (`?part=`): Programs, Business
Transformation and EdTech. A download holds every tab (`regional/service.go`).

## What was tested

- All 577 integration tests were run. The five new ones pass
  (`internal/integration/rvp_year_test.go`). The others that fail give the
  same result on the code before this work, with three kinds of cause: dates
  that fall on the holiday of 26 January 2027, a test database that already
  holds the records a test makes, and the analytics worker's Python packages,
  which the test computer does not have.
- `TestTheRegionalRolesMoneyGoesToTheVicePresident` failed because the test
  database lacked `fund_requests.0021`. With it applied, it passes. The same
  would happen in production without that migration: the accounts of a
  regional activity with two cost lines cannot be saved.
- `TestASummaryStandsWhileNothingItWasMadeFromChanged` fails under load and
  passes alone.
- About 25 pages were looked at on a desktop and a phone screen.
- All eight tests of countries with their own copy pass
  (`internal/countryhost`): twelve countries' loans, six countries kept apart,
  and one online orientation for six countries. On PostgreSQL 16 the
  administrator that runs them needs `pg_signal_backend`, or
  `TestSixCountriesAndTheThirtyWaysAcross` cannot stop a country's database.

## After the owner read the document (30 December, evening)

**Who sets targets.** "Targets are assigned and set by CD, IA and PL and
Project coordinator", and, on a card, the Vice President sets those of the
regional leaders. So:

- The Vice President approves a country's yearly milestones, and no longer
  changes them or hands them out: the role lost `strategicPriorities.edit` and
  `strategicPriorities.allocate` (`apps/core/rbac.py`, exported to
  `role_permissions.json`).
- A regional priority's targets go to the people whose position is regional.
  A target that a Country Director already holds can be withdrawn, not changed
  (`regionaldesk/goals.go`). Their row on Performance reads "Targets set in
  the country".

**The monthly budget** needed no change. Every amount already comes from the
month's scheduled activities and the country's admin plan
(`moneydesk/country.go`); the Country Director reviews and submits it.

**Regional Numbers** (`/regional/numbers`, `regional/numbers.go`) answers
"regional numbers, Training, SSA, Visits ... by month, quarter, year". One
choice of period feeds three tables: what was planned and done beside the
period before and the year so far, the same by country, and every month or
quarter of the year side by side. It opens on the last period that is over. An
SSA counts once for a school, in the month of its latest confirmed one of the
fiscal year, so the year equals SSA coverage. People trained are attendances.
The money column is the amount of school loans disbursed ("Paid out should be Loan
disbursed Amount", the owner, 30 December), by value date and without reversed
payments, as Business Transformation counts it. It shows only to positions that
may read loans.
The periodic reports show visits, trainings and people beside activities.

**Planned and achieved** have their own columns ("Achieved should have both
numbers and percentage. do it for all"): "742 (91.6%)". Regional Numbers now
has five tables, and Countries, Work Plan, Program Oversight, a country's
teams, projects and partners, financial training, EdTech programs and the
periodic reports follow. The plan for people is the number for each school
times the schools invited; for SSA, the schools with a visit or training that
collects one. Loans have no plan. Headings over several columns are now drawn
on phones too (`PhoneTable.tsx`, `PageTableView.tsx`).

**From priorities to the budget.** The owner's steps: "Country priorities are
agreed by CD and RVP, IA and PLs Set target based on each PL, Each PL
distribute targets to their CCEOs ... CD sets the cost of each activities.
every activities planned will be automatically attached to a budget. CD plan
admin budget which is part of the monthly budget." Two steps differed:

- The Country Director published the year's priorities alone. Now the Regional
  Vice President answers first, from their To-Do: agrees, or asks for changes
  with a note (`/strategic-priorities/agree/<year>`). The answer is a row on
  the audit log that names every milestone and its version, so a figure
  changed afterwards is asked about again (`targets/agreement.go`,
  `targetdesk/agreement.go`; Django: `apps/hr/priority_services.py`). No table
  or permission was added. Years already published are left as they are.
- A Program Lead had no say in the target their team received. They can now
  ask for another one, and Impact Assessment decides (`targetdesk/amend.go`).

The rate card, the budget that fills itself and the admin plan already worked
as described.

Tests: `TestTheVicePresidentSetsNoCountryTarget`,
`TestTheRegionsNumbersReadByMonthQuarterAndYear`,
`TestACountryPriorityBecomesAnOfficersResult`, `regional/numbers_test.go`,
`apps/hr/test_target_distribution.py`
and `apps/hr/test_master_priority_editor_authority.py`.

## What was left

- The quarterly loan report does not reach the Vice President's To-Do.
- The list of people who can cover a regional leave is long and unsuited.
- 22 planning lists stay empty for this role. They left the menu, but Country
  Planning still links to them.
- "December 2026-12" on Submitted Budgets.
- Readers of an approved report find it from their notice only.
- Not tried: real users, a real phone, Django, and warnings on real data.

## Before production

These need the owner's approval first: migrations `org_structure` 0008 and
0009 (and the earlier `fund_requests` 0021, see above); the region limits; the Vice President's right to plan meetings; the two rights
the Vice President loses over countries' priorities; and the
read right on three columns of `strategic_reserve_activation` in
`platform/deploy/db/roles.sql`, where
`activity.leaders_per_school` is a new read right too; and publishing a
country's priorities only after the Vice President agrees them.
