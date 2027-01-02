# 11. Speed

All figures were measured on one shared machine with four processors, which ran the database, the server and the test itself. They show where the limits are, not what the real servers will do.

## One person, small data

19 main pages in a real browser, from click to finished page: 0.2 to 0.6 seconds. The brief's limits are 1 to 2 seconds. All 19 pass ([results/page-times.json](results/page-times.json)).

## Many people, 42,700 schools

60 seconds each, reading a mix of pages as their roles do ([results/load.jsonl](results/load.jsonl), tool `platform/backend/cmd/loadtest`).

| People at once | Requests | Failed | Half within | 95% within |
|--:|--:|--:|--:|--:|
| 50 | 373 | 0 | 0.11 s | 0.86 s |
| 100 | 715 | 0 | 0.15 s | 1.6 s |
| 250 | 1,246 | 14 (1%) | 2.9 s | 15.6 s |
| 500 | 1,428 | 324 (23%) | 16.0 s | 30 s |
| 1,000 | 2,471 | 1,069 (43%) | 25.7 s | 30 s |

## Against the brief's targets

| Target | At 50 | At 100 | At 250 and more |
|---|---|---|---|
| Reads: 95% within 0.25 s | Not met | Not met | Not met |
| Dashboards: 95% within 2 s | Not met for the Program Lead and Country Oversight (2.5 to 2.8 s) | Not met | Not met |
| Fewer than 0.1% fail | Met | Met | Not met |

The 50-person test held almost three times the brief's 15,000 schools.

## Before and after

At 100 people, half the requests took 1.22 s and 95% took 19.4 s before the slow queries were fixed; 13 of 1,093 failed. After, 0.15 s, 1.6 s and none. The two runs mixed pages a little differently, so read this as the direction and not an exact ratio.

## Not measured

- 200,000 to 1,000,000 schools, six countries under load at once, and 2,500 people. This machine cannot hold them honestly.
- Database query time and waiting for a connection as separate figures.
- Phones on slow networks.

## Next

Caching, ready-made summaries and loading ahead are the next piece of work on this branch. It repeats these same runs so the gain can be compared.
