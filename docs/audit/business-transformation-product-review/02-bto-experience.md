# 2. The BTO experience

Everything here was seen in the test copy unless marked *(code)*.

## First impression

The BTO has 19 menu entries in six groups. Two are called Business Transformation ("BT Overview" and "Business Transformation"), and they show different figures for the same portfolio. Home shows "55 Critical, 56 To-Do" and no money figure. When 55 of 56 items are critical, nothing is.

The Loans page starts with a list of five links, a sentence about access, and six filters. The register begins below the first screen. It has 13 columns, and none of them says overdue, next payment or outstanding balance.

## The 23 management questions

| # | Question | Answered? | Where, or what is missing |
|---|---|---|---|
| 1 | Financing made available to partners | No | No screen can record it, and none shows it |
| 2 | Received by each partner | No | Same |
| 3 | Disbursed by each partner | Yes | Loans, lender table (lifetime) |
| 4 | Left to lend | No | Needs 1 and 2 |
| 5 | Unique schools financed | Partly | 43 this year; the lifetime figure of 71 is not shown |
| 6 | Loans issued | Partly | Regional page only |
| 7 | Which countries, regions, districts lead | Partly | Countries yes; districts only one filter at a time |
| 8 | Which areas have few or none | Partly | One monthly To-Do names districts with none; no share of eligible schools |
| 9 | Repaid so far | No | Shown only as a percentage |
| 10 | Outstanding | Partly | Right on BT Overview, 100 times too large on the regional page |
| 11 | Overdue amount | No | Not shown anywhere |
| 12 | Who has defaulted | Partly | By filtering the register |
| 13 | Partners needing follow-up | No | The "At risk" column said 3; the ledger has 19 overdue loans |
| 14 | Loans verified | Partly | A count, with no list |
| 15 | Awaiting Salesforce | Yes | To-Do and register |
| 16 | What was bought or built | Partly | EdTech loans only |
| 17 | Students potentially reached | Yes | 5,313, counted once per school from verified counts |
| 18 | Teachers upgrading | No | |
| 19 | Are financed schools improving | No | Nothing starts an impact conclusion |
| 20 | Need financial training | No | 0 schools listed, and no action on the page |
| 21 | Struggling with requirements | No | 0 schools listed; no screen records an assessment |
| 22 | Priorities achieved | Partly | My Workspace has the place; none were set |
| 23 | What to do today | Partly | To-Do exists, but almost everything is critical |

Yes 3, partly 10, no 10.

## Main problems

| Problem | Priority |
|---|---|
| Amounts 100 times too large on the regional page and its Excel file | P0 |
| The top To-Do asked the BTO to confirm a **canceled** loan in Salesforce. It was accepted, as was a loan never paid out | P1 |
| The To-Do's Complete button opens the Loans page at the top, not the loan | P1 |
| "Collected of due" counts instalments not yet due. It says 8.3%; on instalments due so far the same figure is 71.0% | P1 |
| "Installments on time" has the same error: 6.6% (15 of 228), against 15 of 28 due so far | P1 |
| "Schedule Loan-Use Verification" sends the BTO to a school page where they cannot schedule | P1 |
| The BTO cannot plan anything: Planning and My Plan are not open to them, and Meetings "is not available here yet" | P1 |
| Finance and Government pages have no action, and tell the BTO that others plan every visit | P1 |
| A Close School button is shown to a BTO who may not close schools | P2 |
| The export's Summary says "All dates" while its last sheet says October 2026 to September 2027 | P2 |

## The 15-minute daily review

Times are estimates from the number of pages and steps, not from a person.

| Task | Target | Today |
|---|---|---|
| Review regional portfolio | 2 min | 3 to 4 min over two pages that disagree |
| Identify loan issues | 2 min | Cannot be finished; overdue is not shown |
| Partner performance | 2 min | 2 min for disbursed only |
| Send follow-ups | 3 min | No follow-up action to a lender on the web |
| Review verification | 2 min | A count only |
| Financial health and requirements | 2 min | Two pages with no action |
| Personal responsibilities | 2 min | About 2 min |

**Proposal:** one Home that answers these from one page ([wireframe](wireframes/01-bto-home.png)).
