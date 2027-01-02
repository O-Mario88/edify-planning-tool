# 13. Defect register

Made by `platform/tools/audit/defects.py` from `defects.tsv`. The same list with every field is in [results/defects.json](results/defects.json), with the source files of each commit. A defect is marked fixed only after the check named beside it passed on the changed code.

| Severity | Fixed | Open |
|---|--:|--:|
| P0 | 1 | 0 |
| P1 | 25 | 0 |
| P2 | 67 | 0 |
| P3 | 36 | 8 |

## Open

### GO-094 · P3 · Clusters

An accountant can remove a school from a cluster with a hand-made request (also in the old app).

- Who and where: Accountant; country: All
- To see it: Send the request by hand
- Cause: The old right includes it
- Expected: Owner to decide
- Why it is open: Not offered on any screen

### GO-095 · P3 · Forms

One of these is too long to save does not say which or how long.

- Who and where: All; country: All
- To see it: Paste a very long text
- Cause: Database refusal translated
- Expected: Field and length
- Why it is open: Wording to change

### GO-096 · P3 · Money

The Accountability page reads a retired table and is always empty (also in the old app).

- Who and where: Accountant; country: All
- To see it: Open /accounts/accountability
- Cause: Retired table
- Expected: Leads to the current page
- Why it is open: To retire with the old app

### GO-097 · P3 · Partners

A retired database function for partner assignment writes no audit line.

- Who and where: Partner; country: All
- To see it: Call it directly in SQL
- Cause: Old field-work prototype
- Expected: Removed
- Why it is open: No page or program calls it; remove with the old app

### GO-098 · P3 · Planning

Plan sources for December 2027 shows the financial year beside a calendar month.

- Who and where: PL; country: All
- To see it: Open the plan sources drawer
- Cause: Title joins the month to the FY number
- Expected: December 2026
- Why it is open: Wording to change

### GO-099 · P3 · Projects

A project's own activity that is not a course cannot be chosen when several schools go to a partner.

- Who and where: Coordinator; country: All
- To see it: Tick project schools, assign
- Cause: The list holds governed courses only
- Expected: Offered too
- Why it is open: None exists in the test data; one school at a time works

### GO-100 · P3 · Projects (old app)

The old app's drawer still says Sundays are blocked.

- Who and where: Coordinator; country: All
- To see it: Open the drawer in the old app
- Cause: Old text
- Expected: Sundays warn
- Why it is open: Retired with the old app

### GO-101 · P3 · Settings (phone)

Settings and two-step sign-in open the website from the phone.

- Who and where: All; country: All
- To see it: Phone, More, Settings
- Cause: No screen in the app
- Expected: In the app, or said so
- Why it is open: Works in the browser; owner to say whether it is wanted in the app

## Fixed

### GO-001 · P0 · Exports

The Export button on Debriefs, Escalations, Personal Time Off, Decision Log and several cluster and advance lists gave every person's records in every country, restricted incidents and the raw audit log included.

- Who and where: All; country: All
- To see it: Open Debriefs as an officer, press Export CSV
- Cause: The export service read whole tables; the page's own scope was never applied
- Expected: A file holds what its page shows that reader, and only for roles with the export right
- Done: Each kind reads through its page's own scoped reader and asks for data.export
- Commit `c6f0295a` (34 source files); checked again by: TestAFileHoldsOnlyWhatItsReaderMayOpen

### GO-002 · P1 · Core

Two saves that deadlocked in the database: one was lost with a vague message.

- Who and where: All; country: All
- To see it: Press Save on the same plan twice at once
- Cause: A deadlock undone by PostgreSQL was not tried again; a presence stamp then disabled the retry
- Expected: Both saves made
- Done: The request is made again
- Commit `7ce3557c` (6 source files); checked again by: TestTwoSavesThatDeadlockAreBothMade

### GO-003 · P1 · Core

Every page hung once all database connections were taken by pages waiting for a second one.

- Who and where: All; country: All
- To see it: Open many pages at once
- Cause: A reader held one connection while asking for another
- Expected: No waiting on itself
- Done: Second reads use the held connection
- Commit `14bb4f68` (16 source files); checked again by: unit test in internal/deadlock and load test

### GO-004 · P1 · Dashboard

Five invented tabs showed other teams' debriefs on the Program Lead dashboard.

- Who and where: Program Lead; country: All
- To see it: Open /dashboard as a lead
- Cause: The Go page was a stand-in, not a port
- Expected: The five real views over the lead's own team
- Done: Rebuilt from the old rules
- Commit `0377bfe6` (20 source files); checked again by: TestSixCountriesAndTheThirtyWaysAcross

### GO-005 · P1 · Dashboard

The Admin dashboard was a stand-in with invented content.

- Who and where: Admin; country: All
- To see it: Open /dashboard as Admin
- Cause: Stand-in page
- Expected: Platform work first, then the overview
- Done: Rebuilt
- Commit `77bfda27` (7 source files); checked again by: page comparison, doc 191

### GO-006 · P1 · Dashboard

The regional dashboard was a stand-in.

- Who and where: RVP; country: All
- To see it: Open /dashboard as RVP
- Cause: Stand-in page
- Expected: The old dashboard's figures and drill-down
- Done: Rebuilt
- Commit `14d6c5e3` (16 source files); checked again by: TestACountrysWorkReachesTheRegionalDashboard

### GO-007 · P1 · Evidence

Evidence could not be added to partner work.

- Who and where: Partners, CCEO; country: All
- To see it: Open partner work, add a photo
- Cause: The upload's right was asked of the wrong person
- Expected: Added
- Done: Right corrected
- Commit `57077f89` (22 source files); checked again by: TestAPartnersWorkGoesFromAssignmentToPayment

### GO-008 · P1 · Exports

School directory and visit files were given country-wide, and to roles whose rights exclude exporting data.

- Who and where: CCEO, HR, partners, lenders; country: All
- To see it: Open School Directory as an officer, press Export
- Cause: The kind was gated by page access, not by the export right
- Expected: Refused, and the button is not drawn
- Done: Allowed() asks for data.export; buttons hidden
- Commit `c6f0295a` (34 source files); checked again by: TestAFileHoldsOnlyWhatItsReaderMayOpen

### GO-009 · P1 · Exports (web)

A file of several ticked rows held only the last of them.

