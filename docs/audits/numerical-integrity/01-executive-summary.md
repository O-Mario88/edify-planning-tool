# 1. Executive summary

**Verdict: AMBER.** Every wrong figure that was found is corrected on this branch, and the figures leaders use most, in every area, now agree with an independent answer. The whole platform is not certified: some choices wait for approval, and Uganda's real data was not touched or read.

## What was done

- Every page of 18 kinds of user was opened on made-up data and every number on it was listed: 10,197 figures on 258 kinds of page ([metric-register.csv](metric-register.csv)).
- The made-up country has 500 schools and known right answers, also for loans, targets, special projects, online learning, HR, fund requests and Partner costs, worked out from its records and not from the app's own queries.
- 115 main figures are compared with those answers, and **all 115 agree**. The first 72 were also read on the version before, with the same database: 23 were right.
- 53 faults were corrected where the figure is worked out, not on the screen ([16](16-defects-and-corrections.md)).
- One set of counting rules now says what "planned", "completed", "approved", "visit", "training" and "meeting" mean, and the pages ask it ([03](03-business-calculation-definitions.md)).

## The faults that mattered most

| Figure | Shown before | Right |
|---|--:|--:|
| Country Planned Activities | 322 | 517 |
| Planned work, on five other pages | 627 | 517 |
| Partner work scheduled, on two pages | 44 and 270 | 170 |
| Trainings Delivered on Reports | 2 | 30 |
| SSA Activities on Reports | 0 | 200 |
| Schools Reached, Vice President | 228 | 298 |
| Schools with no training, Vice President | 467 | 382 |
| Core visits scheduled | 0 of 400 | 220 of 400 |
| Money requested | UGX 3,090,000 | UGX 3,000,000 |
| Attendance rate in the brief's example | 90% | 80% |
| A lender's own money lent | UGX 83.1M | UGX 77.1M |
| Fund approvals from October to December | looked for a year late | in their month |

The main cause was the same each time: a page kept its own list of states or activity types, and the lists had drifted apart.

## What keeps it from GREEN

1. **Approval.** A database read right on `target_setting` must be agreed before production.
2. **One choice that is Edwin's.** Where "Far Exceeded" starts ([03](03-business-calculation-definitions.md)).
3. **Definitions.** 995 of the 2,514 headline tiles have a written definition. The rest are listed without one.
4. **Size.** With 50,000 schools the pages are right but some take 4 to 5 seconds. The app ran out of memory there with 50 readers; that is corrected, and 200 readers no longer stop it ([18](18-performance-benchmarks.md)).
5. **Real data.** Uganda's own records have not been checked for faults. Document [19](19-production-data-repair-proposal.md) says how to do that without changing anything.

Production was not opened, read or changed.
