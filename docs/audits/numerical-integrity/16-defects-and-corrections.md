# 16. Defects and corrections

38 defects were found and all are corrected on this branch: 27 high (P1) and 11 medium (P2). None is in production, because nothing of this branch is.

**How to read it.** *Shown* is what the version before this work (commit `07788a16`) showed on the made-up data of this audit; *right* is the answer worked out from the records themselves. Where the two columns hold numbers, both versions were run on the same database. Where they hold words, the fault was found by reading the calculation, or shows only with records the made-up data does not hold; the test named beside it covers the rule. To see any of them, open the page as the role named with the data of `platform/tools/audit/numbers/dataset.py`. Files are under `platform/backend/` unless they start with `apps/` or `platform/`.

P1: a leader could decide wrongly from the figure. P2: wrong, with a small effect or in a rare case.

## Overview

| ID | Metric | Page | Shown | Right | Difference | % | Severity |
|---|---|---|--:|--:|--:|--:|---|
| NUM-001 | Planned activities | /partner-oversight, /team-planning-oversight, /dashboard, /planning, /country-map | 627 | 517 | 110 | +21.3% | P1 |
| NUM-002 | Country Planned Activities | /team-planning-oversight | 322 | 517 | -195 | -37.7% | P1 |
| NUM-003 | Awaiting Verification | /team-planning-oversight | 46 | 66 | -20 | -30.3% | P1 |
| NUM-004 | Handed to Partners, not yet dated | /team-planning-oversight, /partner-oversight | 0 | 100 | -100 | -100.0% | P1 |
| NUM-005 | Partner Work Scheduled | /partner-oversight | 44 | 170 | -126 | -74.1% | P1 |
| NUM-006 | Partner Activities Scheduled | /partners | 270 | 170 | 100 | +58.8% | P1 |
| NUM-007 | High-Risk Partner Delays | /partners | 52 | 20 | 32 | +160.0% | P1 |
| NUM-008 | Trainings Delivered | /reports | 2 | 30 | -28 | -93.3% | P1 |
| NUM-009 | SSA Activities | /reports | 0 | 200 | -200 | -100.0% | P1 |
| NUM-010 | Partner Activities | /reports | 0 | 78 | -78 | -100.0% | P1 |
| NUM-011 | School Visits | /reports | 283 | 270 | 13 | +4.8% | P2 |
| NUM-012 | Targets on Reports | /reports | sum of all levels | one level | not a single figure | n/a | P2 |
| NUM-013 | Teachers Trained | /dashboard | 472 | 432 | 40 | +9.3% | P1 |
| NUM-014 | Schools Reached | /dashboard | 228 | 298 | -70 | -23.5% | P1 |
| NUM-015 | Learners Impacted | /dashboard | 57,098 | 90,177 | -33,079 | -36.7% | P1 |
| NUM-016 | Schools with No Training | /dashboard | 467 | 382 | 85 | +22.3% | P1 |
| NUM-017 | SSA change of a project | /dashboard | mixed groups | same schools | not a single figure | n/a | P2 |
| NUM-018 | Requested | /budget | 3,090,000 | 3,000,000 | 90,000 | +3.0% | P1 |
| NUM-019 | Visits Scheduled | /core-schools | 0 | 220 | -220 | -100.0% | P1 |
| NUM-020 | Trainings Scheduled | /core-schools | 0 | 20 | -20 | -100.0% | P1 |
| NUM-021 | Region average SSA | /core-schools | 6.1 | 7.2 | -1.1 | -15.3% | P1 |
| NUM-022 | SSA averages | /core-schools, school, cluster and staff profiles | unconfirmed scores included | confirmed only | not a single figure | n/a | P1 |
| NUM-023 | Average over several clusters | District, sub-region and cluster profiles | 7.0 | 7.8182 | not a single figure | n/a | P1 |
| NUM-024 | Improvement | School and cluster profiles | mixed groups | same schools | not a single figure | n/a | P1 |
| NUM-025 | Attendance rate | /clusters, /cluster-oversight | 90% (example of the brief) | 80% | not a single figure | n/a | P1 |
| NUM-026 | Trainings and meetings | Several | 170 and 10 | 43 and 1 | not a single figure | n/a | P1 |
| NUM-027 | Schools With A Plan | /country-map | 420 | 310 | 110 | +35.5% | P1 |
| NUM-028 | Region Planned Activities | /dashboard | 727 | 517 | 210 | +40.6% | P1 |
| NUM-029 | FY Target | /dashboard | 50 | 61 | -11 | -18.0% | P2 |
| NUM-030 | Clusters and learners | /regional and its reports | closed schools in | closed schools out | not a single figure | n/a | P2 |
| NUM-031 | Work of a person with no school | /regional | left out | counted | not a single figure | n/a | P2 |
| NUM-032 | Money lent by a lender | /regional lender scorecards | deleted loans in | deleted loans out | not a single figure | n/a | P2 |
| NUM-033 | Completed activities | Activity exports | fewer rows than the page | same as the page | not a single figure | n/a | P1 |
| NUM-034 | Visits, trainings and meetings of a person | Performance conversation | part of the work | all of the work | not a single figure | n/a | P1 |
| NUM-035 | Rates with nothing to measure | Core Schools, Team Plan, IA analytics, CPD, Time Off, Projects | 0% | N/A | not a single figure | n/a | P2 |
| NUM-036 | Staff against Partner change | /core-schools | a false gap | N/A | not a single figure | n/a | P2 |
| NUM-037 | Active Partners | /partner-oversight | 1 | 3 | -2 | -66.7% | P2 |
| NUM-038 | Records in a file | Every downloaded list | silently short | says so | not a single figure | n/a | P2 |

