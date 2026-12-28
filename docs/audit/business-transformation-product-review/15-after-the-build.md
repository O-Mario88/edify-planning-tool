# 15. After the build

Edwin chose "Fix faults, then simplify" on 2026-12-28. Steps P0 and P1 of the roadmap were built in the test version the same day. Nothing is in production. The build record is `docs/migration/221-business-transformation-and-lenders.md`.

## The ten scenarios again

Walked by Claude in the running app with made-up loans. These are not usability tests. The person who built the pages also walked them, so real loan officers must repeat this.

| # | Scenario | Before | Now | What was measured |
|---|---|---|---|---|
| 1 | BTO, five minutes before the RVP | Partly | Yes, for one country | One page: what needs the BTO, four figures, partners, districts. Several countries were not tested |
| 2 | Lender registers 2 classrooms and 10 computers | No | Yes | 12 clicks, 9 typed fields, one form; the 12 payments are worked out |
| 3 | Lender records a partial repayment | No | Yes | 2 clicks, 2 typed fields |
| 4 | CCEO checks what was bought, in a visit | No | Yes | One form on a phone-sized screen, tied to the visit. Saving it was tested by the automatic test, not on screen |
| 5 | BTO confirms loans in Salesforce | Yes | Yes | From Home, 2 clicks and the number. The form takes many loans at once; it was walked with one |
| 6 | EdTech loan followed | Partly | Partly | Use and help needed are now on the loan. Training is not |
| 7 | Monthly lender meeting | No | Yes | 4 clicks and a time; the agenda and guests are filled in |
| 8 | Falling financial health | No | No | Not in P0 or P1 |
| 9 | Registration gaps in a district | No | No | Not in P0 or P1 |
| 10 | Quarterly report for the RVP | Partly | Partly | Amounts are right and one download holds every loan. There is no quarter to choose and no written summary |

Completed 6 (was 1), partly 2 (was 3), not completed 2 (was 6).

## Scores again

| BTO | Weight | Before | Now | Why |
|---|---|---|---|---|
| Simplicity | 15 | 5 | 10 | 6 menu entries (was 19), one Home. School Support keeps the old, wordy pages |
| Relevance | 10 | 5 | 7 | Partners, meetings and money sent are there; support pages are still empty |
| Regional visibility | 15 | 6 | 9 | Late loans by partner and district. Several countries not tested |
| Financial accuracy | 15 | 4 | 12 | Totals equal an independent count. No comparison with a lender's own books yet |
| Automation | 15 | 4 | 9 | Reminders, agendas and late warnings made from payments |
| Impact | 10 | 4 | 5 | Use checks can now be recorded; conclusions are unchanged |
| Workflow integration | 10 | 4 | 7 | Visits, meetings and Salesforce connect. SSA and training do not |
| Mobile | 5 | 3 | 3 | Fits, but tables still need swiping |
| Speed | 5 | 4 | 4 | 0.15 to 0.3 seconds a page with 76 loans |
| **Total** | 100 | **39** | **66** | The plan expected 80 |

| Loan Partner | Weight | Before | Now | Why |
|---|---|---|---|---|
| Simplicity | 20 | 6 | 15 | 4 menu entries (was 10); Home starts with who has to pay |
| Loan registration | 15 | 1 | 12 | One form. No agreement upload, and no bulk upload |
| Repayment recording | 15 | 1 | 12 | One form; repeated receipts are refused. No preview before saving, no receipt upload |
| Financial accuracy | 15 | 4 | 12 | Balances come from payments only; reversals work |
| Navigation | 10 | 4 | 8 | No empty or staff pages |
| Less duplicate entry | 10 | 2 | 8 | Dates, balances and the monthly report are worked out |
| Mobile | 10 | 4 | 7 | Number keyboard; tables still need swiping |
| Speed | 5 | 4 | 4 | 0.2 to 0.3 seconds a page |
| **Total** | 100 | **26** | **78** | The plan expected 85 |

Neither is ready to be called finished. The scores stay below the plan because of the gaps named above, and because no real person has used the pages.

## Found while walking

- **Plan meeting did not open.** The address carried the whole agenda and was too long. The earlier automatic test used a short address and missed it. The test now opens and saves the form from the page's own address.
- **"Collected of due" was too high on the regional page:** 72.2% instead of 45.7%. Money paid ahead for later installments was counted. The independent count now gives the same 45.7%.
- Loan tables were wider than the screen, so the button was cut off.

## Totals compared

An independent count from the 74 loans put in the test copy gave the same result as the pages, before the walk added loans: paid out UGX 880,000,000; principal left UGX 808,750,000; overdue UGX 67,020,000 on 19 loans; 43% collected of what was due.

## Not tested

Real phones and the built phone app (its code compiles and its 379 tests pass), real users, several countries, Django connected, and thousands of loans.
