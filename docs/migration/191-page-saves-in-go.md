# 191 · The pages' remaining saves, in Go (2026-12-25)

Doc 189 left many pages that opened from Go but could not save with Django off. This document says which saves Go makes now, how each was tested, where Go differs from Django on purpose, and what is still missing. "Saved in Go" here means the gateway was run with no Django behind it (`EDIFY_EXISTING_APP_URL` unset).

Django stays the authority until cutover. Nothing here has been deployed.

## How a page's action works

`internal/desk` is the framework. A package registers routes: a path, the page whose permission opens it, a drawer that asks, and a save. `Desk.Dress` marks a page's own form as savable when a route answers it. A save runs in one transaction, answers in words when it refuses, and writes Django's audit row, notices and outbox rows.

Every action now opens a drawer. Where Django has a bare button, the drawer says what will happen and has the button.

## What Go saves now

| Area | Package | Actions |
|---|---|---|
| Schools and clusters | `schooldesk` | add, edit, change type, close, reopen, transfer (one, several, a district), match a holder, join and leave a cluster, edit, delete and score clusters, catchments, group trainings and meetings, undo, champion schools, mark a duplicate as unique |
| SSA | `ssadesk`, `iadesk` | enter, correct, confirm and return scores; link, create a school from, hold and ignore an unmatched row; verification, grading, duplicates, back-checks |
| My Plan and Planning | `plandesk`, `activities`, `coreforms` | edit, reschedule and cancel (one or several ticked), complete, evidence with pages joined into one PDF, attendance, partner dating, Core package work, work plan |
| Today and To-Do | `todaydesk`, `actiondesk` | the row decisions, weekly acceptance, snoozes, action centre, escalations, help feedback |
| Money | `moneydesk` | fund approvals, disbursements, holds, accountability, partner payments, closure and reopening, the country monthly budget, cost settings, budget amendments |
| Projects and partners | `projectdesk`, `partnerdesk`, `partnerprofile` | create and change projects, enrolment, capacity, oversight decisions, withdrawals, returns; create a partner, its team and status |
| Leadership | `leaddesk`, `countrydesk`, `debriefdesk`, `qualitydesk` | follow-ups, sends, requests, calendar events, insights and decisions, risks, debrief reviews, data issues |
| Targets and priorities | `targetdesk` | priorities, milestones, distributions, ceilings, catch-up plans, guidance, imports, measurement rules, planning years |
| People | `hrdesk`, `programmedesk`, `pddesk` | leave and cover, performance cycle, vacancies to offboarding, cases, surveys, recovery plans, professional development |
| Admin | `admindesk` | tickets, incidents, work items, repairs, the Activity Catalogue, accounts opened and closed, an organisation deleted, districts and Secondary District Groups |
| Messages, documents, loans, exports | `messagedesk`, `documents`, the loan packages | send, reply, archive, attach; a new document and its review; loan decisions; the page exports |

The per-address list is `190-save-ledger.md`. Its "unproved" rows that name this document were pressed with Django off but not replayed one by one against Django. Pages whose buttons post back to the page itself (User Management, Geographical Location Setup, the duplicate queue, the Unmatched SSA queue, leave approvals, the debrief report) are not rows of that ledger.

## How it was tested

- **Against Django, table by table.** The same steps were sent to Django and to Go on two copies of one database, and every table was compared. This was done for the money, planning, partner, amendment, admin setup and most HR saves. The steps are not kept in the repository.
- **Pressed with Django off.** A script opened every page as each role and sent every form and drawer it found: 3,347 saves tried, 2,338 saved, 1,008 refused in words. The remainder were defects, since fixed.
- **In the browser.** A production build of the web app over the gateway: about 800 pages opened by clicking. The bar for ticked rows was tested through its requests, not clicked.
- **Row menus, clicked as eleven roles.** Every kind of entry in the rows' Actions menus was opened in a browser on 40-odd pages. That found two defects, both fixed: the menu opened off the screen on a scrolled page, and the Salesforce ID was refused for work already handed in. Django takes the ID from anyone who may see the work.
- **CI's UI sweep** found that Loans, Target Distribution and Batch Payments fetched their export file as soon as the page opened. A feed's link to a file is now a plain link (`FeedLink`), fetched only when pressed.
- **Integration tests** in `internal/integration`, on a database built afresh by Django's migrations.

