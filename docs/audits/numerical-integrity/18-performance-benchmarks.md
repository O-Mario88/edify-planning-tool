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

## Many readers, 50,000 schools

The first run used all the memory: the machine stopped the app, and 58 of 150 answers failed. The cause was found and corrected, and the test was repeated with the app held to 1 GB, the size of a small server.

| Readers at once | Answers | Failed | Told to try again | Most memory |
|--:|--:|--:|--:|--:|
| 50 | 150 | 0 | 0 | 901 MB |
| 200 | 600 | 0 | 11 | under the 1 GB limit |

**What used it up**

- Every large page was worked out at the same time, however little memory was left.
- Finished pages kept for the next reader were weighed at a fraction of what they take. "128 MB kept" could be several times that.
- An answer too large to keep was still copied whole.
- The oversight pages held the same words again for each of 200,000 activities, and asked the database once for each school.

**What changed**

- Each page enters with the memory it is expected to need, learned from the last time. Small pages pass, large ones take turns. One that waits 12 seconds is told that Edify is busy, and the largest is stopped before the server's limit is reached (`internal/memroom`).
- Kept pages are weighed as they are, a repeated word is held once, and a month's schools are ranked from one reading.
- Eleven of the largest pages were compared word for word with the version before: no difference. No total is cut or estimated.

**Settings.** The app reads its server's memory by itself; `EDIFY_MEMORY_LIMIT_MB` says otherwise. `EDIFY_PAGE_CACHE=memory` keeps pages in the app and is recommended while there is no Redis. A bigger server makes large pages wait less; it is not needed to keep the app from stopping.

**The limit of this claim.** It covers the pages, downloads and saves of the Go application. The older application, which is the one in use, was not changed or measured for memory.

## Not measured

- 500 and 1,000 readers.
- Processor use, and the drawing time in a browser or on a phone.
- The real servers, their network and a shared Redis cache.
