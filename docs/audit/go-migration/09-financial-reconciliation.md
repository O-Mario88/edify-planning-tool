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

## Open: two rules for the owner

Neither can lose or pay money. The old app does the same.

1. **GO-026.** When someone spends less than they received and explains it without returning money, the item can never be cleared. Who may clear it, and on what ground?
2. **GO-027.** When an invoice was confirmed and its work is then cancelled, it stays on the payable list and refuses payment. Should it leave the list by itself, or should the accountant void it?
