# KPI definitions and reconciliation

All figures come from one reading of the schools and the year's activities
(`programlead/facts.go`). Every grouping is a sum over the same records.

| Figure | Definition |
|---|---|
| Priority achievement | The Country Director's approved contract, read and not recomputed. With several countries: how many are at 80% or more |
| Planning coverage | Visits planned with a day, at most what each school is due, over the visits due by the country's rule |
| Execution completion | Activities delivered, of those planned for today or before and not cancelled |
| Core school coverage | Core schools whose visits and trainings given are as far along as the year |
| SSA improvement | Schools that rose, of those with confirmed SSA in both years over the same interventions |
| Schools requiring attention | SSA fell or is under 5, no visit planned, late work, or no core package (or an incomplete one in the last three months) |

## Checked against a separate count

The figures on the page were compared with SQL written for this check, which
shares no code with the application, on the made-up test copy.

| Figure | Page | Separate count |
|---|---|---|
| Schools | 704 | 704 (103 core, 562 client, 39 champion) |
| Visits due, FY2026 | 974 | 974 (103 core at 4, 562 client at 1) |
| Execution, FY2026 | 260 of 260 | 260 of 260 |
| Schools with no visit planned, FY2026 | 564 | 564 |
| Schools with no visit planned, FY2027 | 704 | 704 |
| SSA improved, FY2027 | 196 of 306, average +0.9 | 196 of 306, average +0.9 |

The 129 visits counted toward planning coverage, the core package figure and
the 637 schools requiring attention in FY2026 were not counted separately.

## Recommendations

The Python worker gets figures and codes, and no names. It changes nothing.
Its 25 tests pass. A recommendation has a problem, evidence, action, expected
outcome and who answers; a person acts on it or sets it aside.
