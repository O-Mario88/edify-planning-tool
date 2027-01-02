# End-to-end acceptance tests

Run on 28 December 2026 on made-up data, with no Django and no production
system involved. "API evidence" names the automated test that makes the
requests a page makes and reads the database after them; each is in
`platform/backend/internal/integration` unless said otherwise. The named
tests all pass at the state this document was committed with. A fix was
retested by the same row's test.

"Seen at three sizes" means the page was opened in a browser as the Regional
Program Lead at phone, tablet and desktop width, with an accessibility check
and no error. "By test" means the screen itself was not looked at in this run.

**Result: 59 pass, 2 of them in automated tests only and not on a phone
(RPL-54, RPL-55). 1 does not apply (RPL-36, the owner's decision).**

The whole integration suite was run on a fresh database: 448 passed, 100 were
skipped because they compare with recordings of the older application or are
load tests switched on by hand, and 1 failed and then passed three times
(`TestStep4SchedulerControlledClockTwoReplicasCrashAndQuarantine`, which
expects PostgreSQL to notice a dropped connection at once; it is not part of
this role). RPL-09's check was added after that run and passes.


## Getting in

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-01 Admin activates the account and assigns the RVP | A region with a Regional Vice President; an administrator | The administrator appoints the person; the RVP is their supervisor | The appointment writes the supervisor line: one row in `staff_supervisor_assignment`, naming the RVP. No country staff member is put under the RPL | `TestTheProgramLeadIsAppointedUnderTheVicePresident` | By test | Pass | None |
| RPL-02 Signs in through Go | RPL-01 | Signs in through Go | A session from the Go sign-in opens the dashboard; no other server is running | Same test | Signed in in a browser | Pass | None |
| RPL-03 Navigation and permissions | RPL-02 | Only the role's own pages and actions | Six entries whose pages are tabs, none twice and no School Directory; what is folded away opens from a page. HR, structure and direct reports refuse | `TestTheProgramLeadsMenuIsShortAndLosesNothing`, `TestRegionalPagesRefuseEveryoneElse` | Seen at three sizes | Pass | D05, D08, D10 fixed |

## Regional overview

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-04 Opens the regional dashboard | A country with a year's work | Six figures, needs, countries | The figures agree with a separate count (06-analytics-validation.md) | `TestTheProgramDashboardOpensWhatIsBehindEachFigure` | Seen at three sizes | Pass | D07 fixed |
| RPL-05 Filters by country and year | RPL-04 | Country and year change every figure | Choices are kept in every link; a country outside the region is refused | Same test | Seen at three sizes | Pass | None |
| RPL-06 Expands a country to PL and CCEO | RPL-04 | Country, Program Lead, CCEO | Each of 8 groupings opens for 5 figures and adds up to the same whole | Same test | Seen at three sizes | Pass | D13 fixed |
| RPL-07 Opens a school | A school | Its own record | School, cluster, staff, activity and partner records open; a CCEO is refused | `TestTheProgramPagesSaveAsWorkbooksAndOpenTheirRecords` | Seen at three sizes | Pass | D12 fixed |
| RPL-08 Reviews country priorities | Approved priorities | Read, not edited | The priorities tab lists each country's approved targets; no save exists | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-09 Finds undistributed targets | A target not shared out | It is named | A published target of 120 with no part given to anyone reads "Not shared out" | Same test | Seen at three sizes | Pass | None |
| RPL-10 Reviews staff and partner planning | Staff and partner work planned | Both shown | Planning tab and the idle-staff, partner-waiting and thin-district lists open | Same test | Seen at three sizes | Pass | None |
| RPL-11 Planned against completed | Planned and completed work | Done of what fell due | 260 of 260 for FY2026, as counted separately | `TestTheProgramDashboardOpensWhatIsBehindEachFigure` | Seen at three sizes | Pass | None |
| RPL-12 A country with overdue work | An activity made late | It shows as overdue | The region's figures change when the activity becomes late | `TestTheRegionFollowsACountrysWorkAndKeepsItsYears` | Seen at three sizes | Pass | None |

## From a gap to its resolution

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-13 Sends a follow-up to the CD | A core school without a package visit | Goes to the Country Director | One row in `program_lead.follow_up`, about that school; sending to a Program Lead directly is refused | `TestAFollowUpGoesDownTheLineAndComesBack` | Walked in a browser as each person | Pass | None |
| RPL-14 CD delegates to a PL | RPL-13 | The CD passes it on | A second row under the first; the RPL cannot pass it on | `TestAFollowUpGoesDownTheLineAndComesBack` | Walked in a browser as each person | Pass | None |
| RPL-15 PL coordinates | RPL-14 | The Program Lead passes it on | A third row under the second | `TestAFollowUpGoesDownTheLineAndComesBack` | Walked in a browser as each person | Pass | None |
| RPL-16 CCEO completes | RPL-15 | The CCEO answers | Saved; refused without evidence where it was asked for | `TestAFollowUpGoesDownTheLineAndComesBack` | Walked in a browser as each person | Pass | None |
| RPL-17 RPL verifies | RPL-16 | The RPL checks and closes | All three rows end `verified`; the RPL reads the whole chain | `TestAFollowUpGoesDownTheLineAndComesBack` | Walked in a browser as each person | Pass | None |

## Own regional work

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-18 Single-country visit | An open day | A country visit in the plan | One activity, owned by the RPL, in My Plan; 17 attempts to change a country's work are refused and change nothing | `TestTheRegionalProgramLeadPlansTheirOwnWorkOnly` | Seen at three sizes; the form opened on phone and desktop | Pass | D09 fixed |
| RPL-19 Multi-country activity | Two countries | One activity in both | One row in `activity`, two in `online_session_country` | `TestAnActivityInSeveralCountriesCountsOnce` | As RPL-18 | Pass | None |
| RPL-20 Regional online meeting | People to invite | Planned, sent, moved, held | Invitations are sent once; moving keeps the same activity | `TestAMeetingFromPlanToFollowUp` | As RPL-18 | Pass | None |
| RPL-21 Local times | Uganda and Rwanda | Each country's own hour | 10:00 and 09:00 on the same page | `TestAnActivityInSeveralCountriesCountsOnce` | By test | Pass | None |
| RPL-22 Budget | RPL-18 with people and a venue | The cost from the price list | The activity's page, the budget and the week's request name one sum | `TestTheRegionalRolesMoneyGoesToTheVicePresident` | Seen at three sizes | Pass | D06 fixed |
| RPL-23 Fund request | RPL-22 | One request, to the RVP | Status `submitted_to_rvp`; one person is told | Same test | Seen at three sizes | Pass | D01 fixed |
| RPL-24 Supervisor and accountant | RPL-23 | RVP approves, accountant pays | `confirmed_for_advance`, then `disbursed`; a Country Director is refused | Same test | By test | Pass | D01 fixed |
| RPL-25 Executes, uploads evidence | RPL-24 | Held, attendance and minutes kept | Completed with a file | Same test | By test | Pass | None |
| RPL-26 Accountability | RPL-25 | Accounts, RVP, Impact Assessment, accountant | Every cost line `accounted` under one NetSuite code, for the whole sum | Same test | By test | Pass | D02 fixed |

## Quality, people and programs

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-27 Country review | A country | Planned, held, completed, closed | The figures are kept as they were; decisions and open actions go into the next review | `TestACountryReviewKeepsItsFiguresAndOpensTheNext` | Seen at three sizes | Pass | None |
| RPL-28 Quality findings | A rubric the RVP approved | Findings and a follow-up | No score with too few points rated; a finding goes to the CD | `TestQualityIsRatedOnAnApprovedRubric` | Seen at three sizes | Pass | None |
| RPL-29 Mentorship | A staff need | Coaching planned and held | A private note is read by the two people alone. The test coaches a Program Lead; the form refuses a CCEO, whose own Program Lead logs it on Team Coaching | `TestDevelopmentIsAgreedAndCoachingStaysPrivate` | Seen at three sizes | Pass | None |
| RPL-30 Development records | RPL-29 | The record moves on | Recommended, agreed by the supervisor, scheduled, attended, applied. It is kept in `program_lead.need`; HR's own training record is linked, not written | Same test | Seen at three sizes | Pass | None |
| RPL-31 SSA improvement | Two years of SSA | Improvement | 196 of 306 schools, +0.9, as counted separately | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-32 Core schools | Core schools | Those behind | Lists of core schools with no package and behind it | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-33 Clusters | Clusters | Quiet, falling, no leader | Each list opens | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-34 Partners | Partner work | Done of assigned | Tab, partner record and waiting list open | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-35 EdTech | EdTech work | Read only | Departments tab, and the EdTech pages it links | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | D14 fixed |
| RPL-36 Teacher Online Learning | - | - | Not part of this role, by the owner's decision of 28 December 2026. Every Teacher Online Learning page refuses the RPL | `TestTheTwoRegionalRolesStayApart` | - | Not applicable | D05 fixed |
| RPL-37 Business Transformation | Business Transformation work | Read only | Departments tab and the regional page | `TestTheProgramOversightOpensEveryAreaAndEveryGap`, `TestRegionalPagesRefuseEveryoneElse` | Seen at three sizes | Pass | None |
| RPL-38 Special Projects | Special Projects | Read only | Departments tab | `TestTheProgramOversightOpensEveryAreaAndEveryGap` | Seen at three sizes | Pass | None |
| RPL-39 Recommendations | The Python worker running | Recommendations with evidence | Each has a problem, action, outcome, answerer and evidence; none names a person to the worker; none returns once acted on | `TestWhatTheFiguresSuggestIsActedOnOrSetAside`; 25 tests of the worker | Seen at three sizes | Pass | None |

## Reports and own performance

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-40 Monthly report | A month's figures | Submitted with its figures | The figures and their time are kept with version 1 | `TestAReportKeepsWhatWasSubmitted` | Walked in a browser as each person | Pass | None |
| RPL-41 RVP returns it | RPL-40 | The RVP returns it with a reason | Status `returned` | `TestAReportKeepsWhatWasSubmitted` | Walked in a browser as each person | Pass | None |
| RPL-42 Resubmits | RPL-41 | Version 2 is sent and approved | 1 `replaced`, 2 `approved` | `TestAReportKeepsWhatWasSubmitted` | Walked in a browser as each person | Pass | None |
| RPL-43 Own performance | Weights approved by HR and the RVP | Counts from own records | A completed review counts by itself; what the countries did is labelled as theirs | `TestThePerformanceAreasNeedBothApprovals` | Seen at three sizes | Pass | None |
| RPL-44 HR unlocks the quarter | A performance cycle | HR opens the quarter | Locked before, open after | `TestTheVicePresidentHoldsTheProgramLeadsConversation` | Seen at three sizes | Pass | None |
| RPL-45 RVP evaluates | RPL-44 | The RVP alone reviews and signs | A CD and the other regional role are refused; signed off is locked | Same test | By test | Pass | None |

## Limits of the role

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-46 Filtered export | Choices on a page | The file holds the same | 32 workbooks open with the page's choices | `TestTheProgramLeadsReachEndsWhereItShould` | By test | Pass | None |
| RPL-47 School IDs in exports | Lists of schools | A School ID column | Every list of schools in those files has it | `TestTheProgramLeadsReachEndsWhereItShould` | By test | Pass | D12 fixed |
| RPL-48 Cannot change finance records | Requests of others | Refused, unchanged | Pay, confirm, return and approve refused on five requests; a checksum of both money tables is the same after | `TestTheProgramLeadsReachEndsWhereItShould` | By test | Pass | None |
| RPL-49 No confidential HR | HR pages | Refused | 13 HR addresses and two people's conversations refuse | `TestTheProgramLeadsReachEndsWhereItShould` | By test | Pass | None |
| RPL-50 Country staff restricted | Country staff | Their own country | Regional pages refuse a CCEO; the front door sends each person to their own country | `TestRegionalPagesRefuseEveryoneElse`, `TestAPersonReachesTheirOwnCountryAndNoOther` | By test | Pass | None |

## Fresh, separate and repeatable

| Test | Preconditions | Expected | Actual, with database evidence | API evidence | Frontend | Result | Defect |
|---|---|---|---|---|---|---|---|
| RPL-51 Updates after completion | An activity completed | The region changes | The figures move with each change, in this copy and in what a copy sends the region | `TestTheRegionFollowsACountrysWorkAndKeepsItsYears` | By test | Pass | D16 fixed |
| RPL-52 Kept pages stay accurate | Pages kept in memory | Never out of date | The suite runs with kept pages; a page with another copy's figures is not kept | `TestTheRegionFollowsACountrysWorkAndKeepsItsYears`, `TestCountriesKeptInTheirOwnDatabasesAreReadTogether` | By test | Pass | D17 fixed |
| RPL-53 An unavailable country | Six countries in separate copies, one silent, one on an old version | Named, not zero | Both are named as missing with when they last sent, and are left out of the totals | `TestCountriesKeptInTheirOwnDatabasesAreReadTogether` | By test | Pass | D04 fixed |
| RPL-54 Country switching on a phone | Two countries | No mixing | Front door: 7 tests. Phone: a kept answer is no other country's | `internal/frontdoor` tests; `keptAnswers`, `homeCountry` in the phone's tests | Phone's own tests; **not on a phone** | Pass, automated only | None |
| RPL-55 Offline country visit | A visit opened earlier, then no signal | Kept, sent once | Attendance, completion and observation wait in order; the same form sent twice makes one record | `TestAMeetingFromPlanToFollowUp`, `TestQualityIsRatedOnAnApprovedRubric`; `offlineForms` in the phone's tests | Phone's own tests; **not on a phone** | Pass, automated only | D15 fixed |
| RPL-56 One event, one count | RPL-19 | Counted once | One activity more, one cost | `TestAnActivityInSeveralCountriesCountsOnce` | By test | Pass | None |
| RPL-57 Notices open the record | RPL-13 | The notice opens that record | `target_route` is the follow-up's own address, both ways | `TestTheProgramLeadsReachEndsWhereItShould` | Opened in a browser | Pass | D18 fixed |
| RPL-58 Year rollover | A clock one year on | Last year unchanged | FY2026 reads the same a year later; the new year opens | `TestTheRegionFollowsACountrysWorkAndKeepsItsYears` | By test | Pass | None |
| RPL-59 Python unavailable | No Python worker | Everything else works | The whole suite and the test copy run without it; the advice page says so | `TestWhatTheFiguresSuggestIsActedOnOrSetAside` | Seen at three sizes | Pass | None |
| RPL-60 Legacy backend stopped | No Django running | Everything works | The whole suite and the test copy run without it | All of the above | Seen at three sizes | Pass | None |
