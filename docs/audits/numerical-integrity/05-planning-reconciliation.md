# 5. Planning reconciliation

Made-up country, FY 2027, seen on 31 December 2026: 7 field staff, 500 schools (100 Core, 400 Client).

| Figure | Formula | Right | Shown |
|---|---|--:|--:|
| Staff capacity | 5 × 560 + 2 × 280 | 3,360 | 3,360 |
| Visits required, Core | 100 × 4 | 400 | 400 |
| Visits required, Client | 400 × 1 | 400 | 400 |
| Planned activities | dated, in the plan | 517 | 517 |
| of them visits | staff 300, Partner 150 | 450 | 450 |
| of them trainings | | 64 | 64 |
| of them meetings | | 3 | 3 |
| Handed to Partners, no day yet | | 100 | 100 |
| Schools with planned work | different schools | 310 | 310 |
| Late and not started | | 41 | 41 |
| Core visits planned | of 400 | 220 | 220 |

Capacity, required and planned are three figures and are shown as three.

**The brief's Partner example.** 500 schools handed over and none dated gives 0 planned. After 200 are dated it gives 200. `workcount/counts_integration_test.go` holds this.

**Figures that differ on purpose**

- Work Plan shows 526 for the year: its list also holds 5 activities taken out of the plan and 4 sent back, which its reader must act on.
- The country map shows 510: work with no school cannot be put on a map.
- Team Performance shows 512: it keeps work done at schools that have since closed.
- Planning's "In My Plan" is 517 for a country reader and only the reader's own schools for an officer.

**Not independently checked:** training ceilings and their concurrent use are held by existing tests (`TestPlacesAreNeverGivenTwice`, `TestTwoSavesDoNotTakeAPartnersLastPlace`), and were not recomputed here.