- Who and where: Roles with export; country: All
- To see it: Tick three rows, export
- Cause: The web passed on only the last of repeated values
- Expected: The file holds every ticked row
- Done: The whole query is passed on
- Commit `6cc2ee46` (101 source files); checked again by: platform/web/src/app/api/quick-export/route.test.ts

### GO-010 · P1 · Finance year

The new financial year's roll-over did not run without Django.

- Who and where: Admin; country: All
- To see it: Stop Django over 1 October
- Cause: Django job not ported
- Expected: The year opens
- Done: Go job
- Commit `c225957d` (11 source files); checked again by: year roll-over tests

### GO-011 · P1 · IA

IA Learning and IA Operations were stand-ins.

- Who and where: IA; country: All
- To see it: Open /ia/learning
- Cause: Stand-in pages
- Expected: The old pages
- Done: Rebuilt
- Commit `14bb4f68` (16 source files); checked again by: page comparison

### GO-012 · P1 · IA

IA home and the Outcomes and Impact reports were unavailable once two years of scores existed.

- Who and where: IA; country: All
- To see it: Add a second year of scores
- Cause: Unported branch handed to Django
- Expected: The report
- Done: Branch ported
- Commit `b405455d` (70 source files); checked again by: TestARecommendationFollowsItsSchoolsWork

### GO-013 · P1 · Impact

Change stories could not be reviewed: accept, return and publish did nothing.

- Who and where: IA; country: All
- To see it: Open a story as IA
- Cause: Reading was built, deciding was not
- Expected: IA decides and the author is told
- Done: Built, with audit and notices
- Commit `6cc2ee46` (101 source files); checked again by: acceptance_impact_test.go

### GO-014 · P1 · Lending

Lending evidence (use of the loan, enrolment, outputs, teachers, conclusions) could not be checked.

- Who and where: IA; country: All
- To see it: Open the lending evidence queue
- Cause: Reading was built, deciding was not
- Expected: Verified or returned with a reason
- Done: Built for all five kinds
- Commit `6cc2ee46` (101 source files); checked again by: acceptance_lending_test.go

### GO-015 · P1 · Lists

Lists were unavailable past the first page of rows.

- Who and where: All; country: All
- To see it: Open page 2 of a long list
- Cause: Later pages were handed to Django
- Expected: Page 2
- Done: Paging ported
- Commit `b405455d` (70 source files); checked again by: page 2 walk of every list

### GO-016 · P1 · Lists

Page 2 and later of the record tables did not open.

- Who and where: All; country: All
- To see it: Open page 2 of a district's schools
- Cause: Handed to Django
- Expected: Page 2
- Done: Ported
- Commit `b405455d` (70 source files); checked again by: page 2 walk of every list

### GO-017 · P1 · Money

A part-paid month's advance was overstated.

- Who and where: Accountant; country: All
- To see it: Pay half a month, open Disbursements
- Cause: The SQL summed the whole month twice
- Expected: The paid part only
- Done: Query corrected
- Commit `d65d0018` (3 source files); checked again by: money path tests

### GO-018 · P1 · Performance

An agreed review could not go to calibration except by returning it.

- Who and where: Lead, HR; country: All
- To see it: Agree a review at year end
- Cause: The step had no door
- Expected: Send for calibration
- Done: Step added
- Commit `5d0314c9` (8 source files); checked again by: TestAPerformanceReviewGoesFromTheDraftToTheArchive

### GO-019 · P1 · Planning

A training linked to a second intervention could not be planned.

- Who and where: CCEO; country: All
- To see it: Plan a training whose course has two
- Cause: The mapping was read as unique
- Expected: Planned with the intervention chosen
- Done: All mappings read
- Commit `fc362155` (13 source files); checked again by: TestAClusterMeetsTrainsAndCountsWhoCame

### GO-020 · P1 · Planning

Half of an in-school training pair, once returned, could not be sent again.

- Who and where: CCEO; country: All
- To see it: Return the training, correct it, submit
- Cause: The pair was asked for as a whole
- Expected: The returned half goes alone
- Done: Checked by half
- Commit `87ce3a6e` (2 source files); checked again by: TestAReturnedTrainingIsSentAgainWithoutItsVisit

### GO-021 · P1 · Priorities

Another country's own priorities were listed.

- Who and where: All; country: All
- To see it: Open Strategic Priorities in a country with its own
- Cause: No country filter on country-owned priorities
- Expected: Only the reader's country and the shared ones
- Done: Country condition added
- Commit `f5b5c98b` (29 source files); checked again by: TestSixCountriesAndTheThirtyWaysAcross

### GO-022 · P1 · Security

The check that the audit log was not altered did not run without Django.

- Who and where: Admin; country: All
- To see it: Stop Django, open System Health
- Cause: The seal check was a Django job
- Expected: The check runs in Go
- Done: Go job and page check
- Commit `f5b5c98b` (29 source files); checked again by: System Health, 51 checks

### GO-023 · P1 · Targets

Approved targets could never be changed (also in the old app).

- Who and where: IA, CD; country: All
- To see it: Approve a target, ask for a change
- Cause: No amendment path
- Expected: A change with a second person's agreement
- Done: Amendment request and decision built
- Commit `495228a8` (17 source files); checked again by: TestACountryPriorityBecomesAnOfficersResult

### GO-024 · P1 · Targets

Impact Assessment could not approve a team's quarterly spread.

- Who and where: IA; country: All
- To see it: Submit a spread, open it as IA
- Cause: Wrong office checked
- Expected: IA approves
- Done: Office check corrected
- Commit `495228a8` (17 source files); checked again by: TestACountryPriorityBecomesAnOfficersResult

### GO-025 · P1 · Targets

Strategic Priorities was empty for every role.

- Who and where: All; country: All
- To see it: Open the page
- Cause: A filter compared unlike keys
- Expected: The year's priorities
- Done: Filter corrected
- Commit `495228a8` (17 source files); checked again by: TestACountryPriorityBecomesAnOfficersResult

### GO-026 · P1 · To-Do

The To-Do queue was a stand-in; lists were lost for missing read rights and once targets were approved.

- Who and where: All; country: All
- To see it: Compare /todos with the old app
- Cause: Simplified rules, missing database grants, one failing list hid the rest
- Expected: The old app's own queue
- Done: Rebuilt from its rules; each list read on its own
- Commit `61e4ca88` (47 source files); checked again by: To-Do comparison, identical

