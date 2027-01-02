# 8. Financial integrity

## Reconciliation

The same 74 loans were calculated separately, outside the app, from the list used to create them.

| Figure | Reader | My calculation | App | Match |
|---|---|---|---|---|
| Disbursed this year | BTO | 548,000,000 | UGX 548M | Yes |
| Outstanding principal | BTO | 808,750,000 | UGX 808.75M | Yes |
| Principal in loans over 30 days late | BTO | 12.2% | 12.2% | Yes |
| Disbursed / outstanding | First lender | 458,000,000 / 718,750,000 | 458M / 718.75M | Yes |
| Disbursed / outstanding | One loan officer | 254,000,000 / 388,250,000 | 254M / 388.25M | Yes |
| Disbursed / outstanding | Second lender | 90,000,000 / 90,000,000 | 90M / 90M | Yes |
| Students, verified baseline | BTO | 5,313 | 5,313 | Yes |
| Disbursed, regional page and Excel | BTO, RVP, Regional Program Lead | 548,000,000 | **54,800,000,000** | **No, 100 times** |
| Outstanding, regional page and Excel | Same | 808,750,000 | **80,875,000,000** | **No, 100 times** |
| Collected of due this year | Regional page | 71.0% of instalments due so far | **8.3%** | **No** |
| Overdue loans | Lender table | 19 | **3** | **No** |
| Overdue amount | - | 67,020,000 | Not shown | - |

Interest is not treated as principal: outstanding fell only by the principal part.

## Faults

| Fault | How it was shown | Priority |
|---|---|---|
| Hundredths printed as shillings on the regional page | Page, Excel and `regional/oversight.go:471` | P0 |
| Purpose plan, baseline and schedule cannot be saved | Each function called; the first also failed through the app | P0 |
| Disbursement does not update the loan's status, amount or date | Function called; the loan stayed "processing" with no amount | P0 |
| A reversal does not restore the balance | Paid amount was 1,590,000 before and after | P0 |
| A facility can be over-reserved | UGX 500M reserved from UGX 100M, through the app | P0 |
| Every disbursement is labelled as Edify's facility money | `edify_facility` is fixed in the function *(code)* | P0 |
| Typed positions are not checked, and disagree with the ledger | UGX 99M repaid on a UGX 16M loan was saved | P0 |
| Frequency is always monthly and currency always UGX on a registered loan | Seen on the registered loan | P1 |
| Due and on-time figures include future instalments | `btportfolio/metrics.go` uses the later of today and the year's end | P1 |
| Totals add amounts without looking at currency | *(code)*; harmless with one country per copy, wrong for a regional total | P1 |

## Money lenders receive

No screen or service records money received by a lender, money returned, or tranches, although the tables exist. The proposal is one short form on the lender's profile, for the person Edwin names, and one sum shown to everyone allowed:

> received from Edify + the lender's own money + other sources − disbursed + principal recovered ± approved adjustments = available to lend

Each source is kept apart, so money lent twice (relending) is counted as disbursed twice and received once.

## Payment cases

| Case | Result |
|---|---|
| Full, partial, missed, late, defaulted, fully repaid | Balances right, on inserted records |
| Reversed, with its split | Right, on inserted records |
| Reversed through the app's own function | **Wrong**: the balance is not restored |
| Same bank reference twice on one loan | Refused by the database |
| Overpayment | Extra is held, not applied *(code; not run)* |
| Early payment, termly schedule | Handled in code *(not run)* |
| Restructure, grace period, write-off | No screen or service |

Because the workflow stops before disbursement, no payment could be made from start to finish.
