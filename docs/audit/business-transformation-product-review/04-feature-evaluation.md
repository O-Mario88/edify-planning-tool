# 4. Feature evaluation

Nothing was removed. "Remove candidate" means the feature has no use today, and it is a proposal.

## Business Transformation Officer

| Feature | Current experience | Problem | User impact | Recommendation | Classification | Priority |
|---|---|---|---|---|---|---|
| Dashboard | Home, BT Overview and a regional page | Three starting points that disagree | No one answer | One Home | MERGE | P0 |
| Priorities | In My Workspace | Separate from work | Checked rarely | A line on Home; details in My Work | REPOSITION | P2 |
| Planning | Not open to the BTO | No way to plan | Work is kept elsewhere | One Schedule drawer | MISSING | P1 |
| My Plan | Not open to the BTO | Same | Same | Inside My Work | MISSING | P1 |
| Calendar | Opens, nothing to add | Read only for the BTO | Low value | Tab in My Work | MERGE | P2 |
| Loan oversight | Four figures, then long lists | No overdue amount, no exceptions | Must search | Exceptions first | REDESIGN | P1 |
| Loan register | 13 columns, 6 filters | Hides balance, next payment and lateness | Slow follow-up | One table, 9 columns, tabs | SIMPLIFY | P1 |
| Financial partners | Shared "Partner Activities" page | Training figures for a lender | No lending view | Lender profile | REDESIGN | P1 |
| Financing received by MFIs | Tables exist, no screen | Cannot be recorded | Questions 1, 2, 4 unanswered | Record receipts on the lender profile | MISSING | P1 |
| Loan applications | Web list reads the older table; new applications go to another *(code)* | Two lists | Applications missed | One list, a stage of the loan | MERGE | P1 |
| Loan disbursements | Phone workflow | Fails | No loan can be paid out | Fix, then simplify | REDESIGN | P0 |
| Loan recovery | A percentage | Counts future instalments | Looks like failure | Collected of due to date | SIMPLIFY | P1 |
| Repayment tracking | Lender's typed position | Disagrees with the ledger | Two truths | Ledger only | REDESIGN | P0 |
| Default management | A status | No workflow | No follow-up | Suggest at an agreed limit, a person decides | SIMPLIFY | P2 |
| Utilization verification | A To-Do that leads nowhere | Nothing creates a check | Never verified | Add to normal visits | REDESIGN | P1 |
| Salesforce confirmation | Row button and drawer | One at a time; canceled loans included | About 10 min for 30 | Confirm and next; bulk file | SIMPLIFY | P1 |
| EdTech financing | Linked to the loan | Good; not on the BTO's loan page | Two places | Show in the loan's Use tab | KEEP | P2 |
| Loan impact | Page of zeros | No conclusion can be started | No impact story | Suggest from verified data | AUTOMATE | P2 |
| School financial health | Read-only page | No action, no trend table | Cannot act | One School Support table | REDESIGN | P2 |
| Business accounting | Same page | Overlaps | | Merge with financial health | MERGE | P2 |
| Government requirements | Read-only page | Nothing records an assessment | Empty | Same School Support table | REDESIGN | P2 |
| MFI mentorship | None | | Kept elsewhere | Meeting type with an agenda | MISSING | P1 |
| MFI meetings | "Not available here yet" | | Same | Same | MISSING | P1 |
| Partner performance | Lender table | "At risk" uses typed positions | 3 shown, 19 late | Use the ledger | SIMPLIFY | P1 |
| Training | In country teams' workflow | Not linked to a weak school | | Recommend training from the row | REPOSITION | P2 |
| School assessments | SSA on the school page | Fine | | Reuse | KEEP | - |
| School profiles | Rich page | Loans are in one panel | | Keep | KEEP | - |
| Regional oversight | Separate page | 100 times error; same subject as Overview | Wrong decisions | Fix, then merge in Home | MERGE | P0 |
| Geographical coverage | One monthly To-Do | No share of eligible schools | Unfair comparison | Coverage by district | REDESIGN | P2 |
| Impact stories | Elsewhere | Not linked to loans | | Link to the loan | SECONDARY | P3 |
| Reports | Two downloads and one page | No quarter choice | Manual work | One quarterly report | SIMPLIFY | P2 |
| Budgeting | Edify's fund requests | Fine for rare use | | In Personal | SECONDARY | - |
| Accountability | Same | | | In Personal | SECONDARY | - |
| Notifications | 99+ waiting in the test copy | Too many to read | Ignored | Group by issue | SIMPLIFY | P1 |
| Messages | Works | | | Keep in the top bar | KEEP | - |
| Performance management | Two menu entries | Rarely needed | | In Personal | SECONDARY | - |
| My Actions, Extra Work, Decision Log | Three entries | Overlap To-Do or rarely used | Longer menu | Into My Work | MERGE | P2 |