### GO-027 · P2 · Batch Payments

Single payments could not be ticked for a payment file, only all of them, and a partner was shown by code.

- Who and where: Accountant, Admin; country: All
- To see it: Open Batch Payments
- Cause: The page read the old page without its table's ticks
- Expected: Ticks per row, Export selected, the partner's name
- Done: The table and its export form are drawn by the server
- Commit `6cc2ee46` (101 source files); checked again by: TestAPaymentFileHoldsTheTickedPayments

### GO-028 · P2 · Business Transformation

The loan portfolio and the referrals never appeared on the overview.

- Who and where: BT officer, RVP and others; country: All
- To see it: Open Business Transformation
- Cause: The old page fetched them after opening
- Expected: Both tables
- Done: Go reads and pages both; a role that sees totals only is told so
- Commit `b5882eb9` (35 source files); checked again by: TestNoPageWaitsForAPartThatNeverComes

### GO-029 · P2 · Cache

A cached dashboard page repeated its sections and could be stale.

- Who and where: Leads; country: All
- To see it: Open twice
- Cause: The cached value was changed in place
- Expected: A fresh copy
- Done: Copied on reading
- Commit `0377bfe6` (20 source files); checked again by: unit test

### GO-030 · P2 · Clusters

School Participation was wrong.

- Who and where: CCEO; country: All
- To see it: Mark who came, open Cluster Oversight
- Cause: Invited counted as attended
- Expected: Those who came
- Done: Same rule as the old app
- Commit `fc362155` (13 source files); checked again by: TestAClusterMeetsTrainsAndCountsWhoCame

### GO-031 · P2 · Clusters

The cluster session drawer opened for roles refused at the end.

- Who and where: Several; country: All
- To see it: Open it as IA
- Cause: Gate only on saving
- Expected: Refused at once
- Done: Gate on opening
- Commit `fc362155` (13 source files); checked again by: role replay

### GO-032 · P2 · Core Schools

The Planning Queue, Impact and Performance tabs said "Loading…" for ever, and the school list was drawn twice.

- Who and where: CCEO, PL, Admin and others; country: All
- To see it: Open Core Schools, choose the second tab
- Cause: The old page fetched each tab when it was opened; Go sent the waiting line and stacked the contents below
- Expected: Each tab holds its own contents
- Done: The contents are in the tabs, once; the queue's next step is a button
- Commit `b5882eb9` (35 source files); checked again by: TestNoPageWaitsForAPartThatNeverComes

### GO-033 · P2 · Core schools

A core school whose School ID holds letters could open none of its drawers.

- Who and where: CCEO, IA; country: All
- To see it: Open JR-0004, press an action
- Cause: The address rule allowed digits only
- Expected: Opens
- Done: Letters allowed
- Commit `6cc2ee46` (101 source files); checked again by: TestACoreSchoolBecomesAChampion

### GO-034 · P2 · Country Map (phone)

The map card showed "The map could not load. Try again" and an empty table.

- Who and where: CD, IA, RVP and others; country: All
- To see it: Phone, More, Country Map
- Cause: The browser filled the card on the old page
- Expected: The sub-regions and their figures
- Done: A row for each sub-region, counted from the records
- Commit `b5882eb9` (35 source files); checked again by: TestTheCountryMapsRowsAddUpToTheCountry

### GO-035 · P2 · EdTech

Nothing was suggested where trained schools hardly use their devices.

- Who and where: Coordinator; country: All
- To see it: Train, then record 1 hour a week
- Cause: Rule missing
- Expected: EdTech Integration training suggested
- Done: Rule added
- Commit `c6f0295a` (34 source files); checked again by: TestWhatASchoolNeedsNextIsSuggestedAndAnswered

### GO-036 · P2 · Exports

The directory file ignored most of the page's filters.

- Who and where: All; country: All
- To see it: Filter by district, export
- Cause: Three of the filters were passed
- Expected: All of them
- Done: Every filter passed
- Commit `c6f0295a` (34 source files); checked again by: TestAFileHoldsOnlyWhatItsReaderMayOpen

### GO-037 · P2 · Exports

A payment voucher said December 2027 for December of FY 2027 (also in the old app).

- Who and where: Accountant; country: All
- To see it: Print a December voucher
- Cause: The financial year was used as the calendar year
- Expected: December 2026
- Done: Month named from the year's start
- Commit `c6f0295a` (34 source files); checked again by: aboutfile unit tests

### GO-038 · P2 · Exports

The disbursement list had no School ID.

- Who and where: Accountant; country: All
- To see it: Export disbursements
- Cause: Column missing
- Expected: School ID in every list of schools
- Done: Column added
- Commit `c6f0295a` (34 source files); checked again by: TestAFileHoldsOnlyWhatItsReaderMayOpen

### GO-039 · P2 · Exports

Files did not say their title, period, year, country, filters, date or totals.

- Who and where: All; country: All
- To see it: Open any file
- Cause: Never written
- Expected: A description in each
- Done: Sheet or lines added to every file
- Commit `c6f0295a` (34 source files); checked again by: TestAFileHoldsOnlyWhatItsReaderMayOpen

### GO-040 · P2 · Exports

A download needed two requests answered by the same server, so it would fail behind several.

- Who and where: All; country: All
- To see it: Run two gateways
- Cause: The file was kept in memory between them
- Expected: One request
- Done: The file comes in the first answer
- Commit `c6f0295a` (34 source files); checked again by: exports unit tests

### GO-041 · P2 · Exports

Export lists of people and partners named other countries' staff.

- Who and where: All; country: All
- To see it: Open an export's Whose list
- Cause: No country filter
- Expected: This country's only
- Done: Filter added
- Commit `c79ad32e` (24 source files); checked again by: TestSixCountriesAndTheThirtyWaysAcross

### GO-042 · P2 · Filters

An unknown filter in a link silently dropped the others.

- Who and where: All; country: All
- To see it: Open ?x=1&district=2
- Cause: The whole query was refused
- Expected: The known ones apply
- Done: Read one by one
- Commit `b405455d` (70 source files); checked again by: query walk

### GO-043 · P2 · Follow-ups

A follow-up about one school asked for up to 25 others.

