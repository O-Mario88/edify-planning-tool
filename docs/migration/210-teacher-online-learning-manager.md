# The Teacher Online Learning Manager

The brief of 28 December 2026, as it was built. Nothing here is in
production. Everything was tested on made-up data in separate databases;
Uganda's live system was not touched. Teachers, not staff, are who this is
for: they never get an Edify account.

## The role

The Online Training Coordinator is now the Teacher Online Learning Manager,
who reports to the Regional Vice President. The stored key stays
`OnlineTrainingCoordinator` (position `online_training_coordinator`), so
nobody's account changes.

Teacher online learning is this role's work alone. Its pages are listed only
in this manager's menu. The Regional Program Lead opens none of them. People
with a part in it (the Country Director, the Project Coordinator, a CCEO,
Impact Assessment, the Vice President) have at most one menu entry, Teacher
Online Learning, and only the steps that are theirs. The manager gets no human
resources records, loans, payroll or system administration.

## What was built

| Part | Where |
|---|---|
| Meetings and orientations for one country or several: plan, invite, remind, move, cancel, hold, attendance, follow-ups | `internal/meetings`, `/regional/meetings` |
| Courses, cohorts and their public links | `internal/teacherlearning/courses.go` |
| The teachers' own pages: register, answer an invitation, give an opinion | `teacherlearning/public.go`, `/learn/…` |
| Registrations, onboarding to TalentLMS by hand, progress, uploads with a preview | `registrations.go`, `onboarding.go`, `uploads.go` |
| Teachers, participating schools, prospective schools | `teachers.go`, `schools.go`, `profiles.go` |
| Seeing the classroom, and what schools need next | `practice.go`, `advice.go` |
| Dashboard, analytics, outlook, reports, downloads | `dashboard.go`, `outlook.go`, `reports.go`, `exports.go` |
| One meeting or cohort across countries with their own databases | `internal/crossing`, `internal/doorlink`, the two `crossing.go` |

Courses are the ones the Project Coordinator set up; none is made here. The
outlook is worked out by the Python analytics program from totals only. It
opens no database.

## How it was read

The brief left these open. Each can be changed.

- A meeting is planned once, in its organizer's plan. Its cost is asked for
  once, in the organizer's budget, with each country's share noted. The Vice
  President approves the request and the accounts.
- Teachers' names stay in their country. Others receive totals.
- EdTech clubs and devices stay with the Project Coordinator and the Regional
  EdTech Lead, so clubs supported is not a figure here.
- A year's figures count what happened in that year, and a teacher once.
- Participation is low when fewer than 1 in 10 of a country's open schools
  has a teacher registered this year, once a cohort has been open 14 days.
- The outlook says a course needs attention below 60% expected completion. It
  says nothing under 10 onboarded teachers or in the first quarter of a cohort.
- Late classroom visits and follow-ups are told from 08:00 and again after 7
  days, to the person and their supervisor, in one summary.
- A teacher is recognised by email or telephone, never by name alone.
- Nothing is sent to anybody until the manager presses Send.
- The manager and the Regional Program Lead each see their own meetings, and
  those they are invited to. The Vice President sees all of them.

## The 30 journeys

All of these ran against PostgreSQL. "Two copies" and "six copies" mean
separate databases and applications behind the front door.

