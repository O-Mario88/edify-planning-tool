# 8. Python analytics and recommendations

**State: AMBER.** The figures and recommendations people use are worked out in Go and are tested. The Python service has been tested too, but only one of its six functions is called by the app.

## The Python service

| Function | Tests | Used by the app |
|---|---|---|
| Portfolio summary | Pass | Yes |
| SSA analysis | Pass | No |
| Coverage gaps | Pass | No |
| Route efficiency | Pass | No |
| Predictive insights | Pass | No |
| Global report | Pass | No |

30 tests pass, covering missing values, empty input, rounding and agreement with sums worked by hand. With the service off, ten pages of six roles opened as usual ([12](12-reliability-recovery.md)).

## The fifteen areas of the brief

| Area | Where it is worked out today |
|---|---|
| SSA, core schools, champions, clusters, training, planning, schools | Go: SSA, core and cluster pages and the recommendation engine |
| Staff, partners, projects | Go: team performance, partner oversight, project monitoring |
| Loans, EdTech | Go: loan and EdTech figures |
| Budget | Go: approved, spent and remaining, and a forecast of work completed. There is no forecast of spending |
| Geography | Go: country map and coverage |
| Education | Enrolment growth in Go. Examination results are not collected by either app |

## Recommendations

Each SSA recommendation is stored with its school, intervention, score and band, the suggested activity, a rank, the reason in words, the date, the financial year, the person responsible and the version of the rules. That covers all ten things the brief requires.

- The weakest need is answered first, and at most four needs are suggested (`TestTheFirstRecommendationAnswersTheWeakestNeed`, `TestOnlyTheFourWeakestSSANeedsAreRecommended`).
- A recommendation follows what is done about it: planned, then completed (`TestARecommendationFollowsItsSchoolsWork`).
- A cluster's recommendation joins the needs of its members.
- Champion eligibility uses the official formula and is a suggestion. A person decides.
- A school with no assessment gets "assessment required", never an invented score.

## Decision needed later

Five Python functions repeat what Go does or offer something no screen shows. Either screens should use them or they should go. They do no harm as they are.
