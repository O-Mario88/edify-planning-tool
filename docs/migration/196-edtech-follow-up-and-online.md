# 196. EdTech programs: follow-up after training and online learning

Requested by the owner on 25 December 2026. Third stage of the EdTech workflow, built on docs 194 and 195. Not in production.

The owner's decisions behind it:

- The Project Coordinator enters online learning by hand. There is no import.
- Learners do not use an Edify platform. Edify tracks each school's enrollment and counts the learners reached from it.

## Follow-up after training

- The first look is due within 90 days of the verified training. A core school has a second within 180 days. A look shows as due 30 days before.
- One in five client schools is followed up, once. The choice is fixed by the school, so it is always the same schools.
- **One visit, two purposes.** When a visit to the school is already planned, the Project Coordinator adds the follow-up to it. Whoever makes the visit is told, and says in a short form what they saw. The visit stays one visit, so it counts once.
- A partner's own follow-up, and a partner's EdTech visit that carries one, ask the same questions when the work is handed in.
- What the visitor says is not yet a record. The Project Coordinator records the lesson observation, the readiness assessment or the student project, and Impact Assessment confirms it. Only then is the look done.
- Each week the Project Coordinator gets one message with what is late and due.
- **Workload.** The Follow-up tab counts, for each program, the looks needed, done, done in time and late, how many shared another visit, how many needed one of their own, and how many a week are still to do.

| Program | First look | Second look |
|---|---|---|
| EFT | lesson observation | readiness for Integration training |
| EIT | lesson observation | lesson observation |
| Innovation | student project | the same project, ready for the competition |
| Online Learning | the month's answer | the month's answer |

## Learners are the school's enrollment

No EdTech form asks how many learners there are. This holds for all of EdTech, not only this stage:

- Each program's page shows **Learners reached**, the enrollment of its verified schools.
- Equipment, checks and purchases keep the school's enrollment where a typed number stood. The cost of a purchase for each learner is worked out from it.
- The region's figure is the enrollment of the schools where a check in the last six months found a working device. A school counts once, however many kinds of device it has. The priority measure is now named Learners in schools using technology.
- Partners are no longer asked how many learners started or how many accounts work.
- Records made before keep the number typed in them, but the region's figures no longer read it.

## Online learning

- Once a month the Project Coordinator says, for each school, whether online learning was in use. The school's enrollment and the month before stand beside it. A form holds 40 schools.
- A photo, list or report can be attached for the month. Without one, Impact Assessment is told that nothing was attached.
- A school left empty is **not entered**. It is never read as not in use.
- Each month keeps the enrollment of the day it was entered, so past totals do not move.
- A school's steps are Accepted, Started, In use and In regular use, which means in use two months running.
- Impact Assessment confirms a school's first month in use in each fiscal year. Changing a confirmed month takes the confirmation away.
- A school that has not used it for 60 days goes on the Project Coordinator's list.
- The Learning Platform target now counts schools with confirmed use, not schools trained.

## Pages and forms

| Address | Who |
|---|---|
| `/edtech/programs`, tab Follow-up | those who read the programs; a CCEO also sees their own visits that carry a follow-up |
| `/edtech/programs/looks/<school>/add`, `/drop` | Project Coordinator |
| `/edtech/programs/visits/<activity>/say` | the person making the visit |
| `/edtech/schools/<id>/project` | Project Coordinator |
| `/edtech/programs/online/month` | Project Coordinator |
| `/edtech/programs/online/confirm` | Impact Assessment |

## A fault of stage 2, fixed

A partner's verified program training did not count toward the EdTech targets, or in a school's journey, because the training was read only from the activity's own item. It is now read from the course as well.

## Database and deployment

One migration, `internal/edtech/schema/migrations/0007_follow_up.sql`: five tables, and a visit's id on two existing `edtech` tables. No table outside the `edtech` schema changes, and no database role. It goes with that schema's approval (doc 193) and **must run before the gateway starts**.

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Follow-up and online learning (`internal/integration/edtech_followup_test.go`) | 6 tests pass |
| EdTech, regional, partner, home and To-Do integration tests | pass. The rest of the Go integration tests were not run for this stage |
| Unit tests of the packages changed, `go vet`, lint | pass |
| Web | build passes. This stage changes no web code |
| Phone app | not changed. Not tried on a real phone |
| Browser | Project Coordinator, CCEO and Impact Assessment on desktop, Project Coordinator at phone width: no layout or serious accessibility finding |

## Limits

- The figures are as good as the enrollment on the school's profile. A school with none on file adds no learners.
- The School Evidence page outside EdTech still has its own optional boxes for learners.
- A partner's visit can carry a follow-up only when it is work of an EdTech program. A staff member's can whatever it is for.
- The workload is measured from real use, so it says nothing until a pilot has run for some weeks.
- The Innovation stage is doc 197. Equipment and results are a later stage.
