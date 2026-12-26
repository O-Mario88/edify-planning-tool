# 2. Feature migration matrix

Every address of the old app was listed from its own routes and matched with what the Go app does at that address and the test or save that proved it. The full table, one row an address with its module, roles, state and proof, is [results/feature-matrix.csv](results/feature-matrix.csv). `platform/tools/audit/matrix.py` makes it.

| Module | Verified | Replaced on purpose | All |
|---|--:|--:|--:|
| Accounts, sign-in and settings | 76 | 4 | 80 |
| Clusters | 22 | 5 | 27 |
| Core schools and projects | 48 | 2 | 50 |
| Dashboards and oversight | 91 | 12 | 103 |
| Home, To-Do and notices | 37 | 4 | 41 |
| Learning and documents | 45 | 1 | 46 |
| Loans | 19 | 1 | 20 |
| Money | 83 | 12 | 95 |
| Partners | 39 | 1 | 40 |
| People and HR | 137 | 4 | 141 |
| Planning and execution | 92 | 8 | 100 |
| SSA and Impact Assessment | 131 | 6 | 137 |
| Schools and ownership | 43 | 3 | 46 |
| Targets and priorities | 56 | 1 | 57 |
| **All** | **919** | **64** | **983** |

**How to read it**

- *Verified* means the address was opened or saved to by a test on the Go server with no old backend, or was read in the browser sweep. It does not mean every combination of data was tried.
- *Replaced on purpose* means the work moved to another page or button. The row says where.
- No row is partly migrated, read-only, placeholder, mock or missing.
- Late in the audit five page parts were found that showed "Loading…" for ever, although their addresses were marked as verified. They were fixed and a test now looks for such words. This is why the sweep reads what pages say, not only whether they answer.

**Outside the table**

- Django's own `/admin/*` screens, two help-editing actions and one notification test button stay with the old app on purpose (`docs/migration/190-save-ledger.md`). No role needs them for daily work.
- Submitting a monthly plan has no button on the web in the old or the new app.