| # | Journey | Result | Test |
|---|---|---|---|
| 01 | The Coordinator's course reaches the manager, who opens a cohort | Pass | `TestACourseSetUpByTheCoordinatorReachesTeachers` |
| 02–04 | Link made; teachers register from a listed and an unlisted school | Pass | same, `TestATeacherFromRegistrationToClassroom` |
| 05–06 | Several teachers of one prospective school; no duplicate teacher | Pass | `TestATeacherFromRegistrationToClassroom` |
| 07–09 | Approval, file for TalentLMS, onboarding confirmed one by one and together | Pass | same, `TestManyTeachersAreConfirmedTogetherAndTheFilesAgree` |
| 10–11 | Meetings for one district and for several | Pass | `TestOrientationsByPlaceMovedMissedAndRetried` |
| 12–13 | One orientation for six countries, each on its own clock | Pass, six copies | `TestOneOrientationForSixCountries` |
| 14–18 | Invitations, answers, moving it, attendance, an unexpected teacher, those who missed it | Pass | `TestTeachersAnswerInvitationsWithoutAnAccount`, `TestAMeetingFromPlanToFollowUp`, `TestOrientationsByPlaceMovedMissedAndRetried` |
| 19–21 | Progress and completion uploaded; the CCEO sees the classroom | Pass | `TestATeacherFromRegistrationToClassroom` |
| 22–23 | A prospective school is verified and joined; its teachers keep their history | Pass | same |
| 24 | A meeting's budget, approval and accounts | Pass in the joined version (PR 342), where the Vice President approves | `TestTheRegionalRolesMoneyGoesToTheVicePresident/otc` |
| 25 | A meeting in several countries counts once | Pass, two and six copies | `TestCountriesShareACohortAndItsOrientation`, `TestOneOrientationForSixCountries` |
| 26 | No teacher is seen from another country | Pass | same |
| 27 | Figures agree with the files | Pass | `TestManyTeachersAreConfirmedTogetherAndTheFilesAgree` |
| 28 | The Vice President's reporting | Pass | `TestATeacherFromRegistrationToClassroom`, `TestEveryRegionalPageOpensForThePeopleItIsFor` |
| 29 | Registration and attendance on a phone | Partly: looked at in a browser at phone width; the phone app itself was not run | |
| 30 | All of it in Go, with no link to a learning system | Pass | all of the above |

Also tested: the same form sent twice, one upload applied twice, messages that
fail and are tried again, the last place on a cohort asked for by many at once
(`TestPlacesAreNeverGivenTwice`), a move onto a taken day, and a country that
could not be reached and catches up later.

## Speed

15,400 schools and 30,000 made-up teachers, Redis on, one small shared
machine (`teacher_learning_load_test.go`, run with `EDIFY_LEARNING_LOAD=1`).
"p95" is the time that 95 of 100 requests stayed under.

| What | Measured | Target |
|---|---|---|
| Teacher search | median 91 ms, p95 116 ms | 200 ms |
| Opening the scheduling form | p95 10 ms | 100 ms |
| A registration | p95 270 ms | 1 s |
| Dashboard, opened again | p95 under 3 ms | 500 ms |
| Dashboard, first opening | 513 ms | none given |
| Dashboard just after a registration | p95 718 ms | none given |
| Most pages, opened again | p95 1.6 to 2.6 ms | 20 ms |
| Registrations and onboarding lists, opened again | p95 170 and 276 ms | above the 20 ms for cached pages |
| Registration form, server only | p95 5.6 ms | 2 s on a phone network, not measured |

Redis on its own, a real mobile network and drawing in the browser were not
measured.

## Setting it up

- Run the migrations, then `platform/deploy/db/apply-roles.sh`, which now
  includes `teacher_learning_roles.sql`.
- Each country's copy must place its own country in a region
  (Regional Structure).
- `EDIFY_APP_BASE_URL` must be the address teachers reach. Behind the front
  door that is `<front door>/c/UG` for Uganda, or the links on invitations
  open nothing.
- `EDIFY_SHARE_EVERY` is how often copies exchange shared meetings, cohorts
  and totals. It has a default.
- Invitations go by the email and SMS already set up. The manager can also pass
  the text on by WhatsApp, by hand.

## Limits

- Work for several countries is planned from Uganda's copy, which knows its
  neighbours. Only the copy that made a meeting or cohort changes it.
- When a shared cohort has a limit, each country with its own copy is given its
  own number of places.
- Weekly and monthly reports hold this copy's teachers. From other copies come
  yearly totals and meeting attendance.
- The calendar shows days, not times, as it did before.
- An invitation reads as delivered only when the sender confirms it.

## Needs approval before production

- `org_structure` migrations 0005 and 0006.
- The front door's new table for shared work, in
  `platform/backend/internal/frontdoor/schema.sql`.
- The new schema `teacher_learning` (migrations 0001 to 0003) and
  `platform/deploy/db/teacher_learning_roles.sql`.
