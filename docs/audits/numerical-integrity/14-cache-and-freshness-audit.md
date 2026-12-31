# 14. Cache and freshness

| Where | Kept for | What it does to a figure |
|---|---|---|
| Pages | until a table they were made from changes | A save marks every page made from the table it changed. |
| Money, approvals and accounts | never kept | Read from the records each time. |
| Regional pages and reports | about one minute | Can be a minute old. Kept apart by year and countries. |
| Pages opened by many at once | one reading is shared | All of them get the same answer. |
| Prepared summaries | until a table they were made from changes | Worked out again. Kept in the country's own database. |

**Test.** A visit was approved and Reports was opened again: 270 became 271 on the next read, 0.01 seconds later. Undoing it brought back 270.

**Many readers.** 200 readers at once received 600 answers. No page showed two different figures.

**Whose data.** A kept page is found by country, year, person, role and question. Another person, role or country cannot find it.

**Locked figures.** Results stored when a period is locked do not follow later changes. That is intended.

**Not covered:** the cache was tested in one process. The shared Redis cache, and several copies of the app at once, were not running here.
