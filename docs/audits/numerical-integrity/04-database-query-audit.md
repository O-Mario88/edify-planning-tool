# 4. Database query audit

## How it was done

Every query behind a page that counts work, schools, scores or money was read for: joins that multiply rows, the states it includes, deleted records, closed schools, the date it uses, division, and the country it is limited to. A crafted database then tested the answers.

## Findings

| Risk | Result |
|---|---|
| A join multiplies rows | None found in the totals after correction. A test gives a school five visits, three trainings and several cost lines and expects one school, five visits and the money once. |
| Different states on different pages | The main fault. 28 Go packages that kept lists of their own now ask package `workcount`. |
| Undated work | Was counted as planned. A date is now required. |
| Deleted records | One case: a lender's money (NUM-032). |
| Closed schools | Regional clusters and learners counted them (NUM-030). |
| Averages of averages | Cluster, district and sub-region profiles (NUM-023). |
| Missing treated as zero | Several rates and one comparison (NUM-035, NUM-036). |
| Money as floating point | None. Of the 98 columns whose name says amount, cost or balance, 73 are whole numbers and 25 are exact decimals. |
| Mixed currencies | Regional pages keep money by country and currency. A sum across currencies is not shown. |
| Assessments of another year | Region average in Core Schools (NUM-021). |

## Constraints

No new constraint or migration is proposed. Rules that no constraint holds, such as finished work without a date, are now watched instead: see the seven checks in document [16](16-defects-and-corrections.md#watching-for-new-faults).

## One change to a database right

`platform/deploy/db/roles.sql`: the read-only role may also read `scope_type` and `scope_id` of `target_setting`, so that Reports does not add a target to its own parts. Approved by Edwin for production on 31 December 2026, as at commit `908aa937`. It is not applied yet.

## Not covered

The older application's queries were read only where a Go page takes its rule from them. The analytics worker reads no table of its own.