## Each defect

### NUM-001 · P1 · Partners: Planned activities

- **Page and roles:** /partner-oversight, /team-planning-oversight, /dashboard, /planning, /country-map. CD, IA, RVP, Regional Lead, Admin, Accountant.
- **Formula before:** Every activity that is not called off.
- **Correct formula:** Activities in a planned or later state that have a date.
- **Shown / right:** 627 / 517.
- **Cause:** Work handed to a Partner who has not chosen a day was counted as planned. Different pages each kept their own list of states.
- **Corrected in:** `internal/workcount`, `apps/planning/planning_service.py` and the pages that read them.
- **Test:** `workcount/counts_integration_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-002 · P1 · Oversight: Country Planned Activities

- **Page and roles:** /team-planning-oversight. CD, IA, RVP, Admin.
- **Formula before:** The planned work of the one Program Lead whose tab is open, staff only.
- **Correct formula:** All planned work of the country, staff and Partners.
- **Shown / right:** 322 / 517.
- **Cause:** The tile is named for the country but was drawn from the open tab.
- **Corrected in:** `internal/planningoversight/countrylens.go`, `countryplan.go`.
- **Test:** `integration/planning_oversight_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-003 · P1 · Oversight: Awaiting Verification

- **Page and roles:** /team-planning-oversight. CD, IA, RVP, Admin.
- **Formula before:** As above.
- **Correct formula:** Finished work not yet approved, whole country.
- **Shown / right:** 46 / 66.
- **Cause:** Same cause as NUM-002.
- **Corrected in:** `internal/planningoversight/countryplan.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-004 · P1 · Oversight: Handed to Partners, not yet dated

- **Page and roles:** /team-planning-oversight, /partner-oversight. CD, IA, RVP, Admin, Accountant.
- **Formula before:** Hand-overs without any activity record.
- **Correct formula:** Hand-overs without a date.
- **Shown / right:** 0 / 100.
- **Cause:** A hand-over that already had an activity record was called scheduled although it had no date.
- **Corrected in:** `internal/partneroversight/build.go`, `internal/planningoversight/items.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-005 · P1 · Partners: Partner Work Scheduled

- **Page and roles:** /partner-oversight. CD, IA, RVP, Regional Lead, Admin, Accountant.
- **Formula before:** The rows of the table on the open tab.
- **Correct formula:** All dated Partner work the reader may see.
- **Shown / right:** 44 / 170.
- **Cause:** The strip above the table added up only the group that happened to be open.
- **Corrected in:** `internal/partneroversight/work.go`, `workpage.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-006 · P1 · Partners: Partner Activities Scheduled

- **Page and roles:** /partners. Project Coordinator, Partner.
- **Formula before:** Dated and undated work together.
- **Correct formula:** Dated work only.
- **Shown / right:** 270 / 170.
- **Cause:** 100 undated hand-overs were counted twice, as scheduled and as still to schedule.
- **Corrected in:** `internal/partnerworkspace/page.go`, `apps/frontend/views/partner_views.py`.
- **Test:** `partnerworkspace/counts_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-007 · P1 · Partners: High-Risk Partner Delays

