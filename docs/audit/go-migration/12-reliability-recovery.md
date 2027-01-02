# 12. Failure and recovery

Rehearsed on the test machine with `platform/tools/audit/recovery.py`. Results: [results/recovery.json](results/recovery.json).

| What was broken | What happened | |
|---|---|---|
| Server killed in the middle of 400 saves | All 62 confirmed saves kept, none twice, none without its audit line. Ready again in 0.4 s | Pass |
| Database restarted under readers and savers (2.3 s) | 96 of 263 page requests refused meanwhile, with a plain message. Pages back 0.1 s after the database. All 1,783 confirmed saves kept | Pass |
| Redis killed, then back empty | Pages kept opening | Pass |
| Analytics service off | Ten pages of six roles opened | Pass |
| Upload cut halfway | No half file left behind | Pass |
| Session ran out | The person is told and signs in again | Pass |
| Server asked to stop | Four slow pages finished first | Pass |

## Events and timed jobs

There is no CDC (copying changes straight from the database log). What a save must cause, such as notices, regional totals or a phone message, is written in the same transaction and sent afterwards by a worker.

| Case | Test |
|---|---|
| Worker stops halfway, two workers at once | `TestRunnerSingleExecutorLeasePreventsDuplicateRuns` |
| A reader reconnects and gets what was missed | `TestBrokerLastEventIDReplay` |
| Two servers share messages through Redis | `TestMultiReplicaRedisPubSubFanoutAndIsolation` |
| The lending ledger is down, or refuses | `TestALedgerRefusalKeepsItsReasonAndAnOutageIsNotARefusal` |
| One country's copy stops | `TestACountryThatStopsIsTriedAgain` |

Money does not pass through events, so a repeated event cannot pay twice.

## Not rehearsed

- Restoring from a backup, and moving to a standby database. Both need the real hosting.
- A whole server or network lost.
- The "refused meanwhile" words are the general ones, "Something went wrong on our side. Please try again."
