# 4. Roles and permissions

19 roles and 128 permissions. The full grid is [results/role-permissions.csv](results/role-permissions.csv), made by `platform/tools/audit/roles.py` from the rules the server itself uses. (The brief names 20 roles. A Cluster Leader has no permission of their own and works through the cluster they lead.)

| Role | Permissions | Addresses seen in use |
|---|--:|--:|
| Accountant | 22 | 65 |
| Admin | 81 | 321 |
| Associate Country Director | 10 | 32 |
| Business Transformation Officer | 18 | 37 |
| CCEO | 34 | 101 |
| Cluster Leader | 0 | 3 |
| Country Director | 84 | 216 |
| Human Resources | 18 | 88 |
| Impact Assessment | 86 | 214 |
| Lender's Loan Officer | 8 | 24 |
| Lender's Administrator | 11 | 24 |
| Online Training Coordinator | 10 | 36 |
| Partner Administrator | 3 | 37 |
| Partner Field Officer | 3 | 39 |
| Program Lead | 40 | 164 |
| Project Coordinator | 28 | 102 |
| Regional Education Technology Lead | 10 | 36 |
| Regional Program Lead | 17 | 62 |
| Regional Vice President | 38 | 96 |

## How it was tested

- 10,462 calls were made as each role to addresses it may and may not use, and the answers compared with the grid. A further replay made 11,749 tries. Every refusal expected was given.
- Buttons and links a role may not use are not drawn, so a person is not led to a refusal.
- Someone acting for a Program Lead or a Country Director works in that seat with the acting limits: an acting Country Director follows up and decides nothing.
- Permission is checked on the server for every save, whatever the screen shows.

## Rules worth knowing

- CCEOs, HR, partners, cluster leaders and lenders do not hold the right to export data. The school list export is therefore gone from the CCEO's screens. The old app showed it against its own rules.
- Only the Country Director may take a Business Transformation case.
- Where a country has a single Impact Assessment officer, the Country Director may acknowledge what that officer submitted.
- One P3 is open: an accountant can remove a school from a cluster with a hand-made request. No screen offers it, and the old app allows it too.
