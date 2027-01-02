# Regional EdTech Lead: six faults and a simpler role

What was built after the owner chose "Fix faults, then simplify" on 29
December 2026. Nothing here is in production, and everything was tested on
made-up data. The evaluation is in
`docs/audit/regional-edtech-product-review/`; what the build changed in its
answers and scores is in its document 17.

## Where it is

| Part | Where (`platform/backend/internal`) |
|---|---|
| EdTech totals a country sends, and the region's sums | `edtech/figures.go`, kept by `frontdoor/store.go`, sent by `doorlink` |
| Home, menu | `edtech/home.go`, `edtech/menu.go` |
| Countries: stages, what holds schools back, all four programs | `edtech/countries.go` |
| Schools: all, core, equipment and loans, training | `edtech/schoollist.go` |
| The one follow-up form, its list and page | `edtech/followups.go` |
| The EdTech tab of a school's profile | `edtech/schools.go` (`SchoolTab`), `schoolprofile/service.go` |
| Reports | `edtech/reports.go` |
| One message for all of a vendor's faults | `edtech/faults.go` |
| Schedule form and Planning page for this role | `meetings`, `orgstructure/planned.go` |
| Phone tables and figures | `platform/web/src/components/phone` |
| Tests | `integration/edtech_lead_test.go`, `countryhost/edtech_integration_test.go`, `edtech/figures_test.go` |

## Rules

- A country's figures are its own copy's, sent when they change and at least every 15 minutes. A country that sent none is named, with a dash. It is never 0 and is not in the totals.
- What a country sends are counts and sums in its own money. No school, person or vendor is named.
- "Using technology" has one meaning everywhere: a working device, at least one teacher using it, and 2 hours a week or more, at the last confirmed check or visit of six months.
- Each stage is counted by itself. A school can have devices and no training.
- A follow-up is about one thing in one country. While one is open, the form says who was asked and when, and asks for a tick before another is sent. Its page compares the number of schools then and now.
- Asking a Country Director is a request. The Regional EdTech Lead supervises nobody in a country.
- The Regional EdTech Lead plans own visits, meetings and workshops. The Regional Vice President approves the money. Their Planning page lists no school to schedule.
- A week that hands in a monthly report owes no weekly one.
- A report's figures are fixed on the day it is submitted. What did not happen in the period is left out.
- In a report, what another country confirmed within a week or month is "In its own report": a country sends the year's totals, not each day's.

## Needs the owner's approval before production

1. **Rights** (`apps/core/rbac.py`, exported to the Go rule files): the Regional EdTech Lead may plan, carry out and cost their own activities, and opens Meetings. A Project Coordinator opens Extra Work.
2. **Order of the update:** the front door first, then the country copies. An older front door refuses totals that carry EdTech figures.

No SQL role file, schema or migration changed.

## Which schools count

Decided by the owner on 29 December 2026: this role works on the schools CCEOs and Program Leads assigned for EdTech, not on every school. `regional.Journey.Assigned` and `AssignedBy` say it; `view.journeys` returns only those and `view.everySchool` all. The country totals carry `assigned`, `coreAssigned` and `assignedReached`. Schools added by a Project Coordinator count, which the owner has not said in words.

## Chosen for the owner, easy to change

Own planning for this role; requests to a Country Director; no weekly report in
a week with a monthly one; reports of any period stay readable by a
Country Director once the Regional Vice President has accepted them.

## Left for later

- The native phone app was not changed. The phone changes are in the web app on a phone.
- Rows of tables stay 32 px high, as the owner fixed on 5 September. Buttons can be pressed over 44 px.
- A vendor's page has no history of past repairs.
- `/edtech/oversight` and `/edtech/workspace` still open for every role that had them; for this role they left the menu.

Not tested: real users, a real phone, countries on separate servers, Django connected.

## Partner Plans, 30 December 2026

The owner, on the same day: the Project Coordinator assigns schools to EdTech partners, the partners schedule activities with the school, the Project Coordinator tracks the partners' plan and implementation, and the Regional EdTech Lead has access to the schools, the plans and the implementation. EdTech loans are tracked by the Project Coordinator and the Business Transformation Officer.

What was missing was one page of plan and work: the days stood school by school inside each program.

- **Partner Plans** (`/edtech/partners?tab=plans`, `internal/edtech/partnerplans.go`) is now the first tab of Partners for whoever watches a country's EdTech: each partner's work as late, no day set, planned, to be confirmed and confirmed, then the same school by school. It filters by partner, program and standing, and downloads as a workbook. Nothing on it is typed.
- The Project Coordinator assigns schools from it and takes back one with no day. The lead ticks schools and sends a follow-up.
- Work whose day has passed is one line on the Project Coordinator's To-Do.
- EdTech loans needed no change: both already read them under Financing.
- No right, role file or migration changed. A country with its own copy keeps its partners' plans there, and the page says so.

The owner added the same day: the planning tool tracks planning and implementation by partner, and the work follows the application's partner workflow, from receiving the schools to scheduling, implementing and completing the activity by uploading its document (visit form or training attendance).

- Checked, no change needed: EdTech work already uses that workflow. The partner receives the school under Assigned Schools, sets the day, starts, uploads and hands in; without the document it cannot be handed in. Project Monitoring and Country Planning Oversight count it at each step.
- Added to Partner Plans: planned and implemented as a share of the work given to each partner, work that has started, and for every school which document the work needs and whether it is uploaded.
- `TestPartnerWorkIsTrackedStepByStepAndNeedsItsDocument` walks through it for a training and up to the upload for a visit.