- Who and where: CD, RVP; country: All
- To see it: Follow up a school
- Cause: The list was taken from the page's scope
- Expected: The school named
- Done: Only the named school
- Commit `ce9cc11f` (2 source files); checked again by: TestADirectorsFollowUpReachesTheOfficerAndCloses

### GO-044 · P2 · Guidance

A guidance notice did not open the acknowledgement.

- Who and where: CCEO; country: All
- To see it: Press the notice
- Cause: General link
- Expected: The acknowledgement
- Done: Exact link
- Commit `b405455d` (70 source files); checked again by: link walk

### GO-045 · P2 · Imports

The class results upload did not answer at an address without its final slash.

- Who and where: IA; country: All
- To see it: Post to /ia/school-evidence
- Cause: The route kept the slash
- Expected: Both forms
- Done: Route matching corrected for every page
- Commit `c6f0295a` (34 source files); checked again by: TestClassResultsAreUploadedFromTheirTemplate

### GO-046 · P2 · Leave

A leave request could not be cancelled.

- Who and where: All; country: All
- To see it: Ask for leave, change your mind
- Cause: No action
- Expected: Cancel
- Done: Built
- Commit `5d0314c9` (8 source files); checked again by: TestLeaveGoesFromTheRequestToThePlan

### GO-047 · P2 · Leave

The person named as cover was not told until approval.

- Who and where: All; country: All
- To see it: Name a cover
- Cause: No notice
- Expected: Told and asked
- Done: Built
- Commit `5d0314c9` (8 source files); checked again by: TestLeaveGoesFromTheRequestToThePlan

### GO-048 · P2 · Leave

Cover lists and lead leave notices reached other countries.

- Who and where: All; country: All
- To see it: Ask for leave in Uganda
- Cause: No country filter
- Expected: Same country
- Done: Filter added
- Commit `5d0314c9` (8 source files); checked again by: TestSixCountriesAndTheThirtyWaysAcross

### GO-049 · P2 · Leave

Maternity leave asked for a Program Lead's approval.

- Who and where: HR; country: All
- To see it: Ask for maternity leave
- Cause: Wrong approver rule
- Expected: HR decides
- Done: Rule corrected
- Commit `57077f89` (22 source files); checked again by: TestLeaveGoesFromTheRequestToThePlan

### GO-050 · P2 · Leave Approvals

A request's counts stood against the wrong labels: Activities showed the plan items, Plan Items the partner work, and so on.

- Who and where: PL, CD, HR; country: All
- To see it: Open a leave request with affected work
- Cause: The old page writes each count above its label and the reading took the one below
- Expected: Each count beside its own label
- Done: Each check and count is a labelled row
- Commit `6cc2ee46` (101 source files); checked again by: TestTheRequestsCountsStandBesideTheirOwnLabels

### GO-051 · P2 · Loans

The lending gap counted other countries.

- Who and where: CD; country: All
- To see it: Open the CD dashboard
- Cause: No country filter
- Expected: This country
- Done: Filter added
- Commit `14d6c5e3` (16 source files); checked again by: TestSixCountriesAndTheThirtyWaysAcross

### GO-052 · P2 · Loans

Partner work was missing from people totals.

- Who and where: BT; country: All
- To see it: Compare totals
- Cause: Assigned partner ignored
- Expected: Counted
- Done: Added
- Commit `14d6c5e3` (16 source files); checked again by: figure comparison

### GO-053 · P2 · Messages, Notifications (phone)

Messages, the notification centre and record pages opened the website instead of the app.

- Who and where: All; country: All
- To see it: Press the message or bell icon on the phone
- Cause: These pages had no screen in the app
- Expected: Read and answered in the app
- Done: Screens built; every page the server draws opens in the app
- Commit `6cc2ee46` (101 source files); checked again by: platform/mobile/src/__tests__/inbox.test.ts

### GO-054 · P2 · Money

An officer was never told their accounts were cleared.

- Who and where: CCEO; country: All
- To see it: Clear an account
- Cause: No notice
- Expected: Told
- Done: Added
- Commit `107c2455` (6 source files); checked again by: TestANewSchoolGoesFromTheRegisterToClearedAccounts

### GO-055 · P2 · Money

A receipt was lost when the form was refused.

- Who and where: CCEO; country: All
- To see it: Attach a receipt, miss a field
- Cause: The staged file was dropped
- Expected: Kept
- Done: Kept until saved
- Commit `d65d0018` (3 source files); checked again by: money path tests

### GO-056 · P2 · Money

Under-spending explained without returning money can never be cleared (also in the old app).

- Who and where: Accountant; country: All
- To see it: Explain an under-spend with no return
- Cause: No rule for it
- Expected: The accountant clears it once the lead agrees
- Done: Owner decided 2026-12-26. The lead and the accountant each see the shortfall and its explanation; the accountant accepts it by a tick
- Commit `d3abafef` (16 source files); checked again by: TestExplainedUnderSpendingIsClearedByTheAccountantAfterTheLeadAgrees

### GO-057 · P2 · Money

A confirmed invoice for work then cancelled stays listed as payable but refuses (also in the old app).

- Who and where: Accountant; country: All
- To see it: Cancel the work after confirming
- Cause: No rule for it
- Expected: The accountant voids it with a reason
- Done: Owner decided 2026-12-26. Void Invoice, offered only when work on it was cancelled; the partner is told
- Commit `d3abafef` (16 source files); checked again by: TestAnInvoiceWhoseWorkWasCancelledIsVoidedByTheAccountant

### GO-058 · P2 · Money

The admin budget breakdown opened nothing.

- Who and where: Admin; country: All
- To see it: Press Breakdown
- Cause: Route missing
- Expected: The breakdown
- Done: Added
- Commit `15d84811` (6 source files); checked again by: drawer walk

### GO-059 · P2 · Navigation

On a computer, tabs past the end of a long row could not be reached (To-Do, Cluster Oversight, Verification).

- Who and where: All; country: All
- To see it: Open Cluster Oversight at 1440 wide
- Cause: The rail hides what does not fit; the old site's script that folds it was not ported
- Expected: They fold into More
- Done: RailMore on every rail
- Commit `3b7ecb09` (17 source files); checked again by: RailMore.test.tsx and ten-width sweep

### GO-060 · P2 · Navigation

About 20 pages had no way in for roles that may open them.