- **Page and roles:** /partners. Project Coordinator, Partner.
- **Formula before:** Past its date and not 'completed'.
- **Correct formula:** Past its date and not handed in.
- **Shown / right:** 52 / 20.
- **Cause:** Work the Partner had finished, and that waited for approval or was already paid, was called late.
- **Corrected in:** `internal/partnerworkspace/page.go`, `apps/frontend/views/partner_views.py`.
- **Test:** `partnerworkspace/counts_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-008 · P1 · Reports: Trainings Delivered

- **Page and roles:** /reports. CD, IA, RVP, Admin, Coordinator.
- **Formula before:** One of the six training types.
- **Correct formula:** All six training types.
- **Shown / right:** 2 / 30.
- **Cause:** Group trainings of clusters were left out.
- **Corrected in:** `internal/reports/page.go`, `apps/reports/management/commands/export_reports_rules.py`.
- **Test:** `workcount/counts_integration_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-009 · P1 · Reports: SSA Activities

- **Page and roles:** /reports. CD, IA, RVP, Admin, Coordinator.
- **Formula before:** Activities of the type 'SSA activity'.
- **Correct formula:** Confirmed assessments of the year.
- **Shown / right:** 0 / 200.
- **Cause:** Assessments are kept as assessments, not as activities, so the count was always 0.
- **Corrected in:** `internal/reports/page.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-010 · P1 · Reports: Partner Activities

- **Page and roles:** /reports. CD, IA, RVP, Admin, Coordinator.
- **Formula before:** An activity type no record uses.
- **Correct formula:** Approved work delivered by a Partner.
- **Shown / right:** 0 / 78.
- **Cause:** The report looked for a type that is never saved.
- **Corrected in:** `internal/reports/page.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-011 · P2 · Reports: School Visits

- **Page and roles:** /reports. CD, IA, RVP, Admin, Coordinator.
- **Formula before:** Approved work and old 'completed' work.
- **Correct formula:** Approved work only.
- **Shown / right:** 283 / 270.
- **Cause:** 13 visits recorded as completed but never approved were credited against the target.
- **Corrected in:** `internal/reports/page.go`.
- **Test:** `workcount/counts_integration_test.go`, `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-012 · P2 · Reports: Targets on Reports

- **Page and roles:** /reports. CD, IA, RVP, Admin.
- **Formula before:** Targets of every level added together.
- **Correct formula:** The targets of the highest level that has them.
- **Shown / right:** sum of all levels / one level.
- **Cause:** A country target and the staff targets under it were added, which doubles the target.
- **Corrected in:** `internal/reports/page.go`, `platform/deploy/db/roles.sql`.
- **Test:** `reports/targets_integration_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested. Needs a wider read right on `target_setting`, which waits for approval.

### NUM-013 · P1 · Vice President: Teachers Trained

- **Page and roles:** /dashboard. RVP.
- **Formula before:** Attendance at finished trainings, called verified.
- **Correct formula:** Attendance at approved trainings.
- **Shown / right:** 472 / 432.
- **Cause:** The label says verified, the count did not ask for approval.
- **Corrected in:** `internal/rolehome/vicepresident_read.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-014 · P1 · Vice President: Schools Reached

- **Page and roles:** /dashboard. RVP.
- **Formula before:** Schools named on a finished activity.
- **Correct formula:** Schools with approved work, including those that attended a group session.
- **Shown / right:** 228 / 298.
- **Cause:** Schools reached through a cluster session were left out, and unapproved work was counted.
- **Corrected in:** `internal/rolehome/vicepresident_read.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-015 · P1 · Vice President: Learners Impacted

