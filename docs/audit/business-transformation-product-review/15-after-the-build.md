# 15. After the build

Edwin chose "Fix faults, then simplify" on 2026-12-28. Steps P0 and P1 of the roadmap were built in the test version the same day. On 2026-12-29 Edwin asked for every country to be tested and for the five open scenarios to be finished, and that is in here too. Nothing is in production. The build record is `docs/migration/221-business-transformation-and-lenders.md`.

## The ten scenarios again

Walked by Claude in the running app with made-up loans. Scenarios 6 and 8 to 10, and the countries, went through the app's own forms in automatic tests, and their screens were then looked at. These are not usability tests. The person who built the pages also walked them, so real loan officers must repeat this.

| # | Scenario | Before | Now | What was measured |
|---|---|---|---|---|
| 1 | BTO, five minutes before the RVP | Partly | Yes | One page: what needs the BTO, four figures, partners, districts, and a "By country" table when there are several countries |
| 2 | Lender registers 2 classrooms and 10 computers | No | Yes | 12 clicks, 9 typed fields, one form; the 12 payments are worked out |
| 3 | Lender records a partial repayment | No | Yes | 2 clicks, 2 typed fields |
| 4 | CCEO checks what was bought, in a visit | No | Yes | One form on a phone-sized screen, tied to the visit. Saving it was tested by the automatic test, not on screen |
| 5 | BTO confirms loans in Salesforce | Yes | Yes | From Home, 2 clicks and the number. The form takes many loans at once; it was walked with one |
| 6 | EdTech loan followed | Partly | Yes | The loan shows each EdTech training since it was paid out, who came, and use and help needed. When none was held it says so, and one button asks the school's officer to plan it |
| 7 | Monthly lender meeting | No | Yes | 4 clicks and a time; the agenda and guests are filled in |
| 8 | Falling financial health | No | Yes | "School finances" lists falling and weak schools from the assessments, asks the officer for training, shows what is planned or done, and says whether the next assessment is better |
| 9 | Registration gaps in a district | No | Yes | Choose the district; confirmed gaps are apart from schools nobody checked. One follow-up goes to each officer and closes itself when the paper is confirmed |
| 10 | Quarterly report for the RVP | Partly | Yes | Choose a quarter; the summary is written from the figures, the BTO adds words and sends it to the RVP. The figures of five quarters equal an independent count |

Completed 10 (was 1). "Yes" means the work can be done from start to end in the test version. It does not mean that a loan officer has found it easy.

## Scores again

| BTO | Weight | Before | Now | Why |
|---|---|---|---|---|
| Simplicity | 15 | 5 | 10 | 6 menu entries (was 19), one Home. School Support keeps the old, wordy pages |
| Relevance | 10 | 5 | 8 | Partners, meetings, school finances and requirements are there. Support Cases is still an old page |
| Regional visibility | 15 | 6 | 13 | Every country in its own money, checked in all 12. Totals come when a country sends them, not at once |
| Financial accuracy | 15 | 4 | 12 | Totals equal an independent count. No comparison with a lender's own books yet |
| Automation | 15 | 4 | 10 | Reminders, agendas, late warnings, follow-ups that close themselves, and the report's summary |
| Impact | 10 | 4 | 7 | Financial health before and after help, and training beside each technology loan. No link to learning results |
| Workflow integration | 10 | 4 | 9 | Visits, meetings, Salesforce, assessments and training connect |
| Mobile | 5 | 3 | 3 | Fits, but tables still need swiping |
| Speed | 5 | 4 | 4 | 0.15 to 0.3 seconds a page with 76 loans |
| **Total** | 100 | **39** | **76** | It was 66 before 29 December. The plan expected 80 |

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

- **No lender in a new country could have added a loan.** No page joined a lender's staff to their lender, so the account opened and stayed empty. The BTO now does it on the lender's page, with "Add person". Uganda's made-up lenders had been joined by hand, which hid it.
- **Only the BTO could open the finance and requirement pages,** so the officer who visits the school could not record a paper and Impact Assessment could not confirm it. Both can now.
- **To-Do failed** for an officer with a requirement to correct. Fixed.

## Every country

Each of the 12 countries whose places are ready (Uganda, Rwanda, Kenya, Ethiopia, Tanzania, Malawi, Burundi, South Sudan, Somalia, DR Congo, Djibouti and Eritrea) was opened as in real use, with its own copy of the app, its own database and its own money.

In each of the 11 added countries the automatic test then did this through the app's own forms: opened the accounts, added two schools and a lender, joined the lender's staff, added two loans, recorded a payment, let one loan fall 45 days late, asked for EdTech training, added a legal requirement of that country, recorded and confirmed it at both schools, followed up the gap, and asked for finance training at a school whose score fell. Uganda was tested with 76 loans in the other tests.

| Checked | Result |
|---|---|
| Loans, schools, paid out, left, overdue, long late, falling finances and open requirements, as each country's own database counts them | The same where the countries' totals meet, for all 12. Uganda lent nothing in that run; its totals were compared in the test with 76 loans |
| Paid out, left and overdue on the regional BTO's Home | Right for each country, in its own currency |
| "All countries" row | Schools and loans are added up. Money is not, because the currencies differ |
| Words "Uganda", "UGX", "Kampala", "URA", "NSSF" on the pages of other countries | None |
| A new country's legal requirements | Starts empty. Uganda's list is not copied |
| A Country Director | Sees no other country's name or money on the loan, requirement and report pages |
| A lender of one country opening another country's loan | Refused |
| A CCEO | Sees the loan and what it paid for, no amounts |
| Names of schools, people or lenders in what countries send | None |

## Totals compared

An independent count from the 74 loans put in the test copy gave the same result as the pages, before the walk added loans: paid out UGX 880,000,000; principal left UGX 808,750,000; overdue UGX 67,020,000 on 19 loans; 43% collected of what was due.

## Not tested

Real phones and the built phone app (its code compiles and its 379 tests pass), real users, Django connected, and thousands of loans. The countries ran side by side on one computer, not on servers of their own. A country's real legal requirements were not looked up: each country has to enter its own.