- Who and where: Several; country: All
- To see it: Compare menus with rights
- Cause: Links left out
- Expected: A link on the page before
- Done: Declared in page_doors.go
- Commit `c79ad32e` (24 source files); checked again by: ways_in_test.go

### GO-061 · P2 · Navigation

Buttons were offered for steps that would be refused (Edit, Invite, Reschedule, Complete, Verify on finished or waiting work).

- Who and where: All; country: All
- To see it: Press each offered button as each role
- Cause: Buttons not tied to the rule behind them
- Expected: Offered only when it will work
- Done: Each button asks its rule
- Commit `57077f89` (22 source files); checked again by: role replay, 11,749 tries

### GO-062 · P2 · Notices

A money notice stayed open after its request was decided, paid or cleared (also in the old app).

- Who and where: All; country: All
- To see it: Approve a request, open the bell
- Cause: Nothing closed it
- Expected: Closed with the decision
- Done: Settled in the same save
- Commit `e8ebee71` (8 source files); checked again by: money path tests

### GO-063 · P2 · Notices

Invoice, weekly and accountability notices opened a general page.

- Who and where: Accountant, partners; country: All
- To see it: Press the notice
- Cause: Link to the list
- Expected: The exact record
- Done: Exact links
- Commit `107c2455` (6 source files); checked again by: TestAPartnersWorkGoesFromAssignmentToPayment

### GO-064 · P2 · Notices

A message notice or money notice opened a general page rather than its record.

- Who and where: All; country: All
- To see it: Press each kind of notice
- Cause: General links
- Expected: The exact record
- Done: Exact links
- Commit `107c2455` (6 source files); checked again by: TestAMessageReachesThePhoneAndIsReadInItsConversation

### GO-065 · P2 · Offline

A visit could not be completed offline, and a repeat read as an error.

- Who and where: CCEO; country: All
- To see it: Complete offline, reconnect twice
- Cause: Not queued; no repeat key
- Expected: Once, and "saved already"
- Done: Queued with a key
- Commit `27259b5f` (5 source files); checked again by: offline tests, 34

### GO-066 · P2 · Partners

Several schools could not be handed to a partner for a training; the form never asked which training.

- Who and where: CCEO, PL; country: All
- To see it: Tick schools, choose In-school Training
- Cause: The save handed on and nothing was behind it
- Expected: Asks for the training and saves
- Done: Built, with the same rules as one school
- Commit `6cc2ee46` (101 source files); checked again by: TestSeveralSchoolsArePlannedInOneSave

### GO-067 · P2 · People development

The staff development form could not be downloaded as a PDF.

- Who and where: PL, HR; country: All
- To see it: Open a plan, press PDF
- Cause: Not built in Go
- Expected: The filled form as a PDF
- Done: Built
- Commit `6cc2ee46` (101 source files); checked again by: acceptance_leading_test.go

### GO-068 · P2 · Performance

HR could approve again and undo calibration.

- Who and where: HR; country: All
- To see it: Approve twice
- Cause: No state check
- Expected: Refused
- Done: State checked
- Commit `5d0314c9` (8 source files); checked again by: TestAPerformanceReviewGoesFromTheDraftToTheArchive

### GO-069 · P2 · Performance

A signed conversation could not be reopened.

- Who and where: HR; country: All
- To see it: Reopen it
- Cause: Missing action and database right
- Expected: Reopened with a reason
- Done: Built
- Commit `5d0314c9` (8 source files); checked again by: TestAPerformanceReviewGoesFromTheDraftToTheArchive

### GO-070 · P2 · Performance

Performance Reviews showed HR's register to a lead.

- Who and where: Program Lead; country: All
- To see it: Open it as a lead
- Cause: Same page for both
- Expected: The lead's team
- Done: Own page
- Commit `f5b5c98b` (29 source files); checked again by: role replay

### GO-071 · P2 · Phone app

More tabs and Next were off the screen on 320 and 360 phones.

- Who and where: All; country: All
- To see it: Open Planning at 320 in the phone app
- Cause: The rail and the pager did not give way
- Expected: All controls on screen
- Done: Tabs shrink, pager wraps
- Commit `2d0f5cfa` (5 source files); checked again by: phone sweep

### GO-072 · P2 · Phone app

Pages known to the server only with a closing slash were reported as not found.

- Who and where: PL, Accountant and others; country: All
- To see it: Open Planning Monitor from a link on the phone
- Cause: The app asked for one spelling only
- Expected: Both spellings open the page
- Done: The app tries the other spelling
- Commit `6cc2ee46` (101 source files); checked again by: platform/mobile/src/__tests__/clients.test.ts

### GO-073 · P2 · Planning

Work could be planned on a public holiday.

- Who and where: All; country: All
- To see it: Plan on Christmas Day
- Cause: Restrictions lifted 2026-09-30
- Expected: Refused (owner, 2026-12-26)
- Done: Block in every planning path, old and new
- Commit `5aa70082` (24 source files); checked again by: holiday tests in Go and Django

### GO-074 · P2 · Planning

Plan and budget downloads failed with a filter, a person or a district.

- Who and where: Leads, IA; country: All
- To see it: Filter, then export
- Cause: Branch handed to Django
- Expected: The file
- Done: Ported
- Commit `b405455d` (70 source files); checked again by: export walk

### GO-075 · P2 · Planning

A Country Director could not record their own visits.

- Who and where: CD; country: All
- To see it: Plan a visit as CD, complete it
- Cause: Handed to Django
- Expected: Saved
- Done: Ported
- Commit `57077f89` (22 source files); checked again by: role replay

### GO-076 · P2 · Planning (old app)

A visit made on a holiday could not be completed as an in-school training.

- Who and where: CCEO; country: All
- To see it: Complete a 1 January visit as a training
- Cause: The planning check ran on work already done
- Expected: Recorded
- Done: Check skipped for work already on its day
- Commit `7b412202` (1 source files); checked again by: test_completion_purpose

### GO-077 · P2 · Policies

A new person's policies to read were not recorded when they signed in.

- Who and where: New staff; country: All
- To see it: Add a person, sign in
- Cause: Signal not ported
- Expected: Recorded at sign-in
- Done: Ported
- Commit `42d209fa` (5 source files); checked again by: TestAPolicyGoesFromItsFileToItsReadersAnswers

