# 194. EdTech programs: putting schools forward and accepting them

Requested by the owner on 25 December 2026. First stage of the improved EdTech workflow, built on doc 193. Not in production.

The owner's decisions behind it:

- Each training program is a project of its own: EdTech Foundation Training (EFT), EdTech Integration Training (EIT), Innovation Competition and Skills, and the Online Learning Platform.
- A full partner will be a stop that the Project Coordinator can lift with a reason. Built in the next stage (doc 195).
- Adding schools is shown for each CCEO and is not counted in anybody's targets.

## How it works

1. The Project Coordinator sets a program up on **EdTech Programs** (`/edtech/programs`). This makes its project, or takes an EdTech project they already run.
2. A CCEO adds their own schools, and a Program Lead the team's, from **Add to EdTech Program**. It is on the School Directory's bar, in Add to Project, on a school's EdTech page and on EdTech Programs, on the web and the phone.
3. The Project Coordinator accepts, returns with a reason, or moves the school to another program. Many can be answered at once. A school the Project Coordinator adds is accepted at once.
4. An accepted school is an ordinary school of the program's project, so planning, partners, budgets and monitoring work as before.
5. The step of each school (Accepted, Assigned, Scheduled, Delivered, Verified) is worked out from the plans, the partner's work and Impact Assessment's verification. Nobody types it.

| | Project Coordinator | CCEO | Program Lead | EdTech Lead, RVP, Country Director, Impact Assessment |
|---|---|---|---|---|
| Add schools | any in the country | their own | their team's | |
| Accept, return, move | yes | | | |
| Withdraw | yes, while nothing is planned | their own additions, while nothing is planned | as CCEO | |
| Set limits | yes | asks for more | asks for more | |
| Read | the country | their own schools | their team's | all of their countries |

## Rules

- **Limits** are for a person, a program and a fiscal year. Until one person has a limit in a program, nobody is limited there. After that, whoever has none must ask. The last number stands until a new one is given.
- **Places used** are the schools waiting and the schools accepted this year, with those carried over. Returning or withdrawing a school frees its place. Two people cannot both take the last one.
- **Carry-over.** A school that joined in an earlier year and was not verified before this one stays in this year's count.
- **The general Add to Project refuses a program** and leads to its own form, one school or many. The project's own Add schools and Project Capacity do the same.
- **Messages.** The Project Coordinator hears of waiting schools at most once a day, and their To-Do has one line with the whole count. A returned school is told to the person who added it, with the reason.
- **Schools in the present EdTech project** are listed for the Project Coordinator, each group matched with a program by the last EdTech course planned or done, Foundations when there is none. Nothing moves until the Project Coordinator presses Move. The old project keeps its record.
- Every download has the School ID.

## Database

One migration, `internal/edtech/schema/migrations/0005_programs.sql`: programs, schools put forward, limits and asks for more places, all in the `edtech` schema. No existing table changes and no new database role. It goes with the `edtech` schema's approval for production (doc 193).

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Programs from start to finish (`internal/integration/edtech_programs_test.go`) | 5 tests pass: every answer, limits, hand-over to a partner, six people racing for the last place, steps and carry-over, the general forms refusing, and sorting the older project |
| All EdTech pages and forms, opened as 13 people | pass |
| All Go integration tests | 274 pass, none fail. 95 skip because they compare with a running Django application |
| Go unit tests and `go vet` | pass |
| Web | type check, lint, 520 tests and build pass |
| Phone | type check and 291 tests pass. Not tried on a real phone |
| Browser | the directory, both forms and the program pages as Project Coordinator and CCEO; no layout or serious accessibility finding |

The race for the last place first hung: a save asked for a second database connection while others waited for it. Saves now read through their own transaction.

## Limits

- **The existing Django pages do not know the programs.** Its own Add to Project could still put a school in a program's project without an answer. This matters only while Django still serves that page.
- The program pages were not measured with 53,200 schools.
- Partner limits, stopping a full partner and the partner's own page came in the next stage (doc 195). Online learning figures entered by the Project Coordinator are a later stage.
- "Verified" on a program's page counts the work done under that program's project. The year's priority numbers (doc 193) count every verified training of that course, so the two can differ.