Some buttons appear only when a record is in a rare state, and the first sweeps missed those because the seed had none. They were found again by comparing every control in Django's templates with Go's routes, and by seeding the state. A button that needs a state nobody has thought of could still be missing.

## Still not Go's

Checked 2026-12-25 by opening every page address of Django's as sixteen accounts with Django off.

- **Pages with no Go version**, so their own actions are missing too:
  - Money: the Finance Command Center (`/accounts`), an activity's finance detail, the accountant's evidence review, a partner invoice, a submitted budget.
  - Activities: the closure workspace, evidence packet, timeline and completed activity record.
  - Schools and uploads: the Core School plan; the school upload, its preview and result; the SSA upload's preview and result; a bulk completion batch and its error report.
  - Impact Assessment: the review workspace and the partner evidence review.
  - Partners: one assignment's page (for the partner); Partner Monitoring for the Regional Vice President.
  - People and admin: one user's page (edit, invite, unlock, managed people), notification delivery health, a performance conversation's document, a pulse survey's answer page.
  - Help: the manager, the article editor and the per-role manual.
  - Sign-in: password reset, forced password change, authenticator set-up; also the offline page.
- **Dashboards of three roles**: HR is sent to HR Today and the Coordinator to Projects instead; the Regional Lead's does not open.
- **Old addresses** Django redirects and Go does not, such as `/analytics`, `/ssa`, `/impact`, `/decisions`, `/trainings`, `/fund-requests`, `/projects/filter`, `/leave-requests` and `/mfi-portal`. The page each leads to is in Go.
- **A person acting in another role's appointment** is refused by many pages and saves.
- **Not proved:** the OneTest results save was not compared with Django; file attachments made by Django in a message do not open from Go.

## Never saved in Django either

These have no control, or their view always fails: `/fund-requests/generate-request`, `/analytics/schedule-report`, `/analytics/customize-dashboard`, `/accounts/activities/<id>/netsuite-id`, `/schools/<id>/delete`, `/dashboard/cd-approve`, `/dashboard/cd-return`, `/accounts/monthly-request/action`, `/partner-oversight/allowance-grant`, `/my-plan/<id>/request-amendment`, `/strategic-priorities/action`. The performance cycle's separation and recovery-outcome actions have no button; Go makes them on their own records.

Four failed in Django and save in Go: a milestone's Define, the Business Transformation triage, a second budget rescan, and Create District, whose form posts to an address that does not exist.

## Differences kept on purpose

### Everywhere
- A blank or impossible date, a text longer than its column, and a choice not on the list are refused in words. Django often saves nothing silently, or fails.
- Buttons and links a role may not use are not drawn. A page with an unknown filter or year opens as it first opens.
- A save that is refused keeps nothing. Django sometimes keeps the first half.
- Refused attempts do not write Django's `unauthorized_*` rows or raise an Admin incident.
- Long lists on one record are shown whole, without a pager.
- A loan's reference and officer, school and place, and money lines are parted by a dot. Django's feed runs them together ("Not disbursedApproved").

### Schools, clusters and SSA
- A new school does not refile SSA rows parked under its ID; the Unmatched queue links them.
- An unmatched row's `_fy` note, which makes Django refuse the match, is not read as a score. The district is matched by exact name first. A school ID already used is refused in words.
- A decided row shows Matched or Ignored; Django shows Pending.
- Joining a cluster does not write the cluster's primary `cluster_service_district` row. Country roles may not schedule cluster sessions.
- An ownership transfer has no preview. Disbursed work keeps its old price. Graduating an ineligible champion school is refused.

