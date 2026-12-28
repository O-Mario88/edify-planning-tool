# The Regional Program Lead

The role of the owner's brief of 28 December 2026, as it is built. Nothing
here is in production, and everything was tested on made-up data. The audit
and the test results are in `docs/audit/regional-program-lead/`.

## What the role is

The Regional Program Lead reports to the Regional Vice President and follows
the program work of every country in their region. They ask, advise, coach and
report. They supervise nobody in a country, set no target, approve no money
and see no confidential HR record.

| Part | Where |
|---|---|
| Pages under `/regional/program/` | `platform/backend/internal/programlead` |
| Home | `internal/programlead/home.go` |
| Records of their own | schema `program_lead`, `internal/programlead/schema/migrations` |
| What the database lets the gateway do | `platform/deploy/db/program_lead_roles.sql` |
| Totals of countries with their own database | `internal/frontdoor`, `internal/doorlink` |

## Decisions of the owner

- **Teacher Online Learning is the Teacher Online Learning Manager's alone**
  (28 December 2026). This replaces the brief's Teacher Online Learning
  oversight: the Regional Program Lead has no page, menu entry, department
  figure, follow-up or recommendation about it. A country review still
  counts the online sessions held, as one of the country's totals.
- **The Regional Program Lead plans oversight alone** (28 December 2026). They
  plan coaching of Program Leads, training of Program Leads and CCEOs,
  oversight visits, and the reviews, assessments and meetings around them.
  This replaces the brief's wider list: core, champion and other school
  visits, classroom observation, cluster support, meetings with school
  leaders, proprietors and stakeholders, donor visits, conferences, research,
  documentation and resource preparation are closed to the role, and so are a
  country's own non-school activities. The list is `notOversight` in
  `internal/orgstructure/planned.go`.
- **Their Planning page lists that oversight and no school** (28 December
  2026). Schools are read under Program Oversight.
  `internal/meetings/oversight.go`.
- **No School Directory** (28 December 2026). The Regional Program Lead reaches
  schools through planning oversight. The directory's page, its download and
  the links to it are closed to the role.
- **Fixes and redesign together** (28 December 2026). After an evaluation that
  scored the role's experience 57 of 100, the owner chose both the critical
  fixes and the redesign, in the test version. What it changed is under "The
  redesign".
- **A Country filter everywhere, and an Overview of the whole region**
  (28 December 2026). Every page under Countries has a Country filter, with one
  country as with several. Overview totals the region, with a line for each
  country; one that sent nothing is named without figures and is left out of
  the totals. The Planning tab opens the region's planning, which leads to the
  one country's full planning page. A page that shows one country opens the
  region's when "Every country" is chosen, and another country's totals when
  that country is (`offerCountries` in `internal/programlead/dress.go`).
- **Coaching follows the reporting line** (28 December 2026). The Regional
  Vice President coaches Country Directors and Associate Country Directors,
  the Regional Program Lead coaches Program Leads, and Program Leads coach
  their CCEOs. The first two start it on Coaching and Development. A country
  leader's coaching is seen only by them and the Regional Vice President. A CCEO's development need agreed by their Program Lead is
  coached on the existing Team Coaching page. The region sees how many CCEOs
  each Program Lead coached in the last 90 days, never what was said.
- **The Regional Vice President approves the regional roles' spending**
  (28 December 2026): the fund requests and accounts of the Regional Program
  Lead and the Teacher Online Learning Manager. They wait on Budget Oversight
  and on the Regional Vice President's To-Do list, and no Country Director can
  decide them. A request waiting there has the status `submitted_to_rvp`.
  Whoever stands in for the Regional Vice President decides in their place;
  with neither, the request waits.
- **One NetSuite code clears one activity** (28 December 2026). It used to
  clear one advance, so an activity with several cost lines, such as transport
  and lunch, could not be accounted for by anyone. All of an activity's
  advances now share its code, and a code still never clears two activities.
  `apps/fund_requests/migrations/0021_netsuite_code_per_activity.py` keeps the
  rule in the database, and `day_money_roles.sql` refuses it in plain words.

## The redesign

- **Six menu entries**: Home, My Work, Countries, Schools and Programs, Support
  and Reports. An entry's pages are tabs on the page, and a reader's own pages
  (leave, budget, performance) are in the account menu. `programlead/menu.go`
  holds the plan and `internal/navigation` serves it. A new page that the plan
  does not place goes under "More", so none is lost. Roles without a plan keep
  their menu.
- **Home** says what needs attention, how each country stands and what the day
  holds. Every issue names who is responsible and has one action. A country
  with its own copy is offered a call, because a follow-up cannot reach its
  staff from here.
- **One Schedule form** asks for the activity, the date, the place and the
  people, and fills in the title, the agenda and the rest. The other fields
  are under "More choices".
- **A follow-up** starts with the figure it is about, warns when the same
  matter is already open or was closed lately, and shows that figure when it
  was sent and now. A change in the figure is not proof that the follow-up
  caused it, and the page does not claim so.
- **The day without a signal**: today's and the next six days' plan, with the
  schools and the agenda, stay readable on the phone or computer that opened
  the application. They are the reader's own, and signing out removes them.
  `GET /api/v1/my-day`, `web/src/lib/myDay.ts`.
- **Notifications** that differ only in the record they name are shown as one
  line that opens to all of them.

## Setting it up

1. Where countries have their own databases, update the front door before the
   country copies. An older front door refuses the new totals.
2. Apply `fund_requests.0021` and the `program_lead` migrations, then `program_lead_roles.sql`,
   `money_desk_roles.sql` and `day_money_roles.sql`.
3. Appoint the person on Regional Structure. The appointment, not the account
   role alone, opens a region.

## Waiting for the owner's approval

- The `program_lead` schema and `program_lead_roles.sql`.
- The new status in `money_desk_roles.sql` and `day_money_roles.sql`.
- `internal/edtech/schema/migrations/0010_ledger_read.sql`.
- Applying `fund_requests.0021` to the live database. The rule itself is
  decided.

Inside the application, the quality rubrics and the performance weights are
approved by HR and the Regional Vice President, and count for nothing before.

## Limits

- A country with its own database gives totals only. Its schools and people
  are opened in that country's copy.
- Such a country's totals are about 16 seconds old at worst. A page that holds
  them is not kept.
- Without a signal the phone records a visit's or meeting's attendance and
  completion, and observations, once their page was opened. Everything else
  needs a connection.
- Nothing of this role was tried on a real phone, and no Regional Program Lead
  has used it. The evaluation and the checks were walkthroughs by its builder.
- The speeds in `09-performance-results.md` were measured before the redesign
  and not again since.
- A country that does not answer is named as missing and never counted as
  zero.