## Loan Partner

| Feature | Current experience | Problem | User impact | Recommendation | Classification | Priority |
|---|---|---|---|---|---|---|
| Dashboard | Two figures | No action | Useless | To-dos, buttons, four figures | REDESIGN | P1 |
| School search | None on the web | | Cannot start | First field of Add loan | MISSING | P0 |
| Loan applications | Phone | Fine for new loans | | Keep for new loans only | KEEP | P1 |
| Loan registration | Web form that cannot finish | See fault 3 | Cannot report | Add loan drawer | REDESIGN | P0 |
| Loan assessment | Phone, many fields | A lender has its own | Double work | Optional; upload the lender's own | SECONDARY | P2 |
| Recommendations | Phone | Same | Same | Optional | SECONDARY | P2 |
| Collateral records | Phone, 11 fields | Lender's own business | Double work | Optional | SECONDARY | P3 |
| Disbursement | Phone | Fails | | Part of Add loan | REDESIGN | P0 |
| Repayment schedules | Built from terms | Cannot be saved | No due dates | Work out, allow changes or upload | AUTOMATE | P0 |
| Repayment recording | Web: none. Phone: 7 fields and a mandatory receipt, then a second person | Slow or impossible | Not reported | Record repayment drawer | REDESIGN | P0 |
| Outstanding balances | Typed by the lender | System knows it | Errors | Calculate | AUTOMATE | P0 |
| Overdue loans | "Not Started" on every row | | Missed | Calculate | AUTOMATE | P1 |
| Defaulted loans | Status needs a reason that cannot be typed | | Stuck | Ask for the reason | SIMPLIFY | P1 |
| Loan closure | Phone | Reached only after payments work | | Suggest at zero balance | AUTOMATE | P2 |
| Collateral return | Phone | Rare | | Keep with collateral | SECONDARY | P3 |
| Loan utilization | EdTech report only | Other purposes have no report | Not reported | Same form for every purpose | SIMPLIFY | P1 |
| Supporting documents | Phone | None on the web | | On the loan | REPOSITION | P1 |
| Bulk uploads | None | Page promises it | Retyping | One spreadsheet with a preview | MISSING | P2 |
| Reports | Copy of the dashboard; export refused | | No report | One download | REDESIGN | P2 |
| Monthly Portfolio Return | A list that is always empty | Nothing creates one | Confusing | Replace by payments and a monthly "all correct" tick | REMOVE CANDIDATE | P1 |
| Data Issues | Always empty | Same | Confusing | Into To-Do | MERGE | P1 |
| Notifications | Link to a closed page | | Dead end | Link to the loan | SIMPLIFY | P1 |
| Messages | Works | | | Under Account | KEEP | - |
| Follow-up requests | None | | Edify calls instead | To-Do with a reply | MISSING | P1 |
| Institutional profile | Shared partner page | Shows all partners | Privacy | Own profile only | REDESIGN | P0 |
| Account settings | Works | | | Under Account | KEEP | - |
| Calendar, Leave, Decision Log | In the lender's menu | For Edify staff | Confusing | Take out of the lender's menu | REMOVE CANDIDATE | P1 |
