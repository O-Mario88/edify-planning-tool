# 18. Switching over, and back

A proposal. Nothing here has been done, and nothing here gives permission to do it. The commands are in `docs/migration/186-uganda-cutover-runbook.md`.

## Conditions to start

- Every AMBER area in [17](17-production-readiness.md) is GREEN, or the owner has accepted it in writing.
- The rehearsal on an approved copy passed ([15](15-uganda-data-protection.md)).
- The database files are approved as they stand on the day.
- A backup was taken and restored somewhere else.

## Order

1. **Side by side.** Put the new app on its own address, reading only, for a few staff. The old app stays the one everybody uses.
2. **A quiet evening.** Tell staff. Stop the old app's timed jobs. Seal the last audit lines. Take the backup and write down the counts and the money totals.
3. **Add** the approved schemas and permission files. Preview, then make, the change to the 17 census sub-regions. Compare counts and money again.
4. **Turn on** saving in the new app and its scheduler. Send a few people to it, one from each role.
5. **Watch** for an hour: errors, slow pages, one real request from plan to approval.
6. **Send everyone.** Keep the old app ready, not running its jobs.
7. **Other countries** start only after Uganda has been steady.

## Going back

Both apps use the same tables, so going back means pointing the address at the old app and starting its timed jobs again. No records are copied back.

| | |
|---|---|
| Go back at once if | Money is wrong, someone sees another country's data, saves are lost, or more than 1 in 100 requests fails for ten minutes |
| Who decides | The owner, or the person named for the evening |
| What stays | The new schemas. The old app ignores them |
| What does not carry back | Things only the new app has, such as country copies. Their tables stay for later |
| If records are damaged | Stop both apps and restore the backup. This is the last resort, because work since the backup is lost |

Rehearse going back on staging before the real evening. It has not been rehearsed.

## Afterwards

Keep the old app ready for at least one full month-end and one pay cycle. Take it away only on the owner's word.