### GO-078 · P2 · Projects

The open project's schools never appeared.

- Who and where: Coordinator, Admin and others; country: All
- To see it: Open Projects
- Cause: The old card fetched its schools when opened
- Expected: The schools, with Schedule and Assign
- Done: The first twelve schools stand under the card, the rest one link away
- Commit `b5882eb9` (35 source files); checked again by: TestNoPageWaitsForAPartThatNeverComes

### GO-079 · P2 · Recommendations

A cancelled or declined plan never gave its recommendation back.

- Who and where: CCEO; country: All
- To see it: Plan from a recommendation, cancel
- Cause: Signal not ported
- Expected: The school is recommended again
- Done: Ported
- Commit `42d209fa` (5 source files); checked again by: TestARecommendationFollowsItsSchoolsWork

### GO-080 · P2 · School Directory, school page (phone)

Several buttons of the School Directory and of a school's page sent the person to the website.

- Who and where: All; country: All
- To see it: Open School Directory on the phone, open a school's menu
- Cause: The app had no form for these addresses
- Expected: The form opens in the app
- Done: The app's own forms are used; only files and site-only addresses go to the browser
- Commit `6cc2ee46` (101 source files); checked again by: platform/mobile/src/__tests__/schoolActions.test.ts

### GO-081 · P2 · Schools

School names were cut in the middle on phones up to 375 wide.

- Who and where: All; country: All
- To see it: Open School Directory at 320
- Cause: Fixed column widths left 30px for the name
- Expected: Whole names
- Done: Narrower ID column, Actions as an icon
- Commit `3b7ecb09` (17 source files); checked again by: ten-width sweep

### GO-082 · P2 · Schools

School names were cut at the edge on laptops, so three schools read the same.

- Who and where: All; country: All
- To see it: Open School Directory at 1280
- Cause: One line for every name
- Expected: Whole names
- Done: They wrap
- Commit `2d0f5cfa` (5 source files); checked again by: DirectoryList.test.tsx

### GO-083 · P2 · Schools

An Admin could not delete a school added by mistake.

- Who and where: Admin; country: All
- To see it: Open the school, look for Delete
- Cause: Not built in Go
- Expected: Admin only, never while work is under way
- Done: Built; the row is kept and marked deleted
- Commit `6cc2ee46` (101 source files); checked again by: TestAnAdminDeletesASchoolAddedByMistake

### GO-084 · P2 · Settings

A cost rate with a regional reference could not be edited.

- Who and where: Admin; country: All
- To see it: Edit it
- Cause: Branch handed to Django
- Expected: Saved
- Done: Ported
- Commit `b405455d` (70 source files); checked again by: save walk

### GO-085 · P2 · Setup

A country could be made on a server that held another system.

- Who and where: Admin; country: New
- To see it: Point the form at a used server
- Cause: No check
- Expected: Refused
- Done: Check added
- Commit `2cc3fde3` (1 source files); checked again by: TestACountryIsNotMadeBesideAnotherSystem

### GO-086 · P2 · Smart Route

The map was 100px wide between two panels on a 1024 screen.

- Who and where: CCEO, Lead; country: All
- To see it: Open Smart Route at 1024
- Cause: Three fixed panels
- Expected: A usable map
- Done: The list goes under the map
- Commit `3b7ecb09` (17 source files); checked again by: ten-width sweep

### GO-087 · P2 · Speed

The visit rule was read school by school.

- Who and where: CCEO, IA; country: All
- To see it: Open Planning with 700 schools
- Cause: One query a school
- Expected: One query
- Done: Read together
- Commit `2fc7f22f` (50 source files); checked again by: timing walk

### GO-088 · P2 · Speed

The dashboard took 3 to 4 s and To-Do 2 s where a team holds 10,000 schools.

- Who and where: Program Lead; country: All
- To see it: Open /dashboard on the 42,700-school copy
- Cause: The database was asked once for every officer, twice a page
- Expected: Under 2 s before any cache
- Done: The whole team read once
- Commit `a4f10400` (13 source files); checked again by: 122 pages compared before and after; load test

### GO-089 · P2 · Speed

Fund Approvals asked four questions for each waiting invoice.

- Who and where: Program Lead; country: All
- To see it: Open it with 100 waiting invoices
- Cause: Leads looked up invoice by invoice
- Expected: One set of questions
- Done: Read together
- Commit `a4f10400` (13 source files); checked again by: page comparison; TestAPartnersWorkGoesFromAssignmentToPayment

### GO-090 · P2 · Targets

My Targets' area drawer was missing.

- Who and where: All; country: All
- To see it: Open an area
- Cause: Route missing
- Expected: The drawer
- Done: Added
- Commit `495228a8` (17 source files); checked again by: drawer walk

### GO-091 · P2 · Targets

Team Targets and Guidance showed invented content.

- Who and where: IA, Leads; country: All
- To see it: Open them
- Cause: Stand-in
- Expected: The old pages
- Done: Rebuilt
- Commit `b405455d` (70 source files); checked again by: page comparison

### GO-092 · P2 · Telemetry

Request times were not recorded.

- Who and where: Admin; country: All
- To see it: Open System Health
- Cause: Django middleware not ported
- Expected: Recorded
- Done: Go middleware
- Commit `f5b5c98b` (29 source files); checked again by: System Health, 51 checks

### GO-093 · P2 · Telemetry

System Health had been replaced by a smaller page.

- Who and where: Admin; country: All
- To see it: Compare the pages
- Cause: Simplified
- Expected: All 51 checks
- Done: Rebuilt
- Commit `f5b5c98b` (29 source files); checked again by: System Health, 51 checks

### GO-102 · P3 · About 50 lists

Page numbers under a list were a column of links, and an empty list said its message twice in capitals.

- Who and where: All; country: All
- To see it: Open a list of more than fifty rows, or one with none
- Cause: Read from the old page's markup as plain text
- Expected: A pager, and the message once
- Done: Both are drawn as what they are
- Commit `b5882eb9` (35 source files); checked again by: TestThePagerLeadsToItsPages, TestAnEmptyTableSaysItsMessageOnce

### GO-103 · P3 · Batch Payments (web)

The switch between advances and partner payments ran off a 320 screen.

