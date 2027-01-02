# 17. Test results

All runs were on 31 December 2026, on a local machine with throwaway databases.

| Suite | Result |
|---|---|
| Main figures against the independent answer (`check.py`) | 115 of 115. Of the first 72, the version before had 23 right. |
| Go tests without a database | All pass |
| Go tests against a real database | 490 passed, 101 were skipped, 2 failed. Both fail without this work. See below. |
| Go tests of several countries (`countrybuild`, `frontdoor`, `countryhost`) | All pass in the first round; not run again. The web browser part was left out: the web app was not built here. |
| `go vet` | Clean |
| Older application, the seven apps this work changes in the second round | 1,886 tests, 9 fail. All 9 fail without this work too. See below. |
| Older application, tests of other apps that read team percentages | 153, all pass |
| `ruff` on the changed Python files | Clean |

The two that still fail: `TestAReturnedExhibitionGoesBackToWhoDecidesOnTheChange` picks 26 January 2027, a public holiday, and `TestStep5MultiCountryAnalyticsGRPCAndSLOBenchmarks` meets a database that another test changed and passes on its own.

Two tests were corrected in the second round because they met what other tests had left: one used a school name too close to another test's, and one followed a link to work that another test had deleted a moment before. The Regional Program Lead's readings are kept for up to a minute, on purpose.

After that run team percentages were changed once more (NUM-054). The Go tests without a database, the comparison of the main figures and the 15 database tests of team targets, analytics and planning oversight were run again: 12 pass and 3 are skipped. The other database tests were not run again.

**The older application.** The seven apps are targets, projects, clusters, fund_requests, team_performance, professional_development and hr. The first run of six of them reported 73 failures, because the test database was left without its starting data by a run that had been stopped. The 15 test files concerned were run again on a new database, and 9 tests still fail. The same 9 fail on the version before this work (`07788a16`):

- Four in `apps.team_performance.test_report` expect a number of schools and read 0.
- Three in `apps.fund_requests.test_plan_change_takes_request_back`: two pick a public holiday, and one asks for a request that is already sent.
- `test_rescheduling_moves_the_period_without_duplicating_cost` in `apps.clusters`.
- The new application's copy of the Partner payment rules is out of date.

## The first round: the five that failed

| Test | What it was | Now |
|---|---|---|
| `TestPlanningOversightCountryLensIsGos` | It expected the country's tile to show the open Program Lead's number, which is fault NUM-002. It now compares with the country's own records. | Passes |
| `TestStep5MultiCountryAnalyticsGRPCAndSLOBenchmarks` | Met a database another test had changed. | Passes on its own |
| `TestTheRegionsNumbersReadByMonthQuarterAndYear` | The starting data has no in-school training. Its own sum also counted undated work as planned, and was corrected. | Passes on the audit's data; still fails on the starting data, as before this work |
| `TestTheVicePresidentSetsNoCountryTarget` | The starting data has no priorities. | Still fails, as before this work |
| `TestAReturnedExhibitionGoesBackToWhoDecidesOnTheChange` | It picks 26 January 2027, a public holiday. It fails on some days of the year. | Still fails, as before this work |

After that run the export limit, the three tests named last below and some audit tools were added. The tests that touch them (33) were run again and pass.

The 99 skipped tests mostly compare a page with a recorded answer of the older application, and need a file that is not kept in the repository.

## The ten that fail in the older application

The first run listed 16. Some of those came from a file being reformatted while the run was going, so the eight test files concerned were run again, on this version and on the one before. The same 10 tests fail on both:

- Eight compare a list kept in the repository (pages, cards, buttons, KPI tiles, permissions, requirements) with the code. Those lists were already out of date. This work moves some lines, so the KPI list is now further out of date: 80 of its entries differ and 21 did before. The lists should be made again once, when the open branches are merged.
- One limits the size of the style sheet, which was already 0.4 KB over.
- One moves a meeting by a month and fails on the 31st day of a month.

## Expectations that were changed

In the older application the frozen copy of Team Targets (`apps/targets/test_team_targets_oracle.py`) now averages the people for the quarter, as Edwin chose.

Else only where the expected number itself was a sum with the fault in it: the first and the third test above. Both now ask the records. No other expectation was changed to make a test pass, except where a rate with nothing to measure is now N/A and not 0%.

## New tests

| Test | Holds |
|---|---|
| `workcount/counts_integration_test.go` | 500 handed over and 200 dated; one school counted once; 6,000 random records, where approved work is always completed, completed is always handed in, and no visit is also a training |
| `partnerworkspace/counts_test.go` | A hand-over is scheduled only with a day; finished work is not late |
| `clusteroversight/attendance_rate_test.go` | 80 of 100, not 90 |
| `planningoversight/sessions_test.go` | A group training is one training |
| `regional/totals_test.go` | 7.8182; no comparison; the bands at 90 and 100; 105% stays 105% |
| `integration/system_health_test.go` | The seven checks for faulty records, with 30 September and 1 October |
| `reports/targets_integration_test.go` | A target shared out counts once |
| `perfconversation/kinds_integration_test.go` | Every kind of approved work is credited, and nothing unapproved |
| `integration/acceptance_exports_test.go` | The completed work file equals the records |
| `exports/formats_test.go` | A file that was cut says so |
| `apps/planning/test_work_count_rules_export.py` | The two apps use the same lists |
| `teamtargets/figures_test.go` | A team is the average of its people: 75% and not 95% |
| `fundapprovals/month_test.go` | December of FY2027 is December 2026; work nobody asked money for is no request |
| `disbursements/totals_integration_test.go` | 250 payments and 30 claims are all in the total |
| `projectspage/budget_integration_test.go`, `counts_test.go`, `apps/projects/test_dashboard_budget.py` | Deleted and called-off work costs nothing and is not left to do |
| `lending/lender_sums_integration_test.go` | A deleted loan leaves the lender's sums |
| `apps/clusters/test_cluster_outcomes.py` | A school counts once; a loan in default was paid out |
| `cpdlearning/certificate_test.go`, `apps/professional_development/test_completion_upload.py` | Only a finished course has its certificate |
| `regional/budget_words_test.go` | Budget use says what it is a share of |
| `memroom/memroom_test.go`, `integration/ranked_interventions_test.go` | Large pages take turns; schools ranked together are ranked as alone |

## Not tested

- The web and phone apps' own tests: no file of theirs was changed.
- Reading in a real browser or phone.
- The older application's other apps, except those named above.
