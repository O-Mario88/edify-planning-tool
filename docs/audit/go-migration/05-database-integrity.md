# 5. Database integrity

`platform/tools/audit/integrity.py` asks 22 questions of a database, each of which should find nothing. Results: [results/integrity.json](results/integrity.json).

| Area | Questions | Examples |
|---|--:|---|
| Links | 4 | Work belongs to a person who exists; planned work is at a school that exists |
| Twice | 6 | One school for each School ID; one payment for one instalment of one piece of work |
| Money | 9 | A line is price times quantity; a request is the sum of its lines; nothing is paid before approval |
| Audit | 1 | The chain of audit lines is unbroken |
| Scores | 2 | A school's average is the average of its scores |

**Result:** no contradiction in the four seeded test databases, nor in the three that the server tests write to. Two other databases, filled at random to make volume for load tests, contradict themselves by design and are not evidence either way.

## Structure

- The Go app reads the tables the old app made. Its own new tables sit in separate schemas with numbered migrations that can be run again safely. `TestABuildThatStoppedIsStartedAgain` stops one halfway and starts it again.
- Every foreign key is enforced and has been checked.
- Two saves that block each other are both made (`TestTwoSavesThatDeadlockAreBothMade`).
- No record is deleted to tidy up. A cancelled or removed record is marked and stays.

## Not shown

These are made-up records. Whether Uganda's own records hold contradictions can be learnt only by running the same tool on an approved copy ([15](15-uganda-data-protection.md)). It reads and changes nothing.