- Who and where: Accountant, Admin; country: All
- To see it: Open at 320
- Cause: Two long labels in one row
- Expected: One row, the rest under More
- Done: The switch is a tab rail
- Commit `6cc2ee46` (101 source files); checked again by: platform/tools/ui-sweep/sweep.py

### GO-104 · P3 · Cluster leader

Shell links to Messages and Notifications answer not found.

- Who and where: ClusterLeader; country: All
- To see it: Press them as a cluster leader
- Cause: The role has no such pages
- Expected: Not drawn
- Done: Not drawn for a role whose work is only in the app
- Commit `6cc2ee46` (101 source files); checked again by: TopBar.test.tsx: draws neither for a role whose work is only in the app

### GO-105 · P3 · Clusters

The cluster owner's name was blank.

- Who and where: All; country: All
- To see it: Open a cluster
- Cause: Id kind mixed up
- Expected: The name
- Done: Both kinds read
- Commit `fc362155` (13 source files); checked again by: TestAClusterMeetsTrainsAndCountsWhoCame

### GO-106 · P3 · Core Schools

Every school's officer read "Staff Owner" in the planning queue.

- Who and where: CCEO, PL; country: All
- To see it: Open the planning queue
- Cause: The name was looked up by account, the school holds the People record
- Expected: The officer's name
- Done: Looked up by both (also wrong in the old app)
- Commit `b5882eb9` (35 source files); checked again by: TestNoPageWaitsForAPartThatNeverComes

### GO-107 · P3 · Country Map

Sub-region names beside the ring were cut to one letter at 1024.

- Who and where: CD, IA, regional; country: All
- To see it: Open Country Map at 1024
- Cause: No room rule
- Expected: Whole names
- Done: The list goes under the ring
- Commit `a4f10400` (13 source files); checked again by: ten-width sweep

### GO-108 · P3 · Debriefs

The last debrief category could not be reached on a small laptop.

- Who and where: All; country: All
- To see it: Open Field Debrief at 1024
- Cause: The row neither wrapped nor folded
- Expected: It folds into More
- Done: RailMore
- Commit `2d0f5cfa` (5 source files); checked again by: ten-width sweep

### GO-109 · P3 · EdTech

Of two checks on one day, either could be taken as the latest.

- Who and where: Coordinator; country: All
- To see it: Record two checks today
- Cause: Tie broken by a random id
- Expected: The later one
- Done: Ordered by when recorded
- Commit `c6f0295a` (34 source files); checked again by: TestWhatASchoolNeedsNextIsSuggestedAndAnswered

### GO-110 · P3 · Exports

PDF files cut names to equal columns.

- Who and where: All; country: All
- To see it: Export a PDF
- Cause: Equal widths
- Expected: Widths by content
- Done: Column widths measured
- Commit `c6f0295a` (34 source files); checked again by: formats_test.go

### GO-111 · P3 · Exports

PDF files drop accented letters.

- Who and where: All; country: All
- To see it: Export a name with an accent as PDF
- Cause: The built-in font has no such letters
- Expected: The letter
- Done: Letters are written in the encoding the built-in fonts draw; a letter they lack loses only its mark
- Commit `6cc2ee46` (101 source files); checked again by: TestAnAccentedNameIsPrintedWhole

### GO-112 · P3 · Exports

A loan workbook of several sheets said "Records in this file: 1" when it held 74.

- Who and where: Lenders, BT officer; country: All
- To see it: Export loans to Excel, open About this file
- Cause: The first sheet's count was used for all
- Expected: A count for each sheet
- Done: Each sheet has its own count
- Commit `b5882eb9` (35 source files); checked again by: TestAWorkbookOfSeveralSheetsCountsEach

### GO-113 · P3 · Figures

Words in a figure card were cut ("Priorities ...") and a title ran into its group ("coverageProgram Quality").

- Who and where: All; country: All
- To see it: Open Priorities on a phone
- Cause: One line for every value; two texts joined with no space
- Expected: Words wrap, parts are separated
- Done: Style for word values; separator added
- Commit `3b7ecb09` (17 source files); checked again by: ten-width sweep

### GO-114 · P3 · Figures

Averages were rounded differently from the old app.

- Who and where: All; country: All
- To see it: Compare to one decimal
- Cause: Binary rounding
- Expected: Half-even, as the old app
- Done: pyRound
- Commit `61e4ca88` (47 source files); checked again by: golden tests

### GO-115 · P3 · Home

Action links were drawn over the text on a 320 screen.

- Who and where: IA; country: All
- To see it: Open Home at 320
- Cause: No room rule for small phones
- Expected: Only the arrow
- Done: Style added
- Commit `3b7ecb09` (17 source files); checked again by: ten-width sweep

### GO-116 · P3 · Jobs

Jobs read the financial year in UTC for three hours on 1 October.

- Who and where: All; country: All
- To see it: Run at 01:00 Kampala
- Cause: UTC date
- Expected: Country date
- Done: homecountry date
- Commit `c225957d` (11 source files); checked again by: year roll-over tests

### GO-117 · P3 · Leave

An unreadable date in a link closed Personal Time Off and Leave Approvals.

- Who and where: All; country: All
- To see it: Open with date=x
- Cause: Error not handled
- Expected: Ignored
- Done: Handled
- Commit `5d0314c9` (8 source files); checked again by: query walk

### GO-118 · P3 · Leave

The cover's workload always said 0 active, and a notice said "her".

- Who and where: Leads; country: All
- To see it: Open the cover drawer
- Cause: Wrong column; fixed pronoun
- Expected: The count; "their"
- Done: Corrected
- Commit `5d0314c9` (8 source files); checked again by: TestLeaveGoesFromTheRequestToThePlan

### GO-119 · P3 · Leave, Work Plan, Country Oversight, partner and BT pages

Two values ran together in one cell, for example a person and the reviewer; an empty Chart data line on Country Oversight; role codes shown in place of role names.

- Who and where: All; country: All
- To see it: Open Personal Time Off as HR
- Cause: Values joined with no space
- Expected: Read apart
- Done: A separator, a label or a role name was added
- Commit `6cc2ee46` (101 source files); checked again by: TestCountryOversightCoverageIsGosInTheExistingDesign, TestWorkPlanListsAnOfficersOwnVisitWithItsCost

### GO-120 · P3 · Messages

The bell went on announcing a message already read.

