# 9. Financial reconciliation

Made-up advances, in shillings.

| Figure | Right | Shown |
|---|--:|--:|
| Requested | 3,000,000 | 3,000,000 |
| Paid out | 1,000,000 | 1,000,000 |
| Accounts accepted | 480,000 | 480,000 |
| Returned | 120,000 | 120,000 |
| Still open | 400,000 | 400,000 |
| Cancelled requests, left out | 90,000 | not in any total |

1,000,000 − 480,000 − 120,000 = 400,000. Paid ÷ requested = 33%.

- **Corrected:** cancelled requests were part of "Requested" on the Budget, the regional pages and the Vice President's pages (3,090,000).
- **Kinds of number:** every money column is a whole number or an exact decimal. None is a floating point number.
- **Currencies:** amounts of different currencies are never added.
- **Rounding:** tiles show millions and thousands ("UGX 3M"). Tables and exports show the whole amount.
- **No past transaction was changed** and nothing here changes how money is approved, paid or posted.

**Seen and not changed:** a person's expenses can be more than the advance. That is an over-spend to pay back and is not an error. The new check looks only for money returned beyond what was left.

## Requests, Partners and the budget

| Figure | Right | Shown |
|---|--:|--:|
| Weekly requests of one lead's team: waiting, approved this month | 30,000 and 60,000 | the same |
| Partner invoices with the lead, with the accountant, paid | 150,000 for each of 3 Partners | the same |
| Verified Partner work not yet paid | 69 | 69 |
| Scheduled Partner work | 2,900,000 | 2,900,000 |
| The year's planned budget, and December's | 5,900,000 and 2,670,000 | the same on both pages |
| Course money, of USD 3,000 | USD 600 | USD 600 |

**Corrected:** the lead's month panel in October to December (NUM-049), the number of requests (NUM-050), and the accountant's totals past 200 payments (NUM-051).

**To know:** "Total Funds This Month" for the accountant includes every Partner payment that is due, whatever its month. The older application says so in its code, and it stays.

## Loans

42 loans at two lenders: 33 paid out, 5 being decided, 2 cancelled (one of them after its payment was taken back) and 2 deleted. The records are made by `platform/tools/audit/numbers/more.py`.

| Figure | Right | Shown |
|---|--:|--:|
| Schools financed | 32 | 32 |
| Paid out | 145,080,000 | 145.1M |
| Principal left | 48,225,000 | 48.2M |
| Collected of what was due | 87% | 87% |
| Overdue | 17,113,400, 12 loans | 17.1M, 12 loans |
| Own money of the two lenders | 77,100,000 and 55,620,000 | the same; before, 83.1M and 62.28M |
| Paid out this year | 28,080,000 | 28.08M |
| Installments on time this year | 37 of 63 | 37 of 63 |

**Not independently checked:** NetSuite codes and the two cost lists. The existing tests of those steps pass, among them `TestALineIsPaidOnceFromItsWeekOrItsMonth` and `TestAccountsAreCorrectedReimbursedAndClosed`.
