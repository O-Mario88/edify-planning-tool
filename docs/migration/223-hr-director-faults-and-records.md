# HR Director: eight faults, and who opens HR records

What was built after the owner chose "Fix faults, close HR records" on 30
December 2026. Nothing here is in production, and everything was tried on
made-up data.

## Who opens HR records

Named staff matters stay with Human Resources, administrators and the
person's own managers. Impact Assessment no longer opens 27 HR pages
(`IA_HR_RECORD_PAGES` in `apps/core/navigation.py`), nor their forms. This
narrows the owner's rule of 2 November 2026, which gave that role the
administrator's view apart from settings and users. Impact Assessment keeps
its own leave, its own conversation and learning, the staff list and field
activity. Two rights left the role in `apps/core/rbac.py`: seeing the leave
planner and commenting on policies under review.

The Regional Vice President opens Recruitment, and a supervisor opens the
onboarding of someone who reports to them. Neither got a menu entry: the To-Do
and the notice lead there.

## The faults

| Fault | Now | Where |
|---|---|---|
| Leave sent to HR was hidden behind a status filter | Leave Approvals opens on every request still to decide | `internal/leaveapprovals` |
| Nobody was told of a vacancy, and it could not be declined | The Country Director is told, or the Vice President for a Country Director's post or a country without one. Declining needs a reason, and HR is told either way | `internal/hrforms/recruitment.go`, `internal/programmedesk/recruitment.go` |
| A recommended improvement plan waited unseen | HR gets a notice, a To-Do and a line on HR Today, and may say that a plan does not start | `internal/hrtoday`, `internal/programmedesk/recovery.go` |
| Employees could not send their priorities | "Send to my manager" on their own page. HR's return goes back to the employee | `internal/hrdesk/conversation.go`, `cycle.go` |
| Onboarding was dated from the day of the form, and check-ins could be ticked early | A first working day is asked for and dates everything. A check-in cannot be marked before its day. The direct supervisor confirms readiness | `internal/programmedesk/recruitment.go`, `lifecycle.go` |
| The Vice President's leave had no approver | Human Resources decides it, and nobody else | `internal/leaveapprovals/approver.go` |
| Two compliance counts disagreed | Home, HR Analytics and the register read one count | `internal/hrregister/analytics.go` |
| Employees were not told of awards or plans | They are told, and read their own plan on their conversation page. An escalation to conduct is not announced | `internal/hrforms/recognition.go`, `internal/programmedesk/recovery.go`, `internal/perfconversation/alone.go` |

## Tests

`internal/integration/acceptance_people_test.go` and `acceptance_hr_test.go`
walk every row above, wrong people included.

## For production

A changed list of rights and pages (`apps/core/rbac.py`,
`apps/core/navigation.py`) needs the owner's yes. No migration and no database
role file changed.

## Left as it was

- A Country Director who reviews people reads a plan on the conversation page,
  not on Improvement Plans.
- HR can still approve priorities that were never sent, after a warning.
