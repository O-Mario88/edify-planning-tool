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

**Not independently checked:** weekly requests, monthly budgets, Partner invoices, NetSuite codes and the two cost lists. The existing tests of those steps pass, among them `TestALineIsPaidOnceFromItsWeekOrItsMonth` and `TestAccountsAreCorrectedReimbursedAndClosed`. Loans: the existing loan tests pass; the made-up data has none.
