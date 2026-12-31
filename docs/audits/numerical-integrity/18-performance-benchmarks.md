# 18. Speed at scale

One test machine: 4 processors, 15 GB of memory, database and app together. Made-up data: 50,876 schools and 1,004,197 activities. Measured by `platform/tools/audit/numbers/load.py`.

**The figures stayed right.** At this size Reports and the oversight pages were compared with plain queries: visits 270, planned work 201,221, due 150,945, assessments 20,976, schools with two assessments 15,840. All equal.

## One reader, 50,000 schools, nothing kept

| Page | Before | Now |
|---|--:|--:|
| Reports | 0.44–0.49 s | 0.49–0.58 s |
| Team Plan Oversight, country | 5.0–5.4 s | 5.1–5.3 s |
| Team Plan, Program Lead | | 4.3 s |
| Dashboard, Program Lead | | 3.5–4 s |
| Planning Monitor | | 1.5 s |
| My Plan | | 1.5 s |
| Partner Oversight | | 1.4 s |
| Dashboard, Vice President | | 1.4 s |
| Dashboard, Impact Assessment | | 1.0 s |
| Country map | | 0.55 s |
| Planning | | 0.25 s |
| Core Schools | | 0.11 s |
| Budget | | 0.03 s |

The corrections did not make the pages slower, apart from about 0.06 seconds on Reports. An empty cell was not measured on the old version.

## Many readers, 500 schools

| Readers at once | Answers | Failed | Different figures | Middle | 95 of 100 within |
|--:|--:|--:|--:|--:|--:|
| 1 | each page | 0 | 0 | 17–233 ms | |
| 50 | 150 | 0 | 0 | 0.66 s | 2.9 s |
| 200 | 600 | 0 | 0 | 1.8 s | 8.4 s |

## Many readers, 50,000 schools: failed

With 50 readers at once the app used all the memory and was stopped by the machine. 58 of 150 answers failed. The oversight pages read every activity of the year into memory. The made-up data makes this worse than life: it gives five officers all 50,000 schools.

The old version reads the records the same way; it was not run with 50 readers. This was not solved here. It matters only for a country far larger than Uganda, and needs its own piece of work: the database should add up the totals, and a table should read only its own page.

## Not measured

- 500 and 1,000 readers.
- Processor use, and the drawing time in a browser or on a phone.
- The real servers, their network and a shared Redis cache.
