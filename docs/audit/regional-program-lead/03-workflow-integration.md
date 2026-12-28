# Workflow integration

Each hand-over, who gets it, and where it is stored. Every arrival is a
notification that opens the exact record, and appears in To-Do when it waits
for a person.

| From | To | What | Record |
|---|---|---|---|
| RPL | Country Director | Follow-up from any figure, gap, review, observation or recommendation | `program_lead.follow_up` on `hr_extra_assignment` |
| Country Director | Program Lead | The same, passed on | A second row under the first |
| Program Lead | CCEO | The same | A third row |
| CCEO, Program Lead, CD | Whoever asked them | The answer, with evidence where required | Status and event log |
| RPL | RVP | Escalation; the RVP's direction goes back to the CD | `escalated_at`, `directed_at` |
| RPL | Country Director | Country review, for comment | `program_lead.review` |
| RPL | RVP | Rubric for approval | `program_lead.rubric` |
| RPL | The person's supervisor | Development recommendation | `program_lead.need` |
| Supervisor | HR Director | What was recommended, without what was seen | Notice only |
| RPL | RVP | Report; returned, revised as a new version, approved | `program_lead.report` |
| RPL | RVP | Fund request, and later the accounts | `weekly_fund_request`, `advance_request` |
| RVP | Accountant | Approved request, to pay | Existing money desk |
| RPL | Impact Assessment | Completed activity, to verify | Existing verification |
| HR Director, RVP | RPL | Quarter opened; manager's evaluation | Existing performance conversation |
| Go | Python worker | Figures without names | gRPC; the worker writes nothing |
| Country copy | Regional copy | Totals without names | Front door |

The chain from the RPL to the CCEO and back, and the report to the RVP and
back, were walked in a browser on 28 December 2026, each step signed in as the
person who takes it.
