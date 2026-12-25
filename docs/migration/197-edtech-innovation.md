# 197. EdTech programs: student innovation and the exhibition

Requested by the owner on 25 December 2026. Fourth stage of the EdTech workflow, built on docs 194 to 196. Not in production.

The owner's decision behind it, of the same day: the tool makes sure the exhibition is planned and completed. Judges do not log in, and how projects are judged, ties included, is settled outside the tool by the judges, the Project Coordinator, the Regional EdTech Lead and the Country Director. A first version with marks and results was taken out again.

## Student projects

- The Project Coordinator registers a school's project from the Innovation tab, the school's row or the form itself. A project seen at a follow-up fills it in.
- Its stage is Idea or Building. It becomes Exhibited when an exhibition it was shown at is completed, and Supported further when the Project Coordinator says who supports it.
- The mentor is a member of staff or a named person from outside.
- The tool keeps no student's name and asks for no number of students.
- There are eleven categories. An administrator can add one or stop using one that was added.

## The exhibition

It is one event, of the kind the EdTech conference already had, so it counts once toward the priority plan and only when completed. Plan an event no longer offers a conference: Plan an exhibition does.

1. **Plan.** The Project Coordinator writes the plan and its budget and sends it.
2. **Approve.** The Regional EdTech Lead and the Country Director answer side by side. Either can return it. After a change only the person concerned looks again: the day and venue go to the Country Director, the theme and purpose to the EdTech Lead, the budget to both.
3. **Complete.** Once it is over, the Project Coordinator fills in one form: the schools that came, the projects shown, teachers, parents and businesses, what came of it and what was spent. Spending over the budget needs a reason. The EdTech Lead and the Country Director are told.

Inviting schools, which tells their CCEOs, and adding documents, awards and pledges are optional.

Learners at the exhibition are the enrollment of the schools that came. The exhibition records what it cost. It asks for and approves no money.

To-Do items cover each answer, correction and the completing, due 14 days after the day. An approval waiting five working days gets a reminder.

## Pages and forms

| Address | Who |
|---|---|
| `/edtech/programs`, tab Innovation | those who read the programs |
| `/edtech/innovations/<id>` | the same, the school's CCEO and Program Lead, and the mentor |
| `/edtech/events/<id>` | those who read events |
| `/edtech/innovations/new`, `/edtech/events/exhibition` and the forms on both pages | Project Coordinator |
| approve and return | Regional EdTech Lead and Country Director, each for their own part |
| `/edtech/settings/categories/new` | administrator |

## A fault of the web's forms, fixed

A form opened straight from a link, such as a To-Do item or a notification, saved correctly but left the page showing the state before the save. This held for every form of the web, not only EdTech's. The page is now drawn again. The change is in `platform/web/src/components/drawer/DrawerHost.tsx`.

## Database and deployment

One migration, `internal/edtech/schema/migrations/0008_innovation.sql`: eight tables in the `edtech` schema. No table outside it changes, and no database role. It goes with that schema's approval (doc 193) and **must run before the gateway starts**.

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Innovation (`internal/integration/edtech_innovation_test.go`) | 4 tests pass, one of them an exhibition planned, approved twice and completed with its costs |
| EdTech, regional, partner, home and To-Do integration tests | pass. The rest of the Go integration tests were not run for this stage |
| Unit tests of the packages changed, `go vet`, lint | pass |
| Web | type check, 521 tests and build pass; lint run on the folder changed |
| Phone app | not changed. Not tried on a real phone |
| Browser | one exhibition planned, sent, approved by both and completed by hand. The forms and pages at desktop width, and completing and reading it at phone width: no layout or serious accessibility finding |

## Limits

- An exhibition cannot be changed once completed, its costs included.
- Only schools in the innovation program, or invited, can be named as having come.
- Equipment and results are a later stage.
