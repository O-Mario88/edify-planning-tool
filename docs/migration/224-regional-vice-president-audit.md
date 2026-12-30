# Regional Vice President: the product audit, built

What was built after the owner chose "Build the whole audit" and "Own region,
exceptions by grant" on 30 December 2026. Nothing here is in production, and
everything was tried on made-up data.

## Who reads which region

The Regional Vice President, HR Director, Regional Program Lead, Business
Transformation Officer, Regional EdTech Lead and Teacher Online Learning
Manager read only the region they are appointed to. This replaces the rule of
25 December 2026, under which every regional role read every country.

- An administrator grants another region under "Other regions they may read" on
  the person's permissions form. It is reading only, it is audited, and taking
  it back works at once.
- Each country has its own copy of the application. A copy whose country is in
  a region the person does not reach answers no page and no form
  (`orgstructure.Reach`, asked in `auth`), and its totals leave the person's
  country list (`doorlink`).
- `org_structure` migration 0008 adds the table `other_region`.

## Repairs

| Fault | Now | Where |
|---|---|---|
| The Dashboard and the country page counted schools without an assessment differently | Both count confirmed assessments of the year | `internal/rolehome/vicepresident_read.go` |
| Direct Reports and Tasks counted different tasks | Both count the year's tasks, without the Regional Program Lead's own follow-ups | `internal/regional/tasks.go` |
| Attendance at online sessions was not in the training totals | It is, by channel, and a session a staff plan records too counts once | `internal/regional/facts.go` |
| Escalations, leave and the online learning report did not reach To-Do | They do, and leave it once answered | `internal/todos/rvp.go`, `region.go` |
| To-Do opened the wrong Dashboard view for a budget | It opens the view with the budgets | `internal/todos/rvp.go` |
| A budget or Work Plan of nothing could be sent | It is refused | `internal/moneydesk` |