- Who and where: All; country: All
- To see it: Read a message in its conversation
- Cause: The notice was not settled
- Expected: Read in both places
- Done: Settled on reading
- Commit `c88cd7f1` (0 source files); checked again by: TestAMessageReachesThePhoneAndIsReadInItsConversation

### GO-121 · P3 · Messages (web)

Times in a conversation were three hours early.

- Who and where: All; country: All
- To see it: Open a conversation in Kampala
- Cause: Times were written in the server's zone
- Expected: The country's own time
- Done: The country's zone is used
- Commit `6cc2ee46` (101 source files); checked again by: Seen on the built web app with the browser set to another time zone

### GO-122 · P3 · Money

Opening another person's accounts said unavailable.

- Who and where: CCEO; country: All
- To see it: Open the link
- Cause: Wrong refusal
- Expected: Not yours
- Done: Right refusal
- Commit `d65d0018` (3 source files); checked again by: money path tests

### GO-123 · P3 · Money

A week never closed after reimbursement.

- Who and where: CCEO; country: All
- To see it: Reimburse
- Cause: State not set
- Expected: Closed
- Done: Set
- Commit `d65d0018` (3 source files); checked again by: money path tests

### GO-124 · P3 · Navigation

Addresses without a final slash and /dashboard/pl did not open.

- Who and where: All; country: All
- To see it: Open /ia/analytics
- Cause: Exact match
- Expected: They open
- Done: Both forms
- Commit `b405455d` (70 source files); checked again by: address walk

### GO-125 · P3 · Old links

/mfi-portal and /rvp/approvals answered "not available here yet".

- Who and where: Lenders, RVP; country: All
- To see it: Open the old link
- Cause: No entry in the old address list
- Expected: Leads to the page that replaced it
- Done: Entries added
- Commit `6cc2ee46` (101 source files); checked again by: TestAnOldAddressLeadsToAPageThatOpens

### GO-126 · P3 · Partners, coaching

A role that may not act was told the wrong reason.

- Who and where: Several; country: All
- To see it: Open the action by hand as another role
- Cause: One general sentence
- Expected: The true reason
- Done: Words follow the rule that refused
- Commit `a4f10400` (13 source files); checked again by: TestCoachingGoesFromTheRegionToTheOfficer

### GO-127 · P3 · Phone app

Bottom bar labels, filter values, names, tabs and the last page button were cut at 320.

- Who and where: All; country: All
- To see it: Open Planning, Users and any dashboard at 320
- Cause: One line with no room to shrink or wrap
- Expected: Read whole
- Done: Names take two lines, single-line controls shrink, page buttons wrap
- Commit `6cc2ee46` (101 source files); checked again by: phone sweep, results/phone-sweep.json

### GO-128 · P3 · Planning

Completing finished work answers "Click Complete first to unlock completion".

- Who and where: CCEO; country: All
- To see it: Complete it twice from two windows
- Cause: Generic text
- Expected: This was saved already.
- Done: Work already handed in answers "This was saved already."
- Commit `6cc2ee46` (101 source files); checked again by: TestAFinishedWorksSecondPressSaysItWasSaved

### GO-129 · P3 · Planning

A planning drawer shows "Dec. 26, 2026, midnight".

- Who and where: CCEO; country: All
- To see it: Open the drawer
- Cause: Date written with its time
- Expected: The date
- Done: A day with no hour set is written as the day alone
- Commit `6cc2ee46` (101 source files); checked again by: TestAPlannedDayWithNoHourIsTheDayAlone

### GO-130 · P3 · Projects

The bulk plan drawer said Sundays are blocked.

- Who and where: Coordinator; country: All
- To see it: Open the drawer
- Cause: Old text
- Expected: Sundays warn
- Done: Text corrected in Go
- Commit `5aa70082` (24 source files); checked again by: drawer walk

### GO-131 · P3 · School Directory

Dates and cluster names were cut off on a desktop; filter names and the year on narrow phones.

- Who and where: All; country: All
- To see it: Open at 1440 and 360
- Cause: Fixed widths with cut text
- Expected: Read whole
- Done: Text wraps; the year keeps its width
- Commit `6cc2ee46` (101 source files); checked again by: platform/tools/ui-sweep/sweep.py

### GO-132 · P3 · School Directory (phone)

Export was shown to people whose rights exclude it.

- Who and where: CCEO, HR, partners; country: All
- To see it: Open School Directory as an officer
- Cause: The button did not ask for the right
- Expected: Not drawn
- Done: The button follows data.export
- Commit `6cc2ee46` (101 source files); checked again by: platform/mobile/src/__tests__/schoolActions.test.ts

### GO-133 · P3 · Sign-in and More (web)

Forgot password? was too small to tap, and a long menu name was cut at 320.

- Who and where: All; country: All
- To see it: Open both at 320
- Cause: Fixed heights
- Expected: At least 24 px, and whole words
- Done: Taller link; the name wraps
- Commit `b5882eb9` (35 source files); checked again by: platform/tools/ui-sweep/sweep.py

### GO-134 · P3 · Smart Route

The role was shown as PartnerFieldOfficer, cut off.

- Who and where: Partners; country: All
- To see it: Open Smart Route as a partner officer at 1024
- Cause: The internal name was sent
- Expected: Partner Field Officer
- Done: The readable name is sent; the line wraps
- Commit `a4f10400` (13 source files); checked again by: ten-width sweep

### GO-135 · P3 · Smart Route

Map options ran under the layers button on a small laptop.

- Who and where: All; country: All
- To see it: Open Smart Route at 1024
- Cause: One fixed row
- Expected: All options in reach
- Done: They wrap
- Commit `a4f10400` (13 source files); checked again by: ten-width sweep

### GO-136 · P3 · Targets

Admin was offered Distribute and Publish and then refused.

- Who and where: Admin; country: All
- To see it: Open Targets as Admin
- Cause: Button not gated
- Expected: Not drawn
- Done: Gated
- Commit `495228a8` (17 source files); checked again by: role replay

### GO-137 · P3 · Targets

Typing a locked figure again said it had changed.

- Who and where: IA; country: All
- To see it: Save the same figure
- Cause: Text compared, not value
- Expected: No change
- Done: Compared as numbers
- Commit `495228a8` (17 source files); checked again by: TestACountryPriorityBecomesAnOfficersResult