- **Page and roles:** /dashboard. RVP.
- **Formula before:** Learners of the schools of NUM-014 before.
- **Correct formula:** Learners of the schools reached.
- **Shown / right:** 57,098 / 90,177.
- **Cause:** Follows NUM-014.
- **Corrected in:** `internal/rolehome/vicepresident_read.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-016 · P1 · Vice President: Schools with No Training

- **Page and roles:** /dashboard. RVP.
- **Formula before:** Schools not named on a training.
- **Correct formula:** Schools that attended no training.
- **Shown / right:** 467 / 382.
- **Cause:** Schools that came to a cluster training were called untrained.
- **Corrected in:** `internal/rolehome/vicepresident_read.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-017 · P2 · Vice President: SSA change of a project

- **Page and roles:** /dashboard. RVP.
- **Formula before:** Average of this year's schools minus average of last year's schools.
- **Correct formula:** Average change of the schools assessed in both years.
- **Shown / right:** mixed groups / same schools.
- **Cause:** Two different groups of schools were compared, so a change could come from who was assessed.
- **Corrected in:** `internal/rolehome/vicepresident_read.go`.
- **Test:** None of its own. `regional/totals_test.go` holds the same rule for countries and regions.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected; no automatic test of its own.

### NUM-018 · P1 · Money: Requested

- **Page and roles:** /budget. CD, RVP, Accountant, Admin.
- **Formula before:** Every advance, also cancelled ones.
- **Correct formula:** Advances still asked for.
- **Shown / right:** 3,090,000 / 3,000,000.
- **Cause:** UGX 90,000 of cancelled requests stayed in the total. 'Disbursed, % of requested' was 32% and is 33%.
- **Corrected in:** `internal/budgetpage/country.go`, `internal/regional/facts.go`, `internal/rolehome`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-019 · P1 · Core Schools: Visits Scheduled

- **Page and roles:** /core-schools. CD, IA, PL, CCEO, Admin.
- **Formula before:** Slots of an older core plan table.
- **Correct formula:** Planned staff visits plus planned Partner visits.
- **Shown / right:** 0 / 220.
- **Cause:** The page read a table that today's planning no longer fills. The schools' own rows showed the right split beside a total of 0.
- **Corrected in:** `internal/coreschools/kpis.go`, `matrix.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-020 · P1 · Core Schools: Trainings Scheduled

- **Page and roles:** /core-schools. CD, IA, PL, CCEO, Admin.
- **Formula before:** As NUM-019.
- **Correct formula:** As NUM-019.
- **Shown / right:** 0 / 20.
- **Cause:** As NUM-019.
- **Corrected in:** `internal/coreschools/kpis.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-021 · P1 · Core Schools: Region average SSA

- **Page and roles:** /core-schools. CD, IA, PL, CCEO, Admin.
- **Formula before:** Average of every assessment of every year.
- **Correct formula:** Average of each school's latest confirmed assessment.
- **Shown / right:** 6.1 / 7.2.
- **Cause:** A region was compared with a differently built average, so the only region was 'below average' against itself. Shown as 7.2 for 7.25 (rounded down at .5).
- **Corrected in:** `internal/coreschools/performance.go`, `apps/core_schools/core_planning_services.py`.
- **Test:** `platform/tools/audit/numbers/check.py`, `apps.core_schools`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-022 · P1 · SSA: SSA averages

- **Page and roles:** /core-schools, school, cluster and staff profiles. All field roles.
- **Formula before:** Latest assessment, confirmed or not.
- **Correct formula:** Latest confirmed assessment.
- **Shown / right:** unconfirmed scores included / confirmed only.
- **Cause:** An unconfirmed upload could change an average.
- **Corrected in:** `internal/coreschools`, `internal/schoolprofile`, `apps/clusters/scores.py`.
- **Test:** `internal/schoolprofile` tests, `apps.clusters`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-023 · P1 · SSA: Average over several clusters

- **Page and roles:** District, sub-region and cluster profiles. CD, IA, PL, CCEO.
- **Formula before:** Average of the clusters' averages.
- **Correct formula:** Average weighted by assessed schools.
- **Shown / right:** 7.0 / 7.8182.
- **Cause:** A cluster with 10 schools weighed as much as one with 100. The regional totals already weighed by schools; a test now holds both.
- **Corrected in:** `internal/clusterpage/cards.go`, `internal/schoolprofile/scope_*.go`.
- **Test:** `regional/totals_test.go`, `internal/clusterpage/page_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-024 · P1 · SSA: Improvement

- **Page and roles:** School and cluster profiles. CD, IA, PL, CCEO.
- **Formula before:** This year's schools against last year's schools.
- **Correct formula:** Schools assessed in both years.
- **Shown / right:** mixed groups / same schools.
- **Cause:** Schools with no earlier score took part in one side of the comparison.
- **Corrected in:** `internal/schoolprofile/overview.go`.
- **Test:** `internal/schoolprofile` tests, `regional/totals_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-025 · P1 · Clusters: Attendance rate

