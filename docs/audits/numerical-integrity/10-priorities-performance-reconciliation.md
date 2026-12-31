# 10. Priorities, targets and performance

| Check | Result |
|---|---|
| A country target of 400, shared out as 250 and 150 | Counts as 400. Before, Reports would add them to 800 (`reports/targets_integration_test.go`). |
| Only approved work earns | Yes, on every page that shows an achievement. |
| Above 100% | Shown as it is, for example 105%. Only the drawn bar stops at its end. |
| Bands | Below 90 Not Met; 90 to below 100 Met Some Targets; 100 Met Target; above 100 Exceeded (`regional/totals_test.go`). |
| Far Exceeded | Exists at 120% as a setting of the region. Not confirmed; see document [03](03-business-calculation-definitions.md). |
| No target | N/A, not 0%. |
| Supervisor's result | Two ways exist, average of people and combined work. See document 03. |

**A change that people will notice.** The performance conversation credited 2 of the 15 kinds of visit, 5 of the 6 kinds of training and 1 of the 2 kinds of meeting. A coaching visit could be planned, done and approved and still earn nothing. It now uses the same lists as every other page. A person's live achievement can only stay or go up. Figures stored when a period was locked are not touched. Confirmed by Edwin on 31 December 2026.

**Not independently checked:** the made-up data has no targets and no priorities, so achievements were tested by rule and not compared for a whole country. The existing tests from a country priority to an officer's result pass (`TestACountryPriorityBecomesAnOfficersResult`).
