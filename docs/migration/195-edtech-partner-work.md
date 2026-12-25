# 195. EdTech programs: partners' limits, work and answers

Requested by the owner on 25 December 2026. Second stage of the EdTech workflow, built on doc 194. Not in production.

The owner's decision behind it: a full partner is a stop that the Project Coordinator can lift with a reason.

## How it works

1. The Project Coordinator ticks accepted schools of one program and presses **Assign to a partner**. The form lists the partners, best fit first, with the places each has left and what the work costs at approved rates. The coordinator chooses the work, the quarter, the follow-ups expected, the evidence wanted and any instructions.
2. The partner sees the schools on Assigned Schools, by program, with its own places. It sets the day, starts, and hands the work in as for any other activity.
3. Handing in asks the program's own questions. On its page for the visit the partner also records the devices it finds.
4. Impact Assessment sees the answers, the devices and what looks wrong before it confirms or returns the work.
5. Confirmed work is paid as any partner's work is. Nothing about payment changed.

## Rules

- **Limits** are for a partner, a program and a fiscal year. A school counts once, however much is asked for it. Without a limit a partner is not limited. The last number stands until a new one is given.
- **A full partner stops the assignment.** The form then asks for a higher limit and why. Every change is kept, with the reason, on the Partners and Limits tab. Two saves cannot both take the last place. Reassigning a returned school follows the same rule.
- **Taking a school back** is possible until the partner has set a day. The Project Coordinator does it; a CCEO can ask for a school they put forward.
- **Reminders.** After 14 days with no day set the partner is reminded. Seven days later the Project Coordinator is told. Each is one message for all the schools.
- **Equipment visit** is a new purpose of a visit, for assessing, installing, technical support and checking devices.
- **Online work** has no visit cost and pays nothing.
- **What looks wrong** is shown and stops nothing: evidence missing, more teachers than the school has, the same training given before, another program or partner than was assigned, or somebody who is not on the partner's team. Impact Assessment's queue puts such work first.
- **Devices.** A count that differs from the records is shown to Impact Assessment in the form that confirms the work. Confirmed counts appear on the school's EdTech page. They do not change the equipment records.

## Pages and forms

| Address | Who |
|---|---|
| `/edtech/programs`, tab Partners and Limits | Project Coordinator; read by those who read the programs |
| `/edtech/programs/assign`, `/edtech/programs/partners/limit` | Project Coordinator |
| `/edtech/programs/members/<id>/ask-back` | the CCEO who put the school forward |
| `/edtech/programs/members/<id>/take-back`, `/edtech/programs/back/<id>/decline` | Project Coordinator |
| `/edtech/programs/visits/<activity>/devices` | the partner doing the work |

Existing pages that now know the programs: a partner's Assigned Schools, its page for an activity, Impact Assessment's Partner Evidence and its forms, and a partner's return of a school.

## Database and deployment

One migration, `internal/edtech/schema/migrations/0006_partner_work.sql`: six tables in the `edtech` schema. No existing table and no database role changes. It goes with the `edtech` schema's approval (doc 193).

**The `edtech` schema must be migrated before the gateway is started.** Partner planning, returns and Assigned Schools now read it, for every partner and not only in these programs.

The test that lists which code may write which table (`internal/dbguard`) has one new entry: `internal/activities/program_assign.go` writes `edtech.assignment`, so that a reassigned school keeps what was asked for it.

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Partner work (`internal/integration/edtech_partner_work_test.go`) | 9 tests pass, among them one school from added to paid in each of the four programs |
| All Go integration tests | pass before the last page wording and layout edits; the EdTech and partner tests were run again after them |
| Go unit tests, `go vet`, lint | pass |
| Django | 243 partner and rules tests pass; no migration missing |
| Web | type check, lint, 521 tests and build pass |
| Phone app | type check and 291 tests pass. Not tried on a real phone |
| Browser | one visit from assignment to Impact Assessment's confirmation, on desktop and phone widths; no layout or serious accessibility finding |

The browser check found that forms linked from inside a panel opened a failing page on the phone's web view. They now open as forms, for every page.

## Limits

- The tool holds no number of teachers for a school, so the partner is asked for it.
- The kinds of student project are a fixed list until the Innovation stage.
- Impact Assessment's full review page (`/ia/partner-evidence/<id>`) has no Go version (doc 191). Complete and Return work from the queue's Actions menu. The school's name there still links to the missing page.
- The Django pages do not know partners' limits or the program questions while they still serve.
- Follow-up and online learning are in doc 196. Innovation is in doc 197, and equipment and results in doc 198.
