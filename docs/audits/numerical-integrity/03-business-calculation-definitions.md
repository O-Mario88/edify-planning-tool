# 3. Definitions

## Where they live

The lists are written once in the existing application (`apps/planning/country_oversight/policy.py`, `apps/core/activity_types.py`, `apps/activities/completion_columns.py`), exported to `platform/backend/internal/workcount/rules.json`, and read by every Go page through package `workcount`. A test fails when the two differ. No new metric system was built.

## Counting work

| Word | Meaning |
|---|---|
| Assigned | Handed to someone. Work handed to a Partner who has not chosen a day is assigned, not planned. |
| Planned | A date, and one of: `accountant_confirmed`, `awaiting_ia_verification`, `closed`, `completed`, `completion_started`, `evidence_accepted`, `evidence_uploaded`, `ia_verified`, `in_progress`, `partner_scheduled`, `planned`, `rescheduled`, `returned_by_ia`, `returned_by_pl`, `salesforce_id_required`, `scheduled`, `submitted_to_pl`. |
| Handed in (done) | `accountant_confirmed`, `awaiting_ia_verification`, `closed`, `completed`, `ia_verified`, `submitted_to_pl`. |
| Completed | `accountant_confirmed`, `closed`, `completed`, `ia_verified`. |
| Approved | `accountant_confirmed`, `closed`, `ia_verified`. Only this earns a target. |
| Called off | `cancelled`, `deferred`, `not_planned`, `rejected`. Never in a total. |
| Late | Its day has passed and it is neither handed in nor called off. |
| Visit | `baseline_ssa_visit`, `coaching_visit`, `core_assessment_visit`, `core_visit`, `donor_visit`, `follow_up_visit`, `in_school_coaching_visit`, `in_school_support`, `partner_ssa_collection`, `school_invitation`, `school_visit`, `school_visit_ssa_collection`, `social_visit`, `story_gathering_visit`, `training_follow_up_visit`. |
| Training | `cluster_training`, `cluster_training_ssa_collection`, `core_training`, `in_school_training`, `school_improvement_training`, `training`. |
| Meeting | `cluster_meeting`, `cluster_meeting_ssa_review`. Never a training. |

## Formulas

| Figure | Formula |
|---|---|
| Visits, trainings, meetings | Different activities. One group session is one, however many schools came. |
| Schools visited or trained | Different schools. A school with one visit or five is one. |
| Attendance rate | Invited schools that came ÷ invited schools. Schools that came uninvited count as attending, not in the rate. |
| Average SSA | Sum of the latest confirmed scores ÷ schools with one. Above a cluster it is weighed by schools, never an average of averages. |
| SSA change | Only over schools with a confirmed score in both years. Without one: no comparison. |
| Achievement | Approved ÷ target. It may pass 100%. Without a target: N/A. |
| Capacity | 560 visits for a CCEO, 280 for a Program Lead. |
| Visits required | 4 for a Core school (2 staff, 2 Partner); 1 for Client, Core Trained and Graduate; none for Champion. |
| Requested | Advances, without the cancelled and those that ask for no money. |
| Money still open | Paid out − accounts accepted − returned. |
| Financial year | 1 October to 30 September. FY 2027 began 1 October 2026. |
| Nothing to measure | N/A, not 0%. A real zero is 0. |

## Rules that were already agreed and stay as they are

- The Planning Monitor and My Plan count an in-school training as a school visit.
- "Schools With A Visit Planned" on the Planning Monitor includes schools handed to Partners, and says so.
- Team Performance counts uploaded assessments, confirmed or not (decided 20 October 2026).

## Agreed during this audit

- Every approved kind of visit, training and meeting counts toward a person's performance. Confirmed by Edwin on 31 December 2026. Before: 2 of 15 visit types, 5 of 6 training types and 1 of 2 meeting types.
- A team's achievement is the average of its people's results, for the month, the quarter and the year alike. Chosen by Edwin on 31 December 2026. Each person's share is rounded only once, at the end (NUM-054). Before, the quarter divided the team's work by the team's target (75% and 95.45% in the brief's example; 298% and 367% on the made-up data).
- "Far Exceeded" is more than 30% over what was expected: above 130%. Exactly 130% is Exceeded. Said by Edwin on 31 December 2026. Before, a person's priorities used 150% and the region's page 120%. The Vice President can still set another limit for a region.

## Definitions that need an answer

| Question | What the app does now |
|---|---|
| Should a quarter be compared with the year's target on Reports? | It is, and the page says so. |
| Should a country's target equal the sum of its people's? | It need not. A target of 240 set for the country stands beside officers' targets that add up to 400, and the split by region shows the 400. |
| How should projects be averaged? | "Avg Annual SSA Delta" gives each project the same weight, whatever its number of schools. |
| Does a loan in default count as "Schools With Loans"? | Not on the cluster pages. The money it paid out does count. |
| Does a person with no target this month pull a district down? | On "Districts most behind" such a person counts as 0%. In the team's own percentage they are left out. |
| Should Cluster "Avg SSA" use this year only? | It uses each school's latest score of any year. |
