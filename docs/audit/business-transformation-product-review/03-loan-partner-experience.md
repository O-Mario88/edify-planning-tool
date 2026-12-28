# 3. The Loan Partner experience

## First impression

A lender signs in to Edify's staff Home, which says "Nothing needs you right now". The To-Do page lists 5 items, and 19 of the lender's loans are overdue. The portal dashboard shows two figures and no button. Dashboard and Reports are the same page. There are 10 menu entries, including Decision Log and Leave & Personal Time Off, which are for Edify staff.

"Governed referral", "snapshot", "ledger-derived", "MFI scope" and "certification" appear on the lender's screens. None is explained.

## The 10 questions

| # | Question | Answered? | Why |
|---|---|---|---|
| 1 | Which loans must I report? | No | Home and the dashboard say nothing |
| 2 | How do I add a loan? | No | The button jumps to a form that cannot be completed |
| 3 | How do I record a repayment? | No | Only a "position" form that never records a payment |
| 4 | Which loans need an update? | No | |
| 5 | Which instalments are overdue? | No | Every loan says "Not Started" |
| 6 | Which schools need follow-up? | No | |
| 7 | What was sent back? | No | A Returned filter exists, but nothing can send a loan back |
| 8 | Which documents are missing? | No | |
| 9 | Which loans are repaid? | Yes | Status filter |
| 10 | What does Edify want from me? | Partly | "Report what a loan bought", for EdTech loans |

Yes 1, partly 1, no 8.

## Routine tasks against the targets

| Task | Target | Today |
|---|---|---|
| Understand what is pending | 15 s | Not possible from Home |
| Find a loan | 10 s | About 20 s; no search box on the loan list |
| Register a loan | 2 min | Not possible |
| Record a repayment | 30 s | Not possible |
| Upload evidence | 45 s | Web: EdTech report only |
| Respond to Edify | 1 min | Messages only |
| Standard report | 15 s | Not possible; the lender's export is refused |
| Update a status | 30 s | About 3 min, through the 17-field form |

## Main problems

| Problem | Priority |
|---|---|
| Cannot add a loan or record a payment | P0 |
| Other partners' contact details are open to a lender | P0 |
| The position form asks the lender to work out 7 figures the system can calculate, and checks none of them | P0 |
| A wrong position cannot be corrected on the same day | P1 |
| A loan can be moved to Defaulted only with a reason, and the form has no reason field *(code)* | P1 |
| "Salesforce confirmation complete" notices open a page the lender may not see | P1 |
| Monthly Portfolio Return and Data Issues can never have content; nothing uploads a return | P1 |
| One purpose per loan, no quantities, no draft, no "save and add another" | P1 |
| Existing loans must be entered as a new application, and cannot carry their real dates | P1 |

**Proposal:** five menu entries, two main buttons always visible, and a to-do list on Home ([wireframe](wireframes/02-partner-home.png)).