### My Plan and Planning
- Cancelled work cannot be rescheduled; Django revives it. A move out of a frozen week is refused.
- Ticked rows are changed and priced one at a time, at most 50. Each has its own audit row. A partner's paired in-school work is left to its own drawer.
- Work whose rate is missing cannot be added to a Work Plan; Django adds it without a cost and tells the Country Director.
- Edit does not change an activity's school, project, training, purpose or focus.
- A partner cannot date a hand-over with a date in another format, and a hand-over ticked twice counts once.
- A school's Core package made for work that is then refused stays made. When two people take the same Core slot, the second gets the next free one.
- Route batch, recommendation and `school_location_confidence` rows are not written. Intermediate cost snapshots are kept.

### Evidence and completion
- A PDF only its owner can open is refused when joining pages. No second PDF is made of a single photo.
- The completion drawer does not start the work when opened. "+ Add School" is not offered in it.
- `daily_visit_batch.actual_field_cost_per_school` and the `bt.activity.state_changed` event are not written.

### Money
- Reopening an activity needs a reason. Reimbursement offers the amount due. A refused Close undoes its checklist.
- A week with no request shows its costs and says so; Django makes the request on opening.
- A voucher for something not in the queue is refused; Django shows the first item.
- A budget amendment is decided in a drawer with a note, and a decided row names its reviewer.
- NetSuite enqueueing (switched off by a flag) is not done.

### Partners and projects
- A reassignment that approves a hold request marks it suspended; Django leaves it requested. A slot given back clears the partner's name.
- A partner is deleted only when nothing names it. Django also deletes one that has project assignments or money allowed to it, with those rows.
- A partner's called-off work cannot be moved. Its cluster hand-overs are not dated in Go, because no form makes them.
- A school already in a project is refused. "Withdraw from project" opens its drawer with the reason when blocked.

### Leadership and targets
- A recorded decision cannot be recorded again. A rescan keeps reviewed findings and gives new ones short ids. An insight's confidence reads 90%; Django prints 1%.
- The RVP's project and annual decisions need a reason. A note needs an active Country Director.
- Accepting a cluster or Core training recommendation says where to plan it.
- A Country Director cannot approve an allocation that awaits Impact Assessment.
- Removing a target is a choice in its form. A blank line in an imported file does not shift the rows below it.

### People
- HR drawers offer only what the reader may do. Impact Assessment no longer opens pay amounts or compliance records.
- Closing an offboarding is refused when the account cannot be closed, and nobody closes their own. Nobody decides their own recovery plan.
- One leave request covers at most a year. Cover must be eligible. A probation extension is 1 to 365 days.
- A final rating is required before it is confirmed. The seven-day reminder at a quarter's end is sent only by the daily job.

### Admin
- User Management's Deactivate refuses one's own account. A deleted organisation's row has no link, because its page is not kept.
- An incident's or ticket's steps are each audited. A mapping review does not mark target ledgers.
- Geographical Location Setup lists districts and groups as tables with menus.

### Messages, Today and debriefs
- A new message starts from the record it is about. Recipients are of the sender's country. Conversations about no record are the Admin's.
- Replying to an archived conversation brings it back. A draft can be deleted and cannot hold files.
- Today's decisions and snoozes open drawers, and Undo is in "Snoozed".
- A Help rating asks for a comment in the same drawer.
- Only a debrief's readers may change its actions.

## Needs the owner before production

These files add database roles, functions and grants, and none may be applied to production without Edwin's approval: `action_desk_roles.sql`, `money_desk_roles.sql`, `completion_roles.sql`, `evidence_upload_roles.sql`, `partner_profile_roles.sql` (it can now delete a partner never given work), `documents_roles.sql`, `todo_roles.sql`, `messaging_roles.sql`, `loan_roles.sql`, `activities_roles.sql` and `roles.sql`. The loan portal's sign-in limits also need the web server's address trusted by the gateway, or every visitor counts as one.
