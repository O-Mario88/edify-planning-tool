# 9. Money

## Result

No unexplained difference and no double payment was found in the test records.

| Check | Result |
|---|---|
| Nine money questions on the records ([05](05-database-integrity.md)) | No contradiction |
| Each money action pressed many times at once: approve, disburse, pay, clear, return | Happened once each |
| Server killed in the middle of saves | None lost, none twice |
| Visit cost, weekly request, disbursement, accountability and clearing followed to the shilling | Pass |
| Partner instalments from assignment to payment | Pass |
| Batch payment file, on web and phone | Holds exactly the rows ticked and their total |
| Loan amounts on the portfolio, the lenders' table and the export | Agree |

[results/reconciliation.json](results/reconciliation.json) compares seven figures between the records, the tile, the table and the exported file. Seven of seven agree. Money figures among them are loans paid out and money lent. The brief asks for seven readings of each figure; here each has two to three, because no single figure is shown in all seven places.

## Rules checked

- Amounts are kept as exact decimals, never as rounded computer fractions.
- A request goes to the next role. The person who made a leave or cluster request cannot answer it.
- Nothing is paid before it is approved, and nothing is paid twice.
- Decisions about money always read the current record.

## Two rules the owner settled on 2026-12-26

The old app has neither, and could finish neither case.

1. **Explained under-spending with no money returned.** The officer explains it, the lead agrees, and the accountant accepts it by a tick. The three are different people. The record keeps the amount, the explanation and who agreed. The item is then accounted, with less spent and returned than was paid out.
2. **An invoice whose work was cancelled.** It stays on the payable list, marked, until the accountant voids it with a reason. The partner is told. Work on it that was done can go on a new invoice. An invoice with any payment on it cannot be voided.