- **Page and roles:** /clusters, /cluster-oversight. CD, PL, CCEO.
- **Formula before:** Schools that came ÷ schools invited, at most 100%.
- **Correct formula:** Invited schools that came ÷ invited schools.
- **Shown / right:** 90% (example of the brief) / 80%.
- **Cause:** 100 invited, 80 of them came and 10 others came: the 10 raised the rate.
- **Corrected in:** `internal/clusteroversight/attendance.go`, `apps/clusters/profile_insights.py`.
- **Test:** `clusteroversight/attendance_rate_test.go`, `apps.clusters`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-026 · P1 · Clusters: Trainings and meetings

- **Page and roles:** Several. CD, PL, CCEO.
- **Formula before:** Some pages counted a cluster meeting as a training.
- **Correct formula:** A meeting is never a training.
- **Shown / right:** 170 and 10 / 43 and 1.
- **Cause:** The Field Plan added every school of a group session, and meetings, to trainings. Values: Program Lead's year, then the page's own month.
- **Corrected in:** `internal/planningoversight/teampage.go`, `teamtables.go`, `internal/schoolprofile`.
- **Test:** `planningoversight/sessions_test.go`, `workcount/counts_integration_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-027 · P1 · Map: Schools With A Plan

- **Page and roles:** /country-map. CD, IA, RVP, Regional Lead, Admin.
- **Formula before:** Schools with any activity record.
- **Correct formula:** Schools with planned work.
- **Shown / right:** 420 / 310.
- **Cause:** Undated hand-overs counted as a plan. 190 schools have none, not 80.
- **Corrected in:** `internal/oversightportfolio/countrymap_data.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-028 · P1 · Regional Lead: Region Planned Activities

- **Page and roles:** /dashboard. Regional Program Lead.
- **Formula before:** Staff and Partner work, plus hand-overs.
- **Correct formula:** Planned work.
- **Shown / right:** 727 / 517.
- **Cause:** Undated hand-overs were counted twice, as activities and as hand-overs.
- **Corrected in:** `internal/rolehome/regionallead.go`, `internal/planningoversight/regionwork.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-029 · P2 · Admin: FY Target

- **Page and roles:** /dashboard. Admin.
- **Formula before:** Approved work ÷ all records.
- **Correct formula:** Approved work ÷ planned work.
- **Shown / right:** 50 / 61.
- **Cause:** Follows NUM-001.
- **Corrected in:** `internal/adminops/dashboard.go`.
- **Test:** None of its own; 315 approved or completed of 517 planned is 61%.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected; no automatic test of its own.

### NUM-030 · P2 · Regional: Clusters and learners

- **Page and roles:** /regional and its reports. RVP, Regional roles.
- **Formula before:** Closed schools counted.
- **Correct formula:** Closed schools left out.
- **Shown / right:** closed schools in / closed schools out.
- **Cause:** Assessed schools left closed schools out, clusters and learners did not.
- **Corrected in:** `internal/regional/facts.go`.
- **Test:** None of its own; read and compared by hand.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected; no automatic test of its own.

### NUM-031 · P2 · Regional: Work of a person with no school

- **Page and roles:** /regional. RVP, Regional roles.
- **Formula before:** Found only by staff record.
- **Correct formula:** Found by staff record or account.
- **Shown / right:** left out / counted.
- **Cause:** Work saved under a person's account id belonged to no country.
- **Corrected in:** `internal/regional/facts.go`.
- **Test:** None of its own; read and compared by hand.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected; no automatic test of its own.

### NUM-032 · P2 · Loans: Money lent by a lender

- **Page and roles:** /regional lender scorecards. RVP, BTO.
- **Formula before:** Deleted loans counted.
- **Correct formula:** Deleted loans left out.
- **Shown / right:** deleted loans in / deleted loans out.
- **Cause:** The number of loans left deleted ones out and the money did not.
- **Corrected in:** `internal/regional/scorecards.go`.
- **Test:** None of its own: neither data set holds a deleted loan that was paid out.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected; no automatic test of its own.

### NUM-033 · P1 · Exports: Completed activities

- **Page and roles:** Activity exports. CD, IA, Admin.
- **Formula before:** Three states that no longer exist.
- **Correct formula:** Completed as on the pages.
- **Shown / right:** fewer rows than the page / same as the page.
- **Cause:** The export listed states the system no longer saves and missed work the accountant had confirmed.
- **Corrected in:** `internal/exports/rows.go`.
- **Test:** `integration/acceptance_exports_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-034 · P1 · Performance: Visits, trainings and meetings of a person

