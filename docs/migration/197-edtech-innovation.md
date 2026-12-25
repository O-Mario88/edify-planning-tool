# 197. EdTech programs: student innovation, the competition and the exhibition

Requested by the owner on 25 December 2026. Fourth stage of the EdTech workflow, built on docs 194 to 196. Not in production.

## Student projects

- The Project Coordinator registers a school's project from the Innovation tab, the school's row or the form itself. A project seen at a follow-up fills it in.
- The Project Coordinator types only the first two stages, Idea and Building. The others follow from what happens: Submitted, Judged (two judges have marked it), Qualified, Exhibited. Supported is said by the Project Coordinator, after a project has qualified.
- The mentor is a member of staff or a named person from outside.
- The tool keeps no student's name and asks for no number of students. A picture needs the signed consent, and taking the picture down removes the consent with it.
- There are eleven categories. An administrator can add one or stop using one that was added.

## The competition

- A project is submitted to one exhibition. Its title and category then stay as they are until it is taken back.
- Judges are staff of the country, who mark in the tool, or people from outside, whose signed sheet the Project Coordinator enters and attaches.
- Marks run from 0 to 10 on eight weighted criteria and give a score out of 100. A project's score is the average of at least two judges.
- **A judge does not mark a school they are linked to.** The tool stops a judge who mentors there, who is the school's CCEO, or whose organisation is the school's partner. Every judge also says whether they have a link. A link found later takes their marks out.
- Marking opens only after the EdTech Lead has approved the judges and categories.
- A tie for the last place stops the results until another judge marks both or the number of places changes.
- The Project Coordinator sends the results and the EdTech Lead confirms or returns them. Until then scores show as Not announced to everyone else.

## The exhibition

It is one event, of the kind the EdTech conference already had, so it counts once toward the priority plan and only when held. Plan an event no longer offers a conference: Plan an exhibition does.

1. The Project Coordinator writes the plan and its budget, adds at least two judges, and sends it.
2. The Regional EdTech Lead and the Country Director answer side by side. Either can return it.
3. After a change, only the person concerned looks again: the day and venue go to the Country Director; categories, judges and places to the EdTech Lead; budget, source of money and purpose to both.
4. Schools are invited and registered, and the competition is judged.
5. The Project Coordinator says how the day went: the schools that came, the projects shown, teachers, parents and businesses, awards and pledges.
6. It is closed with its costs. Spending over the budget needs a reason.

Learners at the exhibition are the enrollment of the schools that came. The exhibition records what it cost. It asks for and approves no money.

Cancelling an exhibition frees its projects for another.

To-Do items cover each answer, correction, marking, the results, the day and the closing within 14 days. An approval waiting five working days gets a reminder.

## Pages and forms

| Address | Who |
|---|---|
| `/edtech/programs`, tab Innovation | those who read the programs |
| `/edtech/innovations/<id>` | the same, the school's CCEO and Program Lead, the mentor and the judges |
| `/edtech/events/<id>` | those who read events, the two who approve, the RVP and the judges |
| `/edtech/innovations/new`, `/edtech/events/exhibition` and the forms on both pages | Project Coordinator |
| approve and return | Regional EdTech Lead and Country Director, each for their own part |
| marks | a judge for their own; the Project Coordinator for a judge from outside |
| `/edtech/settings/categories/new` | administrator |

## A fault of the web's forms, fixed

A form opened straight from a link, such as a To-Do item or a notification, saved correctly but left the page showing the state before the save. This held for every form of the web, not only EdTech's. The page is now drawn again. The change is in `platform/web/src/components/drawer/DrawerHost.tsx`.

## Database and deployment

One migration, `internal/edtech/schema/migrations/0008_innovation.sql`: eleven tables in the `edtech` schema. No table outside it changes, and no database role. It goes with that schema's approval (doc 193) and **must run before the gateway starts**.

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Innovation (`internal/integration/edtech_innovation_test.go`) | 4 tests pass, one of them an exhibition planned, approved twice, judged, held and closed with its costs |
| EdTech, regional, partner, home and To-Do integration tests | pass. The rest of the Go integration tests were not run for this stage |
| Unit tests of the packages changed, `go vet`, lint | pass |
| Web | type check, 521 tests and build pass; lint run on the folder changed |
| Phone app | not changed. Not tried on a real phone |
| Browser | planning, sending, both approvals and submitting projects done by hand; pages opened as Project Coordinator, Country Director, EdTech Lead, a judge and a CCEO on desktop, and as Project Coordinator at phone width: no layout or serious accessibility finding. Marks, results, the day and closing were done only in the integration tests |

## Limits

- A judge from outside has no account. Their marks are as good as the sheet attached.
- The tool knows the links in its own records and those a judge declares. It cannot find a family link nobody mentions.
- A project enters one competition at a time.
- Equipment and results are a later stage.
