# 19. Repairing real data: proposal

**Nothing has been repaired and no repair is included.** Production was not opened. This is what should happen, in order, and each step waits for approval.

## Why there may be nothing to repair

The faults of document [16](16-defects-and-corrections.md) were in how figures were worked out when a page opens. The records under them were not changed by those faults. One of them, NUM-045, did leave a stored month too high, but only in the new application, which is not in use. Correct figures appear as soon as the corrected version runs.

Three things are stored and could hold an old figure:

| What | Risk | Proposal |
|---|---|---|
| Results of a locked performance period | Worked out with fewer kinds of visit and training | Leave as they are. They were what people agreed to. If a review is wanted, list the difference and let HR decide for each person. |
| Regional reports already approved | Show the figures of their day | Leave as they are. A correction is a new report. |
| Files already downloaded | Same | Nothing to do. |

## Step 1. Look, on a copy

**Done on 31 December 2026**, on a copy of the newest backup, on the owner's computer. No record and no total changed when the new app was added, and the 22 checks of `integrity.py` found nothing. The figures that change were listed and explained for the owner. The results are the country's own, so they are not kept here. The copy was deleted. `compare_copy.sh` does item 4 below; `explain_copy.sql` splits the totals.

1. Restore a copy of Uganda's database on a separate machine (`platform/tools/audit/rehearse_copy.sh`, already written and tried on made-up data).
2. Run `platform/tools/audit/integrity.py` and `reconcile.py` on the copy, and open System Health.
3. Report only counts: finished work without a date, work filed under another year or month, unknown states, scores outside 0 to 10, assessments filed under another year, money returned beyond an advance, activities with the same Salesforce ID.
4. Open the ten main pages on the old and the new version on that copy and list each figure that changes, so that leaders are told before they see it.

## Step 2. Decide, line by line

Each kind of fault gets its own list, an owner and a decision. Examples: a finished visit without a date goes to the officer who made it; a score of 82 on a scale of 10 goes to Impact Assessment. A past money record is never corrected by a program. The accountant posts a correction.

## Step 3. Repair, only what was decided

- One reviewed migration for each kind, which names the records it changes and refuses to run if their number differs from the approved list.
- A full backup just before, and a test that it can be restored.
- The old values are saved beside the new ones, with who approved it.
- Tried on the copy first, with the same counts before and after.
- A way back: the saved old values are put back by a second script, tried on the copy.
- The totals of money, visits and schools are compared before and after. Any difference that was not expected stops the work.
