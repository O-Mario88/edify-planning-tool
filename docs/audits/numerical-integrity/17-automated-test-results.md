# 17. Test results

All runs were on 31 December 2026, on a local machine with throwaway databases.

| Suite | Result |
|---|---|
| Main figures against the independent answer (`check.py`) | 72 of 72. The version before: 23 of 72. |
| Go tests without a database | 200 packages pass, none fails |
| Go tests against a real database (588 tests) | 484 passed, 99 were skipped, 5 failed. See below. |
| Go tests of several countries (`countrybuild`, `frontdoor`, `countryhost`) | All pass. The web browser part was left out: the web app was not built here. |
| `go vet`, with and without the database tests | Clean |
| Older application, rule copies (138 tests) | 137 pass, 1 fails. It fails in the same way without this work. |
| Older application, ten apps (5,111 tests) | All pass except 10. The same 10 fail without this work. See below. |
| `ruff` on the changed Python files | Clean |

## The five that failed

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

## Two expectations were changed

Only where the expected number itself was a sum with the fault in it: the first and the third test above. Both now ask the records. No other expectation was changed to make a test pass, except where a rate with nothing to measure is now N/A and not 0%.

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

## Not tested

- The web and phone apps' own tests: no file of theirs was changed.
- Reading in a real browser or phone.
- The older application's other apps, except those named above.
