# 19. Repairing real data: proposal

**No real record has been repaired.** Production was not opened. The owner asked on 31 December 2026 to "repair everything" that the check of step 1 found, and the repair is now written and tested on made-up data. It runs on real data only after the owner has seen its preview.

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

## The repair, as written

`manage.py repair_checked_records` ([code](../../../apps/system_health/management/commands/repair_checked_records.py)). The faults of step 1 are of three sorts.

**1. The app knows the answer, so the command repairs them**

| Kind | Repair |
|---|---|
| Work ahead with no cost lines | Priced by the costing service, as when it is scheduled |
| A staff visit on no shared day | Joins its day, and the day is priced again |
| Partner work with no hand-over | The hand-over is opened |
| A cluster meeting or training with no cluster | Takes the cluster, if all its invited schools are in the same one |
| A route drawn through other schools than its day has | Drawn again |

**2. The record is right and the check was wrong, so the check is corrected, in both apps**

| Check | What was wrong with it |
|---|---|
| Partner-assigned schools still in Staff Planning | The owner decided on 23 September 2026 that they stay there. |
| Cost batch and route batch school counts differ | It compared a day's visits with its visits, trainings and meetings together. |
| Districts missing classification | A visit is priced by where its traveller is based. The district's own mark is needed only for field staff with no primary district. |
| Days under the visit target with no reason | It counted days of trainings alone, which have no visits to fall short of. |
| Partner work invisible to any Partner | It did not see that a Partner's team member can sign in. |

**3. Only a person knows, so the command lists them and changes nothing**

`--lists FOLDER` writes a list for each: Partner work without a date (and which hand-overs look double), Partners nobody can sign in for, late work, unusual numbers of people or photocopies, short days without a reason, days too long to do, schools hard to find, field staff with no primary district, schools without a cluster or in another person's, project schools with nothing planned, planned work not scheduled, and cleared work finance never saw. The lists hold names of people and schools, so they stay with the owner.

## How it is kept safe

- Without `--apply` it makes the repairs, reports every record and total that changes, and takes them all back.
- With `--apply` it needs the approved number of each kind and stops if the records no longer give that number.
- It stops if a money record already confirmed, approved or paid would change, or if anything outside its own list of tables would.
- The old and new values are kept in the audit log. `--undo` puts the old ones back, unless one was changed since.
- Tried on a made-up country: 80 activities repaired, 836 records changed or added, and after the undo every one of the 17 tables compared was exactly as before.

A full backup is still taken first, and the preview is run on a copy before it is run on the real data.
