# 6. EdTech workflow

## The chain, stage by stage

| Stage | Owner | Typed today | Already known | RETL's part | Where it stalls | Easier |
|---|---|---|---|---|---|---|
| School identified | CCEO, PL | School and program | School, enrollment | None | No list of schools ready for the next program | Suggest them |
| Submitted, accepted | Project Coordinator | A few yes/no answers | Electricity and internet, if assessed | Watch | None found | Keep |
| Partner or staff assigned | Project Coordinator | Partner or person | Partner limits | Watch | Full partner, lifted with a reason | Keep |
| Scheduled | Partner or staff | Day | School, program | Watch | None found | Keep |
| Delivered, evidence | Partner or staff | Attendance, evidence | Facilitator, school | Exceptions | None found | Keep |
| Verified | Impact Assessment | Salesforce number | All of the above | None | Not measured | Keep |
| Observed in class | Project Coordinator records | Observed, applying | Training day | Read | Only 10 of 67 trained schools in the test data | Put it on a visit already planned |
| Equipment | Lender, partner or coordinator | Kind, number | Loan | Read | Same item can be a loan, a purchase and a delivery record | One record |
| In use | Coordinator's check, partner's count | Working, hours | Units | Follow up | The check does not reach the "In use" column | Read both |
| Follow-up | RETL to country | Title, text, person, day | Everything | Send | The coordinator cannot open the task | Fix, then attach the list |
| Sustained | System | Nothing | Checks over time | Read | None yet | Keep |

Each stage before "Observed" was read from the pages and the code. I drove these through the screens: setting up four programs, adding schools to them, the exhibition, and a follow-up task.

## Distinctions the brief demands

| Rule | Holds? | Evidence |
|---|---|---|
| Submission is not acceptance | Yes | Separate steps: Waiting, Accepted |
| Acceptance is not assignment | Yes | 100 accepted, 0 assigned on the EFT tab |
| Assignment is not scheduling | Yes | Separate step |
| Scheduling is not completion | Yes | Separate step |
| Training is not application | Yes | 67 trained, 10 observed |
| Application is not improvement | Yes | Separate figures |
| One school counts once in reach | Yes | 79 schools, matched by hand count |

One warning: Oversight counts 57 Foundations trainings while the EFT tab shows 0 verified. The test trainings were recorded outside the program project, so the tab does not see them. The same split would appear in real life for any training held outside the program.

## The journey

The furthest-step ladder is Not started, Assessed, Equipped, Trained, In use, Sustained. A school must pass each step in order.

| Page | Trained | Why |
|---|---|---|
| Oversight, Countries | 9 | Only schools whose furthest step is Trained |
| Results | 67 | Every school trained |

Thirty trained schools appear as "Not started" because nobody assessed them first. A reader would send them training they already had.

**Proposal.** Count each stage on its own, and show the gaps between stages, because each gap has one owner and one action:

| Gap | Action |
|---|---|
| Equipped, not trained | Ask for Foundations |
| Trained, no equipment | Discuss financing |
| Trained, not observed in 90 days | Observe on the next planned visit |
| Equipped, not in use | Ask for support |
| Foundations done, no Integration | Put forward for Integration |

## Consolidated program table

Four program tabs can become one table with rows EFT, EIT, EIC and OLP. Columns: Target, Submitted, Accepted, Assigned, Scheduled, Completed, Followed up, Using it. Each number opens its schools. See `wireframes/03-programs.png`.

## Workflow comparison

Steps are clicks plus fields. Times are estimates from a fixed rule (see [13-user-journey-results.md](13-user-journey-results.md)), not timings of real people.

| Workflow | Current steps | Proposed steps | Current time | Est. future time | Improvement |
|---|---|---|---|---|---|
| Monday review | 5 pages, 7 clicks | 1 page, 0 to 1 click | 1.6 min | 0.4 min | One page |
| Unused computers to follow-up | 8 views, 14 clicks, 4 fields, names typed | 2 clicks, 1 field (day) | 5 min, and it fails | 0.5 min | List attached, works |
| EFT schools ready for EIT | 2 lists compared by eye | 1 filter, 2 clicks | 6 min | 0.4 min | No comparing |
| Core schools with nothing | 2 pages, 4 fields | 1 page, 2 clicks, 1 field | 3 min | 0.6 min | Action on the row |
| Exhibition approval, both rounds | 8 clicks, 1 text | 7 clicks, 1 text | 2.4 min | 2.3 min | Already good |
| Vendor agreement renewal | 4 clicks, 3 fields, 1 file | Same, with schools and faults shown | 1.8 min | 1.8 min | Better informed |
| Workshop for six countries | Not possible | 1 form, about 8 fields | Outside the tool | 2.5 min | New ability |
| Monthly report | 6 clicks, 4 texts, then reworked to one page | 4 clicks, 3 texts, print | 3.8 min plus rework | 2.7 min | One page, loans included |
| A school's technology story | 3 pages, 8 tables | 1 tab, closed sections | 1.2 min | 0.5 min | One place |
