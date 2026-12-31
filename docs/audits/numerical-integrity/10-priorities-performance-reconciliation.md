# 10. Priorities, targets and performance

| Check | Result |
|---|---|
| A country target of 400, shared out as 250 and 150 | Counts as 400. Before, Reports would add them to 800 (`reports/targets_integration_test.go`). |
| Only approved work earns | Yes, on every page that shows an achievement. |
| Above 100% | Shown as it is, for example 105%. Only the drawn bar stops at its end. |
| Bands | Below 90 Not Met; 90 to below 100 Met Some Targets; 100 Met Target; above 100 Exceeded (`regional/totals_test.go`). |
| Far Exceeded | Exists at 120% as a setting of the region. Not confirmed; see document [03](03-business-calculation-definitions.md). |
| No target | N/A, not 0%. |
| Supervisor's result | The average of the people's results. See document 03. |

**A change that people will notice.** The performance conversation credited 2 of the 15 kinds of visit, 5 of the 6 kinds of training and 1 of the 2 kinds of meeting. A coaching visit could be planned, done and approved and still earn nothing. It now uses the same lists as every other page. A person's live achievement can only stay or go up. Figures stored when a period was locked are not touched. Confirmed by Edwin on 31 December 2026.

## A whole country's targets

Two milestones, 400 visits and 60 schools trained, shared among two leads and five officers.

| Who | Right | Shown |
|---|--:|--:|
| Country | 199 of 400 and 27 of 60, 47.85% | the same, on the regional pages as 47.9% |
| Officer 1 | 103 of 80 and 19 of 12, 140.58% | the same |
| Lead 1's team | 195 of 240 and 19 of 36 | the same |

**Corrected:** "In this scope" counted people (NUM-044), and cancelling credited work left the month's figure as it was (NUM-045).

**Chosen by Edwin on 31 December 2026:** on Team Targets the quarter averages the people, as the month and the year do (NUM-053).

The existing tests from a country priority to an officer's result pass (`TestACountryPriorityBecomesAnOfficersResult`).