- **Page and roles:** Performance conversation. Staff, supervisor, HR.
- **Formula before:** 2 of 15 visit types, 5 of 6 training types, 1 of 2 meeting types.
- **Correct formula:** All types of the platform's list.
- **Shown / right:** part of the work / all of the work.
- **Cause:** A coaching or follow-up visit was planned and approved but earned nothing.
- **Corrected in:** `internal/perfconversation/progress.go`, `apps/hr/performance_engine.py`.
- **Test:** `perfconversation/kinds_integration_test.go`, `apps.hr`.
- **Old data:** Achievements in locked periods keep their stored figure. Nothing is recalculated.
- **Status:** corrected and tested. Changes people's live achievement. Confirmed by Edwin on 31 December 2026.

### NUM-035 · P2 · Display: Rates with nothing to measure

- **Page and roles:** Core Schools, Team Plan, IA analytics, CPD, Time Off, Projects. Several.
- **Formula before:** 0%.
- **Correct formula:** N/A.
- **Shown / right:** 0% / N/A.
- **Cause:** A rate with no denominator was shown as a result of zero.
- **Corrected in:** `internal/coreschools`, `planningoversight`, `iapages`, `cpdlearning`, `personaltimeoff`, `projectplanning`, `projectmyplan`.
- **Test:** `internal/iapages/analytics_test.go`, `regional/totals_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-036 · P2 · Core Schools: Staff against Partner change

- **Page and roles:** /core-schools. CD, IA, Admin.
- **Formula before:** A side with no data counted as 0.
- **Correct formula:** No comparison unless both sides are measured.
- **Shown / right:** a false gap / N/A.
- **Cause:** A missing score was replaced with zero.
- **Corrected in:** `internal/coreschools/performance.go`, `apps/core_schools/core_planning_services.py`.
- **Test:** `apps.core_schools`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-037 · P2 · Partners: Active Partners

- **Page and roles:** /partner-oversight. CCEO.
- **Formula before:** Partners of the open group.
- **Correct formula:** Partners with work the reader may see.
- **Shown / right:** 1 / 3.
- **Cause:** Same cause as NUM-005.
- **Corrected in:** `internal/partneroversight/work.go`.
- **Test:** `platform/tools/audit/numbers/check.py`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

### NUM-038 · P2 · Exports: Records in a file

- **Page and roles:** Every downloaded list. All who may export.
- **Formula before:** The first 50,000 records, with no word that there were more.
- **Correct formula:** The same limit, and a line that says the file is not complete.
- **Shown / right:** silently short / says so.
- **Cause:** A file that stops at a limit reads as the whole. The made-up country is too small to reach it.
- **Corrected in:** `internal/exports/rows.go`, `internal/aboutfile/aboutfile.go`.
- **Test:** `exports/formats_test.go`.
- **Old data:** None. The figure is worked out when the page opens; no stored record is wrong.
- **Status:** corrected and tested.

## Watching for new faults

The existing System Health page, which only administrators open, has seven new lines in its list of exceptions. They read and never repair. Nothing was added for other people.

- Finished work without a date.
- Work filed under another financial year than its date.
- Work filed under another month than its date.
- A state no rule knows.
- Assessments filed under another financial year than their date.
- Assessment scores below 0 or above 10.
- Money returned beyond what was left of an advance.

`integration/system_health_test.go` makes one of each, including dates on 30 September and 1 October, and expects each to be found.
