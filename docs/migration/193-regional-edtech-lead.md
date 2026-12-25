# 193. The Regional Education Technology Lead, and education technology in the countries

Requested by the owner on 25 December 2026 from the proposal for the role. Built on doc 192 (the RVP's direct reports). Not in production.

## What it is

The tool now plans, records and follows education technology (EdTech) from a country's plan to a school's working devices. Two decisions of the owner shape it:

- EdTech in a country is the **Project Coordinator's** work: they plan it and record it.
- A country's plan goes from the Project Coordinator to the **Regional Education Technology Lead**, and only after their approval to the **Regional Vice President (RVP)**.

`internal/edtech` holds it. Access comes from an administrator's appointment (doc 192) or, in a country, from the person's own role there. Every page, form, task and file asks on each request.

## Who does what

| | Project Coordinator | EdTech Lead | RVP | Country Director | Impact Assessment | Program Lead | Business Transformation Officer |
|---|---|---|---|---|---|---|---|
| Country EdTech plan | writes, submits | **approves first**, or returns | **approves second**, or returns | reads, drafts too | reads | | |
| Regional strategy | reads when in force | writes, submits | approves, then the COO | reads when in force | reads | | |
| Year's numbers for a country | proposes | reads | reads | proposes | **agrees** | | |
| Readiness, equipment, checks, lesson observations | records, corrects | reads | reads | reads | **confirms** or returns | | |
| Vendors, solutions, agreements | reads, asks | keeps | reads | decides whether a solution is used in the country | reads | | reads |
| A school's purchase | need, choice, money, order, delivery, rating | reads | reads | reads | confirms the delivery | | loan offers |
| Monthly review | attends, holds | calls, holds | attends | holds | reads | attends | |
| Success stories | writes | third approval | reads when published | reads when published | second approval | first approval | |
| Staff EdTech skills | own | | | assesses | | | |
| Lead's weekly and monthly reports | | writes | accepts | | | | |

CCEOs see a school's EdTech on its profile and do not record it. Nobody approves their own record. A story's fourth and last approval is given by the person an administrator names for the development team. The Online Training Coordinator reviews training content on a page of their own.

The Country Director and Associate Country Director reach their assigned countries. Every other regional position reads its field in every country, and acts only in its own region.

## The plan's path

Draft, waiting for the EdTech Lead, waiting for the RVP, approved. Either may return it with a reason, and it starts again at the EdTech Lead. An approved plan never changes: a change is the next version, and the approved version stays in force until the next one is approved. The RVP is not told about a plan, and cannot answer it, before the EdTech Lead has approved it.

## Pages

EdTech Workspace, Strategy and Plans, Oversight, Partners, Reviews and Tasks, Reports, Settings (administrator) and Training Content, under `/edtech/`; and one page for each school, vendor, purchase, event, review, story and document. `/regional/edtech` stays and is linked from Oversight. The menu shows a person only the pages that open for them.

## Rules worth knowing

- **Only what Impact Assessment confirmed counts.** Until then a record is shown as waiting.
- **A school's steps:** assessed, equipped, trained, in use, sustained. In use means working equipment used two hours or more in a normal week, from a check in the last six months.
- **The minimum for a core school each year:** readiness assessment, EdTech Foundations, one lesson observation, safe use reviewed and a maintenance plan.
- **Suggestions.** Nine rules notice what is due, such as equipment with no training after 30 days. A person plans it, passes it on or says why not. An administrator can change each number or switch a rule off.
- **Money is recorded, not moved.** The tool keeps what a purchase cost and how the school pays. No payment or loan is approved here. Currencies are never added together.
- **Learners.** A story with a child needs a signed consent, which only the people who judge the story can open. A withdrawn story's words and photo stop opening at once.
- **Reviews and reports** keep the figures of the day they were closed.
- **Reminders** run with the existing scheduler (`edtech_reminders`).

## On a phone with no signal

The phone app keeps a school's forms (readiness, equipment, check, lesson observation, fault) for a Project Coordinator: for up to 40 schools with a visit planned in the next 14 days, and for any school whose EdTech page they open. A form filled in without a signal, with its photo, waits in the phone's encrypted store and is sent when there is a connection. It carries one key, so sending it twice makes one record. A form the server refuses stays on the phone with the reason, to correct or delete.

## Database

A new schema, `edtech`, in four migrations (`internal/edtech/schema/migrations`; doc 194 adds a fifth). No existing table changes. Equipment and equipment checks are the existing School Evidence records.

`deploy/db/edtech_roles.sql` is new: an owner role and a read and write role for this schema only. The owner approved it, with the schema, on 25 December 2026. It is not applied to production yet.

## Tested

On local synthetic data only, never production.

| Suite | Result |
|---|---|
| EdTech workflows and refusals (`internal/integration/edtech_test.go`) | 10 of 10 pass. They follow each workflow to its end, try it as the wrong person, and open every linked page and form as 13 people |
| Go unit tests and `go vet` | pass |
| Go integration tests | 269 pass and none fail. 95 skip here because they compare with a running Django application |
| Web | type check, lint, unit tests and build pass |
| Phone | type check and 291 tests pass, the app bundles for Android, and the no-signal queue was run against a real local gateway: kept, sent, and sent again without a second record |
| Pages in the browser | EdTech Lead (phone and desktop), Project Coordinator, RVP, Country Director, Impact Assessment and Online Training Coordinator (phone): no layout or serious accessibility finding |

Django's tests were not run: no Django file changed.

## Loading, with 53,200 schools

One person at a time, on a 4-core machine. The first number is the first opening after a save, the second is any opening in the next minute.

| Page | First | Then |
|---|---|---|
| EdTech Lead's workspace | 654 ms | 104 ms |
| Project Coordinator's workspace | 767 ms | 120 ms |
| Project Coordinator's To-Do | 909 ms | 62 ms |
| Oversight | 624 ms | 11 ms |
| Data Quality | 827 ms | 177 ms |
| A school's page | 724 ms | 39 ms |
| RVP's dashboard | 697 ms | 16 ms |

Many people at once was not measured for these pages.

## Limits

**Partly:**
- The phone's offline forms were not tried on a real phone.
- `/dashboard` for Impact Assessment is still the existing application's page, as before.

**Waiting for configuration:**
- The people in doc 192's positions must be appointed. An administrator also appoints who approves the strategy after the RVP (the Chief Operating Officer) and who gives the last approval to a story. Until they are named, a strategy or a story waits at that step.
- The EdTech number for Uganda's core schools is not set. The Country Director or the Project Coordinator proposes it and Impact Assessment agrees it.
- Edify's own EdTech framework was not supplied. The ten readiness areas are a proposal.

**To decide by the owner:**
- `edtech_roles.sql` and the `edtech` schema for production.
- Two hours a week as the line for regular use.
- Who reviews training content: now the Online Training Coordinator or another EdTech Lead for the technical part, a Project Coordinator for local fit, and a Country Director or the RVP for mission.
